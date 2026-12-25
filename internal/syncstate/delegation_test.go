package syncstate

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
)

type swarmProvider struct {
	provider.Provider
	reject bool
	page   provider.SessionPage
}

func (p *swarmProvider) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: provider.Capabilities{Create: true, Send: true, Steer: true, QueueInput: true, SessionDetach: true, SessionDelete: true}}
}
func (p *swarmProvider) Create(context.Context, provider.CreateOptions) (provider.Session, error) {
	return p.page.Sessions[0], nil
}
func (p *swarmProvider) Sessions(context.Context, string) (provider.SessionPage, error) {
	return p.page, nil
}
func (p *swarmProvider) Send(context.Context, string, string) error {
	if p.reject {
		return errors.New("rejected")
	}
	return nil
}
func (p *swarmProvider) Steer(context.Context, string, string, string) error {
	return nil
}
func (p *swarmProvider) Enqueue(context.Context, string, string, string, []string) error {
	return nil
}
func (p *swarmProvider) RemoveQueued(context.Context, string, string) error { return nil }
func (p *swarmProvider) ResumeQueue(context.Context, string, string) error  { return nil }
func (p *swarmProvider) RemoveSession(context.Context, string, provider.RemovalOptions) error {
	return nil
}

func TestDelegationAcrossControllersAndHostRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.db")
	ctx := t.Context()
	fixture := &swarmProvider{page: provider.SessionPage{Sessions: []provider.Session{
		{ID: "child", ProviderID: "demo", Status: "running"},
		{ID: "parent", ProviderID: "demo", Status: "completed"},
	}}}
	var host *control.Dispatcher
	var index *Index
	open := func() {
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		index = &Index{DB: db, Epoch: "host"}
		host = &control.Dispatcher{Directory: index, Execute: db.Execute, Providers: map[string]provider.Provider{"demo": fixture, "other": fixture}}
	}
	open()
	create := control.Request{ID: "create", Method: "create", Provider: "demo", Delegated: true}
	run := func(r control.Request) control.Response {
		t.Helper()
		v := host.HandleRemote(control.WithRemoteIdentity(ctx, "first"), r)
		if v.Error != "" {
			t.Fatal(v.Error)
		}
		return v
	}
	var session provider.Session
	if json.Unmarshal(run(create).Result, &session) != nil || !session.Delegated {
		t.Fatal("no role on creation")
	}
	run(control.Request{ID: "prompt", Method: "send", Provider: "demo", Session: "child", Delegated: true})
	check := func(agent string, child, working bool) {
		t.Helper()
		v := host.HandleRemote(control.WithRemoteIdentity(ctx, "second"), control.Request{Method: "sessions", Provider: agent})
		var page provider.SessionPage
		if v.Error != "" || json.Unmarshal(v.Result, &page) != nil || len(page.Sessions) != 2 {
			t.Fatal("directory preview", v.Error)
		}
		if page.Sessions[0].Delegated != child || page.Sessions[1].DelegationRunning != working || page.Sessions[1].ActiveTurnID != "" || page.Sessions[1].Status != "completed" {
			t.Fatal("wrong roles", page.Sessions)
		}
		if fixture.page.Sessions[0].Delegated || fixture.page.Sessions[1].DelegationRunning {
			t.Fatal("provider page was mutated")
		}
	}
	check("demo", true, false)
	check("other", false, false)
	if err := index.DB.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	index.SetRunningParents(func(agent string) map[string]bool { return map[string]bool{"parent": agent == "demo"} })
	check("demo", true, true)
	delta, err := index.Sync(ctx, fixture, "demo", "", 0)
	if err != nil || !delta.Reset || len(delta.Items) != 2 {
		t.Fatal("full sync failed", err)
	}
	for _, raw := range delta.Items {
		var s provider.Session
		if json.Unmarshal(raw, &s) != nil || s.Delegated != (s.ID == "child") || s.DelegationRunning != (s.ID == "parent") {
			t.Fatal("missing full role")
		}
	}
	fixture.reject = true
	if v := host.Handle(ctx, control.Request{Method: "send", Provider: "demo", Session: "child"}); v.Error == "" {
		t.Fatal("expected failed follow-up")
	}
	check("demo", true, true)
	fixture.reject = false
	for _, method := range []string{"steer", "queue.add", "send"} {
		run(control.Request{ID: method, Method: method, Provider: "demo", Session: "child", Turn: "turn", Text: "more context"})
		check("demo", true, true)
	}
	index.SetRunningParents(nil)
	check("demo", true, false)
	run(control.Request{ID: "detach", Method: "session.detach", Provider: "demo", Session: "child"})
	run(create) // A previously issued receipt must not restore the old marker.
	check("demo", false, false)
	delta, err = index.Sync(ctx, fixture, "demo", index.Epoch, delta.Cursor)
	if err != nil || delta.Reset || len(delta.Changes) != 2 {
		t.Fatal("missing role changes", err)
	}
	for _, change := range delta.Changes {
		var s provider.Session
		if json.Unmarshal(change.Value, &s) != nil || s.Delegated || s.DelegationRunning {
			t.Fatal("stale directory marker")
		}
	}
	for _, method := range []string{"session.detach", "session.delete"} {
		create.ID = "create-" + method
		run(create)
		check("demo", true, false)
		if _, err := index.DB.ExecContext(ctx, `INSERT OR REPLACE INTO device_operations VALUES
			('owned','remote',1,1,'{"parentAgent":"demo","parentSession":"child"}'),
			('other','remote',1,2,'{"parentAgent":"other","parentSession":"child"}'),
			('sibling','remote',1,3,'{"parentAgent":"demo","parentSession":"parent"}')`); err != nil {
			t.Fatal(err)
		}
		run(control.Request{ID: method, Method: method, Provider: "demo", Session: "child"})
		var ids string
		if err := index.DB.QueryRowContext(ctx, "SELECT group_concat(id) FROM (SELECT id FROM device_operations ORDER BY id)").Scan(&ids); err != nil || ids != "other,sibling" {
			t.Fatal("incorrect card cleanup", method, ids, err)
		}
		check("demo", false, false)
	}
}
