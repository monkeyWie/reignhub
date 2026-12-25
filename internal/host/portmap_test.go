package host

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/device"
)

func TestDirectAddressesIncludesMappedPort(t *testing.T) {
	id, err := device.NewIdentity("mapped-host")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{
		state: saved{
			Port:     "24567",
			Identity: id,
		},
		mappedUDP: "203.0.113.7:24567",
		mappedTCP: "203.0.113.7:24567",
	}
	addrs := m.directAddresses(id)
	if len(addrs) == 0 {
		t.Fatal("expected direct addresses")
	}
	if addrs[0].Address != "203.0.113.7:24567" || addrs[0].Pin == "" {
		t.Fatalf("expected mapped external endpoint first, got %+v", addrs[0])
	}
	// Separate external UDP/TCP ports are preserved independently.
	m.mappedUDP = "203.0.113.7:40001"
	m.mappedTCP = "203.0.113.7:40002"
	addrs = m.directAddresses(id)
	if addrs[0].AddressFor("QUIC") != "203.0.113.7:40001" || addrs[0].AddressFor("TCP") != "203.0.113.7:40002" {
		t.Fatalf("expected distinct mapped UDP/TCP endpoints, got %+v", addrs[0])
	}
}
