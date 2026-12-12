package remote

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/relay"
)

// A logical race shares one service admission. Each channel still owns its
// keys, replay counters, candidates, pending RPCs and probe measurements.
type signalGroup struct {
	life         context.Context
	dial         sync.Once
	ws           *websocket.Conn
	welcome      relay.Frame
	err          error
	mu           sync.Mutex
	peers        map[string]*wire
	credentials  *relay.RouteCredentials
	sealed, lost bool
}

func (g *signalGroup) connect(ctx context.Context, p Pairing, o Options) (*Client, error) {
	g.dial.Do(func() {
		g.ws, g.welcome, g.err = dialSignal(ctx, p, "client", connectivity.StageTimeout)
		if g.err == nil {
			g.credentials.Push(g.welcome.RoutePlan)
			g.peers = make(map[string]*wire)
			go g.read(o.Progress)
		}
	})
	if g.err != nil {
		return nil, g.err
	}
	if o.RelayOnly && !g.welcome.AllowRelay {
		return nil, errors.New("当前服务未提供中继权限")
	}
	peer := g.welcome.Peer
	if o.channel != "" {
		peer += "/" + o.channel
	}
	o.group = g
	c, err := newClientPeer(g.ws, peer, p, o)
	if err != nil {
		return nil, err
	}
	w := c.wire
	w.relayLink = &relayLink{}
	g.mu.Lock()
	if g.lost || g.life.Err() != nil {
		g.mu.Unlock()
		c.Close()
		return nil, errors.New("信令连接已断开")
	}
	g.peers[o.channel] = w
	g.mu.Unlock()
	go func() {
		<-w.ctx.Done()
		close(c.done)
		g.release(o.channel)
	}()
	if o.RelayOnly {
		go w.relayLink.run(connectivity.WithProgress(w.ctx, o.Progress), p, "client", peer, nil)
	}
	return c.verifyCandidate(ctx, o, g.welcome.AllowRelay && !o.directOnly)
}

// Seal only after all scheduled attempts have had a chance to register.
func (g *signalGroup) release(channel string) {
	g.mu.Lock()
	if channel == "*" {
		g.sealed = true
	} else {
		delete(g.peers, channel)
	}
	closeSocket := g.sealed && len(g.peers) == 0 && g.ws != nil
	g.mu.Unlock()
	if closeSocket {
		g.ws.CloseNow()
	}
}
func (g *signalGroup) read(progress func(connectivity.Progress)) {
	ctx, cancel := context.WithCancel(g.life)
	defer cancel()
	defer g.ws.CloseNow()
	heartbeat := newSocketHeartbeat()
	heartbeat.skipRenew = func() bool { return g.welcome.IdleSignal }
	go heartbeat.run(ctx, g.ws, true, progress)
	for {
		_, raw, err := g.ws.Read(ctx)
		if err != nil {
			g.mu.Lock()
			g.lost = true
			for _, w := range g.peers {
				w.signalLost.Store(true)
				if !w.hasDirectPath() {
					w.cancel()
				}
			}
			g.mu.Unlock()
			return
		}
		heartbeat.received()
		var f relay.Frame
		if json.Unmarshal(raw, &f) != nil || f.Peer != g.welcome.Peer {
			continue
		}
		if f.Kind == "lease" {
			g.credentials.Push(f.RoutePlan)
			continue
		}
		g.mu.Lock()
		w := g.peers[f.Channel]
		g.mu.Unlock()
		if w != nil && (f.Kind == "hello" || f.Kind == "signal" || f.Kind == "chunk" || f.Kind == "data") {
			w.receive(f)
		}
	}
}
