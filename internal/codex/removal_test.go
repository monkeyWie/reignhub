package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestRemoveDeletesExactThreadAndRejectsRunningWork(t *testing.T) {
	var busy, loseReply atomic.Bool
	var deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ws, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(req.Context())
			if err != nil {
				return
			}
			var message rpc.Message
			_ = json.Unmarshal(raw, &message)
			if message.Method == "initialized" {
				continue
			}
			result := any(map[string]any{})
			switch message.Method {
			case "initialize":
			case "thread/list":
				result = json.RawMessage(`{"data":[{"id":"chosen","source":"cli"}],"nextCursor":"next"}`)
			case "project/list":
				result = json.RawMessage(`{"data":[]}`)
			case "thread/read", "thread/delete":
				var params struct {
					ThreadID string `json:"threadId"`
				}
				_ = json.Unmarshal(message.Params, &params)
				if params.ThreadID != "chosen" {
					t.Error("wrong thread", params.ThreadID)
					return
				}
				if message.Method == "thread/read" {
					status := "idle"
					if busy.Load() {
						status = "active"
					}
					result = map[string]any{"thread": map[string]any{"id": "chosen", "status": map[string]any{"type": status}}}
				} else {
					deletes.Add(1)
					if loseReply.Load() {
						return
					}
				}
			default:
				t.Error("unexpected ownership/execution RPC", message.Method)
				return
			}
			response, _ := json.Marshal(map[string]any{"id": message.ID, "result": result})
			_ = ws.Write(req.Context(), websocket.MessageText, response)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := rpc.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{client: c, cfg: config.Config{DataDir: t.TempDir()}}
	deleteOriginal := provider.RemovalOptions{DeleteOriginal: true}
	defer p.Close()
	busy.Store(true)
	if err := p.RemoveSession(ctx, "chosen", deleteOriginal); err == nil || deletes.Load() != 0 {
		t.Fatal("running thread was deleted", err)
	}
	busy.Store(false)
	detach := &Provider{client: c, cfg: config.Config{DataDir: t.TempDir()}}
	if err := detach.RemoveSession(ctx, "chosen", provider.RemovalOptions{}); err != nil || deletes.Load() != 0 {
		t.Fatal("default removal touched the original", err)
	}
	reopened := &Provider{client: c, cfg: detach.cfg}
	page, err := reopened.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 0 || page.NextCursor != "next" {
		t.Fatal("detached thread returned or broke pagination", page, err)
	}
	if err := reopened.RemoveSession(ctx, "chosen", deleteOriginal); err == nil || deletes.Load() != 0 {
		t.Fatal("stale delete after detachment")
	}

	if err := p.RemoveSession(ctx, "chosen", deleteOriginal); err != nil || deletes.Load() != 1 {
		t.Fatal(err, deletes.Load())
	}
	loseReply.Store(true)
	if err := p.RemoveSession(ctx, "chosen", deleteOriginal); !control.OutcomeUnknown(err) || deletes.Load() != 2 {
		t.Fatal("lost acknowledgement allowed replay", err)
	}
}
