package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/wlynxg/anet"
)

type routeRequest struct {
	Host      string `json:"host"`
	Device    string `json:"device"`
	Peer      string `json:"peer"`
	Grant     string `json:"grant"`
	RelayOnly bool   `json:"relayOnly"`
}

// Each candidate has fresh nonces, its own authenticated peer and request inbox.
type independentPath struct {
	link          *packet.Link
	name          string
	via, endpoint string
}

func (w *wire) readIndependent() {
	w.independent.link.Receive(func(lane byte, b []byte) error {
		if len(b) < 2 {
			return errors.New("empty route record")
		}
		switch b[0] {
		case 5:
			if lane != 0 {
				return errors.New("invalid tunnel lane")
			}
			return w.tunnelRecord(b)
		case 1, 3:
			w.onChunk(b[1:])
		case 2:
			if lane != 0 {
				return errors.New("invalid signaling lane")
			}
			var f relay.Frame
			if json.Unmarshal(b[1:], &f) != nil || f.Peer != w.peer || (f.Kind != "hello" && f.Kind != "signal") {
				return errors.New("invalid route negotiation")
			}
			w.receive(f)
		default:
			return errors.New("unknown route record")
		}
		return w.ctx.Err()
	})
	// Closing admission or revoking the device also ends its private DERP
	// meeting, even while WireGuard is sending directly.
	if w.native.enabled.Load() {
		w.close()
		return
	}
	if w.hasDirectPath() {
		w.detachSignal(nil)
	} else {
		w.close()
	}
}

func ServePaired(ctx context.Context, l *packet.Link, host string, invite *relay.Invitation, opts Options, d *control.Dispatcher, status *HostStatus) {
	defer l.Close()
	stopLink := context.AfterFunc(ctx, l.Close)
	defer stopLink()
	setup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := l.Setup(setup)
	var req routeRequest
	if err != nil || len(raw) > 12000 || json.Unmarshal(raw, &req) != nil || req.Host != host || len(req.Peer) != 32 || opts.ResolveKey == nil {
		return
	}
	if _, err := hex.DecodeString(req.Peer); err != nil {
		return
	}
	if invite == nil && (req.RelayOnly || opts.RelayOnly) {
		return
	}
	if invite != nil && (req.Device != invite.Device || req.Peer != invite.Peer) {
		return
	}
	key, ok := opts.ResolveKey(req.Device)
	if !ok {
		return
	}
	opts.status = status
	opts.RelayOnly = req.RelayOnly || opts.RelayOnly
	w, err := newHostPeer(ctx, nil, req.Peer, key, host, req.Device, opts, d)
	if err != nil {
		return
	}
	w.grant, w.device = req.Grant, req.Device
	name := "P2P · " + l.Network
	if invite != nil {
		name = "Relay · " + l.Network
	}
	w.independent = &independentPath{link: l, name: name, via: "direct"}
	if invite != nil {
		w.independent.via = "node"
		w.independent.endpoint = opts.nodeEndpoint
	}
	defer w.close()
	if w.authorize(host, req.Device, control.Request{Method: "network"}) != nil {
		return
	}
	if !status.reserve(req.Peer, w) {
		return
	}
	defer status.remove(req.Peer, w)
	// An authenticated hello must follow the enrollment record promptly.
	timer := time.AfterFunc(8*time.Second, l.Close)
	defer timer.Stop()
	go func() {
		select {
		case <-w.ready:
			timer.Stop()
		case <-w.ctx.Done():
		}
	}()
	stop := context.AfterFunc(w.ctx, l.Close)
	defer stop()
	w.readIndependent()
	<-w.ctx.Done()
}
func ListenPaired(ctx context.Context, address string, key ed25519.PrivateKey, host string, opts Options, d *control.Dispatcher, status *HostStatus) (*packet.Listener, error) {
	return packet.Listen(ctx, address, key, func(ctx context.Context, l *packet.Link) { ServePaired(ctx, l, host, nil, opts, d, status) })
}
func DirectAddresses(port, pin string) []packet.Endpoint {
	var out []packet.Endpoint
	addresses, _ := anet.InterfaceAddrs()
	for _, a := range addresses {
		ip, _, err := net.ParseCIDR(a.String())
		if err != nil || !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, packet.Endpoint{Address: net.JoinHostPort(ip.String(), port), Pin: pin})
		if len(out) == 8 {
			break
		}
	}
	return out
}
func runRegistered(ctx context.Context, e *relay.Enrollment, host string, opts Options, d *control.Dispatcher, status *HostStatus) {
	slots := make(chan struct{}, 16)
	var sessions sync.WaitGroup
	defer sessions.Wait()
	for ctx.Err() == nil {
		member := opts.Credentials.Current(e)
		setup, cancel := context.WithTimeout(ctx, 15*time.Second)
		l, _, err := member.Dial(setup, "register", relay.Invitation{Host: host, Device: host})
		cancel()
		if err == nil {
			stop := context.AfterFunc(ctx, l.Close)
			status.setRegistered(e, true)
			member.ReceiveInvitations(ctx, l, func(i relay.Invitation) {
				if opts.ResolveKey == nil {
					return
				}
				if _, ok := opts.ResolveKey(i.Device); !ok {
					return
				}
				select {
				case slots <- struct{}{}:
				default:
					return
				}
				sessions.Go(func() {
					defer func() { <-slots }()
					setup, cancel := context.WithTimeout(ctx, 10*time.Second)
					member := opts.Credentials.Current(e)
					path, _, err := member.Dial(setup, "accept", i)
					cancel()
					if err != nil {
						return
					}
					defer path.Close()
					opts.Credentials.Renew(ctx, path, member)
					peerOpts := opts
					peerOpts.nodeEndpoint = qroute.NodeAddress(member.AddressFor(path.Network))
					ServePaired(ctx, path, host, &i, peerOpts, d, status)
				})
			}, opts.Credentials)
			status.setRegistered(e, false)
			stop()
			l.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func RegisterPaired(ctx context.Context, e *relay.Enrollment, host string, opts Options, d *control.Dispatcher, status *HostStatus) {
	if e != nil && e.Host == host && e.Role == "host" {
		runRegistered(ctx, e, host, opts, d, status)
	}
}

func connectPaired(ctx context.Context, p Pairing, opts Options, device, grant string, endpoint packet.Endpoint, network string, node *relay.Enrollment) (*Client, error) {
	var l *packet.Link
	var err error
	peer := relay.ID()
	if network == "" {
		target := *node
		if opts.tailcat {
			target.WSS = ""
		}
		l, peer, err = target.Dial(ctx, "connect", relay.Invitation{Host: p.Host, Device: device})
	} else {
		l, err = packet.Dial(ctx, endpoint, network)
	}
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, l.Close)
	defer stop()
	if node != nil && network != "" {
		err = node.Open(ctx, l, "connect", relay.Invitation{Host: p.Host, Device: device, Peer: peer})
		if err != nil {
			l.Close()
			return nil, err
		}
	}
	c, err := newClientPeer(nil, peer, p, opts)
	if err != nil {
		l.Close()
		return nil, err
	}
	w := c.wire
	name := "P2P · " + network
	if node != nil {
		name = "Relay · " + l.Network
	}
	w.independent = &independentPath{link: l, name: name, via: "direct", endpoint: qroute.NodeAddress(endpoint.AddressFor(l.Network))}
	if node != nil {
		w.independent.via = "node"
	} else {
		protocol := "TCP"
		if l.Network == "QUIC" {
			protocol = "UDP"
		}
		w.addresses.Observe(qroute.CandidateAddress{Side: "local", Protocol: protocol, Address: l.LocalAddress, Kind: "socket"}, opts.Progress)
		w.addresses.Observe(qroute.CandidateAddress{Side: "peer", Protocol: protocol, Address: l.PeerAddress, Kind: "socket"}, opts.Progress)
	}
	go func() { <-w.ctx.Done(); l.Close(); close(c.done) }()
	raw, _ := json.Marshal(routeRequest{p.Host, device, peer, grant, opts.RelayOnly})
	if err = l.Send(ctx, 0, raw); err != nil {
		c.Close()
		return nil, err
	}
	go w.readIndependent()
	if err = w.handshake(ctx); err != nil {
		c.Close()
		return nil, err
	}
	if opts.directOnly {
		go w.offer()
		if err = w.waitPath(ctx); err != nil {
			c.Close()
			return nil, err
		}
	}
	var info control.NetworkStatus
	if err = c.Call(ctx, control.Request{Method: "network"}, &info); err != nil {
		c.Close()
		return nil, err
	}
	c.hostFeatures = info.HostFeatures
	if opts.RememberAddresses != nil {
		addresses := w.advertised
		if node == nil {
			addresses = append([]packet.Endpoint{endpoint}, addresses...)
		}
		opts.RememberAddresses(addresses)
	}
	w.meter.Connected()
	if node != nil {
		opts.Credentials.Renew(w.ctx, l, node)
	}

	w.progress("path:"+name, "transport", name, endpoint.AddressFor(network), "success")
	return c, nil
}
func routeRank(path string) int {
	switch {
	case strings.HasPrefix(path, "P2P · "):
		return 3
	case strings.HasPrefix(path, "Relay · "):
		return 1
	}
	return 0
}

// NetworkKey scopes address hints by the native controller's interface prefixes.
func NetworkKey() string {
	addresses, _ := anet.InterfaceAddrs()
	var prefixes []string
	for _, address := range addresses {
		ip, subnet, err := net.ParseCIDR(address.String())
		if err == nil && ip.IsGlobalUnicast() {
			prefixes = append(prefixes, subnet.String())
		}
	}
	sort.Strings(prefixes)
	sum := sha256.Sum256([]byte(strings.Join(prefixes, ",")))
	return hex.EncodeToString(sum[:8])
}
