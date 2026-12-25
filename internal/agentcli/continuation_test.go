//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type continuationHub struct {
	*eventHub
	mu    sync.Mutex
	turns []provider.Turn
}

func (h *continuationHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if r.Session == "session" && (r.Method == "send" || r.Method == "transcript") {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.Method == "send" {
			if !r.Delegated || r.Turn != h.turns[len(h.turns)-1].ID {
				return nil, errors.New("missing guard")
			}
			h.turns = append(h.turns, provider.Turn{ID: r.ID, Status: "completed", Items: []provider.Item{{Role: "user", Text: r.Text}, {Role: "assistant", Type: "agentMessage", Text: "finished"}}})
			return nil, nil
		}
		return provider.Transcript{Session: provider.Session{ID: "session"}, Turns: append([]provider.Turn{}, h.turns...)}, nil
	}
	return h.eventHub.Call(ctx, target, r)
}

func TestContinueOriginalChild(t *testing.T) {
	s, h, ctx := eventServer(t)
	t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
	h.stopped.Store(true)
	id := launch(t)
	expectLink(t, ctx, s, "completed")
	c := &continuationHub{eventHub: h, turns: []provider.Turn{{ID: "first", Status: "failed", Items: []provider.Item{{Role: "user", Text: "inspect"}}}}}
	s = restartController(t, s, c)
	t.Setenv(delegation.Environment, delegation.Origin("pi", "parent"))
	if execute([]string{"retry", id}, nil).Error == "" {
		t.Fatal("unrelated parent")
	}
	t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
	for _, command := range []string{"retry", "followup"} {
		var r response
		if command == "retry" {
			r = execute([]string{command, id}, nil)
		} else {
			r = execute([]string{command, id}, strings.NewReader("verify"))
		}
		if r.Error != "" {
			t.Fatal(r.Error)
		}
		if execute([]string{"retry", id}, nil).Error == "" {
			t.Fatal("old handle reused")
		}
		id = r.Result.(map[string]any)["task"].(string)
		if v := execute([]string{"wait", id}, nil); v.Error != "" || v.Result.(map[string]any)["answer"] != "finished" {
			t.Fatal(v)
		}
		s = restartController(t, s, c)
		if v := execute([]string{"status", id}, nil); v.Error != "" || v.Result.(map[string]any)["state"] != "completed" {
			t.Fatal(v)
		}
		if execute([]string{"retry", id}, nil).Error == "" {
			t.Fatal("successful turn retried")
		}
	}
	c.mu.Lock()
	if len(c.turns) != 3 || c.turns[1].Items[0].Text != resumeInstruction || c.turns[2].Items[0].Text != "verify" {
		t.Fatal("unexpected prompts")
	}
	c.turns = append(c.turns, provider.Turn{ID: "private", Status: "completed", Items: []provider.Item{{Role: "user", Text: "verify"}}})
	c.mu.Unlock()
	if execute([]string{"followup", id}, strings.NewReader("again")).Error == "" {
		t.Fatal("continued after takeover")
	}
}
