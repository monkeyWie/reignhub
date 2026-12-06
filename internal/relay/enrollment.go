package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/nativepath"
)

// Enrollment is returned only to the authenticated owner of this role.
// The node checks a fresh proof of possession on every transport connection.
type Enrollment struct {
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
func (s *Server) Enroll(namespace, host, device, role, authority string, key ed25519.PrivateKey) *Enrollment {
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
	n, _ := strconv.ParseUint(host[:8], 16, 32)
	idx := int(n % uint64(count))
	var node RelayNode
	if idx < len(s.ExternalRelays) {
		node = s.ExternalRelays[idx]
	} else {
		address := s.nativePublic
		if address == "" {
			name, _, err := net.SplitHostPort(authority)
			if err != nil {
				name = authority
			}
			address = net.JoinHostPort(name, s.nativePort)
		}
		node = RelayNode{nativepath.Endpoint{Address: address, Pin: s.nativePin}, authorizationKey(key)}
	}
	return &Enrollment{Namespace: namespace, Endpoint: node.Endpoint, Host: host, Device: device, Role: role, Key: hex.EncodeToString(memberKey(node.secret, namespace, "", host, device, role))}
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
		out = append(out, map[string]any{"udp": udp, "tcp": tcp, "wss": wss, "state": state})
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
