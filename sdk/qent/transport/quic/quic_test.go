//go:build !js

package quic_test

import (
	"context"
	"crypto/ed25519"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/qent/packet"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/qenttest"
	"github.com/monkeyWie/qent/server"
	qquic "github.com/monkeyWie/qent/transport/quic"
	"github.com/monkeyWie/qent/traversal"
	"github.com/pion/ice/v4"
)

type stubMapper struct {
	externalPort uint16
	calls        atomic.Int32
	closes       atomic.Int32
}

type stubLease struct {
	m  *stubMapper
	ep netip.AddrPort
}

func (m *stubMapper) Map(_ context.Context, network string, port uint16, _ time.Duration) (traversal.Lease, error) {
	if network != "udp" || port == 0 {
		panic("unexpected mapping request")
	}
	m.calls.Add(1)
	ext := port
	if m.externalPort != 0 {
		ext = m.externalPort
	}
	return stubLease{m: m, ep: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), ext)}, nil
}

func (l stubLease) Endpoint() netip.AddrPort    { return l.ep }
func (l stubLease) Renew(context.Context) error { return nil }
func (l stubLease) Close() error                { l.m.closes.Add(1); return nil }

func TestTransportContract(t *testing.T) {
	stun, err := server.ListenSTUN("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	qenttest.Transport(t, func() provider.Transport {
		return qquic.Provider{STUN: []string{stun.Addr().String()}}
	})
}

func TestMappingPublishesExternalPortAndReleases(t *testing.T) {
	mapper := &stubMapper{externalPort: 45678}
	p := qquic.Provider{Mapper: mapper}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := p.StartMapping(ctx)
	hostCand, err := ice.NewCandidateHost(&ice.CandidateHostConfig{
		Network:   "udp",
		Address:   "192.168.1.10",
		Port:      23456,
		Component: ice.ComponentRTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	published := make(chan ice.Candidate, 1)
	m.Observe(ctx, mapper, hostCand, func(c ice.Candidate) {
		published <- c
	})
	select {
	case c := <-published:
		if c.Type() != ice.CandidateTypeServerReflexive || c.Address() != "127.0.0.1" || c.Port() != 45678 {
			t.Fatalf("unexpected mapped candidate: %v", c)
		}
		if c.RelatedAddress() == nil || c.RelatedAddress().Port != 23456 {
			t.Fatalf("unexpected related address: %v", c.RelatedAddress())
		}
	case <-ctx.Done():
		t.Fatal("mapped candidate not published")
	}
	// If another candidate was selected, FinishPair releases the unused lease immediately.
	otherLocal, _ := ice.NewCandidateHost(&ice.CandidateHostConfig{Network: "udp", Address: "192.168.1.10", Port: 9999, Component: ice.ComponentRTP})
	pubRemote, _ := ice.NewCandidateHost(&ice.CandidateHostConfig{Network: "udp", Address: "203.0.113.9", Port: 50000, Component: ice.ComponentRTP})
	m.FinishPair(&ice.CandidatePair{Local: otherLocal, Remote: pubRemote})
	if mapper.closes.Load() != 1 {
		t.Fatalf("expected unused lease to close immediately, got %d", mapper.closes.Load())
	}
	m.Close()
}

func TestMappingSkipsFakeIPReleasesLANAndRetainsExternal(t *testing.T) {
	mapper := &stubMapper{}
	p := qquic.Provider{Mapper: mapper}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := p.StartMapping(ctx)
	fakeIP, err := ice.NewCandidateHost(&ice.CandidateHostConfig{
		Network:   "udp",
		Address:   "198.18.0.1",
		Port:      12345,
		Component: ice.ComponentRTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Observe(ctx, mapper, fakeIP, func(ice.Candidate) {
		t.Error("should not map fake-IP TUN address")
	})
	lanCand, err := ice.NewCandidateHost(&ice.CandidateHostConfig{
		Network:   "udp",
		Address:   "10.0.4.191",
		Port:      34567,
		Component: ice.ComponentRTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	published := make(chan ice.Candidate, 1)
	m.Observe(ctx, mapper, lanCand, func(c ice.Candidate) { published <- c })
	select {
	case <-published:
	case <-ctx.Done():
		t.Fatal("LAN candidate mapping missing")
	}
	// External remote using mapped socket retains lease until Close.
	pubRemote, _ := ice.NewCandidateHost(&ice.CandidateHostConfig{Network: "udp", Address: "203.0.113.9", Port: 50000, Component: ice.ComponentRTP})
	m.FinishPair(&ice.CandidatePair{Local: lanCand, Remote: pubRemote})
	if mapper.closes.Load() != 0 {
		t.Fatal("active mapped port lease closed prematurely")
	}
	m.Close()
	if mapper.calls.Load() != 1 || mapper.closes.Load() != 1 {
		t.Fatalf("expected 1 map / 1 close, got %d / %d", mapper.calls.Load(), mapper.closes.Load())
	}

	// Pure LAN pair recycles the router mapping immediately.
	lanMapper := &stubMapper{}
	m2 := qquic.Provider{Mapper: lanMapper}.StartMapping(ctx)
	pub2 := make(chan ice.Candidate, 1)
	m2.Observe(ctx, lanMapper, lanCand, func(c ice.Candidate) { pub2 <- c })
	<-pub2
	lanRemote, _ := ice.NewCandidateHost(&ice.CandidateHostConfig{Network: "udp", Address: "10.0.4.200", Port: 44444, Component: ice.ComponentRTP})
	m2.FinishPair(&ice.CandidatePair{Local: lanCand, Remote: lanRemote})
	if lanMapper.closes.Load() != 1 {
		t.Fatalf("expected LAN pair to release router mapping immediately, got %d closes", lanMapper.closes.Load())
	}
	m2.Close()
}

func TestOpenLinkTwoLanes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := qquic.Provider{}
	a, err := p.NewAgent()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := p.NewAgent()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_ = a.OnCandidate(func(c ice.Candidate) {
		if c != nil {
			_ = b.AddRemoteCandidate(c)
		}
	})
	_ = b.OnCandidate(func(c ice.Candidate) {
		if c != nil {
			_ = a.AddRemoteCandidate(c)
		}
	})
	if err := a.GatherCandidates(); err != nil {
		t.Fatal(err)
	}
	if err := b.GatherCandidates(); err != nil {
		t.Fatal(err)
	}
	au, ap, _ := a.GetLocalUserCredentials()
	bu, bp, _ := b.GetLocalUserCredentials()
	_, serverKey, _ := ed25519.GenerateKey(nil)
	_, clientKey, _ := ed25519.GenerateKey(nil)
	type res struct {
		link    *packet.Link
		cleanup func()
		err     error
	}
	serverDone := make(chan res, 1)
	go func() {
		conn, err := b.Accept(ctx, au, ap)
		if err != nil {
			serverDone <- res{err: err}
			return
		}
		link, cleanup, err := qquic.OpenLink(ctx, conn, true, serverKey, clientKey)
		serverDone <- res{link: link, cleanup: cleanup, err: err}
	}()
	clientConn, err := a.Dial(ctx, bu, bp)
	if err != nil {
		t.Fatal(err)
	}
	clientLink, clientCleanup, err := qquic.OpenLink(ctx, clientConn, false, serverKey, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { clientLink.Close(); clientCleanup() }()
	srv := <-serverDone
	if srv.err != nil {
		t.Fatal(srv.err)
	}
	defer func() { srv.link.Close(); srv.cleanup() }()
	got := make(chan string, 2)
	go srv.link.Receive(func(lane byte, body []byte) error {
		got <- string(append([]byte{lane + '0', ':'}, body...))
		return nil
	})
	if err := clientLink.Send(ctx, 0, []byte("ctrl")); err != nil {
		t.Fatal(err)
	}
	if err := clientLink.Send(ctx, 1, []byte("bulk")); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for range 2 {
		select {
		case msg := <-got:
			seen[msg] = true
		case <-ctx.Done():
			t.Fatal("missing lane payloads", seen)
		}
	}
	if !seen["0:ctrl"] || !seen["1:bulk"] {
		t.Fatalf("unexpected lane payloads: %v", seen)
	}
}
