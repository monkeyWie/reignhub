//go:build (darwin && !ios) || (linux && !android)

package codex

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Exercises the installed transport with an isolated Codex home and a delayed
// local model response. The wrapper records only the fixture server's own PID.
func TestInstalledPrivateRuntimeRetainsTurn(t *testing.T) {
	cli := os.Getenv("REIGN_TEST_CODEX_BINARY")
	if cli == "" {
		t.Skip("set REIGN_TEST_CODEX_BINARY to an installed CLI with local socket support")
	}
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("OPENAI_API_KEY", "fixture")
	t.Setenv("REIGN_FIXTURE_CLI", cli)
	pids := filepath.Join(dir, "started")
	t.Setenv("REIGN_FIXTURE_PIDS", pids)
	wrapper := filepath.Join(dir, "cli")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\ncase \" $* \" in *' --listen unix://'* ) echo $$ >> \"$REIGN_FIXTURE_PIDS\" ;; esac\nexec \"$REIGN_FIXTURE_CLI\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	started := func() []string {
		data, _ := os.ReadFile(pids)
		return strings.Fields(string(data))
	}
	kill := func(pid string) {
		n, err := strconv.Atoi(pid)
		if err != nil || n <= 1 {
			t.Fatalf("unexpected fixture process %q", pid)
		}
		proc, err := os.FindProcess(n)
		if err == nil {
			_ = proc.Kill()
		}
	}
	stopped := map[string]bool{}
	t.Cleanup(func() {
		for _, pid := range started() {
			if !stopped[pid] {
				kill(pid)
			}
		}
	})
	accepted, release := make(chan struct{}, 1), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case accepted <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"test"}}`,
			`{"type":"response.output_item.done","item":{"id":"answer","type":"message","role":"assistant","content":[{"type":"output_text","text":"fixture complete"}]}}`,
			`{"type":"response.completed","response":{"id":"test","status":"completed","output":[]}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer model.Close()
	defer finish()
	settings := fmt.Sprintf("model = \"fixture\"\nmodel_provider = \"fixture\"\n[model_providers.fixture]\nname = \"Fixture\"\nwire_api = \"responses\"\nbase_url = %q\n", model.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: filepath.Join(dir, "hub"), CodexCLI: wrapper}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	connect := func() *Provider {
		p := New(cfg, "", events.New())
		if err := p.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Close() })
		if p.endpoint != "local-socket" {
			t.Fatal("expected persistent runtime")
		}
		return p
	}
	first := connect()
	thread, err := first.Create(ctx, provider.CreateOptions{CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Send(ctx, thread.ID, "fixture request"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	first.Close()
	second := connect()
	if len(started()) != 1 || second.loadedRuntimeClient(thread.ID) == nil {
		t.Fatal("new controller did not recover original owner")
	}
	if _, err := second.Probe(ctx, thread.ID, "", 0); err != nil {
		t.Fatal(err)
	}
	if !second.isCreatedThread(thread.ID) {
		t.Fatal("original owner did not subscribe to the active turn")
	}
	finish()
	for {
		transcript, err := second.Transcript(ctx, thread.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(transcript.Turns) == 1 && transcript.Turns[0].Status == "completed" {
			found := false
			for _, item := range transcript.Turns[0].Items {
				found = found || item.Text == "fixture complete"
			}
			if !found || requests.Load() != 1 {
				t.Fatal("turn response lost or request replayed")
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	if err := second.RestartRuntime(ctx); err != nil {
		t.Fatalf("restart reattached executor: %v", err)
	}
	stopped[started()[0]] = true
	if len(started()) != 2 || started()[0] == started()[1] {
		t.Fatal("manual restart reused the old executor")
	}
	if models, err := second.ProjectModels(ctx, dir); err != nil || len(models) == 0 {
		t.Fatalf("new executor has no model catalogue: %v", err)
	}
	second.Close()
	stopped[started()[1]] = true
	kill(started()[1])
	connect()
	if len(started()) != 3 {
		t.Fatal("lost server was not replaced")
	}
}

func TestRestartRejectsUnrelatedSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	// Use a short rendezvous even when the default macOS temp path is long.
	dir, err := os.MkdirTemp("/tmp", "rh-sock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", target)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := stopPrivateListener(t.Context(), "codex", path, func() { t.Fatal("unrelated listener was detached") }); !errors.Is(err, errPrivateOwner) {
		t.Fatalf("unexpected identity check: %v", err)
	}
}
