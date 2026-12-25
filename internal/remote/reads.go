package remote

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/transport"
)

const maxPendingReads = 1024

type hostRead struct {
	stop     context.CancelFunc
	watch    string
	replaced atomic.Bool
}
type hostReads struct {
	mu      sync.Mutex
	pending map[string]*hostRead
	watches map[string]string
}

// watchKey scopes persistent subscriptions by session and purpose so a single
// peer can hold distinct live-view, lifecycle, single-turn and Agent
// activity watches without cancelling unrelated streams or immediate write-access probes.
func watchKey(req control.Request) string {
	switch req.Method {
	case control.AgentActivityWatch:
		return "agentActivity"
	case "watch":
		if req.Probe {
			return ""
		}
		if req.Lifecycle {
			return "lifecycle\x00" + req.Provider + "\x00" + req.Session
		}
		if req.Turn != "" {
			return "turn\x00" + req.Provider + "\x00" + req.Session + "\x00" + req.Turn
		}
		return "session\x00" + req.Provider + "\x00" + req.Session
	default:
		return ""
	}
}

func (r *hostReads) hasWatch(req control.Request) bool {
	key := watchKey(req)
	if key == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.watches[key]
	return id != "" && r.pending[id] != nil
}

func (r *hostReads) add(req control.Request, stop context.CancelFunc) (*hostRead, bool) {
	if !control.CancellableRead(req.Method) && req.Method != "deviceLink.exec" {
		return nil, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]*hostRead{}
		r.watches = map[string]string{}
	}
	if r.pending[req.ID] != nil {
		return nil, false
	}
	v := &hostRead{stop: stop, watch: watchKey(req)}
	if v.watch != "" {
		oldID := r.watches[v.watch]
		if old := r.pending[oldID]; old != nil {
			old.replaced.Store(true)
			old.stop()
			delete(r.pending, oldID)
		}
	}
	if len(r.pending) >= maxPendingReads {
		return nil, false
	}
	if v.watch != "" {
		r.watches[v.watch] = req.ID
	}
	r.pending[req.ID] = v
	return v, true
}

func (r *hostReads) remove(id string, v *hostRead) {
	if v == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending[id] == v {
		delete(r.pending, id)
	}
	if v.watch != "" && r.watches[v.watch] == id {
		delete(r.watches, v.watch)
	}
}

func (r *hostReads) cancel(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v := r.pending[id]; v != nil {
		v.stop()
	}
}

func (r *hostReads) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

func (w *wire) discardResponse(request string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, a := range w.chunks {
		if a.request == request {
			w.chunkBytes -= a.size
			delete(w.chunks, id)
		}
	}
}

func (c *Client) cancelRead(r control.Request) {
	if (!control.CancellableRead(r.Method) && r.Method != "deviceLink.exec") || c.wire.ctx.Err() != nil {
		return
	}
	go func() {
		ctx, stop := context.WithTimeout(c.wire.ctx, 3*time.Second)
		defer stop()
		cancelID := relay.ID()
		raw, _ := json.Marshal(control.Request{ID: cancelID, Method: control.CancelRead, Cancel: r.ID, Provider: r.Provider, Session: r.Session})
		_ = c.wire.sendContext(transport.WithRequest(ctx, control.CancelRead, cancelID), cancelID, raw)
	}()
}
