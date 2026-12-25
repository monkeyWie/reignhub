// Package qent provides authenticated peer connections over replaceable paths.
package qent

import (
	"context"
	"crypto"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	r "github.com/monkeyWie/qent/internal/rendezvous"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/storage"
)

type Mode uint8

const (
	Auto Mode = iota
	DirectOnly
	RelayOnly
	LANOnly
	TCPOnly
)

type Config struct {
	// DialOnly skips registration and inbound listeners on controller-only devices.
	DialOnly  bool
	Security  SecurityMode
	Server    string
	Endpoints []provider.Endpoint
	Scope     string
	// STUN holds host:port entries. Native default providers use TCP and UDP.
	STUN []string
	// PortMapping opts native default providers into gateway leases.
	PortMapping bool
	Store       storage.Store
	KeyStore    storage.KeyStore
	Mode        Mode
	// Nil enables defaults. An explicit empty slice disables upgrades.
	Providers  []provider.Transport
	Selector   provider.Selector
	Authorize  func(ctx context.Context, peer, service string) error
	Observe    func(provider.Route)
	Discoverer provider.Discoverer
	Bind       string
	Window     time.Duration
}
type Node struct {
	cfg        Config
	ctx        context.Context
	cancel     context.CancelFunc
	id         string
	key        crypto.Signer
	cert       tls.Certificate
	write      sync.Mutex
	mu         sync.Mutex
	state      identity
	revision   uint64
	generation map[string]uint64
	paths      map[*path]bool
	services   map[string]*listener
	pools      map[string]*pool
	transports map[string]provider.Transport
	local      net.Listener
	slots      chan struct{}
	ready      chan struct{}
	once       sync.Once
	closeOnce  sync.Once
}

var name = regexp.MustCompile("^[a-zA-Z0-9._-]{1,80}$")

func Open(ctx context.Context, c Config) (*Node, error) {
	if c.DialOnly && c.Bind != "" || c.Security > AlwaysEncrypt || c.Mode > TCPOnly || c.Window < 0 {
		return nil, errors.New("qent: invalid network policy")
	}
	if c.Store == nil {
		c.Store = &storage.Memory{}
	}
	if c.Scope == "" {
		c.Scope = "default"
	}
	if c.Window == 0 {
		c.Window = 30 * time.Second
	}
	if c.Providers != nil {
		c.Providers = append([]provider.Transport{}, c.Providers...)
	}
	c.Endpoints = append([]provider.Endpoint(nil), c.Endpoints...)
	if c.Providers == nil {
		if len(c.STUN) > 8 {
			return nil, errors.New("qent: too many probe endpoints")
		}
		for _, server := range c.STUN {
			if _, _, err := net.SplitHostPort(server); err != nil {
				return nil, err
			}
		}
		c.Providers = defaults(c)
	}
	if c.Server != "" {
		c.Endpoints = append([]provider.Endpoint{{Name: "websocket", Address: c.Server, Dial: r.WebSocket, TCPOnly: true}}, c.Endpoints...)
	}
	if len(c.Endpoints) > 8 || len(c.Providers) > 16 {
		return nil, errors.New("qent: too many endpoints or transports")
	}
	if c.Mode == LANOnly {
		c.Endpoints = nil
	}
	if c.Mode == TCPOnly {
		eps := make([]provider.Endpoint, 0, len(c.Endpoints))
		for _, ep := range c.Endpoints {
			if ep.TCPOnly {
				eps = append(eps, ep)
			}
		}
		if len(c.Endpoints) > 0 && len(eps) == 0 && c.Bind == "" && c.Discoverer == nil {
			return nil, ErrNoRoute
		}
		c.Endpoints = eps
	}
	n := &Node{cfg: c, paths: map[*path]bool{}, services: map[string]*listener{}, generation: map[string]uint64{}, pools: map[string]*pool{}, slots: make(chan struct{}, 128), transports: map[string]provider.Transport{}, ready: make(chan struct{})}
	seen := map[string]bool{}
	for _, p := range c.Providers {
		if p == nil {
			return nil, errors.New("qent: nil transport")
		}
		f := p.Features()
		if !name.MatchString(f.ID) || seen[f.ID] || f.Kind != provider.Direct && f.Kind != provider.Relayed && f.Kind != provider.Hybrid {
			return nil, errors.New("qent: invalid provider")
		}
		seen[f.ID] = true
		if c.Mode == RelayOnly && f.Kind != provider.Relayed || c.Mode == DirectOnly && f.Kind != provider.Direct || c.Mode == TCPOnly && !f.TCPOnly || c.Mode == LANOnly {
			continue
		}
		n.transports[f.ID] = p
	}
	for _, ep := range c.Endpoints {
		if ep.Dial == nil || !name.MatchString(ep.Name) {
			return nil, errors.New("qent: invalid endpoint")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e := n.initIdentity(ctx); e != nil {
		return nil, e
	}
	if c.Bind != "" && n.allowLocal() {
		l, e := new(net.ListenConfig).Listen(ctx, "tcp", c.Bind)
		if e != nil {
			return nil, e
		}
		n.local = l
	}
	n.ctx, n.cancel = context.WithCancel(ctx)
	context.AfterFunc(n.ctx, n.shutdown)
	if n.local != nil {
		go n.acceptLocal()
	}
	if len(c.Endpoints) == 0 || c.DialOnly {
		n.online()
		return n, nil
	}
	for _, ep := range c.Endpoints {
		go n.watch(ep)
	}
	return n, nil
}
func (n *Node) online() { n.once.Do(func() { close(n.ready) }) }

// Ready reports first successful registration or local initialization.
func (n *Node) Ready() <-chan struct{} { return n.ready }
func (n *Node) Addr() net.Addr {
	if n.local == nil {
		return nil
	}
	return n.local.Addr()
}
func (n *Node) Close() error { n.cancel(); n.shutdown(); return nil }
func (n *Node) shutdown()    { n.closeOnce.Do(n.cleanup) }
func (n *Node) cleanup() {
	if n.local != nil {
		n.local.Close()
	}
	n.mu.Lock()
	var ps []*path
	for p := range n.paths {
		ps = append(ps, p)
	}
	n.mu.Unlock()
	for _, p := range ps {
		p.mux.Close()
	}
}
func (n *Node) launch(fn func()) bool {
	select {
	case n.slots <- struct{}{}:
		go func() { defer func() { <-n.slots }(); fn() }()
		return true
	default:
		return false
	}
}
func (n *Node) watch(ep provider.Endpoint) {
	backoff := 200 * time.Millisecond
	for n.ctx.Err() == nil {
		c, e := r.Open(n.ctx, ep.Dial, ep.Address, n.key, r.Frame{Op: "listen", Host: n.id})
		if e == nil {
			n.online()
			backoff = 200 * time.Millisecond
			n.monitor(ep, c)
		}
		select {
		case <-n.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}
func (n *Node) monitor(ep provider.Endpoint, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
				c.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if r.Send(c, r.Frame{Op: "ping"}) != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		c.SetReadDeadline(time.Now().Add(75 * time.Second))
		f, e := r.Read(c)
		if e != nil {
			return
		}
		if f.Op != "invite" || !r.Valid(f.Token) {
			continue
		}
		if !n.paired(f.ID) || !n.launch(func() {
			raw, e := r.Open(n.ctx, ep.Dial, ep.Address, n.key, r.Frame{Op: "join", Host: n.id, Token: f.Token})
			if e != nil {
				return
			}
			n.attach(n.ctx, raw, f.ID, "bootstrap", false, provider.Relayed, ep.Name)
		}) {
			c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if r.Send(c, r.Frame{Op: "reject", Token: f.Token}) != nil {
				return
			}
		}
	}
}
func (n *Node) acceptLocal() {
	for {
		c, e := n.local.Accept()
		if e != nil {
			return
		}
		if n.cfg.Mode == LANOnly && !localAddress(c.RemoteAddr().String()) {
			c.Close()
			continue
		}
		if !n.launch(func() { n.attach(n.ctx, c, "", "local", false, provider.Direct, "lan") }) {
			c.Close()
		}
	}
}
func (n *Node) Listen(service string) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if n.cfg.DialOnly || !name.MatchString(service) || n.services[service] != nil {
		return nil, errors.New("qent: invalid or duplicate service")
	}
	l := &listener{n, service, make(chan *Conn, 32), make(chan struct{})}
	n.services[service] = l
	return l, nil
}

type address string

func (a address) String() string { return string(a) }
func (address) Network() string  { return "qent" }

type listener struct {
	node    *Node
	service string
	queue   chan *Conn
	done    chan struct{}
}

func (l *listener) Addr() net.Addr { return address(l.node.id + "/" + l.service) }
func (l *listener) Close() error {
	n := l.node
	n.mu.Lock()
	if n.services[l.service] != l {
		n.mu.Unlock()
		return net.ErrClosed
	}
	delete(n.services, l.service)
	close(l.done)
	n.mu.Unlock()
	for {
		select {
		case c := <-l.queue:
			c.Close()
		default:
			return nil
		}
	}
}
func (l *listener) Accept() (net.Conn, error) {
	for {
		select {
		case <-l.node.ctx.Done():
			return nil, net.ErrClosed
		case <-l.done:
			return nil, net.ErrClosed
		case c := <-l.queue:
			if c.live() {
				return c, nil
			}
			c.Close()
		}
	}
}
func (n *Node) HTTPClient(peer, service string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return n.Dial(ctx, peer, service) }}}
}
func DefaultTransports() []provider.Transport { return defaults(Config{}) }

func (c Config) stunURLs() []string {
	var urls []string
	for _, v := range c.STUN {
		urls = append(urls, "stun:"+v)
	}
	return urls
}

func (n *Node) allowLocal() bool {
	if n.cfg.Mode == RelayOnly {
		return false
	}
	for _, p := range n.cfg.Providers {
		if p.Features().TCPOnly && p.Features().Kind == provider.Direct {
			return true
		}
	}
	return n.cfg.Providers == nil
}
