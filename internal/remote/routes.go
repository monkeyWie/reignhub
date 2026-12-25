package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
)

func ConnectRoutes(ctx context.Context, p Pairing, opts Options, device string, cached relay.Routes, direct []packet.Endpoint) (*Client, error) {
	pool := qroute.NewPathPool(ctx, qroute.PathOps[*Client]{
		Mapping: func(c *Client, path string) qroute.Mapping { return c.wire.mapping(path) },
		Signal: func(c *Client) string {
			if c.wire.ws == nil {
				return ""
			}
			if c.wire.signalLost.Load() {
				return "disconnected"
			}
			return "connected"
		},
		Standby: func(ctx context.Context, c *Client) {
			if c.wire.independent != nil {
				_ = c.wire.independent.link.Send(ctx, 0, []byte{4})
				return
			}
			if ws := c.wire.relaySocket(); ws != nil {
				_ = ws.Write(ctx, websocket.MessageText, []byte(`{"kind":"standby"}`))
			}
		},
		Closed: func(c *Client) bool { return c.wire.ctx.Err() != nil },
		Name:   (*Client).Path, Probe: func(ctx context.Context, c *Client) error {
			err := c.Call(ctx, control.Request{Method: "network"}, nil)
			return control.PeerProbeError(err)
		},
		Select: func(ctx context.Context, c *Client, g uint64) error {
			raw, _ := json.Marshal(g)
			return c.Call(ctx, control.Request{Method: "peer.select", Params: raw}, nil)
		},
		Close: func(c *Client) { c.Close() },
	})
	life := pool.Context()
	group := &signalGroup{life: life}
	race, stop := context.WithTimeout(life, qroute.StageTimeout)
	source := &relay.RouteCredentials{Initial: make(chan *relay.Routes, 1)}
	group.credentials = source
	source.Store(&cached)
	opts.Credentials = source
	opts.logicalID = relay.ID()
	if opts.Progress == nil {
		opts.Progress = qroute.Observer(ctx)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failure error
	seen := map[string]bool{}

	start := func(id, path, via, address string, mode Options, dial func(context.Context, Options) (*Client, error)) {
		mu.Lock()
		if seen[id] {
			mu.Unlock()
			return
		}
		seen[id] = true
		mu.Unlock()
		finish := pool.BeginDial(id, path, via, address)
		wg.Go(func() {
			var delay time.Duration
			switch {
			case via == "direct":
			case via == "node" && !mode.RelayOnly:
				delay = 250 * time.Millisecond
			case via == "node" && !opts.RelayOnly:
				delay = 350 * time.Millisecond
			case id == "signal/relay" && !opts.RelayOnly:
				delay = 550 * time.Millisecond
			case len(direct) > 0 && !opts.RelayOnly:
				delay = 120 * time.Millisecond
			}
			if delay > 0 {
				select {
				case <-race.Done():
					finish(race.Err())
					return
				case <-time.After(delay):
				}
				if active := pool.Active(); active != nil && pathIsDirect(active.Path()) && (cached.Grant != "" || via == "node" || mode.RelayOnly) {
					finish(context.Canceled)
					return
				}
			}
			started := time.Now()
			mode.Progress = pool.ObserveDial(id, opts.Progress)
			c, err := dial(qroute.WithProgress(race, mode.Progress), mode)
			defer finish(err)
			if err != nil {
				mu.Lock()
				failure = errors.Join(failure, fmt.Errorf("%s: %w", id, err))
				mu.Unlock()
				qroute.Note(race, "dial:"+id, "transport", "候选路径未连通", id+" · "+err.Error(), "warning")
				return
			}
			qroute.Note(race, "dial:"+id, "transport", "已验证候选路径", fmt.Sprintf("%s · %d ms", c.Path(), time.Since(started).Milliseconds()), "success")
			pool.AddRoute(race, c, c.wire.meter.ProbeDuration(), id)
		})
	}
	relayOpts := opts
	relayOpts.RelayOnly = true
	if !connectivity.SkipService(ctx) {
		start("signal/relay", "Relay · WebSocket", "service", p.Relay, relayOpts, func(ctx context.Context, mode Options) (*Client, error) { return group.connect(ctx, p, mode) })
	}
	directModes := map[string]Options{}
	if !opts.RelayOnly {
		for _, name := range packet.DirectChannels() {
			if name == packet.Tailcat && (opts.DisableQUIC || opts.DisableNative) || name == "TCP" && opts.DisableTCP || name == "WebRTC" && opts.DisableWebRTC {
				continue
			}
			mode := opts
			mode.directOnly = true
			mode.DisableQUIC = name != packet.Tailcat
			mode.DisableTCP = name != "TCP"
			mode.DisableWebRTC = name != "WebRTC"
			mode.tailcat = name == packet.Tailcat
			directModes[name] = mode
			if mode.tailcat {
				continue
			}
			if connectivity.SkipService(ctx) {
				continue
			}
			mode.channel = name
			start("signal/"+name, "P2P · "+name, "service", p.Relay, mode, func(ctx context.Context, mode Options) (*Client, error) { return group.connect(ctx, p, mode) })
		}
	}
	addRoutes := func(routes relay.Routes) {
		if opts.DisableNative {
			return
		}
		add := func(e packet.Endpoint, node *relay.Enrollment) {
			for _, network := range []string{"QUIC", "TCP", "WSS"} {
				addr := e.AddressFor(network)
				if addr == "" || network == "QUIC" && opts.DisableQUIC {
					continue
				}
				via := "direct"
				kind := "P2P"
				mode := opts
				if node != nil {
					kind = "Relay"
					via = "node"
					mode = relayOpts
				}
				start(kind+"/"+network+"/"+addr+"/"+e.Pin, kind+" · "+network, via, addr, mode, func(ctx context.Context, mode Options) (*Client, error) {
					return connectPaired(ctx, p, mode, device, routes.Grant, e, network, node)
				})
			}
		}
		if !opts.RelayOnly {
			for _, e := range direct[:min(len(direct), 8)] {
				add(e, nil)
			}
		}
		for _, n := range routes.Nodes() {
			if (routes.Expires != 0 && routes.Expires <= time.Now().Unix()) || n.Host != p.Host || n.Device != device || n.Role != "client" {
				continue
			}
			add(n.Endpoint, n)
			// Different node transports may use different servers. The dial race
			// has not yet picked one for this signaling attempt.
			nodeAddress := ""
			for _, transport := range []string{"QUIC", "TCP", "WSS"} {
				address := qroute.NodeAddress(n.AddressFor(transport))
				if address == "" {
					continue
				}
				if nodeAddress != "" && nodeAddress != address {
					nodeAddress = ""
					break
				}
				nodeAddress = address
			}
			for name, mode := range directModes {
				if mode.tailcat && n.AddressFor("QUIC") == "" && n.AddressFor("TCP") == "" {
					continue
				}
				start("node/"+n.Pin+"/"+name, "P2P · "+name, "node", nodeAddress, mode, func(ctx context.Context, mode Options) (*Client, error) {
					return connectPaired(ctx, p, mode, device, routes.Grant, n.Endpoint, "", n)
				})
			}
		}
	}
	addRoutes(cached)
	if opts.FetchRoutes != nil && !connectivity.SkipService(ctx) {
		wg.Go(func() {
			if len(direct) > 0 && cached.Grant != "" {
				select {
				case <-race.Done():
					return
				case <-time.After(125 * time.Millisecond):
				}
				if c := pool.Active(); c != nil && pathIsDirect(c.Path()) {
					return
				}
			}
			if fresh := source.Bootstrap(race, opts.FetchRoutes); fresh != nil && race.Err() == nil {
				if opts.SaveRoutes != nil {
					_ = opts.SaveRoutes(race, *fresh)
				}
				addRoutes(*fresh)
			}
		})
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); group.release("*"); pool.Seal(); stop(); close(finished) }()
	select {
	case <-ctx.Done():
		pool.Close()
		return nil, ctx.Err()
	case <-pool.Ready():
	case <-finished:
		if pool.Active() == nil {
			if failure == nil {
				failure = errors.New("设备未确认可用路径")
			}
			pool.Close()
			return nil, failure
		}
	}
	if opts.FetchRoutes != nil {
		go func() {
			tick := time.NewTicker(30 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-life.Done():
					return
				case <-tick.C:
				}
				if !source.NeedsRenewal(time.Now()) {
					continue
				}
				refresh, cancel := context.WithTimeout(life, qroute.StageTimeout)
				fresh, err := opts.FetchRoutes(refresh)
				cancel()
				if err == nil {
					source.Store(&fresh)
				}
			}
		}()
	}
	return &Client{routes: pool}, nil
}

func pathIsDirect(path string) bool { return len(path) >= 3 && path[:3] == "P2P" }
