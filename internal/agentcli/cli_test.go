//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type mockHub struct {
	sent        atomic.Int32
	stopped     atomic.Bool
	interrupted bool
}

func (h *mockHub) List() ([]map[string]any, error) {
	return []map[string]any{{"id": "remote", "connected": true, "name": "fixture", "key": "secret"}}, nil
}
func (h *mockHub) Call(_ context.Context, target string, r control.Request) (any, error) {
	if target != "remote" || !r.Fresh {
		return nil, errors.New("unexpected route")
	}
	switch r.Method {
	case "providers":
		return []provider.Status{{ID: "codex", Enabled: true, State: "ready", Capabilities: provider.Capabilities{Create: true, Send: true, ProjectCreate: true, ProjectList: true}}}, nil
	case "projects":
		return []provider.Project{{ID: "project", Name: "example", Root: "/remote/example"}}, nil
	case "create":
		if r.Options.ProjectID != "project" || r.Options.CWD != "/remote/example" {
			return nil, errors.New("invalid project")
		}
		return provider.Session{ID: "session"}, nil
	}
	if r.Session != "session" {
		return nil, errors.New("unexpected session")
	}
	switch r.Method {
	case "send":
		h.sent.Add(1)
		return nil, errors.New("acknowledgement lost")
	case "transcript":
		state := "inProgress"
		if h.stopped.Load() {
			state = "completed"
		}
		session := provider.Session{ID: r.Session}
		if h.interrupted {
			session.Status = "interrupted"
		}
		return provider.Transcript{Session: session, Turns: []provider.Turn{{ID: "turn", Status: state, Items: []provider.Item{{Role: "user", Text: "inspect"}, {Role: "tool", Text: "secret"}, {Role: "assistant", Type: "agentMessage", Text: "done"}}}}}, nil
	case "interrupt":
		h.stopped.Store(r.Turn == "turn")
		return nil, nil
	}
	return nil, errors.New("unsupported")
}

func TestTaskDisconnect(t *testing.T) {
	for _, verb := range []string{"wait", "status", "run", "cancel", "activity"} {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = json.NewDecoder(server).Decode(&request{})
		}()
		r := exchange(client, request{Args: []string{verb, "id"}})
		client.Close()
		if r.Error == "" || strings.Contains(r.Error, "No confirmed result") != (verb == "run" || verb == "cancel") {
			t.Fatalf("%s disconnect: %s", verb, r.Error)
		}
		if (verb == "wait" || verb == "status") && r.Result.(map[string]string)["task"] != "id" {
			t.Fatal("lost task ID")
		}
	}
}

func TestInterruptedHostWithStaleTurn(t *testing.T) {
	h := &mockHub{interrupted: true}
	s := &Server{hub: h}
	child := task{target: "remote", session: "session", digest: sha256.Sum256([]byte("inspect"))}
	for _, cancel := range []bool{false, true} {
		r := s.readTask(t.Context(), "id", child, cancel)
		if r.Error != "" || !reflect.DeepEqual(r.Result, taskResult{ID: "id", State: "interrupted"}) || h.stopped.Load() {
			t.Fatal("stale in-progress turn exposed partial results or allowed cancellation")
		}
	}
}

func TestDelegationSocket(t *testing.T) {
	// Keep the socket below the Unix path limit even with a long test name.
	dir, e := os.MkdirTemp("/tmp", "rh-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("REIGNHUB_AGENT_ORIGIN", "")
	t.Setenv("HOME", dir)
	h := new(mockHub)
	srv, err := Start(t.Context(), h, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	invoke := func(args ...string) response {
		var output bytes.Buffer
		input := strings.NewReader("inspect")
		if path := os.Getenv("REIGNHUB_TEST_EXECUTABLE"); path != "" {
			cmd := exec.CommandContext(t.Context(), path, append([]string{"agent"}, args...)...)
			cmd.Stdout = &output
			cmd.Stdin = input
			_ = cmd.Run()
		} else {
			Run(args, input, &output)
		}
		var res response
		if json.Unmarshal(output.Bytes(), &res) != nil || strings.Contains(output.String(), "secret") {
			t.Fatal("bad CLI result")
		}
		return res
	}
	if invoke("activity").Error != "" || invoke("devices").Error != "" || invoke("agents", "remote").Error != "" || invoke("projects", "remote", "codex").Error != "" {
		t.Fatal("discovery unavailable")
	}
	if invoke("run", "remote", "codex", currentProject).Error == "" || invoke("run", "remote", "codex", deviceWorkspace).Error == "" || invoke("run", "remote", "codex", "/tmp").Error == "" || invoke("status", "session").Error == "" {
		t.Fatal("accepted raw path/session")
	}
	r := invoke("run", "remote", "codex", "project")
	if r.Error == "" || r.Result == nil {
		t.Fatal("expected unknown write with handle")
	}
	id := r.Result.(map[string]any)["task"].(string)
	if invoke("cancel", id).Error != "" || !h.stopped.Load() {
		t.Fatal("failed to cancel")
	}
	r = invoke("status", id)
	if r.Error != "" || r.Result.(map[string]any)["answer"] != "done" || h.sent.Load() != 1 {
		t.Fatal("wrong result or replay")
	}
}

func TestSplitRequestTerminator(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	if err := client.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		dec := json.NewDecoder(server)
		var r request
		if err := dec.Decode(&r); err != nil {
			t.Error(err)
			cancel()
			return
		}
		cancelOnDisconnect(dec, cancel)
	}()
	for _, fragment := range []string{`{"Args":["devices"]}`, "\n", " "} {
		if _, err := client.Write([]byte(fragment)); err != nil || ctx.Err() != nil {
			t.Fatal("trailing whitespace interrupted the request", err)
		}
	}
	client.Close()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("client disconnect did not cancel the request")
	}
}
