//go:build !js && !qent_minimal

package qent_test

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/transport/quic"
	"github.com/monkeyWie/qent/transport/tcp"
	"github.com/monkeyWie/qent/traversal"
)

type countingMapper struct {
	want          string
	t             *testing.T
	calls, closes atomic.Int32
}
type mockLease struct {
	m    *countingMapper
	port uint16
}

func (m *countingMapper) Map(_ context.Context, n string, port uint16, _ time.Duration) (traversal.Lease, error) {
	if m.want != n || port == 0 {
		m.t.Error("wrong mapping", n, port)
	}
	m.calls.Add(1)
	return mockLease{m, port}, nil
}
func (l mockLease) Endpoint() netip.AddrPort {
	return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), l.port)
}
func (l mockLease) Renew(context.Context) error { return nil }
func (l mockLease) Close() error                { l.m.closes.Add(1); return nil }
func TestMappedDirect(t *testing.T) {
	for _, proto := range []string{"tcp", "udp"} {
		t.Run(proto, func(t *testing.T) {
			m := &countingMapper{want: proto, t: t}
			var p provider.Transport = tcp.Provider{Mapper: m}
			if proto == "udp" {
				p = quic.Provider{Mapper: m}
			}
			run(t, q.Config{Server: control(t), Mode: q.DirectOnly, Providers: []provider.Transport{p}})
			deadline := time.Now().Add(3 * time.Second)
			for m.closes.Load() != 2 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond * 10)
			}
			if m.calls.Load() != 2 || m.closes.Load() != 2 {
				t.Fatal("mapping lifetime", m.calls.Load(), m.closes.Load())
			}
		})
	}
}
