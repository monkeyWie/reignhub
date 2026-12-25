//go:build !android && !ios

package bridge

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type composerDirectory struct {
	rows []map[string]any
	read func(context.Context, string, control.Request) (any, error)
}

func (d composerDirectory) List() ([]map[string]any, error) { return d.rows, nil }
func (d composerDirectory) Call(ctx context.Context, id string, req control.Request) (any, error) {
	return d.read(ctx, id, req)
}

func TestComposerTargetsUseConnectedAgentsAndIndependentDeviceLinks(t *testing.T) {
	const peer = "https://relay.example|mac|pairing-revision"
	d := composerDirectory{rows: []map[string]any{
		{"id": "local", "name": "Home", "connected": true, "deviceLink": true},
		{"id": peer, "name": "Mac mini", "connected": true, "deviceLink": true, "key": "private"},
		{"id": "worker", "name": "Lab", "connected": true, "deviceLink": false},
		{"id": "offline", "name": "Mac mini", "connected": false, "hasConnected": true, "deviceLink": true},
		{"id": "off", "connected": true, "delegationEnabled": false},
		{"id": "pending", "connected": false, "hasConnected": false},
	}}
	d.read = func(ctx context.Context, id string, req control.Request) (any, error) {
		if id == peer || id == "worker" {
			if req.Method != "composer.agents" || !req.Fresh {
				t.Error("expected live catalogue")
			}
			return []control.ComposerTarget{{Device: "local", Agent: "demo", Name: "Demo"}, {Device: "local", Agent: "demo", Profile: "private"}}, nil
		}
		if id != "local" || req.Method != "providers" || !req.Fresh || id == "pending" || id == "offline" {
			t.Errorf("unexpected discovery request to %q: %+v", id, req)
		}
		return []provider.Status{
			{ID: "demo", Name: "Demo", State: "ready", Enabled: true, Capabilities: provider.Capabilities{Create: true, Send: true}},
			{ID: "off", State: "ready", Enabled: false, Capabilities: provider.Capabilities{Create: true, Send: true}},
			{ID: "missing", State: "unavailable", Enabled: true, Capabilities: provider.Capabilities{Create: true, Send: true}},
			{ID: "viewer", State: "connected", Enabled: true, Capabilities: provider.Capabilities{Send: true}},
		}, nil
	}
	want := []control.ComposerTarget{
		{Device: "local", Label: "Home", Agent: "demo", Name: "Demo"},
		{Device: peer, Label: "Mac mini", Agent: "demo", Name: "Demo"},
		{Device: "worker", Label: "Lab", Agent: "demo", Name: "Demo"},
		{Device: peer, Label: "Mac mini"},
	}
	if got, err := discoverComposerTargets(t.Context(), d, true); err != nil || !slices.Equal(got, want) {
		t.Fatalf("discovery: %+v, %v", got, err)
	}
	d.read = func(context.Context, string, control.Request) (any, error) {
		t.Error("Agent Swarm is off, provider query was unexpected")
		return nil, nil
	}
	if got, err := discoverComposerTargets(t.Context(), d, false); err != nil || !slices.Equal(got, want[3:]) {
		t.Fatalf("Device Link only: %+v, %v", got, err)
	}
}

func TestComposerTargetsHandleUnavailableAgentsAndCancellation(t *testing.T) {
	d := composerDirectory{rows: []map[string]any{{"id": "remote", "connected": true}}}
	failure := errors.New("read failed")
	d.read = func(context.Context, string, control.Request) (any, error) { return nil, failure }
	if _, err := discoverComposerTargets(t.Context(), d, true); !errors.Is(err, failure) {
		t.Fatal("discovery error treated as an empty list", err)
	}
	d.rows[0]["deviceLink"] = true
	if got, err := discoverComposerTargets(t.Context(), d, true); err != nil || len(got) != 1 || got[0].Device != "remote" {
		t.Fatal("a failed Agent read hid an independent Device Link", got, err)
	}
	started := make(chan struct{})
	d.read = func(ctx context.Context, id string, req control.Request) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := discoverComposerTargets(ctx, d, true)
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("discovery never started")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled discovery returned stale targets", err)
	}
}

func TestPairedComposerUsesExecutionDesktop(t *testing.T) {
	peer := &control.Dispatcher{}
	peer.SetDelegationEnabled(true)
	peer.SetComposerTargets(func(context.Context) ([]control.ComposerTarget, error) {
		t.Error("discovery followed a second hop")
		return nil, nil
	})
	host := &control.Dispatcher{}
	row := map[string]any{"id": "controller", "name": "Mac", "connected": true, "deviceLink": true, "key": "never export"}
	directory := composerDirectory{rows: []map[string]any{row}, read: func(ctx context.Context, id string, r control.Request) (any, error) {
		if id != "controller" || r.Method != "composer.agents" || !control.CancellableRead(r.Method) {
			t.Error("not a bounded peer probe")
		}
		resp := peer.HandleRemote(ctx, r)
		if resp.Error != "" {
			t.Error(resp.Error)
		}
		return resp.Result, nil
	}}
	enabled := true
	host.SetComposerTargets(func(ctx context.Context) ([]control.ComposerTarget, error) {
		return discoverComposerTargets(ctx, directory, enabled)
	})
	check := func(want string) {
		t.Helper()
		for _, call := range []func(context.Context, control.Request) control.Response{host.HandleRequest, host.HandleRemote} {
			got := call(t.Context(), control.Request{Method: "composer.targets", Fresh: true})
			if got.Error != "" || string(got.Result) != want {
				t.Fatalf("wrong host targets %s %s", got.Result, got.Error)
			}
		}
	}
	const visible = `[{"device":"controller","label":"Mac"}]`
	host.SetDelegationEnabled(true)
	check(visible)
	enabled = false
	host.SetDelegationEnabled(false)
	check(visible)
	row["deviceLink"] = false
	check("[]")
	row["deviceLink"], row["connected"] = true, false
	check("[]")
}
