//go:build !js

package webapi

import (
	"context"
	"encoding/json"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/remote"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

func TestReconnectSingleAdmissionAndRecovery(t *testing.T) {
	token := strings.Repeat("r", 32)
	host := relay.ID()
	key := strings.Repeat("ab", 32)
	var resolves atomic.Int32
	var admissions atomic.Int32
	var rejectNext atomic.Bool
	transport := relay.New(token)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/p2p/v3/devices/profile":
			json.NewEncoder(w).Encode(map[string]any{})
		case "/p2p/v3/devices/resolve":
			resolves.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"online": true, "device": map[string]any{"id": host, "public": "host-public", "connectionId": "654321", "name": "test host"}})
		case "/p2p/v3/signal":
			if r.URL.Query().Get("role") == "client" {
				admissions.Add(1)
			}
			if r.URL.Query().Get("role") == "client" && rejectNext.Swap(false) {
				http.Error(w, "stale route", http.StatusServiceUnavailable)
				return
			}
			transport.ServeHTTP(w, r)
		default:
			transport.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(device.WithClientInfo(context.Background(), device.ClientInfo{Name: "Microsoft Edge 157", Platform: "windows", Kind: "browser"}))
	defer cancel()
	pair := remote.Pairing{Relay: "ws" + strings.TrimPrefix(server.URL, "http"), Host: host, Key: key, RelayToken: token}
	status := remote.NewHostStatus(pair.Relay)
	profiles := make(chan device.ClientInfo, 16)
	opts := remote.Options{RelayOnly: true, ResolveKey: func(string) (string, bool) { return key, true }, OnClientInfo: func(_ string, info device.ClientInfo) error {
		select {
		case profiles <- info:
		default:
		}
		return nil
	}}
	manager := terminal.New(ctx, nil)
	defer manager.Close()
	go remote.RunHostObserved(ctx, pair, opts, &control.Dispatcher{Terminals: manager}, status)
	until := time.Now().Add(5 * time.Second)
	for status.Snapshot().State != "connected" {
		if time.Now().After(until) {
			t.Fatal("host not ready")
		}
		time.Sleep(time.Millisecond)
	}
	storage := &memoryStore{v: map[string][]byte{}}
	h := New(storage)
	defer h.Close()
	var err error
	id := server.URL + "|" + host
	saved := Object{"id": id, "service": server.URL, "connectionId": "654321", "name": "test host", "host": host, "public": "host-public", "key": key, "relayOnly": true}
	if err = storage.SaveEnvironment(context.Background(), saved); err != nil {
		t.Fatal(err)
	}
	if err = storage.Put("identity:"+server.URL, Object{"token": token}); err != nil {
		t.Fatal(err)
	}
	reconnect := func(ctx context.Context) (any, error) {
		return h.Call(ctx, "client.reconnect", Object{"id": id}, "", nil)
	}
	setup, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	if _, err = reconnect(setup); err != nil {
		t.Fatal(err)
	}
	select {
	case profile := <-profiles:
		if profile.Name != "Microsoft Edge 157" || profile.Platform != "windows" || profile.Kind != "browser" {
			t.Fatalf("incorrect browser profile: %#v", profile)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("browser did not publish authenticated profile")
	}
	devices, err := h.saved()
	if err != nil || len(devices) != 1 || str(devices[0], "platform") != runtime.GOOS {
		t.Fatal("browser pairing did not retain the verified host platform")
	}
	listed, err := h.list()
	rows, _ := listed.([]Object)
	if err != nil || len(rows) != 1 || rows[0]["terminal"] != true || rows[0]["terminalProfiles"] != terminal.SupportsProfiles {
		t.Fatal("verified terminal features missing from device list", rows, err)
	}
	network := obj(rows[0]["network"])
	if obj(network["paths"])["Relay · WebSocket"] != "active" || network["signal"] != "connected" {
		t.Fatal("browser route diagnostics", network)
	}
	first := h.client(id)
	if resolves.Load() != 0 {
		t.Fatal("cached reconnect resolved device again")
	}
	if _, err = reconnect(device.WithClientInfo(setup, device.ClientInfo{Name: "Microsoft Edge 158", Platform: "windows", Kind: "browser"})); err != nil {
		t.Fatal(err)
	}
	select {
	case profile := <-profiles:
		if profile.Name != "Microsoft Edge 158" {
			t.Fatalf("resume did not update browser profile: %#v", profile)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resume did not publish browser profile")
	}
	if h.client(id) != first || resolves.Load() != 0 {
		t.Fatal("healthy connection was replaced")
	}
	first.Close()
	if _, err = reconnect(setup); err != nil {
		t.Fatal(err)
	}
	if h.client(id) == first || resolves.Load() != 0 {
		t.Fatal("lost socket did not recover with cached pairing")
	}
	h.client(id).Close()
	rejectNext.Store(true)
	before := admissions.Load()
	if _, err = reconnect(setup); err == nil || admissions.Load() != before+1 || resolves.Load() != 0 {
		t.Fatal("503 repeated a full admission", err, admissions.Load()-before, resolves.Load())
	}
	if _, err = reconnect(connectivity.IndependentOnly(setup)); err == nil || admissions.Load() != before+1 {
		t.Fatal("offline attempt contacted the service")
	}
	if _, err = reconnect(setup); err != nil {
		t.Fatal(err)
	}
	if resolves.Load() != 0 {
		t.Fatal("recovery bypassed existing pairing")
	}
	modeCtx, mode := connectivity.WithRouteMode(setup, false)
	for _, forced := range []bool{false, true} {
		mode.Set(forced)
		before = admissions.Load()
		previous := h.client(id)
		listed, err := reconnect(modeCtx)
		if err != nil || arr(listed)[0]["relayOnly"] != forced || h.client(id) == previous {
			t.Fatal("switching live browser pool", forced, err)
		}
		if forced {
			if admissions.Load() != before+1 {
				t.Fatal("forced relay admission count", admissions.Load()-before)
			}
			for _, r := range h.client(id).Metrics()["routes"].([]map[string]any) {
				if !strings.HasPrefix(r["path"].(string), "Relay") {
					t.Fatal("direct route in forced mode", r)
				}
			}
		}
	}
	saved["reconnectDisabled"] = true
	if err = storage.SaveEnvironment(context.Background(), saved); err != nil {
		t.Fatal(err)
	}
	if _, err = reconnect(setup); err == nil {
		t.Fatal("manual disconnect was ignored")
	}
}
