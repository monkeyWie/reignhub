package connectivity

import (
	"net"
	"strconv"
	"sync"
)

// Mapping describes the selected candidate pair. A host/host pair needs no
// server-reflexive address. A missing server on other pairs is inconclusive.
type Mapping struct {
	Local, Remote             string
	LocalAddress, PeerAddress string
	HostPair                  bool
}

func (m Mapping) Describe(row map[string]any) {
	if addr := CandidateEndpoint(m.LocalAddress); addr != "" {
		row["localAddress"] = addr
	}
	if addr := CandidateEndpoint(m.PeerAddress); addr != "" {
		row["peerAddress"] = addr
	}
	if m.Local != "" {
		row["localSTUN"] = m.Local
	}
	if m.Remote != "" {
		row["peerSTUN"] = m.Remote
	}
	if m.HostPair {
		row["hostPair"] = true
	}
}

// CandidateMappings associates a peer's reported mapping service only with
// the address it advertised on this ICE transport.
type CandidateMappings struct {
	mu      sync.Mutex
	servers map[string]string
}

func (m *CandidateMappings) Remember(ip string, port int, server string) {
	server = NodeAddress(server)
	if server == "" || len(server) > 260 || port <= 0 || port > 65535 || net.ParseIP(ip) == nil {
		return
	}
	key := net.JoinHostPort(ip, strconv.Itoa(port))
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers == nil {
		m.servers = make(map[string]string)
	}
	if prev, ok := m.servers[key]; ok && prev != server {
		m.servers[key] = "" // Multiple sources for an indistinguishable address.
	} else if len(m.servers) < 128 {
		m.servers[key] = server
	}
}
func (m *CandidateMappings) Lookup(ip string, port int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.servers[net.JoinHostPort(ip, strconv.Itoa(port))]
}
