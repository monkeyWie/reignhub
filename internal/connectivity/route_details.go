package connectivity

import (
	"net/url"
	"strings"
	"sync"
)

// NodeAddress keeps only the host and optional port on a diagnostics surface.
func NodeAddress(raw string) string {
	raw = strings.TrimPrefix(raw, "stun:")
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return u.Host
}

type ProbeNodes struct {
	mu     sync.Mutex
	states map[string]string
}

func (p *ProbeNodes) Observe(event Progress) {
	var protocol, addr string
	switch {
	case strings.HasPrefix(event.ID, "stun:"):
		protocol, addr = "UDP", strings.TrimPrefix(event.ID, "stun:")
	case strings.HasPrefix(event.ID, "tcp-stun:tcp4"):
		protocol, addr = "TCP4", strings.TrimPrefix(event.ID, "tcp-stun:tcp4")
	case strings.HasPrefix(event.ID, "tcp-stun:tcp6"):
		protocol, addr = "TCP6", strings.TrimPrefix(event.ID, "tcp-stun:tcp6")
	default:
		return
	}
	addr = NodeAddress(addr)
	if addr == "" {
		return
	}
	key := protocol + " · " + addr
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.states == nil {
		p.states = map[string]string{}
	}
	if p.states[key] == "" && len(p.states) >= 128 {
		return
	}
	// ICE can gather over multiple peers. Keep a confirmed response for this race.
	if p.states[key] == "success" {
		return
	}
	p.states[key] = event.State
}
func (p *ProbeNodes) Snapshot() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]any, len(p.states))
	for key, state := range p.states {
		out[key] = state
	}
	return out
}

type routeCandidate struct {
	path, via, endpoint string
	pending, retired    bool
}

func (p *ProbeNodes) Reset() { p.mu.Lock(); p.states = nil; p.mu.Unlock() }
