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
			if req.Method != "composer.targets" || !req.Fresh {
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
