package browserclient

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
)

// Each candidate owns an authenticated peer, encryption counters and request inbox.
func ConnectRoutes(ctx context.Context, p Pairing, device string, cached relay.Routes, fetch func(context.Context) (relay.Routes, error)) (*Client, error) {
	pool := qroute.NewPathPool(ctx, qroute.PathOps[*Client]{
		Mapping: func(c *Client, path string) qroute.Mapping {
			c.mu.Lock()
			peer := c.pc
			c.mu.Unlock()
			if p, ok := peer.(interface{ Mapping() qroute.Mapping }); ok {
				return p.Mapping()
			}
			return qroute.Mapping{}
		},
		Signal: func(c *Client) string {
			if c.ws == nil {
				return ""
			}
			if c.signalLost.Load() {
				return "disconnected"
			}
			return "connected"
		},
		Standby: func(ctx context.Context, c *Client) {
			if c.node != nil {
				_ = c.node.Send(ctx, 0, []byte{4})
				return
			}
			if ws := c.dataWS.Load(); ws != nil {
				_ = ws.Write(ctx, websocket.MessageText, []byte(`{"kind":"standby"}`))
			}
		},
		Closed: func(c *Client) bool { return c.ctx.Err() != nil }, Name: (*Client).Path, Close: (*Client).Close,
		Probe: func(ctx context.Context, c *Client) error {
			_, err := c.Call(ctx, Object{"method": "network"})
			return control.PeerProbeError(err)
		},
		Select: func(ctx context.Context, c *Client, g uint64) error {
			_, err := c.Call(ctx, Object{"method": "peer.select", "params": g})
			return err
		},
	})
	race, stop := context.WithTimeout(pool.Context(), qroute.StageTimeout)
	p.logical = id()
	creds := &relay.RouteCredentials{Initial: make(chan *relay.Routes, 1)}
	p.credentials = creds
	creds.Store(&cached)
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]bool{}
	var failure error
	start := func(name, path, via, address string, connect func(context.Context) (*Client, error)) {
		mu.Lock()
		if seen[name] {
			mu.Unlock()
			return
		}
		seen[name] = true
		mu.Unlock()
		finish := pool.BeginDial(name, path, via, address)
		wg.Go(func() {
			dial := qroute.WithProgress(race, pool.ObserveDial(name, qroute.Observer(ctx)))
			c, err := connect(dial)
			defer finish(err)
			if err != nil {
				mu.Lock()
				failure = errors.Join(failure, err)
				mu.Unlock()
				return
			}
			qroute.Note(race, "route:"+name, "transport", locales.Current().BcVerifiedRoute(), name, "success")
			pool.AddRoute(race, c, c.meter.ProbeDuration(), name)
		})
	}
	addNode := func(r relay.Routes) {
		for _, n := range r.Nodes() {
			if n == nil || n.WSS == "" || n.Host != p.Host || n.Device != device || n.Role != "client" || r.Grant == "" || r.Expires != 0 && r.Expires <= time.Now().Unix() {
				continue
			}
			for _, direct := range []bool{false, true} {
				if direct && p.RelayOnly {
					continue
				}
				opts := p
				opts.RelayOnly = !direct
				opts.directOnly = direct
				opts.RouteName = "WSS"
				path := "Relay · WSS"
				name := "relay:"
				if direct {
					name = "webrtc:"
					path = "P2P · WebRTC"
				}
				start(name+n.WSS, path, "node", n.WSS, func(ctx context.Context) (*Client, error) { return connectNode(ctx, opts, n, r.Grant, creds) })
			}
		}
	}
	path := "P2P · WebRTC"
	if p.RelayOnly {
		path = "Relay · WebSocket"
	}
	if !connectivity.SkipService(ctx) {
		start("signal", path, "service", p.Relay, func(ctx context.Context) (*Client, error) { return Connect(ctx, p) })
	}
	addNode(cached)
	if fetch != nil && !connectivity.SkipService(ctx) {
		wg.Go(func() {
			if r := creds.Bootstrap(race, fetch); r != nil {
				if p.SaveRoutes != nil {
					_ = p.SaveRoutes(race, *r)
				}
				addNode(*r)
			}
		})
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); pool.Seal(); close(finished); stop() }()
	select {
	case <-ctx.Done():
		pool.Close()
		return nil, ctx.Err()
	case <-pool.Ready():
	case <-finished:
		if pool.Active() == nil {
			pool.Close()
			return nil, errors.Join(qroute.ErrNoRoute, failure)
		}
	}
	if fetch != nil {
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-pool.Context().Done():
					return
				case <-t.C:
				}
				// Self-hosted grants do not expire. Refresh managed leases before expiry.
				if !creds.NeedsRenewal(time.Now()) {
					continue
				}
				refresh, cancel := context.WithTimeout(pool.Context(), qroute.StageTimeout)
				r, err := fetch(refresh)
				cancel()
				if err == nil {
					creds.Store(&r)
				}
			}
		}()
	}
	return &Client{routes: pool}, nil
}

func connectNode(ctx context.Context, p Pairing, n *relay.Enrollment, grant string, creds *relay.RouteCredentials) (*Client, error) {
	l, err := packet.DialWebSocket(ctx, n.WSS)
	if err != nil {
		return nil, err
	}
	interrupt := context.AfterFunc(ctx, l.Close)
	defer interrupt()
	peerID := id()
	if err = n.Open(ctx, l, "connect", relay.Invitation{Host: p.Host, Device: n.Device, Peer: peerID}); err != nil {
		l.Close()
		return nil, err
	}
	c, err := newClient(ctx, p, nil, peerID)
	if err != nil {
		l.Close()
		return nil, err
	}
	c.node = l
	raw, _ := json.Marshal(Object{"host": p.Host, "device": n.Device, "peer": peerID, "grant": grant, "relayOnly": p.RelayOnly})
	if err = l.Send(ctx, 0, raw); err != nil {
		c.Close()
		return nil, err
	}
	go func() {
		l.Receive(func(lane byte, b []byte) error {
			if len(b) < 2 {
				return errors.New("empty route record")
			}
			switch b[0] {
			case 1, 3:
				return c.receiveChunk(b[1:])
			case 2:
				var f frame
				if lane != 0 || json.Unmarshal(b[1:], &f) != nil || f.Peer != c.id || (f.Kind != "hello" && f.Kind != "signal") {
					return errors.New("invalid route negotiation")
				}
				c.handleFrame(f)
				return nil
			}
			return errors.New("unknown route record")
		})
		c.signalLost.Store(true)
		if !c.Connected() {
			c.Close()
		}
	}()
	_, err = c.verify(ctx)
	if err != nil {
		return nil, err
	}
	creds.Renew(c.ctx, l, n)
	return c, nil
}
