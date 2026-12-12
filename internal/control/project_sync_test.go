package control_test

import (
	"context"
	"encoding/json"
	"github.com/monkeyWie/reignhub/internal/agents"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"path/filepath"
	"slices"
	"testing"
)

type managedProjectFixture struct {
	*agents.Provider
}

func (p managedProjectFixture) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: provider.Capabilities{ProjectManage: true}}
}

func TestSameHostProjectSyncTracksOrderedRootsAndOwner(t *testing.T) {
	configDir := t.TempDir()
	makeAgent := func(id string) managedProjectFixture {
		return managedProjectFixture{agents.New(t.Context(), id, config.Agent{}, configDir, nil)}
	}
	a, b := makeAgent("a"), makeAgent("b")
	d := control.Dispatcher{Providers: map[string]provider.Provider{"a": a, "b": b}}
	request := func(agent, method, key string, params any) control.Response {
		raw, _ := json.Marshal(params)
		return d.HandleRemote(control.WithRemoteIdentity(t.Context(), "paired"), control.Request{Provider: agent, Method: method, ID: key, Params: raw})
	}
	run := func(agent, method, key string, params any) provider.Project {
		t.Helper()
		v := request(agent, method, key, params)
		var pr provider.Project
		if v.Error != "" || json.Unmarshal(v.Result, &pr) != nil || pr.ID == "" {
			t.Fatalf("project operation %s: %v", method, v)
		}
		return pr
	}
	first, second := t.TempDir(), t.TempDir()
	source := run("a", "project.save", "first", provider.Project{Roots: []string{first, second}})
	if source.Name != filepath.Base(first) || source.Root != first {
		t.Fatal(source)
	}
	ref := provider.ProjectRef{Provider: "a", ID: source.ID}
	mirror := run("b", "project.sync", "first-switch", ref)
	if mirror.ID == source.ID || mirror.Origin == nil || *mirror.Origin != ref || !slices.Equal(mirror.Roots, source.Roots) {
		t.Fatal(mirror)
	}
	changed := run("a", "project.save", "edit", provider.Project{ID: source.ID, Name: "Renamed", Roots: []string{second}})
	next := run("b", "project.sync", "second-switch", ref)
	if next.ID != mirror.ID || next.Name != changed.Name || next.Root != second || len(next.Roots) != 1 {
		t.Fatal(next)
	}
	restored, err := makeAgent("b").Projects(t.Context())
	if err != nil || len(restored) != 1 || restored[0].ID != mirror.ID {
		t.Fatal(restored, err)
	}
	if bad := request("a", "project.save", "duplicate", provider.Project{Roots: []string{first, first}}); bad.Error == "" {
		t.Fatal("duplicate accepted")
	}
	if bad := request("b", "project.save", "wrong-owner", provider.Project{ID: mirror.ID, Roots: []string{first}}); bad.Error == "" {
		t.Fatal("mirror edit accepted")
	}
}
