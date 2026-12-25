package agentcli

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type waitAnyHub struct {
	started, stopped chan struct{}
	reads, writes    atomic.Int32
}

func (h *waitAnyHub) List() ([]map[string]any, error) { return nil, nil }

func (h *waitAnyHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	switch r.Method {
	case "approvals":
		return []provider.Approval{{SessionID: r.Session}}, nil
	case "transcript":
		h.reads.Add(1)
	default:
		h.writes.Add(1)
		return nil, errors.New("unexpected RPC")
	}
	state := "completed"
	switch r.Session {
	case "slow":
		close(h.started)
		<-ctx.Done()
		close(h.stopped)
		return nil, ctx.Err()
	case "offline":
		return nil, errors.New("offline")
	case "approval":
		state = "inProgress"
	}
	return provider.Transcript{Session: provider.Session{ID: r.Session}, Turns: []provider.Turn{{ID: "turn", Status: state, Items: []provider.Item{
		{Role: "user", Text: "inspect"}, {Role: "assistant", Type: "agentMessage", Text: "done"},
	}}}}, nil
}

func waitAnyFixture(t *testing.T, states map[string]string) (*Server, *waitAnyHub, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	h := &waitAnyHub{started: make(chan struct{}), stopped: make(chan struct{})}
	s := &Server{life: ctx, hub: h, tasks: map[string]task{}, changed: make(chan struct{}), waiters: make(chan struct{}, 1)}
	s.SetDelegation(true)
	t.Cleanup(func() { s.SetDelegation(false) })
	for id, state := range states {
		s.tasks[id] = task{session: id, target: "remote", agent: "test", expiry: time.Now().Add(time.Hour), state: state, digest: sha256.Sum256([]byte("inspect"))}
	}
	return s, h, ctx
}

// Exercise the full listener route, including validation, cancellation on
// disconnect and the shared waiter slot. No user-scoped socket is opened.
func runWaitAny(t *testing.T, s *Server, ids ...string) <-chan response {
	t.Helper()
	client, server := net.Pipe()
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	go s.handle(s.life, server, slots)
	out := make(chan response, 1)
	go func() {
		defer client.Close()
		out <- exchange(client, request{Args: append([]string{"wait", "--any"}, ids...)})
	}()
	return out
}

func TestWaitAnyIndependentCompletion(t *testing.T) {
	for _, scenario := range []struct{ id, state string }{{"fast", "completed"}, {"approval", "needsApproval"}} {
		t.Run(scenario.state, func(t *testing.T) {
			s, h, ctx := waitAnyFixture(t, map[string]string{"slow": "completed", scenario.id: "running", "other": "reconnecting"})
			done := runWaitAny(t, s, "slow", "other", scenario.id)
			select {
			case <-h.started:
			case <-ctx.Done():
				t.Fatal("slow read never started")
			}
			if len(s.waiters) != 1 || h.reads.Load() != 1 {
				t.Fatal("expected one listener slot and one terminal read")
			}
			s.update(scenario.id, scenario.state)
			select {
			case reply := <-done:
				m, ok := reply.Result.(map[string]any)
				if reply.Error != "" || !ok || m["task"] != scenario.id || m["state"] != scenario.state {
					t.Fatal(reply)
				}
			case <-ctx.Done():
				t.Fatal("stalled on disconnected sibling")
			}
			select {
			case <-h.stopped:
			case <-ctx.Done():
				t.Fatal("losing transcript read not cancelled")
			}
			if h.writes.Load() != 0 || h.reads.Load() != 2 {
				t.Fatal("wait changed tasks or polled active transcripts")
			}
		})
	}
}

func TestWaitAnyReadErrors(t *testing.T) {
	s, h, ctx := waitAnyFixture(t, map[string]string{"offline": "completed", "fast": "completed", "pending": "running"})
	if r := s.waitAny(ctx, []string{"pending", "missing"}); r.Error == "" || r.Result.(map[string]string)["task"] != "missing" {
		t.Fatal(r)
	}
	if h.reads.Load() != 0 {
		t.Fatal("read before checking all handles")
	}
	if r := s.waitAny(ctx, []string{"offline", "pending"}); r.Error == "" || r.Result.(map[string]string)["task"] != "offline" {
		t.Fatal(r)
	}
	r := s.waitAny(ctx, []string{"offline", "fast"})
	if result, ok := r.Result.(taskResult); !ok || r.Error != "" || result.ID != "fast" || result.Answer != "done" {
		t.Fatal(r)
	}
}

func TestWaitAnyDisabled(t *testing.T) {
	s, h, ctx := waitAnyFixture(t, map[string]string{"slow": "completed", "pending": "running"})
	done := runWaitAny(t, s, "pending", "slow")
	select {
	case <-h.started:
	case <-ctx.Done():
		t.Fatal("wait did not start")
	}
	s.SetDelegation(false)
	select {
	case r := <-done:
		m, ok := r.Result.(map[string]any)
		if !ok || m["task"] != nil || !strings.Contains(r.Error, "stopped") {
			t.Fatal(r)
		}
		ids, ok := m["tasks"].([]any)
		if !ok || len(ids) != 2 || ids[0] != "pending" || ids[1] != "slow" {
			t.Fatal("disconnect lost IDs", m)
		}
	case <-ctx.Done():
		t.Fatal("disable did not release waiter")
	}
}

func TestWaitAnyExpiry(t *testing.T) {
	s, h, ctx := waitAnyFixture(t, map[string]string{"left": "preparing", "right": "inProgress"})
	left := s.tasks["left"]
	left.expiry = time.Now().Add(15 * time.Millisecond)
	s.tasks["left"] = left
	r := s.waitAny(ctx, []string{"right", "left"})
	if !strings.Contains(r.Error, "expired") || r.Result.(map[string]string)["task"] != "left" || h.reads.Load() != 0 {
		t.Fatal("wait missed expiry", r)
	}
}

func TestWaitAnyWorkflowNodes(t *testing.T) {
	for _, state := range []string{"blocked", "cancelled", "unsent"} {
		t.Run(state, func(t *testing.T) {
			s, h, ctx := waitAnyFixture(t, map[string]string{"queued": "queued", "outcome": state})
			for id, current := range s.tasks {
				current.session = ""
				current.node = &nodeMeta{Workflow: "fixture", Key: id}
				s.tasks[id] = current
			}
			reply := s.waitAny(ctx, []string{"queued", "outcome"})
			result, ok := reply.Result.(taskResult)
			if !ok || reply.Error != "" || result.ID != "outcome" || result.State != state || h.reads.Load() != 0 {
				t.Fatal("bad terminal result for a sessionless node", reply)
			}
		})
	}
}
