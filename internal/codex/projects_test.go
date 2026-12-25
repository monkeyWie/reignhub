package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestProjectDetailsSurviveFailedListingAfterCreate(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "project/read":
			return json.RawMessage(`{"project":{"id":"pair","name":"Workspace","roots":[{"path":"/main"},{"path":"/other"}]}}`), nil
		case "thread/start":
			return json.RawMessage(`{"thread":{"id":"created","projectId":"pair","cwd":"/main"},"runtimeWorkspaceRoots":["/main","/other"]}`), nil
		case "thread/list":
			return json.RawMessage(`{"data":[{"id":"created","projectId":"pair","cwd":"/main","source":"cli"}]}`), nil
		case "thread/turns/list":
			return json.RawMessage(`{"data":[]}`), nil
		case "project/list":
			return nil, &rpc.Error{Code: -32603, Message: "temporary failure"}
		default:
			t.Errorf("unexpected method %s", m.Method)
			return nil, nil
		}
	})
	created, err := p.Create(t.Context(), provider.CreateOptions{ProjectID: "pair"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := p.Sessions(t.Context(), "")
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != created.ID || !page.Sessions[0].ProjectAssigned {
		t.Fatalf("lost created session: %+v, %v", page, err)
	}
	if project := page.Sessions[0].Project; project == nil || project.ID != "pair" || project.Name != "Workspace" || !slices.Equal(project.Roots, []string{"/main", "/other"}) {
		t.Fatalf("lost confirmed project details: %+v", project)
	}
}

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
	p := &Provider{projects: index, projectsRefreshAt: time.Now().Add(time.Minute)}
	items, err := p.Projects(t.Context())
	if err != nil || len(items) != 1 || items[0].Name != "No sessions" || !slices.Equal(items[0].Roots, []string{"/fixture/a", "/fixture/b"}) {
		t.Fatal(items, err)
	}
}

func TestLiveProjectsRequiresFreshListingForDelegation(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	p.projects = newProjectIndex([]codexProject{{ID: "cached"}})
	p.projectsRefreshAt = time.Now().Add(time.Minute)
	calls := 0
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		if m.Method != "project/list" {
			t.Errorf("unexpected method %s", m.Method)
		}
		calls++
		if calls == 1 {
			return json.RawMessage(`{"data":[{"id":"fresh","roots":[{"path":"/one"}]},{"id":"second","roots":[{"path":"/two"}]}]}`), nil
		}
		return nil, &rpc.Error{Code: -32603, Message: "unavailable"}
	})
	if projects, err := p.LiveProjects(t.Context()); err != nil || len(projects) != 2 || projects[0].Root != "/one" {
		t.Fatal("used stale listing", projects, err)
	}
	if projects, err := p.LiveProjects(t.Context()); err == nil || len(projects) != 0 {
		t.Fatal("used cache on failure", projects, err)
	}
	if projects, err := p.Projects(t.Context()); err != nil || len(projects) != 1 || projects[0].ID != "cached" {
		t.Fatal("replaced sidebar cache", projects, err)
	}
}

func TestCodexMatchedWorkspace(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	roots := []string{t.TempDir(), t.TempDir()}
	calls := 0
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		var start struct {
			CWD, ProjectID        string
			RuntimeWorkspaceRoots []string
		}
		if m.Method != "thread/start" || json.Unmarshal(m.Params, &start) != nil || start.CWD != roots[0] || start.ProjectID != "" || !slices.Equal(start.RuntimeWorkspaceRoots, roots) {
			t.Errorf("incorrect start %s", m.Method)
		}
		calls++
		confirmed := roots
		if calls == 2 {
			confirmed = roots[:1]
		}
		return map[string]any{"thread": map[string]any{"id": "new", "cwd": roots[0]}, "runtimeWorkspaceRoots": confirmed}, nil
	})
	session, err := p.CreateWorkspace(t.Context(), roots)
	if err != nil || session.CWD != roots[0] || session.ProjectAssigned {
		t.Fatal("unexpected project", err)
	}
	if _, err := p.CreateWorkspace(t.Context(), roots); err == nil {
		t.Fatal("accepted incomplete roots")
	}
}
