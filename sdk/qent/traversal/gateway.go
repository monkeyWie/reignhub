package traversal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/libp2p/go-netroute"
)

// Gateway uses the IPv4 default route unless Router is set. The zero value
// tries PCP, NAT-PMP and UPnP IGD in order. No public lookup is performed.
type Gateway struct {
	Router      netip.Addr
	Protocols   []string
	port        uint16
	description string
}

var invalid = errors.New("qent: invalid gateway response")

type lease struct {
	mu       sync.Mutex
	external netip.AddrPort
	apply    func(context.Context, uint32, netip.AddrPort) (netip.AddrPort, error)
	lifetime uint32
	closed   bool
}

func (l *lease) Endpoint() netip.AddrPort { l.mu.Lock(); defer l.mu.Unlock(); return l.external }
func (l *lease) Renew(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	mapped, e := l.apply(ctx, l.lifetime, l.external)
	if e != nil {
		return e
	}
	if !mapped.Addr().IsGlobalUnicast() || mapped.Port() == 0 {
		return invalid
	}
	l.external = mapped
	return nil
}
func (l *lease) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := l.apply(ctx, 0, l.external)
	return err
}
func detectGateway(route func(net.IP) (*net.Interface, net.IP, net.IP, error)) (netip.Addr, error) {
	// Route lookup only. No packet is sent to the documentation address.
	// Split-TUN VPNs/proxies often hijack 1/8..128/1 with a non-private TUN
	// address (such as 198.18.0.1) while leaving the physical LAN router on
	// the IPv4 default route (0.0.0.0). Fall back to 0.0.0.0 when needed.
	var lastErr error
	for _, dst := range []net.IP{net.IPv4(192, 0, 2, 1), net.IPv4zero} {
		_, ip, _, err := route(dst)
		if err != nil {
			lastErr = err
			continue
		}
		if addr, ok := netip.AddrFromSlice(ip.To4()); ok && (addr.IsPrivate() || addr.IsLoopback()) {
			return addr, nil
		}
	}
	if lastErr != nil {
		return netip.Addr{}, lastErr
	}
	return netip.Addr{}, errors.New("qent: no local IPv4 gateway")
}

func (g Gateway) Map(ctx context.Context, network string, port uint16, ttl time.Duration) (Lease, error) {
	if (network != "tcp" && network != "udp") || port == 0 || ttl < time.Second || ttl > 24*time.Hour {
		return nil, errors.New("qent: invalid mapping request")
	}
	if !g.Router.IsValid() {
		r, e := netroute.New()
		if e != nil {
			return nil, e
		}
		g.Router, e = detectGateway(r.Route)
		if e != nil {
			return nil, e
		}
	}
	if !g.Router.Is4() || (!g.Router.IsPrivate() && !g.Router.IsLoopback()) {
		return nil, errors.New("qent: no local IPv4 gateway")
	}
	if g.port == 0 {
		g.port = 5351
	}
	if g.Protocols == nil {
		g.Protocols = []string{"pcp", "nat-pmp", "upnp"}
	}
	var failures []error
	for _, proto := range g.Protocols {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		attempt, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		l := &lease{lifetime: uint32(ttl / time.Second)}
		var nonce [12]byte
		rand.Read(nonce[:])
		l.apply = func(ctx context.Context, seconds uint32, prior netip.AddrPort) (netip.AddrPort, error) {
			return g.request(ctx, proto, network, port, nonce, seconds, prior)
		}
		var err error
		if proto == "upnp" {
			l.apply, err = g.igd(attempt, network, port)
		}
		if err == nil {
			err = l.Renew(attempt)
		}
		cancel()
		if err == nil {
			return l, nil
		}
		failures = append(failures, err)
	}
	return nil, errors.Join(append(failures, errors.New("qent: mapping unavailable"))...)
}
func (g Gateway) request(ctx context.Context, proto, network string, port uint16, nonce [12]byte, seconds uint32, prior netip.AddrPort) (netip.AddrPort, error) {
	var none netip.AddrPort
	c, e := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "udp4", netip.AddrPortFrom(g.Router, g.port).String())
	if e != nil {
		return none, e
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	exchange := func(request []byte, min int) ([]byte, error) {
		c.SetDeadline(time.Now().Add(500 * time.Millisecond))
		if _, e := c.Write(request); e != nil {
			return nil, e
		}
		var buf [1100]byte
		n, e := c.Read(buf[:])
		if e != nil {
			return nil, e
		}
		if n < min || buf[0] != request[0] || buf[1] != request[1]|128 || buf[3] != 0 {
			return nil, invalid
		}
		return buf[:n], nil
	}
	be := binary.BigEndian
	switch proto {
	case "pcp":
		var b [60]byte
		b[0] = 2
		b[1] = 1
		be.PutUint32(b[4:], seconds)
		copy(b[8:24], c.LocalAddr().(*net.UDPAddr).IP.To16())
		copy(b[24:36], nonce[:])
		b[36] = 6
		if network == "udp" {
			b[36] = 17
		}
		be.PutUint16(b[40:], port)
		be.PutUint16(b[42:], prior.Port())
		if prior.IsValid() {
			ip := prior.Addr().As16()
			copy(b[44:], ip[:])
		}
		m, e := exchange(b[:], 60)
		if e != nil {
			return none, e
		}
		if !bytes.Equal(m[24:42], b[24:42]) || seconds > 0 && be.Uint32(m[4:]) == 0 {
			return none, invalid
		}
		ip, _ := netip.AddrFromSlice(m[44:60])
		return netip.AddrPortFrom(ip.Unmap(), be.Uint16(m[42:])), nil
	case "nat-pmp":
		ip := prior.Addr()
		if !ip.IsValid() {
			res, e := exchange([]byte{0, 0}, 12)
			if e != nil {
				return none, e
			}
			ip, _ = netip.AddrFromSlice(res[8:12])
		}
		var b [12]byte
		b[1] = 2
		if network == "udp" {
			b[1] = 1
		}
		be.PutUint16(b[4:], port)
		if seconds > 0 {
			be.PutUint16(b[6:], prior.Port())
		}
		be.PutUint32(b[8:], seconds)
		m, e := exchange(b[:], 16)
		if e != nil {
			return none, e
		}
		if m[2] != 0 || be.Uint16(m[8:]) != port || seconds > 0 && be.Uint32(m[12:]) == 0 {
			return none, invalid
		}
		return netip.AddrPortFrom(ip, be.Uint16(m[10:])), nil
	}
	return none, invalid
}
