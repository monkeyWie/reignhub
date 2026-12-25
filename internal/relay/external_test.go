package relay

import (
	"testing"

	"github.com/monkeyWie/qent/packet"
)

func TestRelayTransportAddresses(t *testing.T) {
	const shared = "relay.example:26332"
	const tcp = "[2001:db8::1]:443"
	key := packet.Key([]byte("test"), "relay")
	pin := packet.Pin(key)
	credential := Credential(key)
	for _, tc := range []struct {
		name      string
		entries   []string
		quic, tcp string
	}{
		{"shared", []string{shared}, shared, shared},
		{"split", []string{"tcp:" + tcp, "udp:" + shared}, shared, tcp},
		{"tcp only", []string{"tcp:" + tcp}, "", tcp},
		{"udp only", []string{"udp:" + shared}, shared, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes, err := ResolveNodes([]NodeConfig{{Addresses: tc.entries, Credential: credential}})
			if err != nil {
				t.Fatal(err)
			}
			got := nodes[0]
			if got.Pin != pin || got.AddressFor("QUIC") != tc.quic || got.AddressFor("TCP") != tc.tcp {
				t.Fatalf("incorrect routes: %#v", got.Endpoint)
			}
			if tc.name == "shared" && got.Address != shared {
				t.Fatal("lost shared-address compatibility")
			}
		})
	}
	for _, addresses := range [][]string{{"wss://Relay.Example:443/"}, {shared, "wss://relay.example"}} {
		nodes, err := ResolveNodes([]NodeConfig{{Addresses: addresses, Credential: credential}})
		if err != nil || nodes[0].WSS != "wss://relay.example/p2p/v1/node" {
			t.Fatal("incorrect browser relay", err)
		}
	}
	for _, entries := range [][]string{nil, {"wss://user@relay.example"}, {"wss://relay.example/?x=1"}, {"wss://relay.example:65536"}, {"wss://relay.example/a"}, {"wss://a", "wss://b"}, {"tcp:" + tcp, shared}, {"udp://relay.example:443"}, {"udp:[invalid]:443"}, {"tcp:relay.example:0"}} {
		if _, err := ResolveNodes([]NodeConfig{{Addresses: entries, Credential: credential}}); err == nil {
			t.Errorf("accepted invalid relay addresses %v", entries)
		}
	}
}
