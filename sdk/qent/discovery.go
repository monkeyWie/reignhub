package qent

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	r "github.com/monkeyWie/qent/internal/rendezvous"
	"github.com/monkeyWie/qent/provider"
)

// Addresses returns an explicit, caller-owned discovery source. A hint is
// never trusted for identity. The connection must authenticate as the peer.
type Addresses map[string][]string

func (a Addresses) Addresses(ctx context.Context, peer string) ([]string, error) {
	return a[peer], ctx.Err()
}
func localAddress(addr string) bool {
	ep, e := netip.ParseAddrPort(addr)
	if e != nil || ep.Port() == 0 {
		return false
	}
	ip := ep.Addr().Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}
func (n *Node) advertise() string {
	if n.local == nil || n.cfg.Mode == RelayOnly {
		return ""
	}
	a := n.local.Addr().(*net.TCPAddr)
	if !a.IP.IsUnspecified() {
		if localAddress(a.String()) {
			return a.String()
		}
		return ""
	}
	var addrs []string
	list, _ := net.InterfaceAddrs()
	for _, entry := range list {
		ip, _, e := net.ParseCIDR(entry.String())
		if e != nil || !ip.IsPrivate() {
			continue
		}
		addrs = append(addrs, net.JoinHostPort(ip.String(), strconv.Itoa(a.Port)))
		if len(addrs) == 8 {
			break
		}
	}
	return strings.Join(addrs, ",")
}
func (n *Node) hints(ctx context.Context, peer string) []string {
	var out []string
	if n.cfg.Discoverer != nil {
		out, _ = n.cfg.Discoverer.Addresses(ctx, peer)
	}
	b, _, e := n.cfg.Store.Load(ctx, n.hintKey(peer))
	if e == nil && len(b) > 0 && len(b) <= 512 {
		out = append(append([]string{}, out...), strings.Split(string(b), ",")...)
	}
	return out[:min(len(out), 8)]
}
func (n *Node) hintKey(peer string) string { return "qent/cache/" + n.id + "/" + peer }
func (n *Node) remember(ctx context.Context, peer, raw string) {
	if raw == "" || len(raw) > 512 {
		return
	}
	for _, a := range strings.Split(raw, ",") {
		if !localAddress(a) {
			return
		}
	}
	key := n.hintKey(peer)
	b, v, e := n.cfg.Store.Load(ctx, key)
	if e == nil && string(b) != raw {
		_, _ = n.cfg.Store.Commit(ctx, key, v, []byte(raw))
	}
}

// Both ends declare whether the rendezvous may carry application streams.
// Direct-only peers can still use this encrypted channel for negotiation.
type negotiation struct {
	allowRelay bool
	paths      map[string]bool
	derp       string
	web        bool
}

func (n *Node) negotiate(ctx context.Context, c net.Conn, client bool, peer string, plan *negotiation) error {
	deadline := time.Now().Add(5 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	defer c.SetDeadline(time.Time{})
	offer := r.Frame{Op: "routes", Paths: map[string]bool{}}
	for id, pr := range n.transports {
		if check, ok := pr.(provider.Availability); ok && !check.Available(plan.derp) {
			continue
		}
		offer.Paths[id] = pr.Features().Binding && n.cfg.Security == TransportSecurity
	}
	if n.cfg.Mode != DirectOnly {
		offer.ID = "relay"
	}
	if n.cfg.Mode != RelayOnly {
		offer.Token = n.advertise()
	}
	if client {
		if e := r.Send(c, offer); e != nil {
			return e
		}
	}
	other, e := r.Read(c)
	if e != nil {
		return e
	}
	if other.Op != "routes" {
		return ErrNoRoute
	}
	if !client {
		if e := r.Send(c, offer); e != nil {
			return e
		}
	}
	if n.cfg.Mode != RelayOnly && other.Token != "" {
		n.launch(func() { n.remember(n.ctx, peer, other.Token) })
	}
	plan.allowRelay = other.ID == "relay" && offer.ID == "relay"
	plan.paths = map[string]bool{}
	for id, reuse := range offer.Paths {
		if support, ok := other.Paths[id]; ok {
			plan.paths[id] = reuse && support
		}
	}
	return nil
}
func (n *Node) tryHints(ctx context.Context, peer string) (*path, error) {
	for _, a := range n.hints(ctx, peer) {
		if n.cfg.Mode == LANOnly && !localAddress(a) {
			continue
		}
		c, e := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", a)
		if e == nil {
			p, e := n.attach(ctx, c, peer, "local", true, provider.Direct, "lan")
			if e == nil {
				return p, nil
			}
		}
	}
	return nil, ErrNoRoute
}
