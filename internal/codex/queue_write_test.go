package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestCodexNativeQueue(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		t.Run(map[bool]string{true: "desktop", false: "private"}[desktop], func(t *testing.T) {
			p := New(config.Config{}, "", events.New())
			added := make(chan string, 3)
			backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
				params := decodeObject(m.Params)
				if params["threadId"] != "selected" {
					t.Errorf("wrong thread for %s", m.Method)
				}
				switch m.Method {
				case "thread/turns/list":
					if desktop {
						t.Error("read stale rollout instead of owner")
					}
					return map[string]any{"data": []any{map[string]string{"id": "current", "status": "inProgress"}}}, nil
				case "thread/queue/add":
					input := object(array(params["input"])[0])
					if input["text"] != "follow up" || input["text_elements"] == nil {
						t.Error("invalid submission")
					}
					client := stringValue(params["clientUserMessageId"])
					added <- client
					return map[string]any{"queuedSubmission": map[string]string{"id": "server", "clientUserMessageId": client}}, nil
				case "thread/queue/delete":
					return map[string]bool{"deleted": params["queuedSubmissionId"] == "server"}, nil
				default:
					t.Errorf("unexpected method %s", m.Method)
					return nil, nil
				}
			})
			if desktop {
				f := attachIPCFixture(t, p, nil)
				f.b.mu.Lock()
				f.b.followed["selected"] = &followedThread{owner: "desktop", changed: make(chan struct{}), state: rawJSON(map[string]any{"turns": []any{map[string]string{"id": "current", "status": "inProgress"}}})}
				f.b.mu.Unlock()
			}
			ctx := context.Background()
			if err := p.Enqueue(ctx, "selected", "old", "follow up", nil); !errors.Is(err, provider.ErrTurnChanged) {
				t.Fatal(err)
			}
			for range 2 {
				if err := p.Enqueue(ctx, "selected", "current", "follow up", nil); err != nil {
					t.Fatal(err)
				}
			}
			if len(added) != 2 {
				t.Fatal("unexpected add count")
			}
			if a, b := <-added, <-added; a == "" || a == b {
				t.Fatal("duplicate client IDs")
			}
			if err := p.RemoveQueued(ctx, "selected", "server"); err != nil {
				t.Fatal(err)
			}
			if err := p.RemoveQueued(ctx, "selected", "gone"); !errors.Is(err, provider.ErrTurnChanged) {
				t.Fatal(err)
			}
		})
	}
}

func TestCodexResumeOnlyCurrentQueueHead(t *testing.T) {
	p := New(config.Config{}, "", events.New())
	starts := make(chan bool, 2)
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "thread/queue/list":
			return map[string]any{"data": []any{map[string]string{"id": "first"}, map[string]string{"id": "second"}}}, nil
		case "thread/read":
			return map[string]any{"thread": map[string]any{"id": "selected", "status": map[string]string{"type": "idle"}}}, nil
		case "thread/queue/start":
			starts <- stringValue(decodeObject(m.Params)["queuedSubmissionId"]) == "first"
			return map[string]any{"turn": map[string]string{"id": "next"}}, nil
		default:
			t.Errorf("unexpected %s", m.Method)
			return nil, nil
		}
	})
	p.created = map[string]*rpc.Client{"selected": p.client}
	if err := p.ResumeQueue(context.Background(), "selected", "second"); !errors.Is(err, provider.ErrTurnChanged) {
		t.Fatal(err)
	}
	if err := p.ResumeQueue(context.Background(), "selected", "first"); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 1 || !<-starts {
		t.Fatal("wrong queue dispatch")
	}
}
