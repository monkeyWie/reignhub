package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestProjectsRequireExplicitAssignment(t *testing.T) {
	roots := []string{"/project/game", "/project/assets"}
	project := codexProject{ID: "game", Name: "Game"}
	for _, root := range roots {
		project.Roots = append(project.Roots, struct{ Path string }{root})
	}
	p := &Provider{projects: newProjectIndex([]codexProject{project})}
	for _, cwd := range roots {
		plain := p.session(thread{Cwd: cwd})
		if plain.ProjectAssigned || plain.Project != nil {
			t.Fatal("directory implied native membership", plain.Project)
		}
		explicit := p.session(thread{Cwd: cwd, ProjectID: "game"})
		if !explicit.ProjectAssigned || explicit.Project.Root != roots[0] || !slices.Equal(explicit.Project.Roots, roots) || explicit.CWD != cwd {
			t.Fatal("lost multi-root membership", explicit.Project)
		}
	}
	unknown := p.session(thread{ProjectID: "not-listed"})
	if !unknown.ProjectAssigned || unknown.Project.ID != "not-listed" {
		t.Fatal("lost explicit membership without metadata")
	}
}

func TestDesktopAssignmentWinsOverWorktreeUntilServerMigration(t *testing.T) {
	home := t.TempDir()
	state, err := json.Marshal(map[string]any{
		"local-projects":                                     map[string]any{"legacy": map[string]any{"id": "legacy", "name": "Website", "rootPaths": []string{"/website", "/docs"}}},
		"thread-project-assignments":                         map[string]any{"thread": map[string]string{"projectKind": "local", "projectId": "legacy"}},
		"app-server-project-id-by-legacy-project-id-by-host": map[string]any{"local:" + home: map[string]string{"legacy": "canonical"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	project := codexProject{ID: "canonical", Name: "Website"}
	project.Roots = append(project.Roots, struct{ Path string }{"/website"})
	index := newProjectIndex([]codexProject{project})
	legacy := newProjectIndex(nil)
	legacy.loadDesktopAssignments(home)
	if !slices.Equal(legacy.assignments["thread"].Roots, []string{"/website", "/docs"}) {
		t.Fatal("desktop assignment dropped project roots")
	}
	index.loadDesktopAssignments(home)
	p := &Provider{projects: index}
	session := p.session(thread{ID: "thread", Cwd: "/worktrees/gopeed"})
	if session.Project == nil || session.Project.ID != "canonical" || session.Project.Name != "Website" || session.CWD != "/worktrees/gopeed" {
		t.Fatalf("lost desktop project assignment: %+v", session)
	}
	session = p.session(thread{ID: "thread", Cwd: "/worktrees/gopeed", ProjectID: "server-assignment"})
	if session.Project.ID != "server-assignment" {
		t.Fatal("local metadata overrode server membership")
	}
}

func TestProjectListIncludesRegisteredRootsWithoutSessions(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte(`{"local-projects":{"a":{"name":"No sessions","rootPaths":["/fixture/a","/fixture/b"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	index := newProjectIndex(nil)
	index.loadDesktopAssignments(home)
	p := &Provider{projects: index, projectsAt: time.Now()}
	items, err := p.Projects(t.Context())
	if err != nil || len(items) != 1 || items[0].Name != "No sessions" || !slices.Equal(items[0].Roots, []string{"/fixture/a", "/fixture/b"}) {
		t.Fatal(items, err)
	}
}
