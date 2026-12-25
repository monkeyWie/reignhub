//go:build (darwin && !ios) || (linux && !android)

package clienthub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/remote"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

func TestDirectAcrossEncryptedRelay(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "rh-direct-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	hub, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	token := strings.Repeat("x", 32)
	service := relay.New(token)
	service.Authorize = func(credential, id, role string) (string, bool) { return "paired-client", credential == token }
	server := httptest.NewServer(service)
	defer server.Close()
	pair := remote.Pairing{Relay: "ws" + strings.TrimPrefix(server.URL, "http"), Host: relay.ID(), Key: strings.Repeat("ab", 32), RelayToken: token}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var allow atomic.Bool
	d := &control.Dispatcher{Terminals: terminal.New(ctx, nil), DeviceLinkAllowed: allow.Load, RemoteTerminalAllowed: func() bool { return !allow.Load() }}
	defer d.Terminals.Close()
	monitor := remote.NewHostStatus(pair.Relay)
	go remote.RunHostObserved(ctx, pair, remote.Options{RelayOnly: true}, d, monitor)
	for monitor.Snapshot().State != "connected" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	client, err := remote.Connect(ctx, pair, remote.Options{RelayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	hub.connections["test"] = client
	if err = hub.DB.SaveEnvironment("test", Saved{ID: "test", Name: "test host", Host: pair.Host, Key: pair.Key, Service: server.URL}); err != nil {
		t.Fatal(err)
	}
	srv, err := agentcli.StartWithDelegation(ctx, hub, hub.DB.DB, false)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	run := func(ok bool, stdin string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if status := agentcli.Run(args, strings.NewReader(stdin), &out); (status == 0) != ok {
			t.Fatalf("unexpected %s status %d: %.240s", args[0], status, out.String())
		}
		return out.String()
	}
	src, dst, copyPath := filepath.Join(home, "a file"), filepath.Join(home, "remote"), filepath.Join(home, "local")
	data := bytes.Repeat([]byte("a\x00b"), 200000)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	run(false, "", "agents", "test")
	run(false, "", "push", "local", src, dst)
	if refusal := run(false, "", "push", "test", src, dst); !strings.Contains(refusal, "DEVICE_LINK_DENIED") {
		t.Fatal("host consent", refusal)
	}
	allow.Store(true)
	run(true, "", "push", "test", src, dst)
	run(false, "", "push", "test", src, dst)
	run(true, "", "pull", "test", dst, copyPath)
	got, err := os.ReadFile(copyPath)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("transfer changed binary contents", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(terminal.Command{Argv: []string{exe, "-test.run=^TestDirectCommandFixture$"}, CWD: home})
	out := run(true, string(in), "exec", "test")
	if !strings.Contains(out, "fixture-output") || !strings.Contains(out, `"exitCode":0`) {
		t.Fatal("missing command result", out)
	}
	var count int
	if err := hub.DB.QueryRow("SELECT count(*) FROM delegation_tasks").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected delegation", err)
	}
	allow.Store(false)
	if refusal := run(false, string(in), "exec", "test"); !strings.Contains(refusal, "DEVICE_LINK_DENIED") {
		t.Fatal("target revocation failed", refusal)
	}
}
func TestDirectCommandFixture(t *testing.T) { os.Stdout.WriteString("fixture-output") }
