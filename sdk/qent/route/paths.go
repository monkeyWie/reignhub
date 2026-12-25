// Package route ranks verified end-to-end connections to one device.
package route

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

type PathOps[T comparable] struct {
	Standby func(context.Context, T)
	Mapping func(T, string) Mapping
	Name    func(T) string
	Signal  func(T) string // Empty for peers established independently of the control server.
	Probe   func(context.Context, T) error
	Select  func(context.Context, T, uint64) error
	Closed  func(T) bool
	Close   func(T)
	// Recover starts a bounded replacement or P2P upgrade race into this pool.
	// When directOnly is true, the caller only tries direct/P2P routes while
	// leaving the active relay undisturbed. Recover must return once every
	// attempt in that round finishes or ctx is canceled.
	Recover func(ctx context.Context, directOnly bool)
	// NetworkKey optionally returns a lightweight fingerprint of local network
	// interfaces. A change immediately triggers health checks and upgrades.
	NetworkKey func() string
}

const (
	selectionWindow     = 30 * time.Second
	initialUpgradeDelay = 30 * time.Second
	maxUpgradeDelay     = 5 * time.Minute
	networkCheckPeriod  = 3 * time.Second
)

type pathSample struct {
	calls             int
	draining          bool
	latency           time.Duration
	failures, samples int
	name, candidate   string
}
type PathPool[T comparable] struct {
	ctx             context.Context
	cancel          context.CancelFunc
	ops             PathOps[T]
	mu, selection   sync.Mutex
	paths           map[T]pathSample
	nodes           ProbeNodes
	addresses       CandidateAddresses
	candidates      map[string]routeCandidate
	pending         map[string]int // Dial counts by transport, including completed attempts.
	signalAttempted bool
	signalDials     int
	active          T
	generation      uint64
	windowGen       uint64
	sealed          bool
	used            time.Time
	ready           chan struct{}
	recovered       chan struct{}
	selectionEnd    time.Time
	selectionTimer  *time.Timer
	settled         bool
	recovering      bool
	recoveryFails   int
	upgradeDelay    time.Duration
	nextUpgrade     time.Time
	lastNetwork     string
	lastNetCheck    time.Time
	wake            chan struct{}
}

func NewPathPool[T comparable](parent context.Context, ops PathOps[T]) *PathPool[T] {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	p := &PathPool[T]{ctx: ctx, cancel: cancel, ops: ops, paths: map[T]pathSample{}, candidates: map[string]routeCandidate{}, pending: map[string]int{}, ready: make(chan struct{}), wake: make(chan struct{}, 1)}
	if ops.NetworkKey != nil {
		p.lastNetwork = ops.NetworkKey()
		p.lastNetCheck = time.Now()
	}
	go p.monitor()
	return p
}
func (p *PathPool[T]) Context() context.Context { return p.ctx }
func (p *PathPool[T]) Ready() <-chan struct{}   { return p.ready }
func (p *PathPool[T]) Active() T                { p.mu.Lock(); defer p.mu.Unlock(); return p.active }
func (p *PathPool[T]) Recovering() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recovering && p.ctx.Err() == nil
}

// AcquireContext behaves like Acquire, but waits for an in-flight automatic
// recovery round if the active path just dropped. It never replays an already
// sent request; callers acquire before writing any bytes.
func (p *PathPool[T]) AcquireContext(ctx context.Context) (T, func()) {
	for {
		c, release := p.Acquire()
		var zero T
		if c != zero {
			return c, release
		}
		p.mu.Lock()
		wait := p.recovered
		recovering := p.recovering && p.ctx.Err() == nil
		p.mu.Unlock()
		if !recovering || wait == nil {
			return zero, func() {}
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return zero, func() {}
		case <-p.ctx.Done():
			return zero, func() {}
		}
	}
}

// Acquire keeps the selected peer alive until this call has consumed its reply.
func (p *PathPool[T]) Acquire() (T, func()) {
	p.mu.Lock()
	c := p.active
	s, ok := p.paths[c]
	if !ok {
		p.mu.Unlock()
		return c, func() {}
	}
	p.used = time.Now()
	s.calls++
	p.paths[c] = s
	p.mu.Unlock()
	return c, func() {
		p.mu.Lock()
		s, ok := p.paths[c]
		if !ok {
			p.mu.Unlock()
			return
		}
		s.calls--
		retire := s.draining && s.calls == 0
		if retire {
			delete(p.paths, c)
		} else {
			p.paths[c] = s
		}
		p.mu.Unlock()
		if retire {
			p.ops.Close(c)
		}
	}
}

// finishSelection serializes with peer.select so local and remote agree on
// the winner. Calls already sent on older paths own those peers until return.
func (p *PathPool[T]) finishSelectionGen(gen uint64) {
	p.selection.Lock()
	p.mu.Lock()
	if gen != p.windowGen || p.ctx.Err() != nil {
		p.mu.Unlock()
		p.selection.Unlock()
		return
	}
	p.settled = true
	var idle []T
	for peer, s := range p.paths {
		if peer == p.active {
			continue
		}
		if d, ok := p.candidates[s.candidate]; ok && s.failures < 2 {
			d.retired = true
			p.candidates[s.candidate] = d
		}
		if s.calls == 0 {
			delete(p.paths, peer)
			idle = append(idle, peer)
		} else {
			s.draining = true
			p.paths[peer] = s
		}
	}
	if active, ok := p.paths[p.active]; ok && active.failures < 2 && pathClass(active.name) == 1 && p.ops.Recover != nil && !p.recovering && p.nextUpgrade.IsZero() {
		if p.upgradeDelay == 0 {
			p.upgradeDelay = initialUpgradeDelay
		}
		p.nextUpgrade = time.Now().Add(p.upgradeDelay)
	}
	p.mu.Unlock()
	p.selection.Unlock()
	for _, peer := range idle {
		p.ops.Close(peer)
	}
}

func (p *PathPool[T]) startRecoveryLocked(directOnly bool) bool {
	if p.ctx.Err() != nil || p.ops.Recover == nil || p.recovering {
		return false
	}
	p.recovering = true
	p.settled = false
	p.nextUpgrade = time.Time{}
	if p.selectionTimer != nil {
		p.selectionTimer.Stop()
	}
	p.windowGen++
	winGen := p.windowGen
	p.selectionEnd = time.Now().Add(selectionWindow)
	p.selectionTimer = time.AfterFunc(selectionWindow, func() { p.finishSelectionGen(winGen) })
	if p.recovered == nil {
		p.recovered = make(chan struct{})
	}
	go func() {
		raceCtx, cancel := context.WithTimeout(p.ctx, StageTimeout)
		defer cancel()
		p.ops.Recover(raceCtx, directOnly)
		p.finishRecovery(directOnly, winGen)
	}()
	return true
}

func (p *PathPool[T]) finishRecovery(directOnly bool, winGen uint64) {
	p.mu.Lock()
	if p.ctx.Err() != nil || p.windowGen != winGen {
		p.mu.Unlock()
		return
	}
	p.recovering = false
	if p.recovered != nil {
		close(p.recovered)
		p.recovered = nil
	}
	activeSample, hasActive := p.paths[p.active]
	activeClass := 0
	if hasActive && activeSample.failures < 2 {
		activeClass = pathClass(activeSample.name)
	}
	settleNow := false
	if directOnly {
		if activeClass >= 2 {
			p.upgradeDelay = initialUpgradeDelay
			p.nextUpgrade = time.Time{}
		} else if activeClass == 1 {
			if p.upgradeDelay == 0 {
				p.upgradeDelay = initialUpgradeDelay
			} else {
				p.upgradeDelay = min(maxUpgradeDelay, p.upgradeDelay*2)
			}
			p.nextUpgrade = time.Now().Add(p.upgradeDelay)
			settleNow = len(p.paths) <= 1
		}
	} else {
		if activeClass > 0 {
			p.recoveryFails = 0
			if activeClass == 1 {
				p.upgradeDelay = initialUpgradeDelay
				p.nextUpgrade = time.Time{}
			}
		} else {
			p.recoveryFails++
		}
	}
	p.mu.Unlock()
	if settleNow {
		p.finishSelectionGen(winGen)
	}
	p.Check()
}

func (p *PathPool[T]) ObserveDial(id string, next func(Progress)) func(Progress) {
	return func(event Progress) {
		if event.Stage == "address" {
			event.Address.dial = id
			p.addresses.Observe(event.Address, next)
			return
		}
		p.nodes.Observe(event)
		if next != nil {
			next(event)
		}
	}
}

// BeginDial records a route before any socket or ICE candidates are available.
func (p *PathPool[T]) BeginDial(id, name, via, address string) func(error) {
	p.mu.Lock()
	endpoint := NodeAddress(address)
	usesSignal := via == "service"
	p.candidates[id] = routeCandidate{path: name, via: via, endpoint: endpoint, pending: true}
	p.pending[name]++
	if usesSignal {
		p.signalAttempted = true
		p.signalDials++
	}
	p.mu.Unlock()
	report := func(state, detail string) {
		if observe := Observer(p.ctx); observe != nil {
			observe(Progress{ID: id, Stage: "candidate", Path: name, Via: via, Endpoint: endpoint, Message: name, State: state, Detail: detail})
		}
	}
	report("running", "")
	return func(err error) {
		p.mu.Lock()
		c := p.candidates[id]
		c.pending = false
		p.candidates[id] = c
		p.pending[name]--
		if usesSignal {
			p.signalDials--
		}
		p.mu.Unlock()
		if err != nil {
			report("warning", err.Error())
		} else {
			report("success", "")
		}
	}
}

// Diagnostics reads the same verified peers used for selection, without probing.
func (p *PathPool[T]) Diagnostics() (T, map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	addresses, byDial := p.addresses.SnapshotsByDial()
	details := make(map[string]map[string]any, len(p.candidates))
	for id, c := range p.candidates {
		state := "unavailable"
		if c.retired {
			state = "stopped"
		} else if c.pending {
			state = "connecting"
		}
		details[id] = map[string]any{"path": c.path, "endpoint": c.endpoint, "via": c.via, "state": state}
		if rows := byDial[id]; len(rows) > 0 {
			details[id]["candidateAddresses"] = rows
		}
	}
	paths := map[string]any{}
	for name, count := range p.pending {
		paths[name] = "unavailable"
		if count > 0 {
			paths[name] = "connecting"
		}
	}
	signal := ""
	if p.signalDials > 0 {
		signal = "connecting"
	} else if p.signalAttempted {
		signal = "disconnected"
	}
	for _, c := range p.candidates {
		if c.retired && paths[c.path] == "unavailable" {
			paths[c.path] = "stopped"
		}
	}
	for peer, sample := range p.paths {
		if sample.draining {
			continue
		}
		if p.ops.Closed != nil && p.ops.Closed(peer) {
			continue
		}
		if p.ops.Signal != nil && p.ops.Signal(peer) == "connected" {
			signal = "connected"
		}
		name := p.ops.Name(peer)
		if pathClass(name) == 0 {
			continue
		}
		if sample.failures >= 2 {
			if paths[name] == nil {
				paths[name] = "unavailable"
			}
			continue
		}
		if d := details[sample.candidate]; d != nil {
			d["state"] = "standby"
			if peer == p.active {
				d["state"] = "active"
			}
			d["path"] = name
			if p.ops.Mapping != nil && strings.HasPrefix(name, "P2P · ") {
				p.ops.Mapping(peer, name).Describe(d)
			}
			if sample.name == name && sample.latency > 0 {
				d["latencyMs"] = max(int64(1), sample.latency.Round(time.Millisecond).Milliseconds())
			}
		}
		if peer == p.active {
			paths[name] = "active"
		} else if paths[name] != "active" {
			paths[name] = "standby"
		}
	}
	rows := make([]map[string]any, 0, len(details))
	for _, d := range details {
		rows = append(rows, d)
	}
	return p.active, map[string]any{"paths": paths, "signal": signal, "routes": rows, "probeNodes": p.nodes.Snapshot(), "candidateAddresses": addresses}
}

// Seal records the completion of the initial dial race. A late candidate can
// still rescue the connection until every outstanding setup has finished.
func (p *PathPool[T]) Seal() { p.mu.Lock(); p.sealed = true; p.mu.Unlock(); p.Check() }
func (p *PathPool[T]) Check() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}
func (p *PathPool[T]) Add(ctx context.Context, c T, latency time.Duration) {
	p.AddRoute(ctx, c, latency, "")
}
func (p *PathPool[T]) AddRoute(ctx context.Context, c T, latency time.Duration, id string) {
	p.mu.Lock()
	if p.ctx.Err() != nil || (!p.recovering && !p.selectionEnd.IsZero() && !time.Now().Before(p.selectionEnd)) {
		p.mu.Unlock()
		p.ops.Close(c)
		return
	}
	if p.ops.Signal != nil && p.ops.Signal(c) != "" {
		p.signalAttempted = true
	}
	p.paths[c] = pathSample{name: p.ops.Name(c), candidate: id, latency: latency, samples: 1}
	p.mu.Unlock()
	p.choose(ctx)
	p.Check()
}
func pathClass(name string) int {
	if strings.HasPrefix(name, "P2P") {
		return 2
	}
	if strings.HasPrefix(name, "Relay") {
		return 1
	}
	return 0
}
func (s pathSample) timeout() time.Duration {
	return min(StageTimeout, max(ResumeTimeout, 3*s.latency))
}

func relayTier(name string) int {
	switch name {
	case "Relay · QUIC":
		return 3
	case "Relay · TCP":
		return 2
	case "Relay · WSS":
		return 1
	default:
		return 0
	}
}

func (s pathSample) prefers(old pathSample) bool {
	rank, prior := pathClass(s.name), pathClass(old.name)
	if rank == 0 || s.failures >= 2 {
		return false
	}
	if prior == 0 || old.failures >= 2 {
		return true
	}
	if rank != prior {
		return rank > prior
	}
	margin := max(12*time.Millisecond, old.latency/5)
	if rank == 2 && s.name == "P2P · QUIC" && old.name == "P2P · WebRTC" && s.samples >= 1 && s.latency > 0 &&
		(old.latency == 0 || s.latency <= old.latency+margin) {
		return true
	}
	if rank == 1 && relayTier(s.name) > relayTier(old.name) && s.samples >= 1 && s.latency > 0 &&
		(old.latency == 0 || s.latency <= old.latency+margin) {
		return true
	}
	return s.samples >= 2 && s.latency > 0 && old.latency-s.latency > margin
}

func betterStandby(a, b pathSample) bool {
	if pathClass(a.name) != pathClass(b.name) {
		return pathClass(a.name) > pathClass(b.name)
	}
	if a.latency > 0 && b.latency > 0 {
		margin := max(12*time.Millisecond, min(a.latency, b.latency)/5)
		if a.latency+margin < b.latency {
			return true
		}
		if b.latency+margin < a.latency {
			return false
		}
	}
	if pathClass(a.name) == 2 && (a.name == "P2P · QUIC") != (b.name == "P2P · QUIC") {
		return a.name == "P2P · QUIC"
	}
	if pathClass(a.name) == 1 && relayTier(a.name) != relayTier(b.name) {
		return relayTier(a.name) > relayTier(b.name)
	}
	return a.latency < b.latency
}
func (p *PathPool[T]) choose(ctx context.Context) {
	p.selection.Lock()
	defer p.selection.Unlock()
	for ctx.Err() == nil && p.ctx.Err() == nil {
		p.mu.Lock()
		deadline := p.selectionEnd
		if !deadline.IsZero() && !time.Now().Before(deadline) && !p.settled {
			p.mu.Unlock()
			return
		}
		previous := p.active
		best := previous
		current := p.paths[previous]
		sample := current
		for c, s := range p.paths {
			// Apply the switching margin against the active path once. Ranking
			// two eligible standbys must not depend on map iteration order.
			if s.draining || c == previous || !s.prefers(current) {
				continue
			}
			if best == previous || betterStandby(s, sample) {
				best, sample = c, s
			}
		}
		if best == previous {
			// Even an open socket can lose its peer. Withdraw an unresponsive
			// route if no usable standby can take over.
			if current.failures >= 2 {
				var zero T
				p.active = zero
			}
			p.mu.Unlock()
			return
		}
		budget := sample.timeout()
		if !deadline.IsZero() && !p.settled {
			budget = min(budget, time.Until(deadline))
		}
		p.mu.Unlock()
		p.generation++
		selectCtx, cancel := context.WithTimeout(ctx, budget)
		err := p.ops.Select(selectCtx, best, p.generation)
		cancel()
		p.mu.Lock()
		if p.ctx.Err() != nil {
			p.mu.Unlock()
			return
		}
		if _, exists := p.paths[best]; !exists {
			p.mu.Unlock()
			continue
		}
		if err == nil {
			p.active = best
			if p.recovered != nil {
				close(p.recovered)
				p.recovered = nil
			}
			if pathClass(sample.name) >= 2 {
				p.upgradeDelay = initialUpgradeDelay
				p.nextUpgrade = time.Time{}
			}
			if p.selectionEnd.IsZero() {
				winGen := p.windowGen
				p.selectionEnd = time.Now().Add(selectionWindow)
				p.selectionTimer = time.AfterFunc(selectionWindow, func() { p.finishSelectionGen(winGen) })
				close(p.ready)
			}
			p.mu.Unlock()
			var zero T
			if p.ops.Standby != nil && previous != zero && pathClass(current.name) == 1 {
				go func() {
					ctx, stop := context.WithTimeout(p.ctx, 3*time.Second)
					defer stop()
					p.ops.Standby(ctx, previous)
				}()
			}
			return
		}
		// Try the next verified peer even when the fastest admission is rejected.
		sample = p.paths[best]
		sample.failures = 2
		p.paths[best] = sample
		p.mu.Unlock()
	}
}

// Compare verified alternatives during selection. Once settled, check the
// retained peer on use, path changes, or an explicit connectivity hint.
func (p *PathPool[T]) monitor() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last, lastRanking time.Time
	for {
		forced := false
		select {
		case <-p.ctx.Done():
			return
		case <-p.wake:
			forced = true
		case <-tick.C:
		}
		p.mu.Lock()
		netChanged := false
		if p.ops.NetworkKey != nil && (forced || time.Since(p.lastNetCheck) >= networkCheckPeriod) {
			p.lastNetCheck = time.Now()
			if cur := p.ops.NetworkKey(); cur != "" {
				if p.lastNetwork != "" && cur != p.lastNetwork {
					netChanged = true
					p.recoveryFails = 0
				}
				p.lastNetwork = cur
			}
		}
		peers := make([]T, 0, len(p.paths))
		changed := false
		repeat := false
		hasHealthy := false
		for c, s := range p.paths {
			if s.draining {
				continue
			}
			if p.ops.Closed != nil && p.ops.Closed(c) {
				delete(p.paths, c)
				if c == p.active {
					var zero T
					p.active = zero
					changed = true
				}
				continue
			}
			name := p.ops.Name(c)
			if s.name != name {
				changed = true
				s.name = name
				s.samples = 0
				s.latency = 0
				p.paths[c] = s
			}
			if name != "Disconnected" {
				peers = append(peers, c)
				repeat = repeat || s.failures == 1 || s.samples == 0
				if pathClass(name) > 0 && s.failures < 2 {
					hasHealthy = true
				}
			} else {
				s.name = name
				p.paths[c] = s
			}
		}
		if p.ops.Recover != nil && p.sealed && !p.recovering {
			activeSample, activeOK := p.paths[p.active]
			activeClass := 0
			if activeOK && activeSample.failures < 2 {
				activeClass = pathClass(activeSample.name)
			}
			switch {
			case !hasHealthy && p.recoveryFails == 0:
				p.startRecoveryLocked(false)
			case p.settled && activeClass == 1 && (netChanged || (!p.nextUpgrade.IsZero() && !time.Now().Before(p.nextUpgrade))):
				if netChanged {
					p.upgradeDelay = initialUpgradeDelay
				}
				p.startRecoveryLocked(true)
			}
		}
		rank := forced || netChanged || changed || repeat || len(peers) > 1 && time.Since(lastRanking) >= 8*time.Second
		need := rank
		if !rank && p.used.After(last) && time.Since(last) >= 10*time.Second {
			// A single half-open path has no standby to trigger ranking.
			// Verify just the in-use route between full ranking rounds.
			if active, ok := p.paths[p.active]; ok && pathClass(active.name) > 0 {
				peers = []T{p.active}
				need = true
			}
		}
		retire := p.sealed && len(p.paths) == 0 && !p.recovering
		p.mu.Unlock()
		if retire {
			p.Close()
			return
		}
		if !need {
			continue
		}
		if changed {
			p.choose(p.ctx)
		}
		last = time.Now()
		if rank {
			lastRanking = last
		}
		var probes sync.WaitGroup
		for _, c := range peers {
			probes.Go(func() {
				before := time.Now()
				p.mu.Lock()
				sample, present := p.paths[c]
				if !present || sample.draining {
					p.mu.Unlock()
					return
				}
				budget := sample.timeout()
				if !p.settled && c != p.active && !p.selectionEnd.IsZero() {
					budget = min(budget, time.Until(p.selectionEnd))
				}
				p.mu.Unlock()
				if budget <= 0 {
					return
				}
				ctx, cancel := context.WithTimeout(p.ctx, budget)
				err := p.ops.Probe(ctx, c)
				cancel()
				p.mu.Lock()
				s, ok := p.paths[c]
				if ok {
					s.name = p.ops.Name(c)
					if err == nil {
						elapsed := time.Since(before)
						if s.latency == 0 {
							s.latency = elapsed
						} else {
							s.latency = (s.latency + elapsed) / 2
						}
						s.samples++
						s.failures = 0
					} else {
						s.failures++
					}
					p.paths[c] = s
				}
				p.mu.Unlock()
			})
		}
		probes.Wait()
		p.choose(p.ctx)
	}
}
func (p *PathPool[T]) Close() {
	p.cancel()
	p.mu.Lock()
	if p.selectionTimer != nil {
		p.selectionTimer.Stop()
	}
	if p.recovered != nil {
		close(p.recovered)
		p.recovered = nil
	}
	p.recovering = false
	peers := p.paths
	p.paths = nil
	var zero T
	p.active = zero
	p.mu.Unlock()
	for c := range peers {
		p.ops.Close(c)
	}
}

var ErrNoRoute = errors.New("设备未确认可用路径")
