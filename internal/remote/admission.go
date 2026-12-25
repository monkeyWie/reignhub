package remote

import (
	"strings"
	"sync"

	"github.com/monkeyWie/reignhub/internal/control"
)

type admissionLane uint8

const (
	laneProbe admissionLane = iota
	laneTerminalCtrl
	laneTerminalRead
	laneInteractive
	laneQuery
	laneWatch
	laneHistory
	laneAttachment
	lanePreview
	laneDeviceLink
	laneCount
)

type laneLimits struct {
	peer        int
	perProvider int
	host        int
}

var defaultLaneLimits = [laneCount]laneLimits{
	laneProbe:        {peer: 8, host: 64},
	laneTerminalCtrl: {peer: 16, host: 64},
	laneTerminalRead: {peer: 16, host: 64},
	laneInteractive:  {peer: 64, perProvider: 32, host: 256},
	laneQuery:        {peer: 64, perProvider: 16, host: 256},
	laneWatch:        {peer: 512, host: 2048},
	laneHistory:      {peer: 16, perProvider: 8, host: 32},
	laneAttachment:   {peer: 16, host: 32},
	lanePreview:      {peer: 48, host: 96},
	laneDeviceLink:   {peer: 16, host: 32},
}

const watchReplacementGrace = 16

func laneForRequest(req control.Request) admissionLane {
	switch req.Method {
	case "network", "peer.select", "peer.info":
		return laneProbe
	case "terminal.read":
		return laneTerminalRead
	case "watch":
		if req.Probe {
			return laneQuery
		}
		return laneWatch
	case control.AgentActivityWatch:
		return laneWatch
	case "transcript":
		return laneHistory
	case "attachment.resolve":
		return laneQuery
	case "send", "steer", "decide", "interrupt", "create", "session.createMatched",
		"queue.add", "queue.remove", "queue.resume", "quota.schedule", "quota.cancel", "composer.configure",
		"session.rename", "session.fork", "session.detach", "session.delete",
		"project.save", "project.sync", "directory.create", "directory.workspace":
		return laneInteractive
	}
	switch {
	case strings.HasPrefix(req.Method, "terminal."):
		return laneTerminalCtrl
	case strings.HasPrefix(req.Method, "attachment."):
		return laneAttachment
	case strings.HasPrefix(req.Method, "preview."):
		return lanePreview
	case strings.HasPrefix(req.Method, "deviceLink."):
		return laneDeviceLink
	default:
		return laneQuery
	}
}

// hostAdmission enforces host-wide caps across all authenticated controller
// connections so expensive resources remain bounded when multiple peers connect.
type hostAdmission struct {
	mu     sync.Mutex
	active [laneCount]int
}

func (h *hostAdmission) tryAcquire(lane admissionLane, grace int) bool {
	if h == nil {
		return true
	}
	limit := defaultLaneLimits[lane].host + grace
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.active[lane] >= limit {
		return false
	}
	h.active[lane]++
	return true
}

func (h *hostAdmission) release(lane admissionLane) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.active[lane] > 0 {
		h.active[lane]--
	}
	h.mu.Unlock()
}

func (h *hostAdmission) count(lane admissionLane) int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active[lane]
}

// peerAdmission isolates workloads per connection and isolates slow Agents
// through per-provider caps without sharing a small global slot pool.
type peerAdmission struct {
	host       *hostAdmission
	mu         sync.Mutex
	active     [laneCount]int
	byProvider [laneCount]map[string]int
}

func newPeerAdmission(host *hostAdmission) *peerAdmission {
	return &peerAdmission{host: host}
}

func (p *peerAdmission) acquire(req control.Request, replacingWatch bool) (func(), bool) {
	lane := laneForRequest(req)
	limits := defaultLaneLimits[lane]
	grace := 0
	if lane == laneWatch && replacingWatch {
		grace = watchReplacementGrace
	}
	provider := ""
	if limits.perProvider > 0 {
		provider = req.Provider
	}

	p.mu.Lock()
	if p.active[lane] >= limits.peer+grace {
		p.mu.Unlock()
		return nil, false
	}
	if provider != "" && p.byProvider[lane][provider] >= limits.perProvider {
		p.mu.Unlock()
		return nil, false
	}
	if !p.host.tryAcquire(lane, grace) {
		p.mu.Unlock()
		return nil, false
	}
	p.active[lane]++
	if provider != "" {
		if p.byProvider[lane] == nil {
			p.byProvider[lane] = make(map[string]int)
		}
		p.byProvider[lane][provider]++
	}
	p.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if p.active[lane] > 0 {
				p.active[lane]--
			}
			if provider != "" {
				if n := p.byProvider[lane][provider]; n <= 1 {
					delete(p.byProvider[lane], provider)
				} else {
					p.byProvider[lane][provider] = n - 1
				}
			}
			p.mu.Unlock()
			p.host.release(lane)
		})
	}, true
}
