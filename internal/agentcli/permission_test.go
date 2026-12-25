//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type permissionHub struct {
	*eventHub
	parentMode, childMode                 provider.PermissionMode
	option                                provider.ComposerChoice
	scenario                              string
	created, reads, writes, verifiedReads atomic.Int32
}

func (h *permissionHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if !r.Fresh {
		return nil, errors.New("stale request")
	}
	switch r.Method {
	case "create":
		h.created.Add(1)
	case "composer.settings":
		if target == "local" && r.Session == "parent" {
			return []provider.ComposerControl{{ID: "permission", Kind: "permission", SelectedPermission: h.parentMode}}, nil
		}
		if r.Session != "session" || target != "remote" {
			return nil, errors.New("unexpected settings read")
		}
		n := h.reads.Add(1)
		if h.scenario == "unavailable" {
			return nil, errors.New("cannot read")
		}
		c := provider.ComposerControl{ID: "acp:session-mode", Kind: "permission", SelectedPermission: h.childMode, Choices: []provider.ComposerChoice{h.option}}
		if h.scenario == "unsupported" {
			c.Choices = nil
		}
		if h.scenario == "unconfirmed" && n > 1 {
			c.SelectedPermission = provider.PermissionAsk
		}
		return []provider.ComposerControl{{ID: "effort", Choices: []provider.ComposerChoice{h.option}}, c}, nil
	case "composer.configure":
		h.writes.Add(1)
		var v provider.ComposerChange
		if target != "remote" || r.Session != "session" || r.ID == "" || json.Unmarshal(r.Params, &v) != nil || v.Control != "acp:session-mode" || v.Value != h.option.ID {
			return nil, errors.New("wrong target or native ID")
		}
		h.childMode = h.option.PermissionMode
		if h.scenario == "lost" {
			return nil, errors.New("lost acknowledgement")
		}
		return nil, nil
	case "send":
		if target == "remote" {
			if h.childMode != h.parentMode {
				return nil, errors.New("sent with wrong permissions")
			}
			h.verifiedReads.Store(h.reads.Load())
		}
	}
	return h.eventHub.Call(ctx, target, r)
}

func TestDelegationInheritsOnlyConfirmedPermissions(t *testing.T) {
	for _, tc := range []struct {
		name            string
		parent, initial provider.PermissionMode
		native          string
		writes, sends   int32
	}{
		{"full", provider.PermissionFull, provider.PermissionAsk, "bypassPermissions", 1, 1},
		{"zcode", provider.PermissionFull, provider.PermissionAsk, "yolo", 1, 1},
		{"downgrade", provider.PermissionReadOnly, provider.PermissionFull, "readOnly", 1, 1},
		{"ask", provider.PermissionAsk, provider.PermissionFull, "build", 1, 1},
		{"edits", provider.PermissionAcceptEdits, provider.PermissionAsk, "acceptEdits", 1, 1},
		{"auto", provider.PermissionAutoReview, provider.PermissionAsk, "auto", 1, 1},
		{"unchanged", provider.PermissionFull, provider.PermissionFull, "yolo", 0, 1},
		{"custom", "custom", provider.PermissionFull, "custom", 0, 0},
		{"unsupported", provider.PermissionReadOnly, provider.PermissionFull, "readOnly", 0, 0},
		{"unavailable", provider.PermissionFull, provider.PermissionAsk, "full", 0, 0},
		{"unconfirmed", provider.PermissionFull, provider.PermissionAsk, "full", 1, 0},
		{"lost", provider.PermissionFull, provider.PermissionAsk, "yolo", 1, 0},
		{"invalid origin", provider.PermissionFull, provider.PermissionAsk, "full", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, base, ctx := eventServer(t)
			h := &permissionHub{eventHub: base, parentMode: tc.parent, childMode: tc.initial, option: provider.ComposerChoice{ID: tc.native, PermissionMode: tc.parent, FullAccess: tc.parent == provider.PermissionFull}, scenario: tc.name}
			s.hub = h
			token := delegation.Origin("claude-code", "parent")
			if tc.name == "invalid origin" {
				token += "invalid"
			}
			result := s.dispatch(ctx, request{Origin: token, Args: []string{"run", "remote", "codex", "project"}, Prompt: "inspect"})
			if h.writes.Load() != tc.writes || h.sent.Load() != tc.sends {
				t.Fatalf("configuration writes %d, sends %d, error %q", h.writes.Load(), h.sent.Load(), result.Error)
			}
			if tc.sends > 0 {
				if result.Error != "" || result.Result.(taskResult).ParentPermission != tc.parent || result.Result.(taskResult).Permission != tc.parent || h.verifiedReads.Load() != 1+tc.writes {
					t.Fatal("unverified permission", result.Error)
				}
			} else {
				snap, _ := s.Watch(ctx, "")
				if result.Error == "" || result.Result != nil || len(snap.Links) != int(h.created.Load()) {
					t.Fatal("failed setup must only retain created child identities")
				}
				if len(snap.Links) != 0 {
					l := snap.Links[0]
					if l.State != "unsent" || l.Session != "session" || l.ParentSession != "parent" {
						t.Fatal("incorrect setup link")
					}
				}
				if (tc.name == "custom" || tc.name == "invalid origin") && h.created.Load() != 0 {
					t.Fatal("session created without verified parent mode")
				}
			}
		})
	}
}

func TestUnsentChildAfterRestart(t *testing.T) {
	s, base, ctx := eventServer(t)
	h := &permissionHub{eventHub: base, parentMode: provider.PermissionFull, childMode: provider.PermissionAsk,
		option: provider.ComposerChoice{ID: "yolo", PermissionMode: provider.PermissionFull}, scenario: "lost"}
	s.hub = h
	result := s.dispatch(ctx, request{Origin: delegation.Origin("claude-code", "parent"),
		Args: []string{"run", "remote", "codex", "project"}, Prompt: "inspect"})
	if result.Error == "" || h.writes.Load() != 1 || !s.PrepareQuit() {
		t.Fatal("failed setup was left running")
	}
	link := expectLink(t, ctx, s, "unsent")
	s = restartController(t, s, h)
	if got := expectLink(t, ctx, s, "unsent"); !reflect.DeepEqual(got, link) {
		t.Fatal("lost child identity")
	}
	for _, r := range []response{s.inspect(ctx, link.ID, false), s.inspect(ctx, link.ID, true), s.wait(ctx, link.ID), s.fetch(ctx, link.ID, "file")} {
		if r.Error == "" || r.Result != nil {
			t.Fatal("unsent handle granted task access")
		}
	}
	if !s.PrepareQuit() || h.writes.Load() != 1 || h.sent.Load() != 0 || base.reads.Load() != 0 || h.notices.Load() != 0 {
		t.Fatal("unsent setup resumed after restart")
	}
}

func TestCodexDelegationCommandMatchesExactRoute(t *testing.T) {
	args := []string{"run", "remote", "claude-code", "project"}
	command := `printf '%s' "$task" | "/Applications/ReignHub.app/Contents/MacOS/ReignHub" agent run 'remote' "claude-code" project`
	matches := func(detail string) bool {
		return executing(provider.Turn{Items: []provider.Item{{Type: "commandExecution", Role: "tool", Status: "inProgress", Activities: []provider.Activity{{Kind: "command", Detail: detail}}}}}, args)
	}
	if !matches(command) || !matches(`& "C:\Program Files\ReignHub.exe" agent run remote claude-code project | Out-String`) || matches(command+"-other") || matches(strings.Replace(command, "remote", "remote-other", 1)) || matches(strings.ReplaceAll(command, "ReignHub", "AnotherReignHub")) {
		t.Fatal("incorrect route match")
	}
}

func TestDelegationChoosesNearestSafePermission(t *testing.T) {
	const (
		full  = provider.PermissionFull
		auto  = provider.PermissionAutoReview
		edits = provider.PermissionAcceptEdits
		ask   = provider.PermissionAsk
		read  = provider.PermissionReadOnly
	)
	for _, tc := range []struct {
		name            string
		parent, current provider.PermissionMode
		offered         []provider.PermissionMode
		want            provider.PermissionMode
	}{
		{"prefer exact even if last", full, ask, []provider.PermissionMode{read, edits, auto, full}, full},
		{"prefer review for full", full, ask, []provider.PermissionMode{edits, auto}, auto},
		{"full to edits", full, ask, []provider.PermissionMode{read, edits}, edits},
		{"skip missing levels", full, "", []provider.PermissionMode{read, ask}, ask},
		{"reuse current lower mode", full, ask, []provider.PermissionMode{read}, ask},
		{"review cannot become edits", auto, edits, []provider.PermissionMode{full, edits, ask}, ask},
		{"edits cannot become review", edits, auto, []provider.PermissionMode{full, auto, ask}, ask},
		{"ask to read", ask, full, []provider.PermissionMode{full, auto, edits, read}, read},
		{"read only cannot rise", read, ask, []provider.PermissionMode{full, auto, edits, ask}, ""},
		{"unknown parent", "guarded", read, []provider.PermissionMode{read}, ""},
		{"unknown choice", ask, "guarded", []provider.PermissionMode{"plan", full}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := provider.ComposerControl{ID: "target-mode", SelectedPermission: tc.current}
			for _, m := range tc.offered {
				c.Choices = append(c.Choices, provider.ComposerChoice{ID: "native-" + string(m), PermissionMode: m, FullAccess: m == full})
			}
			mode, change := selectPermission(c, tc.parent)
			var wantChange provider.ComposerChange
			if tc.want != "" && tc.want != tc.current {
				wantChange = provider.ComposerChange{Control: c.ID, Value: "native-" + string(tc.want)}
			}
			if mode != tc.want || change != wantChange {
				t.Fatalf("got %q %+v, want %q %+v", mode, change, tc.want, wantChange)
			}
		})
	}
}

func TestDelegationSkipsAmbiguousOrContradictoryModes(t *testing.T) {
	c := provider.ComposerControl{ID: "permission", Choices: []provider.ComposerChoice{
		{ID: "first", PermissionMode: provider.PermissionAutoReview},
		{ID: "second", PermissionMode: provider.PermissionAutoReview},
		{ID: "unsafe", PermissionMode: provider.PermissionAcceptEdits, FullAccess: true},
		{ID: "safe", PermissionMode: provider.PermissionAsk},
	}}
	mode, change := selectPermission(c, provider.PermissionFull)
	if mode != provider.PermissionAsk || change.Value != "safe" {
		t.Fatal("failed to select safe fallback", mode, change)
	}
}
