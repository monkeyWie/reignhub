package agents

import (
	"slices"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestPiComposerResourcesScope(t *testing.T) {
	p := fixtureProvider(t, "pi", t.TempDir(), false)
	cwd := t.TempDir()
	user := provider.ComposerResource{Kind: "skill", Name: "review"}
	project := provider.ComposerResource{Kind: "skill", Name: "release"}
	check := func(id, path string, want ...provider.ComposerResource) {
		t.Helper()
		items, err := p.ComposerResources(provider.WithResourceSession(t.Context(), id), path)
		if err != nil || !slices.Equal(items, want) {
			t.Fatalf("items = %+v, error = %v", items, err)
		}
	}
	check("", cwd, user)
	s, err := p.Create(t.Context(), provider.CreateOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	check(s.ID, cwd, user, project)
	check(s.ID, t.TempDir(), user)
	check("", cwd, user)
}

func TestZCodeComposerResourcesReadOnly(t *testing.T) {
	dir := t.TempDir()
	p := fixtureProvider(t, "zcode", dir, false)
	items, err := p.ComposerResources(provider.WithResourceSession(t.Context(), "existing"), dir)
	want := []provider.ComposerResource{
		{Kind: "skill", Name: "review", Path: "/review"},
		{Kind: "mcp", Name: "fixture"},
	}
	if err != nil || !slices.Equal(items, want) {
		t.Fatalf("items = %+v, error = %v", items, err)
	}
}
