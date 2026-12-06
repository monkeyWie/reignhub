package agents

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestPiPermissionIsSessionScopedAndDurable(t *testing.T) {
	dir := t.TempDir()
	p := fixtureProvider(t, "pi", dir, false)
	s, err := p.Create(t.Context(), provider.CreateOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = p.ConfigureComposer(t.Context(), s.ID, provider.ComposerChange{Control: "permission", Value: "read-only"}); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = fixtureProvider(t, "pi", dir, false)
	other, err := p.Create(t.Context(), provider.CreateOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{s.ID: "read-only", other.ID: "ask"} {
		cs, err := p.ComposerControls(t.Context(), id, "")
		if err != nil {
			t.Fatal(err)
		}
		var perm provider.ComposerControl
		for _, c := range cs {
			if c.Kind == "permission" {
				perm = c
			}
		}
		if perm.Selected != want || len(perm.Choices) != 3 || perm.DuringTurn {
			t.Fatalf("restored permission: %+v", perm)
		}
	}
}

// The installed Pi talks only to a loopback model fixture, which asks its real
// write tool to create a file. No model account or user conversation is used.
func TestInstalledPiPermissionTool(t *testing.T) {
	cli := os.Getenv("REIGN_AGENT_SMOKE_COMMAND")
	if cli == "" || os.Getenv("REIGN_AGENT_SMOKE_PROTOCOL") != "pi" {
		t.Skip("requires installed Pi")
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Role string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		delta := map[string]any{"role": "assistant", "content": "done"}
		finish := "stop"
		if req.Messages[len(req.Messages)-1].Role == "user" {
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "type": "function", "id": "fixture_write", "function": map[string]string{"name": "write", "arguments": `{"path":"proof.txt","content":"ok"}`}}}}
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
			chunk, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "local", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer backend.Close()
	agent := t.TempDir()
	modelConfig := fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"local","name":"local"}]}}}`, backend.URL+"/v1")
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(modelConfig), 0600); err != nil {
		t.Fatal(err)
	}
	p := New(t.Context(), "pi", config.Agent{Protocol: "pi", Command: cli, Env: map[string]string{"PI_CODING_AGENT_DIR": agent}}, t.TempDir(), nil)
	defer p.Close()
	ctx := t.Context()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"read-only", "ask", "full"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			s, err := p.Create(ctx, provider.CreateOptions{CWD: cwd, Model: `{"id":"local","provider":"fixture"}`})
			if err != nil {
				t.Fatal(err)
			}
			if err = p.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "permission", Value: mode}); err != nil {
				t.Fatal(err)
			}
			if err = p.Send(ctx, s.ID, "use the fixture tool"); err != nil {
				t.Fatal(err)
			}
			approved := false
			deadline := time.Now().Add(12 * time.Second)
			for {
				approvals := p.Approvals()
				if len(approvals) > 0 && !approved {
					if mode != "ask" {
						t.Fatal("unexpected approval", mode)
					}
					if _, err := os.Stat(filepath.Join(cwd, "proof.txt")); !os.IsNotExist(err) {
						t.Fatal("write preceded approval")
					}
					if err := p.Decide(ctx, approvals[0].ID, provider.Decision{Decision: "accept"}); err != nil {
						t.Fatal(err)
					}
					approved = true
				}
				tr, err := p.Transcript(ctx, s.ID, "")
				if err != nil {
					t.Fatal(err)
				}
				if tr.Session.Status == "completed" {
					break
				}
				if tr.Session.Status == "failed" || time.Now().After(deadline) {
					t.Fatalf("tool round trip: %s", tr.Session.Status)
				}
				time.Sleep(20 * time.Millisecond)
			}
			data, err := os.ReadFile(filepath.Join(cwd, "proof.txt"))
			if mode == "read-only" {
				if !os.IsNotExist(err) {
					t.Fatal("read-only allowed a write")
				}
			} else if err != nil || string(data) != "ok" {
				t.Fatal("missing approved write", err)
			}
			if approved != (mode == "ask") {
				t.Fatal("wrong approval policy")
			}
		})
	}
}
