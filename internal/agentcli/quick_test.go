//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

type quickHub struct {
	*eventHub
	cwd, command, reject         string
	creates, discovery, fallback atomic.Int32
}

func (h *quickHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	switch r.Method {
	case "transcript":
		if r.Session == "parent" {
			item := provider.Item{Type: "commandExecution", Role: "tool", Status: "inProgress", Activities: []provider.Activity{{Kind: "command", Detail: h.command}}}
			return provider.Transcript{Session: provider.Session{ID: r.Session, CWD: h.cwd}, Turns: []provider.Turn{{ID: "first", Status: "inProgress", Items: []provider.Item{item}}}}, nil
		}
	case "session.createMatched":
		var match control.ProjectMatch
		if target != "remote" || !r.Delegated || json.Unmarshal(r.Params, &match) != nil || len(match.Keys) != 1 || strings.Contains(match.Keys[0], h.cwd) {
			return nil, errors.New("invalid project")
		}
		h.creates.Add(1)
		if h.reject != "" {
			return nil, &control.ResponseError{Code: h.reject, Message: "cannot match"}
		}
		return provider.Session{ID: "session"}, nil
	case "create":
		if target != "local" || r.Options.CWD != h.cwd || !r.Delegated {
			return nil, errors.New("invalid local workspace")
		}
		h.creates.Add(1)
		return provider.Session{ID: "session"}, nil
	case "providers":
		h.discovery.Add(1)
	case "directory.workspace", "project.match", "projects":
		h.fallback.Add(1)
	}
	return h.eventHub.Call(ctx, "remote", r)
}

func TestOneCallProfileAndAuto(t *testing.T) {
	for _, tc := range []struct {
		target  string
		profile bool
		failure string
	}{
		{"local", true, ""}, {"remote", true, ""}, {"remote", false, ""},
		{"remote", true, control.ProjectMissing}, {"remote", true, control.ProjectAmbiguous}, {"remote", false, control.ProjectUnavailable},
	} {
		t.Run(tc.target+tc.failure, func(t *testing.T) {
			s, e, ctx := eventServer(t)
			h := &quickHub{eventHub: e, cwd: t.TempDir(), reject: tc.failure}
			s.hub = h
			t.Setenv("CODEX_THREAD_ID", "parent")
			if err := os.Mkdir(filepath.Join(h.cwd, ".git"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.cwd, ".git", "config"), []byte("[remote \"origin\"]\nurl = git@example.org:team/web.git\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"run", tc.target, "codex", "auto"}
			if tc.profile {
				p, err := swarm.Save(ctx, s.db, swarm.Profile{Name: "Review", Device: tc.target, Agent: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				args = []string{"run", "--profile", p.Ref()}
				if tc.target == "remote" {
					args = append(args, "--workspace", "auto")
				}
			}
			if got := execute(args, strings.NewReader("inspect")); got.Error == "" || h.creates.Load() != 0 {
				t.Fatal("missing literal evidence", got)
			}
			h.command = "ReignHub agent " + strings.Join(args, " ")
			h.discovery.Store(0)
			got := execute(args, strings.NewReader("inspect"))
			if h.creates.Load() != 1 || h.discovery.Load() != 1 || h.fallback.Load() != 0 {
				t.Fatal("expected one availability check and one atomic create", got, h.creates.Load(), h.discovery.Load(), h.fallback.Load())
			}
			if tc.failure != "" {
				if got.Error == "" || h.sent.Load() != 0 {
					t.Fatal("unexpected automatic fallback", got)
				}
				return
			}
			if got.Error != "" || h.sent.Load() != 1 {
				t.Fatal("one-step dispatch failed", got)
			}
			link := expectLink(t, ctx, s, "inProgress")
			if link.Target != tc.target || link.Agent != "codex" || tc.profile && link.ProfileName != "Review" {
				t.Fatal("wrong route", link)
			}
		})
	}
}

type discoverHub struct {
	unblock chan struct{}
}

func (h *discoverHub) List() ([]map[string]any, error) {
	return []map[string]any{{"id": "local", "connected": true, "key": "secret"}, {"id": "offline", "connected": false}, {"id": "remote", "connected": true}}, nil
}
func (h *discoverHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if !r.Fresh || r.Method != "providers" {
		return nil, errors.New("unexpected request")
	}
	if target == "remote" {
		close(h.unblock)
		return nil, errors.New("sensitive failure")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.unblock:
		return []provider.Status{
			{ID: "test", Name: "Demo", Enabled: true, State: "ready", Capabilities: provider.Capabilities{Create: true, Send: true}},
			{ID: "private", Name: "Hidden", State: "disabled"},
		}, nil
	}
}

func TestOneCallDiscovery(t *testing.T) {
	s, _, _ := eventServer(t)
	s.hub = &discoverHub{unblock: make(chan struct{})}
	got := execute([]string{"discover"}, nil)
	data, err := json.Marshal(got.Result)
	var devices []discoveredDevice
	if err != nil || got.Error != "" || json.Unmarshal(data, &devices) != nil || len(devices) != 2 || devices[0].ID != "local" || len(devices[0].Agents) != 1 || devices[0].Agents[0].ID != "test" || devices[1].ID != "remote" || !devices[1].Unavailable {
		t.Fatal("unexpected device catalogue", string(data), got.Error)
	}
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "sensitive") {
		t.Fatal("private data escaped")
	}
}

func TestPlanRequestLimits(t *testing.T) {
	args := []string{"plan", "local", "codex-app", "auto", "remote", "pi", "@device"}
	r := request{Args: args, Thread: "active", Prompt: "{}"}
	if !r.valid() {
		t.Fatal("invalid plan transport")
	}
	for _, v := range []string{"", " ", strings.Repeat("x", promptLimit+1), "\xff"} {
		r.Prompt = v
		if r.valid() {
			t.Fatal("bad plan input")
		}
	}
	if !(request{Args: []string{"wait", "--any", "a", "b"}}).valid() {
		t.Fatal("valid batch rejected")
	}
	for _, a := range [][]string{{"wait", "--any"}, {"wait", "--any", "a"}, {"wait", "--any", "a", "a"}, {"discover", "a"}} {
		if (request{Args: a}).valid() {
			t.Fatal("invalid command accepted", a)
		}
	}
	if !strings.Contains(skill, "agent plan") || !strings.Contains(skill, "agent run --profile") || !strings.Contains(skill, "agent wait --any") {
		t.Fatal("missing managed Skill commands")
	}
	if delegation.ValidPlan([]string{"plan"}) {
		t.Fatal("accepted an empty plan")
	}
}

type peerProfileHub struct {
	*quickHub
	owner *control.Dispatcher
}

func (h *peerProfileHub) List() ([]map[string]any, error) {
	return []map[string]any{{"id": "remote", "service": "https://relay.example/", "public": "owner", "connected": true, "delegationEnabled": true}}, nil
}
func (h *peerProfileHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if target == "remote" && r.Method == "transcript" {
		return provider.Transcript{Session: provider.Session{ID: r.Session}, Turns: []provider.Turn{{ID: "turn", Status: "inProgress", Items: []provider.Item{{Role: "user", Text: "Role\nprivate role\n\nTask\ninspect"}}}}}, nil
	}
	if target == "remote" && (r.Method == "composer.profileCheck" || r.Method == "send") {
		if strings.Contains(r.Text, "private role") || r.ChildProfile == "" {
			return nil, errors.New("unexpected profile payload")
		}
		out := h.owner.HandleRemote(ctx, r)
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return out.Result, nil
	}
	return h.quickHub.Call(ctx, target, r)
}

type profileChild struct {
	provider.Provider
	input chan string
}

func (*profileChild) Status(context.Context) provider.Status {
	return provider.Status{ID: "codex", Name: "Codex", State: "ready", Capabilities: provider.Capabilities{Send: true, Create: true}}
}
func (c *profileChild) Send(_ context.Context, _ string, text string) error {
	c.input <- text
	return nil
}

func TestPeerProfileDispatch(t *testing.T) {
	s, e, ctx := eventServer(t)
	t.Setenv("CODEX_THREAD_ID", "parent")
	child := &profileChild{input: make(chan string, 1)}
	owner := &control.Dispatcher{Providers: map[string]provider.Provider{"codex": child}}
	owner.SetDelegationEnabled(true)
	p := swarm.Profile{ID: strings.Repeat("a", 32), Revision: strings.Repeat("b", 32), Device: "local", Agent: "codex", Name: "Review", Role: "private role"}
	owner.SetProfileAccess(control.ProfileAccess{Resolve: func(context.Context, string) (swarm.Profile, error) { return p, nil }})
	h := &peerProfileHub{&quickHub{eventHub: e, cwd: t.TempDir()}, owner}
	s.hub = h
	if err := os.Mkdir(filepath.Join(h.cwd, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.cwd, ".git", "config"), []byte("[remote \"origin\"]\nurl = git@example.org:team/web.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ref := p.Ref() + "." + swarm.OwnerKey("https://relay.example", "owner")
	args := []string{"run", "--profile", ref}
	h.command = "ReignHub agent " + strings.Join(args, " ")
	parent := &control.Dispatcher{}
	parent.SetDelegationEnabled(true)
	parent.SetProfileAccess(control.ProfileAccess{Network: h})
	_, check, err := control.CheckPeerProfile(ctx, h, ref, "inspect")
	if err != nil || check.Target.Profile != ref || check.Digest != sha256.Sum256([]byte(p.Prompt("inspect"))) {
		t.Fatal(check, err)
	}
	r := control.Request{Method: "send", Targets: []control.ComposerTarget{check.Target}, Provider: "codex", Session: "parent", Text: "inspect"}
	parent.Providers = map[string]provider.Provider{"codex": &profileChild{input: make(chan string, 1)}}
	if out := parent.HandleRemote(ctx, r); out.Error != "" {
		t.Fatal(out.Error)
	}
	if got := execute(args, strings.NewReader("inspect")); got.Error != "" {
		t.Fatal(got.Error)
	}
	select {
	case text := <-child.input:
		if text != p.Prompt("inspect") {
			t.Fatal("unexpected role")
		}
	default:
		t.Fatal("missing child input")
	}
	if link := expectLink(t, ctx, s, "inProgress"); link.Target != "remote" || link.ProfileName != p.Name {
		t.Fatal(link)
	}
	owner.SetDelegationEnabled(false)
	if _, _, err := control.CheckPeerProfile(ctx, h, ref, ""); err == nil {
		t.Fatal("disabled owner")
	}
	if out := parent.HandleRemote(ctx, r); out.Error == "" {
		t.Fatal("accepted disabled profile")
	}
	owner.SetDelegationEnabled(true)
	p.Revision = strings.Repeat("c", 32)
	if _, _, err := control.CheckPeerProfile(ctx, h, ref, ""); err == nil {
		t.Fatal("stale revision")
	}
}
