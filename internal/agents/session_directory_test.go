package agents

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestSessionDirectoryUsesInactiveSessionWithoutRestore(t *testing.T) {
	cwd := t.TempDir()
	s := &session{Imported: true}
	s.Session = provider.Session{ID: "id", CWD: cwd, ProjectDir: t.TempDir()}
	p := &Provider{enabled: true, sessions: map[string]*session{"id": s}}
	if got, err := p.SessionDirectory(t.Context(), "id"); err != nil || got != cwd || s.runtime != nil || s.Turns != nil {
		t.Fatal("read changed an inactive session or used a project directory", got, err)
	}
	s.removing = true
	if _, err := p.SessionDirectory(t.Context(), "id"); err == nil {
		t.Fatal("accepted a session being removed")
	}
}
