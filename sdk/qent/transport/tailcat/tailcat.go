// Package tailcat provides a hybrid WireGuard tunnel. Its outer path may
// switch between peer-to-peer UDP and the operator's DERP at any time.
package tailcat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/monkeyWie/qent/internal/binding"
	"github.com/monkeyWie/qent/internal/qstream"
	"github.com/monkeyWie/qent/packet"
	"github.com/monkeyWie/qent/provider"
	q "github.com/quic-go/quic-go"
	tc "github.com/tailscale/tailcat"
	_ "tailscale.com/feature/condregister/portmapper"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

type Provider struct {
	// Host and Port override the rendezvous operator's DERP endpoint.
	Host           string
	Port, STUNPort int
	// QUIC requests a QUIC stream inside WireGuard. Both peers must opt in.
	QUIC bool
	// CertificateSHA256 pins a private DERP's leaf certificate (lowercase hex).
	CertificateSHA256 string
	STUN              []string
}

func (Provider) Features() provider.Features {
	return provider.Features{ID: "tailcat", Kind: provider.Hybrid, Protocol: "udp", Binding: true}
}
func (p Provider) Available(derp string) bool { return p.region(derp) != nil }
func (p Provider) region(endpoint string) *tailcfg.DERPRegion {
	if p.Host == "" && p.Port == 0 {
		host, port, e := net.SplitHostPort(endpoint)
		if e != nil {
			return nil
		}
		p.Host = host
		p.Port, _ = strconv.Atoi(port)
	}
	if p.Host == "" || p.Port < 1 || p.Port > 65535 || p.STUNPort < -1 || p.STUNPort > 65535 {
		return nil
	}
	n := &tailcfg.DERPNode{Name: "qent1", RegionID: 1, HostName: p.Host, DERPPort: p.Port, STUNPort: p.STUNPort}
	if ip := net.ParseIP(p.Host); ip != nil {
		if ip.To4() != nil {
			n.IPv4 = p.Host
			n.IPv6 = "none"
		} else {
			n.IPv6 = p.Host
			n.IPv4 = "none"
		}
	}
	if p.CertificateSHA256 != "" {
		n.CertName = "sha256-raw:" + p.CertificateSHA256
	}
	reg := &tailcfg.DERPRegion{RegionID: 1, RegionCode: "qent", Nodes: []*tailcfg.DERPNode{n}}
	for _, address := range p.STUN {
		host, port, err := net.SplitHostPort(address)
		num, e := strconv.Atoi(port)
		if err != nil || e != nil || host == "" || num < 1 || num > 65535 || len(reg.Nodes) >= 9 {
			continue
		}
		reg.Nodes = append(reg.Nodes, &tailcfg.DERPNode{Name: "stun" + strconv.Itoa(len(reg.Nodes)), RegionID: 1, HostName: host, STUNPort: num, STUNOnly: true})
	}
	return reg
}

type link struct {
	net.Conn
	once sync.Once
	stop func() error
}

func (c *link) Close() error { c.once.Do(func() { c.Conn.Close(); c.stop() }); return nil }

type hello struct {
	Client key.NodePublic
	Server tc.Addr
	QUIC   bool
	Pin    [32]byte
}

func (p Provider) Connect(ctx context.Context, a provider.Attempt) (net.Conn, error) {
	return p.connect(ctx, a, nil)
}

// Probe reports the current outer UDP peer. An empty address means DERP.
type Probe func(context.Context) (string, error)

// ServePackets runs two independent QUIC lanes inside the authenticated
// WireGuard tunnel. ctx bounds setup. The callback owns the established link.
func (p Provider) ServePackets(ctx context.Context, a provider.Attempt, use func(*packet.Link, Probe)) error {
	p.QUIC = true
	_, err := p.connect(ctx, a, use)
	return err
}
func (p Provider) connect(ctx context.Context, a provider.Attempt, use func(*packet.Link, Probe)) (net.Conn, error) {
	var probe Probe
	reg := p.region(a.DERP)
	if reg == nil {
		return nil, errors.New("qent: missing operator DERP endpoint")
	}
	var ident qstream.Identity
	var err error
	if p.QUIC {
		ident, err = qstream.NewIdentity()
		if err != nil {
			return nil, err
		}
	}
	var other hello
	read := func() error {
		if e := json.NewDecoder(io.LimitReader(a.Signal, 32768)).Decode(&other); e != nil {
			return e
		}
		if other.QUIC != p.QUIC {
			return errors.New("qent: mismatched tunnel profiles")
		}
		return nil
	}
	finish := func(c net.Conn, e error, stop func() error) (net.Conn, error) {
		if e == nil && p.QUIC {
			if use != nil {
				defer stop()
				return tunnel(ctx, c.(tc.ConnPacketConn), a.Initiator, ident, other.Pin, func(l *packet.Link) { use(l, probe) })
			}
			c, e = tunnel(ctx, c.(tc.ConnPacketConn), a.Initiator, ident, other.Pin, nil)
		}
		if e != nil {
			stop()
			return nil, e
		}
		return binding.Bind(&link{Conn: c, stop: stop}, a.Peer, a.Token), nil
	}
	if a.Initiator {
		priv := key.NewNode()
		if e := json.NewEncoder(a.Signal).Encode(hello{Client: priv.Public(), QUIC: p.QUIC, Pin: ident.Pin}); e != nil {
			return nil, e
		}
		if e := read(); e != nil {
			return nil, e
		}
		info, e := tc.ParseAddr(other.Server)
		if e != nil {
			return nil, e
		}
		// Never dial a DERP supplied by the other peer.
		info.Region = []*tailcfg.DERPRegion{reg}
		info.RegionID = 0
		client := &tc.Client{Key: priv, Server: info.Addr(), Logf: logger.Discard}
		probe = func(ctx context.Context) (string, error) {
			result, err := client.DiscoPing(ctx)
			if err != nil || result == nil {
				return "", err
			}
			return result.Endpoint, nil
		}
		var c net.Conn
		if p.QUIC {
			c, e = client.DialUDPPort(ctx, 443)
		} else {
			c, e = client.DialTCPPort(ctx, 443)
		}
		return finish(c, e, client.Close)
	}
	if e := read(); e != nil {
		return nil, e
	}
	if other.Client.IsZero() {
		return nil, errors.New("qent: missing tunnel identity")
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan net.Conn)
	publish := func(c net.Conn) {
		select {
		case ch <- c:
		case <-life.Done():
			c.Close()
		}
	}
	s := &tc.Server{Key: key.NewNode(), Region: reg, Logf: logger.Discard, AllowClient: func(k key.NodePublic) bool { return k == other.Client }}
	if p.QUIC {
		s.OnUDP = func(port uint16) func(tc.ConnPacketConn) {
			if port != 443 {
				return nil
			}
			return func(c tc.ConnPacketConn) { publish(c) }
		}
	} else {
		s.OnTCP = func(port uint16) func(net.Conn) {
			if port != 443 {
				return nil
			}
			return publish
		}
	}
	if e := s.StartContext(ctx); e != nil {
		return nil, e
	}
	if e := json.NewEncoder(a.Signal).Encode(hello{Server: s.TailcatAddr(), QUIC: p.QUIC, Pin: ident.Pin}); e != nil {
		s.Close()
		return nil, e
	}
	select {
	case c := <-ch:
		return finish(c, nil, s.Close)
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
}

// The netstack endpoint is connected, even though QUIC expects PacketConn.
type packets struct{ tc.ConnPacketConn }

func (p packets) WriteTo(b []byte, _ net.Addr) (int, error) { return p.Write(b) }
func (p packets) ReadFrom(b []byte) (int, net.Addr, error) {
	n, e := p.Read(b)
	return n, p.RemoteAddr(), e
}
func tunnel(ctx context.Context, c tc.ConnPacketConn, client bool, ident qstream.Identity, pin [32]byte, use func(*packet.Link)) (net.Conn, error) {
	tr := &q.Transport{Conn: packets{c}}
	cleanup := sync.OnceFunc(func() { c.Close(); tr.Close() })
	cfg := ident.TLS("qent-tunnel", pin)
	config := qstream.Config()
	if use != nil {
		config = packet.QUICConfig()
		config.HandshakeIdleTimeout = 10 * time.Second
		config.InitialPacketSize = 1200 // WireGuard carries packets inside a smaller MTU.
	}
	var conn *q.Conn
	var err error
	if client {
		conn, err = tr.Dial(ctx, c.RemoteAddr(), cfg, config)
	} else {
		var l *q.Listener
		l, err = tr.Listen(cfg, config)
		if err == nil {
			conn, err = l.Accept(ctx)
		}
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	if use != nil {
		defer cleanup()
		link, err := packet.QUICLink(ctx, conn, !client)
		if err != nil {
			return nil, err
		}
		defer link.Close()
		use(link)
		return nil, nil
	}
	st, err := qstream.Open(ctx, conn, client, cleanup)
	if err != nil {
		cleanup()
		return nil, err
	}
	return st, nil
}
