package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/nativepath"
)

// Enrollment is returned only to the authenticated owner of this role.
// The node checks a fresh proof of possession on every transport connection.
type Enrollment struct {
	Region string `json:"region,omitempty"`
	nativepath.Endpoint
	Namespace string `json:"namespace"`
	Issuer    string `json:"issuer,omitempty"`
	Grant     string `json:"grant,omitempty"`
	Host      string `json:"host"`
	Device    string `json:"device"`
	Role      string `json:"role"`
	Key       string `json:"key"`
}
type Routes struct {
	Alternates []*Enrollment `json:"alternates,omitempty"`
	Grant      string        `json:"grant"`
	Expires    int64         `json:"expires,omitempty"`
	Node       *Enrollment   `json:"node,omitempty"`
}

func signingMAC(key []byte, parts ...string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(strings.Join(parts, ".")))
	return m.Sum(nil)
}
func memberKey(secret []byte, namespace, issuer, host, device, role string) []byte {
	return signingMAC(secret, "reign-member-v2", namespace, issuer, host, device, role)
}

var regionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{0,32}$`)

func (s *Server) Enroll(namespace, host, device, role, authority string, key ed25519.PrivateKey) []*Enrollment {
	if !idPattern.MatchString(host) || !idPattern.MatchString(device) {
		return nil
	}
	count := len(s.ExternalRelays)
	if s.nativePort != "" {
		count++
	}
	if count == 0 {
		return nil
	}
	s.mu.Lock()
	preferred := ""
	if room := s.rooms[host]; room != nil {
		preferred = room.preferred
	}
	s.mu.Unlock()
	nodes := append([]RelayNode(nil), s.ExternalRelays...)
	if s.nativePort != "" {
		address := s.nativePublic
		if address == "" {
			name, _, err := net.SplitHostPort(authority)
			if err != nil {
				name = authority
			}
			address = net.JoinHostPort(name, s.nativePort)
		}
		nodes = append(nodes, RelayNode{nativepath.Endpoint{Address: address, Pin: s.nativePin}, authorizationKey(key), ""})
	}
	slices.SortFunc(nodes, func(a, b RelayNode) int {
		if a.Pin == b.Pin {
			return 0
		}
		if a.Pin == preferred {
			return -1
		}
		if b.Pin == preferred {
			return 1
		}
		if x, y := relayWeight(host, a.Pin), relayWeight(host, b.Pin); x != y {
			if x > y {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Pin, b.Pin)
	})
	seen := map[string]bool{}
	var ordered, other []RelayNode
	for _, node := range nodes {
		if node.Region != "" && seen[node.Region] {
			other = append(other, node)
		} else {
			ordered = append(ordered, node)
		}
		seen[node.Region] = true
	}
	var result []*Enrollment
	for _, node := range append(ordered, other...) {
		result = append(result, &Enrollment{Region: node.Region, Namespace: namespace, Endpoint: node.Endpoint, Host: host, Device: device, Role: role, Key: hex.EncodeToString(memberKey(node.secret, namespace, "", host, device, role))})
		if len(result) == 3 {
			break
		}
	}
	return result
}

// Hosts maintain assigned managed registrations even when no controller is online.
func (r *Routes) HostRefreshAfter(now time.Time) time.Duration {
	if len(r.Nodes()) == 0 || r.Expires == 0 {
		return 6 * time.Hour
	}
	return max(5*time.Second, time.Unix(r.Expires, 0).Sub(now)-time.Minute)
}

type RouteCredentials struct {
	atomic.Pointer[Routes]
	consumers atomic.Int32
	Initial   chan *Routes
	published atomic.Bool
}

// Push updates live node consumers immediately. Only the first plan may
// schedule new candidates; a lease refresh cannot reopen a settled race.
func (s *RouteCredentials) Push(plan *Routes) {
	if plan == nil || s == nil {
		return
	}
	s.Store(plan)
	if s.Initial != nil && s.published.CompareAndSwap(false, true) {
		s.Initial <- plan
	}
}

func (s *RouteCredentials) Bootstrap(ctx context.Context, fetch func(context.Context) (Routes, error)) *Routes {
	select {
	case <-ctx.Done():
		return nil
	case p := <-s.Initial:
		return p
	case <-time.After(1500 * time.Millisecond):
	}
	if fetch == nil {
		return nil
	}
	r, err := fetch(ctx)
	if err != nil {
		return nil
	}
	select {
	case p := <-s.Initial:
		return p
	default:
	}
	s.Store(&r)
	return &r
}

// After the initial race only live managed node links consume new tickets.
func (s *RouteCredentials) NeedsRenewal(now time.Time) bool {
	r := s.Load()
	return s.consumers.Load() > 0 && r != nil && r.Expires > 0 && r.Expires <= now.Add(90*time.Second).Unix()
}

func (e *Enrollment) SameNode(other *Enrollment) bool {
	if e == nil || other == nil {
		return e == other
	}
	return e.Endpoint == other.Endpoint && e.Namespace == other.Namespace && e.Issuer == other.Issuer && e.Key == other.Key && e.Role == other.Role && e.Host == other.Host && e.Device == other.Device
}

// Nodes returns a bounded candidate set with one membership per node identity.
func (r *Routes) Nodes() []*Enrollment {
	if r == nil {
		return nil
	}
	var out []*Enrollment
	seen := map[string]bool{}
	add := func(n *Enrollment) {
		if n != nil && !seen[n.Pin] && len(out) < 3 {
			seen[n.Pin] = true
			out = append(out, n)
		}
	}
	add(r.Node)
	for _, n := range r.Alternates {
		add(n)
	}
	return out
}

// DiagnosticNodes exposes only public transport addresses and enrollment state.
// Keep credentials and the unredacted WSS URL inside the transport.
func (r *Routes) DiagnosticNodes(registered func(*Enrollment) bool) []map[string]any {
	var out []map[string]any
	for _, n := range r.Nodes() {
		udp := connectivity.NodeAddress(n.AddressFor("QUIC"))
		tcp := connectivity.NodeAddress(n.AddressFor("TCP"))
		wss := connectivity.NodeAddress(n.WSS)
		if udp == "" && tcp == "" && wss == "" {
			continue
		}
		state := "assigned"
		if registered != nil && registered(n) {
			state = "registered"
		} else if r.Expires > 0 && r.Expires <= time.Now().Unix() {
			state = "expired"
		}
		out = append(out, map[string]any{"udp": udp, "tcp": tcp, "wss": wss, "state": state, "region": n.Region})
	}
	return out
}
func (r *Routes) member(e *Enrollment) *Enrollment {
	for _, n := range r.Nodes() {
		if n.SameNode(e) {
			return n
		}
	}
	return nil
}
func (s *RouteCredentials) Current(e *Enrollment) *Enrollment {
	if s != nil {
		if n := s.Load().member(e); n != nil {
			return n
		}
	}
	return e
}
func (s *RouteCredentials) Renew(ctx context.Context, l *nativepath.Link, e *Enrollment) {
	if s == nil || e == nil || e.Issuer == "" {
		return
	}
	s.consumers.Add(1)
	go func() {
		defer s.consumers.Add(-1)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		last := e.Grant
		for {
			select {
			case <-ctx.Done():
				return
			case <-l.Done():
				return
			case <-tick.C:
			}
			n := s.Load().member(e)
			if n == nil {
				l.Close()
				return
			}
			if next := n.Grant; next != last {
				if err := l.Send(ctx, nativepath.GrantLane, []byte(next)); err != nil {
					l.Close()
					return
				}
				last = next
			}
		}
	}()
}

func relayWeight(host, pin string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(host + ":" + pin))
	return h.Sum32()
}

// A Go control has no geolocation service. Prefer only a known nearby network,
// without resolving any hostnames or retaining the source address.
func (s *Server) preferredRelay(host, remote string) string {
	addr, err := netip.ParseAddrPort(remote)
	if err != nil {
		return ""
	}
	ip := addr.Addr().Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	prefix := netip.PrefixFrom(ip, bits)
	var best string
	for _, n := range s.ExternalRelays {
		for _, address := range []string{n.Address, n.UDPAddress, n.TCPAddress} {
			dst, err := netip.ParseAddrPort(address)
			if err == nil && prefix.Contains(dst.Addr().Unmap()) && (best == "" || relayWeight(host, n.Pin) > relayWeight(host, best)) {
				best = n.Pin
			}
		}
	}
	return best
}
