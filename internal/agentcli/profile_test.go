//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

type profileHub struct {
	*continuationHub
	created  atomic.Int32
	noEffort bool
}

func (h *profileHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	switch r.Method {
	case "models":
		return []provider.Model{{ID: "exact", Name: "Display"}}, nil
	case "composer.settings":
		if h.noEffort {
			return h.eventHub.Call(ctx, target, r)
		}
		return []provider.ComposerControl{
			{ID: "permission", Kind: "permission", SelectedPermission: provider.PermissionAsk},
			{ID: "model", Selected: "exact"},
			{ID: "effort", Selected: "high", Choices: []provider.ComposerChoice{{ID: "high"}}},
		}, nil
	case "create":
		h.created.Add(1)
		if !r.Delegated || r.Options.Model != "exact" {
			return nil, errors.New("wrong profile settings")
		}
	case "send":
		if r.Turn == "" {
			if !r.Delegated || r.Model != "exact" {
				return nil, errors.New("wrong model")
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			h.turns = append(h.turns, provider.Turn{ID: "first", Status: "completed", Items: []provider.Item{
				{Role: "user", Text: r.Text}, {Role: "assistant", Type: "agentMessage", Text: "reviewed"},
			}})
			return nil, nil
		}
	}
	if r.Session != "parent" {
		target = "remote"
	}
	return h.continuationHub.Call(ctx, target, r)
}

func TestProfileRunAndContinuation(t *testing.T) {
	s, events, ctx := eventServer(t)
	h := &profileHub{continuationHub: &continuationHub{eventHub: events}}
	s.hub = h
	p, err := swarm.Save(ctx, s.db, swarm.Profile{Name: "Reviewer", Device: "local", Agent: "codex",
		Model: "exact", Effort: "high", Role: "Check the recovery path."})
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"run", p.Device, p.Agent, "project", "--profile", p.Ref()}
	if execute(args, strings.NewReader("inspect")).Error == "" {
		t.Fatal("accepted a profile without an active parent")
	}
	t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
	if execute(args, strings.NewReader(strings.Repeat("x", promptLimit))).Error == "" || h.created.Load() != 0 {
		t.Fatal("oversize task reached the execution host")
	}
	r := execute(args, strings.NewReader("inspect"))
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	result := r.Result.(map[string]any)
	if result["model"] != p.Model || result["effort"] != p.Effort || result["inheritedPermission"] != "ask" {
		t.Fatal("profile did not retain the requested model, effort and inherited permissions")
	}
	id := result["task"].(string)
	link := expectLink(t, ctx, s, "completed")
	if link.ProfileName != p.Name || link.ID != id || link.Model != p.Model || link.Effort != p.Effort {
		t.Fatal("missing profile metadata")
	}
	wait := execute([]string{"wait", id}, nil)
	if wait.Error != "" || wait.Result.(map[string]any)["answer"] != "reviewed" {
		t.Fatal("profile task input did not match")
	}
	payload, err := json.Marshal([]any{link, r, wait})
	if err != nil || bytes.Contains(payload, []byte(p.Role)) || bytes.Contains(payload, []byte(p.Ref())) {
		t.Fatal("profile details escaped the child prompt")
	}

	updated := p
	updated.Name, updated.Role = "Writer", "New instructions."
	if _, err := swarm.Save(ctx, s.db, updated); err != nil {
		t.Fatal(err)
	}
	if execute(args, strings.NewReader("inspect")).Error == "" || h.created.Load() != 1 {
		t.Fatal("stale revision created a child")
	}
	s = restartController(t, s, h)
	if expectLink(t, ctx, s, "completed").ProfileName != p.Name {
		t.Fatal("renamed a previous assignment")
	}
	next := execute([]string{"followup", id}, strings.NewReader("verify"))
	if next.Error != "" {
		t.Fatal(next.Error)
	}
	nextID := next.Result.(map[string]any)["task"].(string)
	if v := expectLink(t, ctx, s, "completed"); v.ProfileName != p.Name || v.ID != nextID {
		t.Fatal("lost profile during followup")
	}
	s = restartController(t, s, h)
	if expectLink(t, ctx, s, "completed").ProfileName != p.Name {
		t.Fatal("lost the original profile name on restart")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.turns) != 2 || !strings.Contains(h.turns[0].Items[0].Text, p.Role) ||
		!strings.HasSuffix(h.turns[0].Items[0].Text, "inspect") || h.turns[1].Items[0].Text != "verify" {
		t.Fatal("expected role instructions only on first assignment")
	}
}

func TestProfileRejectsDifferentDestinationOrModel(t *testing.T) {
	s, events, ctx := eventServer(t)
	h := &profileHub{continuationHub: &continuationHub{eventHub: events}}
	s.hub = h
	t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
	for _, p := range []swarm.Profile{
		{Name: "Other device", Device: "https://relay.example|other", Agent: "codex", Model: "exact"},
		{Name: "Other Agent", Device: "local", Agent: "pi", Model: "exact"},
		{Name: "Display name collision", Device: "local", Agent: "codex", Model: "Display"},
	} {
		saved, err := swarm.Save(ctx, s.db, p)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"run", "local", "codex", "project", "--profile", saved.Ref()}
		if execute(args, strings.NewReader("inspect")).Error == "" || h.created.Load() != 0 {
			t.Fatalf("%s created a child", p.Name)
		}
	}
}

func TestProfileRequiresConfirmedEffort(t *testing.T) {
	for _, tc := range []struct {
		requested string
		noEffort  bool
	}{{"low", false}, {"max", false}, {"high", true}} {
		t.Run(tc.requested, func(t *testing.T) {
			s, events, ctx := eventServer(t)
			h := &profileHub{continuationHub: &continuationHub{eventHub: events}, noEffort: tc.noEffort}
			s.hub = h
			t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
			p, err := swarm.Save(ctx, s.db, swarm.Profile{Name: "Review", Device: "local", Agent: "codex", Model: "exact", Effort: tc.requested})
			if err != nil {
				t.Fatal(err)
			}
			r := execute([]string{"run", p.Device, p.Agent, "project", "--profile", p.Ref()}, strings.NewReader("inspect"))
			if !strings.Contains(r.Error, "effort") || h.created.Load() != 1 || expectLink(t, ctx, s, "unsent").ProfileName != p.Name {
				t.Fatal("unavailable effort should prevent submission", r.Error)
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.turns) != 0 {
				t.Fatal("submitted despite an unverified effort")
			}
		})
	}
}
