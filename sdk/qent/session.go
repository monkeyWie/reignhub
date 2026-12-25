package qent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	r "github.com/monkeyWie/qent/internal/rendezvous"
	"github.com/monkeyWie/qent/provider"
)

type path struct {
	borrows    atomic.Int32
	traffic    counters
	n          *Node
	mux        *yamux.Session
	peer       string
	gen        uint64
	bootstrap  bool
	signalOnly bool
	plan       negotiation
	route      provider.Route
}
type Conn struct {
	net.Conn
	p *path
}

func (c *Conn) Peer() string          { return c.p.peer }
func (c *Conn) Route() provider.Route { return c.p.stats() }
func (c *Conn) live() bool            { return c.p.live() }
func (p *path) live() bool {
	p.n.mu.Lock()
	defer p.n.mu.Unlock()
	return p.n.ctx.Err() == nil && !p.mux.IsClosed() && p.n.state.Peers[p.peer] && p.gen == p.n.generation[p.peer]
}
func (n *Node) attach(parent context.Context, c net.Conn, peer, token string, client bool, kind provider.Kind, id string) (*path, error) {
	return n.establish(parent, c, peer, token, client, kind, id, protection{})
}
func (n *Node) establish(parent context.Context, c net.Conn, peer, token string, client bool, kind provider.Kind, id string, policy protection) (*path, error) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()

	tc, peer, mode, e := n.protect(ctx, c, peer, token, client, policy)
	if e != nil {
		return nil, e
	}
	plan := negotiation{web: mode == provider.WebCrypto}
	if raw, ok := c.(*r.ServiceConn); ok {
		plan.derp = raw.DERP
	}
	signalOnly := false
	if token == "bootstrap" {
		e := n.negotiate(ctx, tc, client, peer, &plan)
		if e != nil {
			c.Close()
			return nil, e
		}
		signalOnly = !plan.allowRelay
	}
	config := yamux.DefaultConfig()
	config.LogOutput = io.Discard
	config.StreamOpenTimeout = 6 * time.Second
	config.ConnectionWriteTimeout = 5 * time.Second
	config.StreamCloseTimeout = 15 * time.Second
	start := yamux.Server
	if client {
		start = yamux.Client
	}
	mux, e := start(tc, config)
	if e != nil {
		c.Close()
		return nil, e
	}
	var latency time.Duration
	if client {
		stop := context.AfterFunc(ctx, func() { mux.Close() })
		latency, e = mux.Ping()
		if !stop() || e != nil {
			mux.Close()
			if e == nil {
				e = ctx.Err()
			}
			return nil, e
		}
	}
	n.mu.Lock()
	p := &path{plan: plan, traffic: counters{started: time.Now()}, n: n, mux: mux, peer: peer, gen: n.generation[peer], bootstrap: token == "bootstrap", signalOnly: signalOnly, route: provider.Route{Protection: mode, Peer: peer, Provider: id, Kind: kind, Latency: latency}}
	if len(n.paths) >= 256 || !n.state.Peers[peer] || n.ctx.Err() != nil {
		n.mu.Unlock()
		mux.Close()
		return nil, ErrUnauthorized
	}
	n.paths[p] = true
	n.mu.Unlock()
	go func() {
		defer func() { n.mu.Lock(); delete(n.paths, p); n.mu.Unlock() }()
		for {
			ch, err := mux.Accept()
			if err != nil {
				return
			}
			if client || !n.launch(func() { p.receive(ch) }) {
				ch.Close()
			}
		}
	}()
	return p, nil
}
func (p *path) receive(ch net.Conn) {
	n := p.n
	ctx, cancel := context.WithTimeout(n.ctx, n.cfg.Window)
	defer cancel()
	ch.SetDeadline(time.Now().Add(6 * time.Second))
	f, e := r.Read(ch)
	if e != nil || !p.live() {
		ch.Close()
		return
	}
	if f.Op == "upgrade" && p.bootstrap && r.Valid(f.Token) {
		defer ch.Close()
		pr := n.transports[f.ID]
		if _, allowed := p.plan.paths[f.ID]; pr == nil || !allowed {
			return
		}
		if r.Send(ch, r.Frame{Op: "ok"}) != nil {
			return
		}
		ch.SetDeadline(time.Time{})
		p.upgrade(ctx, pr, ch, f.Token, false)
		return
	}
	if p.signalOnly || f.Op != "open" || !name.MatchString(f.ID) || !n.permitted(p.route) {
		ch.Close()
		return
	}
	if n.cfg.Authorize != nil && n.cfg.Authorize(ctx, p.peer, f.ID) != nil {
		ch.Close()
		return
	}
	n.mu.Lock()
	l := n.services[f.ID]
	n.mu.Unlock()
	if l == nil || !p.live() || r.Send(ch, r.Frame{Op: "ok"}) != nil {
		ch.Close()
		return
	}
	ch.SetDeadline(time.Time{})
	n.mu.Lock()
	if n.services[f.ID] == l && n.state.Peers[p.peer] && p.gen == n.generation[p.peer] {
		select {
		case l.queue <- &Conn{ch, p}:
			n.mu.Unlock()
			return
		default:
		}
	}
	n.mu.Unlock()
	ch.Close()
}
func (n *Node) permitted(s provider.Route) bool {
	switch n.cfg.Mode {
	case DirectOnly, LANOnly:
		return s.Kind == provider.Direct
	case RelayOnly:
		return s.Kind == provider.Relayed
	}
	return true
}
func (p *path) open(ctx context.Context, f r.Frame) (net.Conn, error) {
	if !p.live() {
		return nil, ErrUnauthorized
	}
	type result struct {
		c   net.Conn
		err error
	}
	done := make(chan result)
	go func() {
		ch, e := p.mux.Open()
		if e == nil {
			stop := context.AfterFunc(ctx, func() { ch.Close() })
			defer stop()
		}
		if e == nil {
			ch.SetDeadline(time.Now().Add(6 * time.Second))
			e = r.Send(ch, f)
			if e == nil {
				var reply r.Frame
				reply, e = r.Read(ch)
				if e == nil && reply.Op != "ok" {
					e = ErrUnauthorized
				}
			}
			if e == nil {
				ch.SetDeadline(time.Time{})
			} else {
				ch.Close()
			}
		}
		select {
		case done <- result{ch, e}:
		case <-ctx.Done():
			if ch != nil {
				ch.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-done:
		return out.c, out.err
	}
}
func (p *path) upgrade(ctx context.Context, pr provider.Transport, ch net.Conn, token string, client bool) (*path, error) {
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	c, e := pr.Connect(ctx, provider.Attempt{Signal: ch, DERP: p.plan.derp, Peer: p.peer, Initiator: client, Token: token})
	if e != nil {
		return nil, e
	}
	if !p.live() || ctx.Err() != nil {
		c.Close()
		return nil, ErrUnauthorized
	}
	f := pr.Features()
	return p.n.establish(ctx, c, p.peer, token, client, f.Kind, f.ID, protection{web: p.plan.web, reuse: p.plan.paths[f.ID]})
}

type pool struct {
	ctx     context.Context
	cancel  context.CancelFunc
	waiters int
	mu      sync.Mutex
	active  *path
	ready   chan struct{}
	err     error
}

func (s *pool) get() (*path, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.active, s.err }
func (n *Node) Dial(ctx context.Context, peer, service string) (net.Conn, error) {
	if !name.MatchString(service) || !n.paired(peer) {
		return nil, ErrUnauthorized
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	if n.ctx.Err() != nil {
		n.mu.Unlock()
		return nil, net.ErrClosed
	}
	s := n.pools[peer]
	if s != nil {
		p, e := s.get()
		if e != nil || p != nil && (p.mux.IsClosed() || p.gen != n.generation[peer]) {
			s = nil
		}
	}
	if s == nil {
		life, end := context.WithTimeout(n.ctx, n.cfg.Window)
		s = &pool{ready: make(chan struct{}), ctx: life, cancel: end}
		n.pools[peer] = s
		go n.race(peer, s)
	}
	s.waiters++
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		s.waiters--
		if p, _ := s.get(); s.waiters == 0 && p == nil {
			if n.pools[peer] == s {
				delete(n.pools, peer)
			}
			s.cancel()
		}
		n.mu.Unlock()
	}()
	select {
	case <-s.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-n.ctx.Done():
		return nil, net.ErrClosed
	}
	s.mu.Lock()
	p, e := s.active, s.err
	if p != nil {
		p.borrows.Add(1)
	}
	s.mu.Unlock()
	if e != nil {
		return nil, e
	}
	defer p.borrows.Add(-1)
	ch, e := p.open(ctx, r.Frame{Op: "open", ID: service})
	if e != nil {
		return nil, e
	}
	return &Conn{ch, p}, nil
}
func (n *Node) Stats(peer string) (provider.Route, bool) {
	n.mu.Lock()
	s := n.pools[peer]
	n.mu.Unlock()
	if s == nil {
		return provider.Route{}, false
	}
	p, _ := s.get()
	if p == nil || !p.live() {
		return provider.Route{}, false
	}
	route := p.stats()
	route.Active = true
	return route, true
}
func (n *Node) race(peer string, s *pool) {
	ctx := s.ctx
	defer s.cancel()
	var wg sync.WaitGroup
	results := make(chan *path, 32)
	var errs []error
	var mu sync.Mutex
	launch := func(fn func() (*path, error)) {
		wg.Go(func() {
			p, e := fn()
			if e != nil {
				mu.Lock()
				errs = append(errs, e)
				mu.Unlock()
				return
			}
			results <- p
		})
	}
	if n.allowLocal() {
		launch(func() (*path, error) { return n.tryHints(ctx, peer) })
	}
	// A later rendezvous may advertise capabilities the first one lacks.
	var started sync.Map
	for _, ep := range n.cfg.Endpoints {
		if n.cfg.Mode == TCPOnly && !ep.TCPOnly {
			continue
		}
		launch(func() (*path, error) {
			raw, e := r.Open(ctx, ep.Dial, ep.Address, n.key, r.Frame{Op: "dial", Host: peer})
			if e != nil {
				return nil, e
			}
			p, e := n.attach(ctx, raw, peer, "bootstrap", true, provider.Relayed, ep.Name)
			if e != nil {
				return nil, e
			}
			for id := range p.plan.paths {
				if _, loaded := started.LoadOrStore(id, true); loaded {
					continue
				}
				pr := n.transports[id]
				launch(func() (*path, error) {
					token := r.Random()
					ch, e := p.open(ctx, r.Frame{Op: "upgrade", Token: token, ID: pr.Features().ID})
					if e != nil {
						return nil, e
					}
					defer ch.Close()
					return p.upgrade(ctx, pr, ch, token, true)
				})
			}
			return p, nil
		})
	}
	go func() { wg.Wait(); close(results) }()
	var all []*path
	for p := range results {
		all = append(all, p)
		if p.signalOnly || !n.permitted(p.route) || !p.live() {
			continue
		}
		prev, _ := s.get()
		choose := prev == nil || !prev.live()
		if !choose {
			if n.cfg.Selector != nil {
				choose = n.cfg.Selector([]provider.Route{prev.stats(), p.stats()}) == 1
			} else {
				choose = p.route.Kind == provider.Direct && prev.route.Kind != provider.Direct || (p.route.Kind == prev.route.Kind || prev.route.Kind == provider.Relayed && p.route.Kind == provider.Hybrid) && p.route.Latency*5 < prev.route.Latency*4
			}
		}
		if choose {
			s.mu.Lock()
			s.active = p
			s.mu.Unlock()
			if prev == nil {
				close(s.ready)
			}
		}
		if n.cfg.Observe != nil {
			route := p.stats()
			route.Active = choose
			n.cfg.Observe(route)
		}
	}
	active, _ := s.get()
	if active != nil {
		n.mu.Lock()
		if n.pools[peer] != s {
			active = nil
		}
		n.mu.Unlock()
	}
	if current, _ := s.get(); current == nil {
		s.mu.Lock()
		s.err = ErrNoRoute
		if len(errs) > 0 {
			s.err = fmt.Errorf("%w: %w", ErrNoRoute, errors.Join(errs...))
		}
		s.mu.Unlock()
		close(s.ready)
	}
	for _, p := range all {
		if p != active {
			go p.drain()
		}
	}
}

// A stream never migrates after delivery. Let in-flight users finish.
func (p *path) drain() {
	for p.borrows.Load() > 0 || p.mux.NumStreams() > 0 {
		select {
		case <-p.mux.CloseChan():
			return
		case <-time.After(time.Second):
		}
	}
	p.mux.Close()
}
