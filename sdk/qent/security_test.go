package qent_test

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/transport/quic"
	"github.com/monkeyWie/qent/transport/tcp"
	"github.com/monkeyWie/qent/transport/webrtc"
)

type namedTransport struct {
	fakePath
	id    string
	claim bool
}

func transport(id string) namedTransport {
	p := namedTransport{id: id, fakePath: fakePath{&atomic.Int32{}, make(chan net.Conn), make(chan struct{})}}
	close(p.gate)
	return p
}
func (p namedTransport) Features() provider.Features {
	return provider.Features{ID: p.id, Protocol: "udp", Kind: provider.Direct, Binding: p.claim}
}
func TestNegotiatedProviders(t *testing.T) {
	one, two, three := transport("one"), transport("two"), transport("three")
	cfg := q.Config{Server: control(t), Mode: q.DirectOnly, Providers: []provider.Transport{one, two}}
	h := open(t, cfg)
	echo(t, h)
	cfg.Providers = []provider.Transport{three, two}
	c := open(t, cfg)
	pair(t, h, c)
	conn, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	exchange(t, conn)
	r := conn.(*q.Conn).Route()
	if r.Provider != "two" || r.Protection != provider.MutualTLS || two.calls.Load() != 2 || one.calls.Load() != 0 || three.calls.Load() != 0 {
		t.Fatal("incorrect intersection", r)
	}
	cfg.Providers = []provider.Transport{two, two}
	if n, e := q.Open(t.Context(), cfg); e == nil {
		n.Close()
		t.Fatal("duplicate ID")
	}
}
func TestBindingRequired(t *testing.T) {
	p := transport("unverified")
	p.claim = true
	cfg := q.Config{Server: control(t), Providers: []provider.Transport{p}, Mode: q.DirectOnly}
	h, c := open(t, cfg), open(t, cfg)
	pair(t, h, c)
	echo(t, h)
	if conn, e := c.Dial(t.Context(), h.ID(), "echo"); !errors.Is(e, q.ErrUnauthorized) {
		if conn != nil {
			conn.Close()
		}
		t.Fatal("accepted an unverified binding", e)
	}
}
func TestProtection(t *testing.T) {
	for _, row := range []struct {
		name         string
		p            provider.Transport
		host, client q.SecurityMode
		want         provider.Protection
	}{
		{"quic", quic.Provider{}, 0, 0, provider.Reused},
		{"quic-overlay", quic.Provider{}, q.AlwaysEncrypt, 0, provider.MutualTLS},
		{"tcp", tcp.Provider{}, 0, 0, provider.MutualTLS},
		{"webrtc", webrtc.Provider{}, 0, 0, provider.Reused},
		{"host-overlay", webrtc.Provider{}, q.AlwaysEncrypt, 0, provider.MutualTLS},
		{"client-overlay", webrtc.Provider{}, 0, q.AlwaysEncrypt, provider.MutualTLS},
		{"relay", nil, 0, 0, provider.MutualTLS},
	} {
		t.Run(row.name, func(t *testing.T) {
			cfg := q.Config{Server: control(t), Mode: q.RelayOnly, Security: row.host}
			if row.p != nil {
				cfg.Providers = []provider.Transport{row.p}
				cfg.Mode = q.DirectOnly
			}
			h := open(t, cfg)
			cfg.Security = row.client
			cfg.DialOnly = true
			c := open(t, cfg)
			pair(t, h, c)
			echo(t, h)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			conn, e := c.Dial(ctx, h.ID(), "echo")
			if e != nil {
				t.Fatal(e)
			}
			defer conn.Close()
			exchange(t, conn)
			if r := conn.(*q.Conn).Route(); r.Protection != row.want {
				t.Fatal(r)
			}
		})
	}
}
func TestNoProviders(t *testing.T) {
	cfg := q.Config{Providers: []provider.Transport{}, Mode: q.LANOnly, Bind: "127.0.0.1:0"}
	h := open(t, cfg)
	if h.Addr() != nil {
		t.Fatal("explicit empty array enabled local TCP")
	}
	cfg.Mode = q.Auto
	cfg.Server = control(t)
	run(t, cfg)
}
