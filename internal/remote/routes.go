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
	var directMu sync.Mutex
	knownDirect := append([]packet.Endpoint(nil), direct...)
	remember := opts.RememberAddresses
	opts.RememberAddresses = func(endpoints []packet.Endpoint) {
		if len(endpoints) > 0 {
			directMu.Lock()
			knownDirect = append([]packet.Endpoint(nil), endpoints[:min(len(endpoints), 8)]...)
			directMu.Unlock()
		}
		if remember != nil {
			remember(endpoints)
		}
	}

	source := &relay.RouteCredentials{Initial: make(chan *relay.Routes, 1)}
	source.Store(&cached)
	opts.Credentials = source
	opts.logicalID = relay.ID()
	if opts.Progress == nil {
		opts.Progress = qroute.Observer(ctx)
	}
	skipService := connectivity.SkipService(ctx)

	var pool *qroute.PathPool[*Client]
	runRace := func(race context.Context, directOnly bool, initial bool) error {
		raceStart := time.Now()
		group := &signalGroup{life: pool.Context()}
		if initial {
			group.credentials = source
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var failure error
		seen := map[string]bool{}

		directMu.Lock()
		currentDirect := append([]packet.Endpoint(nil), knownDirect...)
		directMu.Unlock()
		currentRoutes := cached
		if loaded := source.Load(); loaded != nil {
			currentRoutes = *loaded
		}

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
				// Race P2P, native relay nodes and the official WebSocket relay
				// in parallel so every available route competes during initial
				// selection. Only give saved direct addresses a brief head start
				// so same-LAN links avoid unnecessary relay dials.
				var delay time.Duration
				if via != "direct" && len(currentDirect) > 0 && !opts.RelayOnly {
					delay = 100 * time.Millisecond
				}
				if wait := delay - time.Since(raceStart); wait > 0 {
					timer := time.NewTimer(wait)
					select {
					case <-race.Done():
						timer.Stop()
						finish(race.Err())
						return
					case <-timer.C:
					}
					if active := pool.Active(); active != nil && pathIsDirect(active.Path()) {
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
		if !directOnly && !skipService {
			start("signal/relay", "Relay · WebSocket", "service", p.Relay, relayOpts, func(ctx context.Context, mode Options) (*Client, error) {
				return group.connect(ctx, p, mode)
			})
		}
		directModes := map[string]Options{}
		if !opts.RelayOnly {
			for _, name := range packet.DirectChannels() {
				if name == packet.QUIC && (opts.DisableQUIC || opts.DisableNative) || name == packet.TCP && opts.DisableTCP || name == packet.WebRTC && opts.DisableWebRTC {
					continue
				}
				mode := opts
				mode.directOnly = true
				mode.DisableQUIC = name != packet.QUIC
				mode.DisableTCP = name != packet.TCP
				mode.DisableWebRTC = name != packet.WebRTC
				directModes[name] = mode
				if skipService {
					continue
				}
				mode.channel = name
				start("signal/"+name, "P2P · "+name, "service", p.Relay, mode, func(ctx context.Context, mode Options) (*Client, error) {
					return group.connect(ctx, p, mode)
				})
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
						return connectPaired(ctx, p, mode, device, e, network, node)
					})
				}
			}
			if !opts.RelayOnly {
				for _, e := range currentDirect[:min(len(currentDirect), 8)] {
					add(e, nil)
				}
			}
			for _, n := range routes.Nodes() {
				if n.Host != p.Host || n.Device != device || n.Role != "client" {
					continue
				}
				if !directOnly {
					add(n.Endpoint, n)
				}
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
					start("node/"+n.Pin+"/"+name, "P2P · "+name, "node", nodeAddress, mode, func(ctx context.Context, mode Options) (*Client, error) {
						return connectPaired(ctx, p, mode, device, n.Endpoint, "", n)
					})
				}
			}
		}
		addRoutes(currentRoutes)
		if opts.FetchRoutes != nil && !skipService && initial {
			wg.Go(func() {
				if len(currentDirect) > 0 {
					select {
					case <-race.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
					if c := pool.Active(); c != nil && pathIsDirect(c.Path()) {
						if len(currentRoutes.Nodes()) > 0 {
							return
						}
						// Direct won before signaling opened; fetch and persist
						// relay enrollments once for future off-LAN/offline recovery.
						if fresh, err := opts.FetchRoutes(race); err == nil && race.Err() == nil {
							source.Store(&fresh)
							if opts.SaveRoutes != nil {
								_ = opts.SaveRoutes(race, fresh)
							}
						}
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
		wg.Wait()
		group.release("*")
		return failure
	}

	pathOps := qroute.PathOps[*Client]{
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
		Name:   (*Client).Path,
		Probe: func(ctx context.Context, c *Client) error {
			err := c.Call(ctx, control.Request{Method: "network"}, nil)
			return control.PeerProbeError(err)
		},
		Select: func(ctx context.Context, c *Client, g uint64) error {
			raw, _ := json.Marshal(g)
			return c.Call(ctx, control.Request{Method: "peer.select", Params: raw}, nil)
		},
		Close:      func(c *Client) { c.Close() },
		NetworkKey: NetworkKey,
	}
	if !opts.RelayOnly {
		pathOps.Recover = func(raceCtx context.Context, directOnly bool) {
			_ = runRace(raceCtx, directOnly, false)
		}
	}
	pool = qroute.NewPathPool(ctx, pathOps)
	life := pool.Context()
	race, stop := context.WithTimeout(life, qroute.StageTimeout)

	var failure error
	finished := make(chan struct{})
	go func() {
		failure = runRace(race, false, true)
		pool.Seal()
		stop()
		close(finished)
	}()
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
	return &Client{routes: pool}, nil
}

func pathIsDirect(path string) bool { return len(path) >= 3 && path[:3] == "P2P" }
