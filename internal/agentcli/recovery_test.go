//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	h, err := appdb.Open(appdb.Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h.DB
}

func restartController(t *testing.T, old *Server, hub Controller) *Server {
	t.Helper()
	old.Close()
	s, err := Start(t.Context(), hub, old.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestDelegationRecovery(t *testing.T) {
	for _, scenario := range []string{"finished offline", "finished before restart"} {
		t.Run(scenario, func(t *testing.T) {
			s, h, ctx := eventServer(t)
			t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
			id := launch(t)
			expectLink(t, ctx, s, "inProgress")
			if scenario == "finished offline" {
				s.Close()
				h.stopped.Store(true)
			} else {
				h.stopped.Store(true)
				h.log.Reset()
				expectLink(t, ctx, s, "completed")
			}
			s = restartController(t, s, h)
			link := expectLink(t, ctx, s, "completed")
			if link.ID != id || link.ParentSession != "parent" || link.ParentTurn != "active" || link.Session != "session" {
				t.Fatal("lost delegation relationship")
			}
			for _, command := range []string{"status", "wait"} {
				result := execute([]string{command, id}, nil)
				if result.Error != "" || result.Result.(map[string]any)["answer"] != "done" {
					t.Fatal("original task did not recover", result.Error)
				}
			}
			s.rememberSettings(ctx, id, sessionSettings{Model: "selected", ModelName: "Selected Display", Effort: "high"})
			s = restartController(t, s, h)
			restored := expectLink(t, ctx, s, "completed")
			if restored.Model != "selected" || restored.ModelName != "Selected Display" || restored.Effort != "high" {
				t.Fatal("lost child settings")
			}
			if h.notices.Load() != 0 || h.sent.Load() != 1 {
				t.Fatal("duplicate submission or notice")
			}
		})
	}
}

func TestRestoredTaskStillValidatesTranscriptAndExpires(t *testing.T) {
	s, h, ctx := eventServer(t)
	id := launch(t)
	expectLink(t, ctx, s, "inProgress")
	s.Close()
	h.changed.Store(true)
	s = restartController(t, s, h)
	expectLink(t, ctx, s, "changed")
	if r := execute([]string{"status", id}, nil); r.Error == "" || r.Result.(map[string]any)["answer"] != nil {
		t.Fatal("read a later turn")
	}
	s.Close()
	if _, err := s.db.Exec("UPDATE delegation_tasks SET created=0"); err != nil {
		t.Fatal(err)
	}
	s = restartController(t, s, h)
	if r := execute([]string{"status", id}, nil); r.Error == "" || !s.PrepareQuit() {
		t.Fatal("expired task restored")
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM delegation_tasks").Scan(&n); err != nil || n != 0 {
		t.Fatal("expired row retained")
	}
}

func TestRestorePreviouslyChangedTaskAfterVerifiedCompletion(t *testing.T) {
	s, h, ctx := eventServer(t)
	id := launch(t)
	expectLink(t, ctx, s, "inProgress")
	h.changed.Store(true)
	h.log.Reset()
	expectLink(t, ctx, s, "changed")
	s.Close()
	h.changed.Store(false)
	h.stopped.Store(true)
	s = restartController(t, s, h)
	expectLink(t, ctx, s, "changed")
	if r := execute([]string{"status", id}, nil); r.Error != "" || r.Result.(map[string]any)["answer"] != "done" {
		t.Fatal("missed the verified result", r.Error)
	}
	expectLink(t, ctx, s, "completed")
	s = restartController(t, s, h)
	expectLink(t, ctx, s, "completed")
	if h.sent.Load() != 1 || h.notices.Load() != 0 {
		t.Fatal("unexpected send while repairing a link")
	}
}

func TestNoPromptWithoutSavedLink(t *testing.T) {
	s, h, _ := eventServer(t)
	if _, err := s.db.Exec("DROP TABLE delegation_tasks"); err != nil {
		t.Fatal(err)
	}
	r := execute([]string{"run", "remote", "codex", "project"}, strings.NewReader("inspect"))
	if r.Error == "" || h.sent.Load() != 0 || !s.PrepareQuit() {
		t.Fatal("prompt sent without recovery record")
	}
}
