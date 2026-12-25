package control_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

type referenceProvider struct {
	provider.Provider
	provider.InputQueue
	cwd    string
	items  []provider.ComposerResource
	lookup func(context.Context, string) ([]provider.ComposerResource, error)
	writes [][]provider.ComposerResource
}

func (p *referenceProvider) Status(context.Context) provider.Status {
	return provider.Status{ID: "test", Name: "Test", State: "ready", Capabilities: provider.Capabilities{Create: true, Send: true, Steer: true, QueueInput: true}}
}

func (p *referenceProvider) SessionDirectory(ctx context.Context, id string) (string, error) {
	if id != "session" {
		return "", errors.New("unexpected session")
	}
	return p.cwd, ctx.Err()
}

func (p *referenceProvider) ComposerResources(ctx context.Context, cwd string) ([]provider.ComposerResource, error) {
	if p.lookup != nil {
		return p.lookup(ctx, cwd)
	}
	if cwd != p.cwd || provider.ResourceSession(ctx) != "session" {
		return nil, errors.New("unexpected resource scope")
	}
	return p.items, nil
}

func (p *referenceProvider) Send(ctx context.Context, session, text string) error {
	p.writes = append(p.writes, provider.SelectedResources(ctx))
	return nil
}
func (p *referenceProvider) Steer(ctx context.Context, session, turn, text string) error {
	return p.Send(ctx, session, text)
}
func (p *referenceProvider) Enqueue(ctx context.Context, session, turn, text string, files []string) error {
	return p.Send(ctx, session, text)
}

func TestComposerDiscoveryOnBothRoutes(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "guide.md"), []byte("private text"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &referenceProvider{cwd: cwd, items: []provider.ComposerResource{{Kind: "mcp", Name: "calendar"}}}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"test": p}, Execute: func(control.Request, func() control.Response) control.Response {
		t.Fatal("read used a command receipt")
		return control.Response{}
	}}
	r := control.Request{Method: "composer.targets", Provider: "test", Session: "session", Options: provider.CreateOptions{CWD: cwd}}
	if resp := d.HandleRemote(t.Context(), r); string(resp.Result) != "[]" {
		t.Fatal("disabled Agent Swarm exposed candidates", resp)
	}
	d.SetDelegationEnabled(true)
	for _, call := range []func(context.Context, control.Request) control.Response{d.HandleRequest, d.HandleRemote} {
		for _, method := range []string{"composer.files", "composer.resources", "composer.targets"} {
			r.Method, r.Revision = method, ""
			if !control.CancellableRead(method) || !control.ReadOnly(method) {
				t.Fatal("expected cancellable discovery", method)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if resp := call(ctx, r); resp.Error == "" || len(resp.Result) != 0 {
				t.Fatal("cancelled read returned candidates", method)
			}
			resp := call(t.Context(), r)
			if resp.Error != "" || resp.Revision == "" {
				t.Fatal(method, resp.Error)
			}
			switch method {
			case "composer.files":
				var result control.ComposerFiles
				if json.Unmarshal(resp.Result, &result) != nil || len(result.Items) != 1 || result.Items[0].Path != "guide.md" || strings.Contains(string(resp.Result), "private text") {
					t.Fatal("expected project-relative name only", string(resp.Result))
				}
			case "composer.resources":
				var items []provider.ComposerResource
				if json.Unmarshal(resp.Result, &items) != nil || !slices.Equal(items, p.items) {
					t.Fatal("wrong catalogue", string(resp.Result))
				}
			case "composer.targets":
				var items []control.ComposerTarget
				if json.Unmarshal(resp.Result, &items) != nil || len(items) != 1 || items[0].Device != control.LocalTarget || items[0].Agent != "test" {
					t.Fatal("wrong execution host", string(resp.Result))
				}
			}
			r.Revision = resp.Revision
			if cached := call(t.Context(), r); !cached.NotModified || len(cached.Result) != 0 {
				t.Fatal("unchanged snapshot was retransmitted", method)
			}
		}
	}
}

func TestComposerResourceVerificationAndReceipts(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cwd := t.TempDir()
	skill := provider.ComposerResource{Kind: "skill", Name: "review", Path: filepath.Join(t.TempDir(), "SKILL.md")}
	tool := provider.ComposerResource{Kind: "tool", Name: "list", Server: "calendar"}
	p := &referenceProvider{cwd: cwd, items: []provider.ComposerResource{skill, tool}}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"test": p}, Execute: db.Execute}
	ctx := control.WithRemoteIdentity(t.Context(), "paired")
	r := control.Request{ID: "first", Method: "send", Session: "session", Provider: "test", Text: "review", Resources: []provider.ComposerResource{skill}, Options: provider.CreateOptions{CWD: cwd}}
	for _, method := range []string{"send", "steer", "queue.add"} {
		r.ID, r.Method = method, method
		if resp := d.HandleRemote(ctx, r); resp.Error != "" || !slices.Equal(p.writes[len(p.writes)-1], r.Resources) {
			t.Fatal("missing verified skill", method, resp.Error)
		}
	}
	p.items = nil
	if resp := d.HandleRemote(ctx, r); resp.Error != "" || len(p.writes) != 3 {
		t.Fatal("replayed or revalidated a completed request", resp.Error)
	}
	r.Options.CWD = t.TempDir()
	if resp := d.HandleRemote(ctx, r); resp.Error == "" || len(p.writes) != 3 {
		t.Fatal("reused a receipt with a different workspace")
	}
	r.ID, r.Method, r.Options.CWD = "expired", "send", cwd
	if resp := d.HandleRemote(ctx, r); resp.Error == "" || len(p.writes) != 3 {
		t.Fatal("submitted a removed skill")
	}
	p.items = []provider.ComposerResource{skill, tool}
	forged := skill
	forged.Path = filepath.Join(t.TempDir(), "SKILL.md")
	wrongTool := tool
	wrongTool.Server = "different"
	for _, item := range []provider.ComposerResource{forged, wrongTool} {
		r.ID, r.Resources = item.Kind, []provider.ComposerResource{item}
		if resp := d.HandleRemote(ctx, r); resp.Error == "" || len(p.writes) != 3 {
			t.Fatal("accepted unlisted resource", item.Kind)
		}
	}
	r.ID, r.Resources = "plain", nil
	if resp := d.HandleRemote(ctx, r); resp.Error != "" || len(p.writes) != 4 || len(p.writes[3]) != 0 {
		t.Fatal("resource selection affected a later plain send", resp.Error)
	}
}

func TestComposerRejectsWrongWorkspaceAndOversizedInputBeforeDiscovery(t *testing.T) {
	cwd := t.TempDir()
	p := &referenceProvider{cwd: cwd}
	p.lookup = func(context.Context, string) ([]provider.ComposerResource, error) {
		t.Fatal("invalid request reached native inventory")
		return nil, nil
	}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	skill := provider.ComposerResource{Kind: "skill", Name: "review"}
	for _, r := range []control.Request{
		{Method: "composer.files", Text: strings.Repeat("a", 513), Options: provider.CreateOptions{CWD: cwd}},
		{Method: "composer.resources", Options: provider.CreateOptions{CWD: "relative"}},
		{Method: "composer.resources", Options: provider.CreateOptions{CWD: cwd + "\x00"}},
		{Method: "composer.resources", Options: provider.CreateOptions{CWD: t.TempDir()}},
		{Method: "send", Options: provider.CreateOptions{CWD: t.TempDir()}, Resources: []provider.ComposerResource{skill}},
		{Method: "send", Options: provider.CreateOptions{CWD: cwd}, Resources: slices.Repeat([]provider.ComposerResource{skill}, 65)},
		{Method: "send", Options: provider.CreateOptions{CWD: cwd}, Targets: make([]control.ComposerTarget, 65)},
	} {
		r.Provider, r.Session = "test", "session"
		if resp := d.HandleRemote(t.Context(), r); resp.Error == "" || len(p.writes) != 0 {
			t.Fatal("unexpected success for invalid", r.Method)
		}
	}
}

func TestDraftResourceReadCancellation(t *testing.T) {
	cwd := t.TempDir()
	p := &referenceProvider{}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	for _, call := range []func(context.Context, control.Request) control.Response{d.HandleRequest, d.HandleRemote} {
		started := make(chan struct{})
		p.lookup = func(ctx context.Context, path string) ([]provider.ComposerResource, error) {
			if _, ok := ctx.Deadline(); !ok || provider.ResourceSession(ctx) != "" || path != cwd {
				t.Error("draft read lacked a deadline or used a session")
			}
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan control.Response, 1)
		go func() {
			done <- call(ctx, control.Request{Provider: "test", Method: "composer.resources", Options: provider.CreateOptions{CWD: cwd}})
		}()
		select {
		case <-started:
			cancel()
		case <-time.After(2 * time.Second):
			t.Fatal("resource request never started")
		}
		select {
		case resp := <-done:
			if resp.Error == "" {
				t.Fatal("returned a cancelled catalogue")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("resource request ignored cancellation")
		}
	}
}

func TestProfileProjectionAndSubmission(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := &referenceProvider{}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"test": p}, Execute: db.Execute}
	profile := swarm.Profile{ID: strings.Repeat("a", 32), Revision: strings.Repeat("b", 32), Name: "Windows QA", Device: "service|windows", DeviceName: "desktop", Agent: "test", AgentName: "Test", Role: "private instructions", Model: "m", ModelName: "Test model", Effort: "high"}
	row := control.ProfileTarget(profile)
	d.SetDelegationEnabled(true)
	d.SetDelegationSkill(func() string {
		t.Fatal("provider without native Skill input triggered a filesystem lookup")
		return ""
	})
	d.SetProfileTargets(func(context.Context) ([]control.ComposerTarget, error) {
		return []control.ComposerTarget{control.ProfileTarget(profile)}, nil
	})
	ctx := control.WithRemoteIdentity(t.Context(), "paired")
	for _, method := range []string{"host.delegation.profiles", "host.delegation.profile.save", "host.delegation.profile.delete"} {
		if got := d.HandleRemote(ctx, control.Request{ID: "priv-" + method, Method: method}); got.Error == "" {
			t.Fatal("remote management allowed", method)
		}
	}
	got := d.HandleRemote(ctx, control.Request{Method: "composer.targets"})
	var rows []control.ComposerTarget
	if err := json.Unmarshal(got.Result, &rows); err != nil || len(rows) != 2 || rows[0] != row || rows[1].Device != "local" || strings.Contains(string(got.Result), "private") {
		t.Fatal("unsafe profile projection", got.Error, string(got.Result))
	}
	r := control.Request{Session: "session", Provider: "test", Text: "review", Targets: []control.ComposerTarget{row}}
	for _, method := range []string{"send", "steer", "queue.add"} {
		r.ID, r.Method = method, method
		if resp := d.HandleRemote(ctx, r); resp.Error != "" {
			t.Fatal(method, resp.Error)
		}
		r.ID = "forged-" + method
		r.Targets[0].Device = "local"
		if resp := d.HandleRemote(ctx, r); resp.Error == "" {
			t.Fatal("accepted a changed route", method)
		}
		r.Targets[0] = row
	}
	profile.Revision = strings.Repeat("c", 32)
	r.ID = "queue.add"
	if resp := d.HandleRemote(ctx, r); resp.Error != "" {
		t.Fatal("revalidated a receipt", resp.Error)
	}
	r.ID = "stale"
	if resp := d.HandleRemote(ctx, r); resp.Error == "" {
		t.Fatal("accepted a stale draft")
	}
	r.ID = "offline"
	r.Targets[0] = control.ProfileTarget(profile)
	profile.Offline = true
	if resp := d.HandleRemote(ctx, r); resp.Error == "" {
		t.Fatal("accepted an offline profile")
	}
	profile.Offline = false
	d.SetDelegationEnabled(false)
	r.ID = "disabled"
	if resp := d.HandleRemote(ctx, r); resp.Error == "" || len(p.writes) != 3 {
		t.Fatal("issued a disabled task")
	}
}
