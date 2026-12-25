package remote

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/qent/punch"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
)

func TestTailcatNodeRPC(t *testing.T) {
	t.Setenv("TS_DISABLE_PORTMAPPER", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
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
	opts := Options{ICEServers: policy.Servers(), DisableTCP: true, DisableWebRTC: true, ResolveKey: func(id string) (string, bool) { return pair.Key, id == device }}
	go RegisterPaired(ctx, hostNode, host, opts, dispatcher, status)
	opts.directOnly = true
	opts.tailcat = true
	client, err := connectPaired(ctx, pair, opts, device, "", clientNode.Endpoint, "", clientNode)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.wire.native.direct.Load() == nil || client.wire.native.pipe.Load() == nil {
		t.Fatal("missing WireGuard or private DERP")
	}
	t.Log("authenticated route", client.Path())
	var sessions provider.SessionPage
	if err := client.Call(ctx, control.Request{Method: "sessions", Provider: "test"}, &sessions); err != nil || len(sessions.Sessions) != 1 {
		t.Fatal(err)
	}
	if err := client.Call(ctx, control.Request{Method: "send", Provider: "test", Session: "original-thread", Text: "continue"}, nil); err != nil || fake.sends.Load() != 1 {
		t.Fatal(fake.sends.Load(), err)
	}
	room.SetRevokedDevices([]string{device})
	select {
	case <-client.wire.ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("revocation did not release tunnel")
	}
}
