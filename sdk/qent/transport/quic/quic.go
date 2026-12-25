//go:build !js

// Package quic establishes direct peer-to-peer QUIC connections over ICE UDP,
// with parallel STUN probing and optional gateway UDP port mapping.
package quic

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/qent/internal/binding"
	"github.com/monkeyWie/qent/internal/qstream"
	"github.com/monkeyWie/qent/packet"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/traversal"
	"github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
	"github.com/pion/transport/v3"
	q "github.com/quic-go/quic-go"
)

const (
	mappingTTL           = 2 * time.Minute
	mappingRenewInterval = 1 * time.Minute
)

// Provider implements direct UDP traversal using ICE + QUIC.
type Provider struct {
	// STUN accepts "host:port" or "stun:host:port" endpoints.
	STUN []string
	// Mapper optionally requests router UDP mappings (PCP / NAT-PMP / UPnP IGD)
	// for a local IPv4 host candidate so peers behind hard NATs can reach it.
	Mapper traversal.Mapper
	// Net optionally instruments UDP sockets (for example STUN source tracking).
	Net transport.Net
}

func (Provider) Features() provider.Features {
	return provider.Features{ID: "quic", Kind: provider.Direct, Protocol: "udp", Binding: true}
}

// NewAgent builds an ICE agent configured for parallel UDP4/UDP6 probing
// with mDNS disabled (avoids .local resolution stalls on native endpoints).
func (p Provider) NewAgent() (*ice.Agent, error) {
	var urls []*stun.URI
	seen := map[string]bool{}
	for _, raw := range p.STUN {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		if !strings.HasPrefix(u, "stun:") {
			u = "stun:" + u
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		parsed, err := stun.ParseURI(u)
		if err == nil {
			urls = append(urls, parsed)
		}
	}
	cfg := ice.AgentConfig{
		Urls:             urls,
		NetworkTypes:     []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeUDP6},
		MulticastDNSMode: ice.MulticastDNSModeDisabled,
	}
	if p.Net != nil {
		cfg.Net = p.Net
	}
	return ice.NewAgent(&cfg)
}

// Mapping holds an active router UDP port mapping tied to one local ICE socket.
type Mapping struct {
	mu        sync.Mutex
	mapCtx    context.Context
	mapCancel context.CancelFunc
	port      uint16
	started   bool
	decided   bool
	keep      bool
	closed    bool
	lease     traversal.Lease
	release   func()
	done      chan struct{}
}

// StartMapping prepares optional router UDP port mapping for one attempt.
func (p Provider) StartMapping(setup context.Context) *Mapping {
	if p.Mapper == nil {
		return nil
	}
	mapCtx, mapCancel := context.WithCancel(context.WithoutCancel(setup))
	return &Mapping{mapCtx: mapCtx, mapCancel: mapCancel, done: make(chan struct{})}
}

// Observe inspects a gathered local candidate and maps the first eligible
// IPv4 host port in the background without delaying ICE gathering.
func (m *Mapping) Observe(setup context.Context, mapper traversal.Mapper, c ice.Candidate, publish func(ice.Candidate)) {
	if m == nil || mapper == nil || c == nil || c.Type() != ice.CandidateTypeHost {
		return
	}
	ip, err := netip.ParseAddr(c.Address())
	if err != nil || !ip.Is4() || c.Port() <= 0 || c.Port() > 65535 {
		return
	}
	// Only map LAN/loopback host sockets; never ask a router to map CGNAT,
	// link-local or split-TUN fake-IP (198.18.0.0/15) addresses.
	if !ip.IsPrivate() && !ip.IsLoopback() {
		return
	}
	m.mu.Lock()
	if m.started || m.closed {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.port = uint16(c.Port())
	port := m.port
	localAddr := c.Address()
	m.mu.Unlock()
	go func() {
		defer close(m.done)
		attempt, cancel := context.WithTimeout(m.mapCtx, 3*time.Second)
		lease, err := mapper.Map(attempt, "udp", port, mappingTTL)
		cancel()
		if err != nil {
			return
		}
		ep := lease.Endpoint()
		if !ep.IsValid() || ep.Port() == 0 {
			_ = lease.Close()
			return
		}
		m.mu.Lock()
		if m.closed || (m.decided && !m.keep) {
			m.mu.Unlock()
			_ = lease.Close()
			return
		}
		if m.decided && m.keep {
			m.release = traversal.Maintain(lease, mappingRenewInterval)
			m.mu.Unlock()
			return
		}
		m.lease = lease
		m.mu.Unlock()
		if setup.Err() == nil && publish != nil {
			cand, err := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
				Network:   "udp",
				Address:   ep.Addr().String(),
				Port:      int(ep.Port()),
				Component: ice.ComponentRTP,
				RelAddr:   localAddr,
				RelPort:   int(port),
			})
			if err == nil && setup.Err() == nil {
				publish(cand)
			}
		}
	}()
}

// FinishPair decides whether to retain and renew the router lease or recycle
// it immediately. Pure LAN pairs and connections not using the mapped local
// socket release the router entry right away so mappings never accumulate.
func (m *Mapping) FinishPair(pair *ice.CandidatePair) {
	if m == nil {
		return
	}
	keep := false
	if pair != nil && pair.Local != nil && pair.Remote != nil {
		localPort := pair.Local.Port()
		if pair.Local.Type() == ice.CandidateTypeServerReflexive && pair.Local.RelatedAddress() != nil {
			localPort = pair.Local.RelatedAddress().Port
		}
		remoteIP, err := netip.ParseAddr(pair.Remote.Address())
		remoteIsLAN := err == nil && (remoteIP.IsPrivate() || remoteIP.IsLoopback() || remoteIP.IsLinkLocalUnicast())
		m.mu.Lock()
		keep = m.started && !remoteIsLAN && localPort != 0 && int(m.port) == localPort
		m.mu.Unlock()
	}
	var toClose traversal.Lease
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.decided = true
	m.keep = keep
	if !m.keep {
		m.mapCancel()
		toClose = m.lease
		m.lease = nil
	} else if m.lease != nil && m.release == nil {
		m.release = traversal.Maintain(m.lease, mappingRenewInterval)
		m.lease = nil
	}
	m.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// Close aborts any pending mapping and releases an active lease.
func (m *Mapping) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	started := m.started
	m.mapCancel()
	m.mu.Unlock()
	if started {
		<-m.done
	}
	m.mu.Lock()
	release := m.release
	m.release = nil
	lease := m.lease
	m.lease = nil
	m.mu.Unlock()
	if release != nil {
		release()
	}
	if lease != nil {
		_ = lease.Close()
	}
}

// ICEPackets adapts a connected *ice.Conn to net.PacketConn for quic-go.
type ICEPackets struct {
	*ice.Conn
	Remote net.Addr
}

func (p ICEPackets) ReadFrom(b []byte) (int, net.Addr, error) {
	n, err := p.Read(b)
	return n, p.Remote, err
}

func (p ICEPackets) WriteTo(b []byte, _ net.Addr) (int, error) { return p.Write(b) }

// OpenLink establishes a mutually pinned TLS 1.3 QUIC connection over an
// established *ice.Conn and opens the two Qent packet lanes (interactive + bulk).
// The returned cleanup closes the QUIC transport when the link ends.
func OpenLink(ctx context.Context, conn *ice.Conn, server bool, serverKey, clientKey ed25519.PrivateKey) (*packet.Link, func(), error) {
	remote := conn.RemoteAddr()
	if remote == nil {
		return nil, nil, errors.New("qent: missing ICE remote address")
	}
	tr := &q.Transport{Conn: ICEPackets{Conn: conn, Remote: remote}}
	// Close the ICE socket before waiting for QUIC's packet reader to exit.
	cleanup := sync.OnceFunc(func() { _ = conn.Close(); _ = tr.Close() })
	clientCert, err := packet.ServerTLS(clientKey)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	var qconn *q.Conn
	if server {
		cfg, err := packet.ServerTLS(serverKey)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		cfg.ClientAuth = tls.RequireAnyClientCert
		cfg.VerifyConnection = packet.ClientTLS(packet.Pin(clientKey)).VerifyConnection
		listener, err := tr.Listen(cfg, packet.QUICConfig())
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		defer listener.Close()
		qconn, err = listener.Accept(ctx)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
	} else {
		cfg := packet.ClientTLS(packet.Pin(serverKey))
		cfg.Certificates = clientCert.Certificates
		qconn, err = tr.Dial(ctx, remote, cfg, packet.QUICConfig())
		if err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	link, err := packet.QUICLink(ctx, qconn, server)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		cleanup()
		return nil, nil, err
	}
	return link, cleanup, nil
}

type signalMessage struct {
	User      string   `json:"user,omitempty"`
	Password  string   `json:"password,omitempty"`
	Pin       [32]byte `json:"pin,omitempty"`
	Candidate string   `json:"candidate,omitempty"`
}

// Connect implements provider.Transport for standalone Qent nodes.
func (p Provider) Connect(ctx context.Context, a provider.Attempt) (net.Conn, error) {
	setup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ident, err := qstream.NewIdentity()
	if err != nil {
		return nil, err
	}
	agent, err := p.NewAgent()
	if err != nil {
		return nil, err
	}
	closeAgent := sync.OnceFunc(func() { _ = agent.Close() })
	mapping := p.StartMapping(setup)
	established := false
	defer func() {
		if !established {
			cancel()
			closeAgent()
			mapping.Close()
		}
	}()
	stopSetup := context.AfterFunc(setup, func() {
		if !established {
			closeAgent()
		}
	})
	defer stopSetup()

	var writeMu sync.Mutex
	enc := json.NewEncoder(a.Signal)
	send := func(msg signalMessage) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if setup.Err() != nil {
			return setup.Err()
		}
		return enc.Encode(msg)
	}
	user, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		return nil, err
	}
	if err := send(signalMessage{User: user, Password: pwd, Pin: ident.Pin}); err != nil {
		return nil, err
	}
	if err := agent.OnCandidate(func(c ice.Candidate) {
		if c == nil || setup.Err() != nil {
			return
		}
		_ = send(signalMessage{Candidate: c.Marshal()})
		mapping.Observe(setup, p.Mapper, c, func(mapped ice.Candidate) {
			_ = send(signalMessage{Candidate: mapped.Marshal()})
		})
	}); err != nil {
		return nil, err
	}
	if err := agent.GatherCandidates(); err != nil {
		return nil, err
	}

	peerInit := make(chan signalMessage, 1)
	readErr := make(chan error, 1)
	go func() {
		dec := json.NewDecoder(io.LimitReader(a.Signal, 64<<10))
		gotInit := false
		for i := 0; i < 64; i++ {
			var msg signalMessage
			if err := dec.Decode(&msg); err != nil {
				if !gotInit {
					select {
					case readErr <- err:
					default:
					}
				}
				return
			}
			if !gotInit && msg.User != "" && msg.Password != "" {
				gotInit = true
				select {
				case peerInit <- msg:
				default:
				}
			}
			if msg.Candidate != "" && len(msg.Candidate) <= 2048 {
				if cand, err := ice.UnmarshalCandidate(msg.Candidate); err == nil {
					_ = agent.AddRemoteCandidate(cand)
				}
			}
		}
	}()

	var remote signalMessage
	select {
	case remote = <-peerInit:
	case err = <-readErr:
		return nil, err
	case <-setup.Done():
		return nil, setup.Err()
	}

	var iceConn *ice.Conn
	if a.Initiator {
		iceConn, err = agent.Dial(setup, remote.User, remote.Password)
	} else {
		iceConn, err = agent.Accept(setup, remote.User, remote.Password)
	}
	if err != nil {
		return nil, err
	}
	remoteAddr := iceConn.RemoteAddr()
	if remoteAddr == nil {
		return nil, errors.New("qent: missing ICE remote address")
	}
	var selectedPair *ice.CandidatePair
	if pair, pairErr := agent.GetSelectedCandidatePair(); pairErr == nil {
		selectedPair = pair
	}

	tr := &q.Transport{Conn: ICEPackets{Conn: iceConn, Remote: remoteAddr}}
	cfg := ident.TLS("qent-quic", remote.Pin)
	var qconn *q.Conn
	if a.Initiator {
		qconn, err = tr.Dial(setup, remoteAddr, cfg, qstream.Config())
	} else {
		var l *q.Listener
		l, err = tr.Listen(cfg, qstream.Config())
		if err == nil {
			defer l.Close()
			qconn, err = l.Accept(setup)
		}
	}
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	cleanup := sync.OnceFunc(func() {
		_ = iceConn.Close()
		closeAgent()
		_ = tr.Close()
		mapping.Close()
	})
	st, err := qstream.Open(setup, qconn, a.Initiator, cleanup)
	if err != nil {
		cleanup()
		return nil, err
	}
	established = true
	stopSetup()
	mapping.FinishPair(selectedPair)
	return binding.Bind(st, a.Peer, a.Token), nil
}
