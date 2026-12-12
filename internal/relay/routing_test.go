package relay

import (
	"github.com/monkeyWie/reignhub/internal/nativepath"
	"slices"
	"testing"
)

func TestHostNetworkAffinityAndStableAssignment(t *testing.T) {
	s := New("")
	host := ID()
	for i, addr := range []string{"10.1.1.1:80", "10.1.2.1:80", "10.1.3.1:80", "10.1.4.1:80"} {
		s.ExternalRelays = append(s.ExternalRelays, RelayNode{Endpoint: nativepath.Endpoint{Pin: string(rune('a' + i)), Address: addr}})
	}
	pin := s.preferredRelay(host, "10.1.4.200:4242")
	if pin != "d" || s.preferredRelay(host, "192.0.2.4:5500") != "" {
		t.Fatal("wrong local prefix match")
	}
	s.rooms[host] = &relayRoom{preferred: pin}
	a := s.Enroll(ID(), host, host, "host", "", nil)
	slices.Reverse(s.ExternalRelays)
	b := s.Enroll(ID(), host, ID(), "client", "", nil)
	if len(a) != 3 || len(b) != 3 || a[0].Pin != "d" {
		t.Fatal("unexpected candidates")
	}
	for i, n := range a {
		if b[i].Pin != n.Pin {
			t.Fatal("different rendezvous order")
		}
	}
}
