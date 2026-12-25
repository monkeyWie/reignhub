package qent

import (
	"sync/atomic"
	"time"

	"github.com/monkeyWie/qent/provider"
)

type counters struct {
	rx, tx  atomic.Uint64
	started time.Time
}

func (c *Conn) Read(b []byte) (int, error) {
	size, err := c.Conn.Read(b)
	c.p.traffic.rx.Add(uint64(size))
	return size, err
}
func (c *Conn) Write(b []byte) (int, error) {
	size, err := c.Conn.Write(b)
	c.p.traffic.tx.Add(uint64(size))
	return size, err
}
func (p *path) stats() provider.Route {
	info := p.route
	info.Sent = p.traffic.tx.Load()
	info.Received = p.traffic.rx.Load()
	info.Age = time.Since(p.traffic.started)
	return info
}

// Refresh retires a selected route for new streams. It neither dials an idle
// device nor replays active streams. Call it after a network change.
func (n *Node) Refresh(peer string) {
	n.mu.Lock()
	s := n.pools[peer]
	if s == nil {
		n.mu.Unlock()
		return
	}
	p, _ := s.get()
	if p == nil {
		n.mu.Unlock()
		return
	}
	delete(n.pools, peer)
	s.cancel()
	n.mu.Unlock()
	go p.drain()
}
