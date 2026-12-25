//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type eventHub struct {
	mockHub
	log                        *provider.EventLog
	changed, approval          atomic.Bool
	missingInput, lagging      atomic.Bool
	reads, heartbeats, notices atomic.Int32
	markedCreate, markedSend   atomic.Bool
}

func (h *eventHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if r.Method == "composer.settings" {
		return []provider.ComposerControl{{ID: "permission", Kind: "permission", Selected: "ask", SelectedPermission: provider.PermissionAsk}}, nil
	}
	if r.Method == "watch" {
		if !r.Lifecycle {
			return nil, errors.New("expected session lifecycle only")
		}
		if r.Probe {
			return h.log.Probe(ctx, r.Session, r.Epoch, r.After)
		}
		if h.heartbeats.Add(1) <= 3 {
			return provider.StreamBatch{Epoch: r.Epoch, Cursor: r.After, Heartbeat: true}, nil
		}
		return h.log.Watch(provider.WithLifecycle(ctx), r.Session, r.Epoch, r.After)
	}
	if target == "local" && r.Session == "parent" {
		switch r.Method {
		case "transcript":
			turn := provider.Turn{ID: "active", Status: "inProgress", Items: []provider.Item{{Role: "tool", Type: "commandExecution", Status: "inProgress", Activities: []provider.Activity{{Kind: "command", Detail: "ReignHub agent run remote codex project"}}}}}
			return provider.Transcript{Session: provider.Session{ID: "parent"}, Turns: []provider.Turn{turn}}, nil
		case "send":
			h.notices.Add(1)
			return nil, nil
		}
	}
	switch r.Method {
	case "create":
		h.markedCreate.Store(r.Delegated)
	case "send":
		h.markedSend.Store(r.Delegated)
		h.sent.Add(1)
		return nil, nil
	case "approvals":
		if h.approval.Load() {
			return []provider.Approval{{SessionID: r.Session}}, nil
		}
		return nil, nil
	case "transcript":
		h.reads.Add(1)
		if h.changed.Load() {
			return provider.Transcript{Turns: []provider.Turn{{ID: "turn"}, {ID: "next", Items: []provider.Item{{Role: "assistant", Type: "agentMessage", Text: "private"}}}}}, nil
		}
		if h.missingInput.Load() || h.lagging.Swap(false) {
			turn := provider.Turn{ID: "turn", Status: "inProgress"}
			if !h.missingInput.Load() {
				turn.Items = []provider.Item{{Role: "user", Text: "inspect"}}
			}
			return provider.Transcript{Session: provider.Session{ID: r.Session}, Turns: []provider.Turn{turn}}, nil
		}
	}
	return h.mockHub.Call(ctx, target, r)
}

func eventServer(t *testing.T) (*Server, *eventHub, context.Context) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "rh-events-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv(delegation.Environment, "")
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	t.Cleanup(cancel)
	h := &eventHub{log: provider.NewEventLog()}
	s, err := Start(ctx, h, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, h, ctx
}
func launch(t *testing.T) string {
	t.Helper()
	r := execute([]string{"run", "remote", "codex", "project"}, strings.NewReader("inspect"))
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	result := r.Result.(map[string]any)
	if result["notification"] != "wait" {
		t.Fatalf("notification = %v", result["notification"])
	}
	return result["task"].(string)
}
func expectLink(t *testing.T, ctx context.Context, s *Server, state string) Link {
	t.Helper()
	revision := ""
	for {
		snap, err := s.Watch(ctx, revision)
		if err != nil {
			t.Fatal(state, err)
		}
		revision = snap.Revision
		if len(snap.Links) == 1 {
			l := snap.Links[0]
			if l.State == state {
				return l
			}
		}
	}
}

func TestWaitWakesOnApprovalAndCompletionWithoutHistoryPolling(t *testing.T) {
	s, h, ctx := eventServer(t)
	id := launch(t)
	expectLink(t, ctx, s, "inProgress")
	wait := func() <-chan response {
		ch := make(chan response, 1)
		go func() { ch <- execute([]string{"wait", id}, nil) }()
		return ch
	}
	first := wait()
	h.log.Publish(provider.StreamEvent{SessionID: "session", Kind: "delta", Delta: "secret"})
	select {
	case <-first:
		t.Fatal("early wake")
	case <-time.After(80 * time.Millisecond):
	}
	if h.reads.Load() != 1 || h.heartbeats.Load() != 4 {
		t.Fatal("heartbeat or text caused transcript reads", h.reads.Load(), h.heartbeats.Load())
	}
	h.approval.Store(true)
	h.log.Publish(provider.StreamEvent{SessionID: "session", Kind: "approval"})
	if r := <-first; r.Error != "" || r.Result.(map[string]any)["state"] != "needsApproval" {
		t.Fatal("no approval wake", r.Error)
	}
	if s.PrepareQuit() {
		t.Fatal("quit during approval")
	}
	h.approval.Store(false)
	h.log.Publish(provider.StreamEvent{SessionID: "session", Kind: "approval"})
	expectLink(t, ctx, s, "inProgress")
	second := wait()
	h.stopped.Store(true)
	h.log.Reset()
	if r := <-second; r.Error != "" || r.Result.(map[string]any)["answer"] != "done" {
		t.Fatal("reset lost completion", r.Error)
	}
	if h.sent.Load() != 1 || h.notices.Load() != 0 {
		t.Fatal("unexpected write")
	}
}

func TestWaitThroughIncompleteHistory(t *testing.T) {
	for _, scenario := range []string{"empty first turn", "completion ahead of history", "stale takeover"} {
		t.Run(scenario, func(t *testing.T) {
			s, h, ctx := eventServer(t)
			t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
			h.missingInput.Store(scenario == "empty first turn")
			h.changed.Store(scenario == "stale takeover")
			id := launch(t)
			switch scenario {
			case "empty first turn":
				link := expectLink(t, ctx, s, "unconfirmed")
				if !link.Active || !s.RunningParents("claude-code")["parent"] {
					t.Fatal("lost the active parent before its input was available")
				}
				h.missingInput.Store(false)
			case "stale takeover":
				expectLink(t, ctx, s, "changed")
				h.changed.Store(false)
			default:
				expectLink(t, ctx, s, "inProgress")
				h.lagging.Store(true)
			}
			done := make(chan response, 1)
			go func() { done <- execute([]string{"wait", id}, nil) }()
			if scenario == "stale takeover" {
				expectLink(t, ctx, s, "inProgress")
			}
			h.stopped.Store(true)
			h.log.Publish(provider.StreamEvent{SessionID: "session", TurnID: "turn", Kind: "turn", Status: "completed"})
			select {
			case r := <-done:
				if r.Error != "" || r.Result.(map[string]any)["answer"] != "done" {
					t.Fatal("failed to recover the original result", r.Error)
				}
			case <-ctx.Done():
				t.Fatal("wait needed an unrelated task to wake up")
			}
			expectLink(t, ctx, s, "completed")
			if h.sent.Load() != 1 || h.notices.Load() != 0 {
				t.Fatal("duplicate submission or synthetic message")
			}
		})
	}
}

func TestQuitDuringWait(t *testing.T) {
	s, h, ctx := eventServer(t)
	id := launch(t)
	expectLink(t, ctx, s, "inProgress")
	done := make(chan response, 1)
	go func() { done <- execute([]string{"wait", id}, nil) }()
	for {
		r := execute([]string{"activity"}, nil)
		a, ok := r.Result.(map[string]any)
		if r.Error != "" || !ok || len(a) != 2 || a["running"] != 1.0 {
			t.Fatal("incorrect activity counts")
		}
		if a["waiters"] == 1.0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("waiter never attached")
		case <-time.After(time.Millisecond):
		}
	}
	if s.PrepareQuit() {
		t.Fatal("quit during execution")
	}
	s.Close()
	select {
	case r := <-done:
		if !strings.Contains(r.Error, "Agent Swarm stopped") || r.Result.(map[string]any)["task"] != id || h.sent.Load() != 1 || h.stopped.Load() {
			t.Fatal("missing task identity, incorrect disconnect or replay", r.Error)
		}
	case <-ctx.Done():
		t.Fatal("shutdown did not release waiter")
	}
}

func TestQuitAndTaskAdmission(t *testing.T) {
	s, h, _ := eventServer(t)
	s.mu.Lock()
	s.tasks["reservation"] = task{state: "submitted"}
	s.mu.Unlock()
	if s.PrepareQuit() {
		t.Fatal("missed a child without a session ID")
	}
	s.update("reservation", "completed")
	if !s.PrepareQuit() {
		t.Fatal("completed task blocked quit")
	}
	r := execute([]string{"run", "remote", "codex", "project"}, strings.NewReader("inspect"))
	if !strings.Contains(r.Error, "shutting down") || h.sent.Load() != 0 {
		t.Fatal("task admitted after quit was approved")
	}
}

func TestParentWaitReturnsInOriginalTurn(t *testing.T) {
	for _, scenario := range []string{"normal", "fast", "child changed"} {
		t.Run(scenario, func(t *testing.T) {
			s, h, ctx := eventServer(t)
			if scenario == "fast" {
				h.stopped.Store(true)
				t.Setenv("CODEX_THREAD_ID", "parent")
			} else {
				t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
			}
			id := launch(t)
			if !h.markedCreate.Load() || !h.markedSend.Load() {
				t.Fatal("missing verified child role")
			}
			if scenario != "fast" {
				l := expectLink(t, ctx, s, "inProgress")
				if l.ParentSession != "parent" || l.ParentAgent != "claude-code" || l.Session != "session" || l.Target != "remote" || !l.Active || !s.RunningParents("claude-code")["parent"] {
					t.Fatal("missing relationship")
				}
				h.changed.Store(scenario == "child changed")
				h.stopped.Store(true)
				h.log.Publish(provider.StreamEvent{SessionID: "session", Kind: "turn", Status: "completed"})
			}
			r := execute([]string{"wait", id}, nil)
			if scenario == "child changed" {
				if r.Error == "" || r.Result.(map[string]any)["answer"] != nil {
					t.Fatal("read later turn")
				}
			} else if r.Error != "" || r.Result.(map[string]any)["answer"] != "done" {
				t.Fatal("no same-turn tool result", r.Error)
			}
			if len(s.RunningParents("claude-code")) != 0 || h.notices.Load() != 0 || h.sent.Load() != 1 {
				t.Fatal("stale activity, synthetic input or duplicate write")
			}
		})
	}
}

func TestRunningParentsUntilLastChildFinishes(t *testing.T) {
	s, _, _ := eventServer(t)
	p := origin{agent: "codex-app", session: "parent", turn: "turn"}
	s.mu.Lock()
	s.tasks["a"] = task{parent: p, state: "inProgress"}
	s.tasks["b"] = task{parent: p, state: "needsApproval"}
	s.mu.Unlock()
	s.update("a", "completed")
	if !s.RunningParents(p.agent)[p.session] || len(s.RunningParents("other")) != 0 {
		t.Fatal("incorrect sibling activity")
	}
	s.update("b", "failed")
	if len(s.RunningParents(p.agent)) != 0 {
		t.Fatal("last terminal child left parent busy")
	}
}

func TestNoUnverifiedParent(t *testing.T) {
	s, _, ctx := eventServer(t)
	for _, r := range []request{
		{Origin: delegation.Origin("claude-code", "parent") + "x", Thread: "parent"},
		{Thread: "parent", Args: []string{"run", "remote", "another", "project"}},
	} {
		if parent, _ := s.parent(ctx, r); parent.session != "" {
			t.Fatal("accepted unverified origin")
		}
	}
}
