package remote

import (
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
	"github.com/pion/transport/v3"
	"github.com/pion/transport/v3/stdnet"
	"github.com/pion/webrtc/v4"
)

// Pion omits the STUN URL from its candidate stats. Remember the first binding
// exchange on each gathering socket. Only a selected srflx candidate with the
// same mapped address and base port may claim that service.
type iceMappingNet struct {
	transport.Net
	mu       sync.Mutex
	resolved map[*net.UDPAddr]string
	bindings map[mappingSocket]string
}
type mappingSocket struct {
	mapped string
	port   int
}

func newICEMappingNet() *iceMappingNet {
	n, err := stdnet.NewNet()
	if err != nil {
		return nil
	}
	return &iceMappingNet{Net: n, resolved: make(map[*net.UDPAddr]string), bindings: make(map[mappingSocket]string)}
}

func (n *iceMappingNet) ResolveUDPAddr(network, address string) (*net.UDPAddr, error) {
	addr, err := n.Net.ResolveUDPAddr(network, address)
	if err == nil {
		n.mu.Lock()
		if len(n.resolved) < 128 {
			n.resolved[addr] = connectivity.NodeAddress(address)
		}
		n.mu.Unlock()
	}
	return addr, err
}
func (n *iceMappingNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := n.Net.ListenUDP(network, addr)
	if err != nil {
		return nil, err
	}
	if addr != nil && !addr.IP.IsUnspecified() && len(addr.IP) != 0 {
		return conn, nil
	}
	return &bindingSocket{UDPConn: conn, network: n}, nil
}

type bindingSocket struct {
	transport.UDPConn
	network             *iceMappingNet
	writeOnce, readOnce sync.Once
	request             atomic.Pointer[bindingRequest]
}

type bindingRequest struct {
	server, address string
	transaction     [12]byte
}

func (c *bindingSocket) WriteTo(data []byte, dest net.Addr) (int, error) {
	c.writeOnce.Do(func() {
		server, ok := dest.(*net.UDPAddr)
		if !ok || len(data) != 20 || !stun.IsMessage(data) || data[0] != 0 || data[1] != 1 {
			return
		}
		n := c.network
		n.mu.Lock()
		address := n.resolved[server]
		delete(n.resolved, server)
		n.mu.Unlock()
		if address != "" {
			c.request.Store(&bindingRequest{server: server.String(), address: address, transaction: [12]byte(data[8:20])})
		}
	})
	return c.UDPConn.WriteTo(data, dest)
}

func (c *bindingSocket) ReadFrom(buf []byte) (int, net.Addr, error) {
	n, from, err := c.UDPConn.ReadFrom(buf)
	if err == nil {
		c.readOnce.Do(func() {
			request := c.request.Load()
			if request == nil || from.String() != request.server {
				return
			}
			msg := stun.Message{Raw: buf[:n]}
			var addr stun.XORMappedAddress
			if msg.Decode() != nil || msg.Type != stun.BindingSuccess || msg.TransactionID != request.transaction || addr.GetFrom(&msg) != nil {
				return
			}
			key := mappingSocket{net.JoinHostPort(addr.IP.String(), strconv.Itoa(addr.Port)), c.LocalAddr().(*net.UDPAddr).Port}
			c.network.mu.Lock()
			if len(c.network.bindings) < 128 {
				c.network.bindings[key] = request.address
			}
			c.network.mu.Unlock()
		})
	}
	return n, from, err
}

func (n *iceMappingNet) source(ip string, port, basePort int) string {
	if n == nil || basePort == 0 {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.bindings[mappingSocket{net.JoinHostPort(ip, strconv.Itoa(port)), basePort}]
}

func quicMapping(n *iceMappingNet, candidate ice.Candidate) string {
	if candidate.Type() != ice.CandidateTypeServerReflexive || candidate.RelatedAddress() == nil {
		return ""
	}
	return n.source(candidate.Address(), candidate.Port(), candidate.RelatedAddress().Port)
}

func (w *wire) observeICE(side, protocol, kind, ip string, port int, source string) {
	w.addresses.Observe(connectivity.CandidateAddress{Side: side, Protocol: strings.ToUpper(protocol), Kind: kind, Address: net.JoinHostPort(ip, strconv.Itoa(port)), Server: source}, w.opts.Progress)
}

func (w *wire) mapping(path string) connectivity.Mapping {
	if ind := w.independent; ind != nil && ind.via == "direct" && ind.name == path && ind.link != nil {
		return connectivity.Mapping{LocalAddress: ind.link.LocalAddress, PeerAddress: ind.link.PeerAddress}
	}
	switch path {
	case "P2P · QUIC":
		w.native.mu.Lock()
		a, n := w.native.agent, w.native.mappingNet
		w.native.mu.Unlock()
		if a != nil {
			if pair, err := a.GetSelectedCandidatePair(); err == nil && pair != nil {
				return connectivity.Mapping{LocalAddress: net.JoinHostPort(pair.Local.Address(), strconv.Itoa(pair.Local.Port())), PeerAddress: net.JoinHostPort(pair.Remote.Address(), strconv.Itoa(pair.Remote.Port())), Local: quicMapping(n, pair.Local), Remote: remoteICECandidateSource(&w.native.remoteMappings, pair.Remote), HostPair: pair.Local.Type() == ice.CandidateTypeHost && pair.Remote.Type() == ice.CandidateTypeHost}
			}
		}
	case "P2P · WebRTC":
		w.mu.Lock()
		pc, n := w.pc, w.mappingNet
		w.mu.Unlock()
		if pc != nil && pc.SCTP() != nil && pc.SCTP().Transport() != nil {
			if pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair(); err == nil && pair != nil {
				local, peer := pair.Local, pair.Remote
				m := connectivity.Mapping{LocalAddress: net.JoinHostPort(local.Address, strconv.Itoa(int(local.Port))), PeerAddress: net.JoinHostPort(peer.Address, strconv.Itoa(int(peer.Port))), HostPair: local.Typ == webrtc.ICECandidateTypeHost && peer.Typ == webrtc.ICECandidateTypeHost}
				if local.Typ == webrtc.ICECandidateTypeSrflx {
					m.Local = n.source(local.Address, int(local.Port), int(local.RelatedPort))
				}
				if peer.Typ == webrtc.ICECandidateTypeSrflx {
					m.Remote = w.remoteMappings.Lookup(peer.Address, int(peer.Port))
				}
				return m
			}
		}
	case "P2P · TCP":
		w.tcpMu.Lock()
		defer w.tcpMu.Unlock()
		if p := w.tcp; p != nil {
			local, remote := w.tcpLocalCandidate, p.candidate
			from, to := local.Address, remote.Address
			if p.conn != nil {
				if from == "" {
					from = p.conn.LocalAddr().String()
				}
				if to == "" {
					to = p.conn.RemoteAddr().String()
				}
			}
			return connectivity.Mapping{LocalAddress: from, PeerAddress: to, Local: local.MappingServer, Remote: remote.MappingServer, HostPair: (remote.Kind == "host" || local.Kind == "host") && remote.Kind != "srflx" && local.Kind != "srflx"}
		}
	}
	return connectivity.Mapping{}
}

func remoteICECandidateSource(m *connectivity.CandidateMappings, c ice.Candidate) string {
	if c.Type() != ice.CandidateTypeServerReflexive {
		return ""
	}
	return m.Lookup(c.Address(), c.Port())
}

func (w *wire) reportMapping(server string) {
	if server != "" {
		w.progress("stun:stun:"+server, "udp", "STUN 节点已返回公网映射", server, "success")
	}
}
