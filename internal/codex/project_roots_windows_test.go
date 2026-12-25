package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestWindowsProjectThreadConfirmation(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	const main = `d:\code\thunder_2025`
	const extra = `d:\code\ext-helper`
	const primary = `D:\code\thunder_2025`
	const secondary = `D:\code\ext-helper`
	for _, tt := range []struct {
		name, project string
		roots         []string
		accept        bool
	}{
		{"drive case", "selected", []string{primary, secondary}, true},
		{"different project", "other", []string{primary, secondary}, false},
		{"different drive", "selected", []string{primary, `E:\code\ext-helper`}, false},
		{"different directory", "selected", []string{primary, `D:\code\other`}, false},
		{"different primary", "selected", []string{secondary, primary}, false},
		{"missing root", "selected", []string{primary}, false},
		{"directory case", "selected", []string{primary, `D:\code\EXT-helper`}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				for {
					_, raw, err := ws.Read(r.Context())
					if err != nil {
						return
					}
					var m rpc.Message
					if json.Unmarshal(raw, &m) != nil {
						return
					}
					var result any
					switch m.Method {
					case "initialize":
						result = map[string]any{}
					case "initialized":
						continue
					case "project/read":
						result = map[string]any{"project": map[string]any{"id": "selected", "roots": []map[string]string{{"path": main}, {"path": extra}}}}
					case "thread/start":
						result = map[string]any{"thread": map[string]string{"id": "created", "projectId": tt.project, "cwd": main}, "runtimeWorkspaceRoots": tt.roots}
					default:
						t.Errorf("unexpected method %s", m.Method)
						return
					}
					b, _ := json.Marshal(map[string]any{"id": m.ID, "result": result})
					if ws.Write(r.Context(), websocket.MessageText, b) != nil {
						return
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
			c, err := rpc.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), p.observe)
			if err != nil {
				t.Fatal(err)
			}
			p.client = c
			defer p.Close()
			session, err := p.Create(ctx, provider.CreateOptions{ProjectID: "selected", CWD: primary})
			if tt.accept {
				if err != nil || !p.isCreatedThread("created") || !session.ProjectAssigned || session.Project == nil || session.Project.ID != "selected" || session.Project.Root != main {
					t.Fatal("failed to bind project", err, session)
				}
			} else if err == nil || !strings.Contains(err.Error(), "Codex 未确认") || p.isCreatedThread("created") {
				t.Fatal("unexpected confirmation", err)
			}
		})
	}
}
