package remote

import (
	"context"
	"crypto/ed25519"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/qent/punch"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
)

func TestDirectQUICOverSignal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	token := strings.Repeat("r", 32)
	room := relay.New(token)
	defer room.Close()
	srv := httptest.NewServer(room)
	defer srv.Close()
	stun, err := punch.ListenSTUN("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	policy := connectivity.Policy{SelfSTUN: []string{"stun:" + stun.Addr().String()}}
	host, device := relay.ID(), relay.ID()
	pair := Pairing{Host: host, Relay: "ws" + strings.TrimPrefix(srv.URL, "http"), RelayToken: token, Key: strings.Repeat("ab", 32)}
	status := NewHostStatus(pair.Relay)
	fake := &testProvider{log: provider.NewEventLog()}
	dispatcher := &control.Dispatcher{Providers: map[string]provider.Provider{"test": fake}, Network: status.Snapshot}
	opts := Options{
		ICEServers:         policy.Servers(),
		DisableTCP:         true,
		DisableWebRTC:      true,
		DisablePortMapping: true,
	}
	go RunHostObserved(ctx, pair, opts, dispatcher, status)
	waitFor(t, func() bool { return status.Snapshot().State == "connected" })
	client, err := ConnectRoutes(ctx, pair, opts, device, relay.Routes{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	waitFor(t, func() bool { return client.Path() == "P2P · QUIC" })
	var sessions provider.SessionPage
	if err := client.Call(ctx, control.Request{Method: "sessions", Provider: "test"}, &sessions); err != nil || len(sessions.Sessions) != 1 {
		t.Fatal(err)
	}
	if err := client.Call(ctx, control.Request{Method: "send", Provider: "test", Session: "original-thread", Text: "continue"}, nil); err != nil || fake.sends.Load() != 1 {
		t.Fatal(fake.sends.Load(), err)
	}
	metrics := client.Metrics()
	var found bool
	for _, r := range metrics["routes"].([]map[string]any) {
		if r["path"] == "P2P · QUIC" && r["state"] == "active" && r["localAddress"] != "" && r["peerAddress"] != "" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing active P2P · QUIC route diagnostics: %v", metrics["routes"])
	}
}

func TestDirectQUICOverNodeSurvivesRelayDrop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	room := relay.New(relay.ID())
	defer room.Close()
	_, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	node, err := room.ListenNative("127.0.0.1:0", "", signer)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	ns, host, device := relay.ID(), relay.ID(), relay.ID()
	hostNode := room.Enroll(ns, host, host, "host", "127.0.0.1", signer)[0]
	clientNode := room.Enroll(ns, host, device, "client", "127.0.0.1", signer)[0]
	pair := Pairing{Host: host, Key: strings.Repeat("ab", 32)}
	status := NewHostStatus("test")
	fake := &testProvider{log: provider.NewEventLog()}
	dispatcher := &control.Dispatcher{Providers: map[string]provider.Provider{"test": fake}, Network: status.Snapshot}
	stun, err := punch.ListenSTUN("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	policy := connectivity.Policy{SelfSTUN: []string{"stun:" + stun.Addr().String()}}
	opts := Options{
		ICEServers:         policy.Servers(),
		DisableTCP:         true,
		DisableWebRTC:      true,
		DisablePortMapping: true,
		ResolveKey:         func(id string) (string, bool) { return pair.Key, id == device },
	}
	go RegisterPaired(ctx, hostNode, host, opts, dispatcher, status)
	opts.directOnly = true
	client, err := connectPaired(ctx, pair, opts, device, clientNode.Endpoint, "", clientNode)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.Path() != "P2P · QUIC" {
		t.Fatalf("got path %q, want P2P · QUIC", client.Path())
	}
	// Closing the relay node must not disrupt an established direct QUIC tunnel.
	node.Close()
	room.Close()
	time.Sleep(100 * time.Millisecond)
	var sessions provider.SessionPage
	if err := client.Call(ctx, control.Request{Method: "sessions", Provider: "test"}, &sessions); err != nil || len(sessions.Sessions) != 1 {
		t.Fatalf("direct QUIC did not survive relay drop: %v", err)
	}
}
