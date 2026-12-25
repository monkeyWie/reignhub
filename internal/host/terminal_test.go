package host

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
)

func TestTerminalPermissionIsLocalAndPersistent(t *testing.T) {
	cfg, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &control.Dispatcher{}
	m := New(cfg, d, nil)
	if !d.RemoteTerminalAllowed() {
		t.Fatal("paired controllers should have terminal access by default")
	}
	r := control.Request{Method: "host.terminal.enabled", Params: json.RawMessage(`{"enabled":false}`)}
	if _, err := m.Local(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(cfg.DataDir)
	if err != nil || saved.RemoteTerminalEnabled || d.RemoteTerminalAllowed() {
		t.Fatal("local opt-out did not persist", err)
	}
	r.Params = json.RawMessage(`{"enabled":true}`)
	if out := d.HandleRemote(context.Background(), r); out.Error == "" || d.RemoteTerminalAllowed() {
		t.Fatal("peer granted itself shell access")
	}
	if _, err := m.Local(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	saved, err = config.Load(cfg.DataDir)
	if err != nil || !saved.RemoteTerminalEnabled || !d.RemoteTerminalAllowed() {
		t.Fatal("local re-enable did not persist", err)
	}
}

func TestDeviceLinkIsIncomingAndIndependent(t *testing.T) {
	cfg, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &control.Dispatcher{}
	m := New(cfg, d, nil)
	if !d.DeviceLinkAllowed() {
		t.Fatal("missing preference should enable Device Link")
	}
	set := func(method string, enabled bool) {
		t.Helper()
		params, _ := json.Marshal(map[string]bool{"enabled": enabled})
		if _, err := m.Local(t.Context(), control.Request{Method: method, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	set("host.deviceLink.enabled", false)
	if d.DeviceLinkAllowed() || !d.RemoteTerminalAllowed() {
		t.Fatal("access controls were coupled")
	}
	peer := control.WithRemoteIdentity(t.Context(), "paired-client")
	if out := d.HandleRemote(peer, control.Request{Method: "host.deviceLink.enabled", Params: json.RawMessage(`{"enabled":true}`)}); out.Error == "" || d.DeviceLinkAllowed() {
		t.Fatal("peer changed host access")
	}
	saved, err := config.Load(cfg.DataDir)
	if err != nil || saved.DeviceLinkEnabled {
		t.Fatal("opt-out lost on restart", err)
	}
	set("host.terminal.enabled", false)
	set("host.deviceLink.enabled", true)
	saved, err = config.Load(cfg.DataDir)
	if err != nil || !saved.DeviceLinkEnabled || saved.RemoteTerminalEnabled || !d.DeviceLinkAllowed() || d.RemoteTerminalAllowed() {
		t.Fatal("independent opt-in lost", err)
	}
}
