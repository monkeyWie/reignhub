//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/agents"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Use the real project store and dispatcher with no vendor processes.
type projectAgent struct {
	*agents.Provider
	id string
}

func (a projectAgent) Status(context.Context) provider.Status {
	return provider.Status{ID: a.id, State: "ready", Capabilities: provider.Capabilities{ProjectList: true, ProjectManage: true, ProjectCreate: true, Create: true, Send: true}}
}

type workspaceHub struct {
	*eventHub
	dispatch *control.Dispatcher
	source   provider.Session
	create   chan provider.CreateOptions
}

func (h *workspaceHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if target != control.LocalTarget || !r.Fresh {
		return nil, errors.New("unexpected route")
	}
	switch r.Method {
	case "providers", "projects", "project.read", "project.sync":
		v := h.dispatch.Handle(ctx, r)
		if v.Error != "" {
			return nil, errors.New(v.Error)
		}
		return v.Result, nil
	case "transcript":
		if r.Provider == "codex-app" && r.Session == "parent" {
			cmd := provider.Activity{Kind: "command", Detail: `printf 'inspect' | "/Applications/ReignHub.app/Contents/MacOS/ReignHub" agent run local zcode '@current'`}
			item := provider.Item{Type: "commandExecution", Role: "tool", Status: "inProgress", Activities: []provider.Activity{cmd}}
			return provider.Transcript{Session: h.source, Turns: []provider.Turn{{ID: "active", Status: "inProgress", Items: []provider.Item{item}}}}, nil
		}
		return h.eventHub.Call(ctx, "remote", r)
	case "create":
		h.create <- r.Options
		if r.Provider != "zcode" || r.Options.CWD != h.source.CWD {
			return nil, errors.New("incorrect workspace")
		}
		return provider.Session{ProviderID: r.Provider, ID: "session", CWD: r.Options.CWD}, nil
	}
	return h.eventHub.Call(ctx, target, r)
}

func TestLocalCurrentProjectDelegation(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "rh-local-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_THREAD_ID", "parent")
	t.Setenv(delegation.Environment, "")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	makeAgent := func(id string) projectAgent { return projectAgent{agents.New(ctx, id, config.Agent{}, home, nil), id} }
	owner, target := makeAgent("codex-app"), makeAgent("zcode")
	root := t.TempDir()
	pr, err := owner.SaveProject(ctx, provider.Project{Name: "fixture", Root: root, Roots: []string{root, t.TempDir()}}, "source")
	if err != nil {
		t.Fatal(err)
	}
	h := &workspaceHub{
		eventHub: &eventHub{log: provider.NewEventLog()},
		dispatch: &control.Dispatcher{Providers: map[string]provider.Provider{owner.id: owner, target.id: target}},
		source:   provider.Session{ID: "parent", ProviderID: owner.id, Project: &pr, ProjectAssigned: true, CWD: root},
		create:   make(chan provider.CreateOptions, 2),
	}
	s, err := Start(ctx, h, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list := execute([]string{"projects", "local", "zcode"}, nil)
	if list.Error != "" {
		t.Fatal(list.Error)
	}
	if choices := list.Result.([]any); len(choices) != 2 || choices[1].(map[string]any)["id"] != deviceWorkspace || choices[0].(map[string]any)["id"] != currentProject {
		t.Fatal("missing current workspace for empty ZCode catalogue")
	}
	args := []string{"run", "local", "zcode", currentProject}
	for _, r := range []request{{Args: args, Prompt: "inspect"}, {Args: []string{"run", "local", "codex-app", currentProject}, Prompt: "inspect", Thread: "parent"}} {
		if s.dispatch(ctx, r).Error == "" {
			t.Fatal("accepted an unverified command")
		}
	}
	if projects, err := target.Projects(ctx); err != nil || len(projects) != 0 || len(h.create) != 0 {
		t.Fatal("discovery or a rejected command wrote project data")
	}
	result := execute(args, strings.NewReader("inspect"))
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	id := result.Result.(map[string]any)["task"].(string)
	link := expectLink(t, ctx, s, "inProgress")
	if link.ID != id || link.ParentAgent != "codex-app" || link.ParentSession != "parent" || link.Agent != "zcode" || link.Target != "local" || link.Session != "session" || h.sent.Load() != 1 {
		t.Fatalf("missing local child link: %+v", link)
	}
	options := <-h.create
	saved, err := target.ReadProject(ctx, options.ProjectID)
	if err != nil || saved.Origin == nil || saved.Origin.Provider != owner.id || saved.Origin.ID != pr.ID || !slices.Equal(saved.Roots, pr.Roots) || options.CWD != root {
		t.Fatal("current workspace was not synchronized", err)
	}
}

func TestCurrentProjectKeepsExactWorkingDirectory(t *testing.T) {
	s := &Server{}
	root := t.TempDir()
	worktree := filepath.Join(root, "different checkout")
	for _, p := range []*provider.Project{nil, {ID: "original", Root: root}} {
		options, err := s.currentWorkspace(t.Context(), "codex-app", "zcode", provider.Session{CWD: worktree, Project: p, ProjectAssigned: p != nil, ProjectDir: root})
		if err != nil || options.ProjectID != "" || options.CWD != worktree {
			t.Fatal("replaced parent directory", options, err)
		}
	}
	if _, err := s.currentWorkspace(t.Context(), "codex-app", "zcode", provider.Session{CWD: "relative"}); err == nil {
		t.Fatal("accepted an untrusted relative path")
	}
}

func TestDelegationSelectionRequiresVerifiedRoots(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[remote \"origin\"]\nurl = git@example.org:team/web.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := provider.Session{CWD: t.TempDir(), ProjectAssigned: true, Project: &provider.Project{ID: "project", Roots: []string{root, root}}}
	choices := checkoutChoices(source)
	if len(choices) != 2 || choices[0].State != "no-origin" || choices[1].Selector == "" {
		t.Fatal("incomplete choices", choices)
	}
	id := choices[1].Selector
	for _, selector := range []string{id + "," + id, id + ",@current", id + ",@device", root, "@repo-unknown"} {
		if _, err := selectedKeys(source, selector); err == nil {
			t.Fatal("accepted", selector)
		}
	}
	source.ProjectAssigned = false
	if _, err := selectedKeys(source, id); err == nil {
		t.Fatal("accepted removed project")
	}
}
