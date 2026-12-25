package transport

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type Priority uint8

const (
	// Critical carries liveness probes, path selection and read cancellations.
	Critical Priority = iota
	// Interactive carries user-driven terminal control/input, chat mutations, approvals and interrupts.
	Interactive
	// Normal carries ordinary metadata queries, live watches and bounded interactive terminal echo.
	Normal
	// Bulk carries large history snapshots, attachment transfers, Device Link blocks, preview payloads and terminal floods.
	Bulk
	priorityCount
)

// FlowGroup isolates independent subsystems sharing the same priority tier so
// parallel downloads cannot drown session history, port previews or terminal output.
type FlowGroup uint8

const (
	GroupDefault FlowGroup = iota
	GroupHistory
	GroupTransfer
	GroupPreview
	GroupTerminal
)

type (
	methodKey   struct{}
	priorityKey struct{}
	groupKey    struct{}
	flowKey     struct{}
	requestKey  struct{}
	probeKey    struct{}
)

func IsProbe(method string) bool            { return method == "network" || method == "peer.select" }
func ProbeContext(ctx context.Context) bool { v, _ := ctx.Value(probeKey{}).(bool); return v }

func WithMethod(ctx context.Context, method string) context.Context {
	if IsProbe(method) {
		ctx = context.WithValue(ctx, probeKey{}, true)
	}
	ctx = context.WithValue(ctx, methodKey{}, method)
	return context.WithValue(ctx, groupKey{}, GroupForMethod(method))
}

func WithRequest(ctx context.Context, method, flow string) context.Context {
	ctx = WithMethod(ctx, method)
	ctx = context.WithValue(ctx, requestKey{}, true)
	if flow != "" {
		ctx = context.WithValue(ctx, flowKey{}, flow)
	}
	return ctx
}

func WithResponse(ctx context.Context, method, flow string) context.Context {
	ctx = WithMethod(ctx, method)
	ctx = context.WithValue(ctx, requestKey{}, false)
	if flow != "" {
		ctx = context.WithValue(ctx, flowKey{}, flow)
	}
	return ctx
}

func WithFlow(ctx context.Context, flow string) context.Context {
	if flow == "" {
		return ctx
	}
	return context.WithValue(ctx, flowKey{}, flow)
}

func WithPriority(ctx context.Context, p Priority) context.Context {
	if p >= priorityCount {
		p = Bulk
	}
	return context.WithValue(ctx, priorityKey{}, p)
}

func WithGroup(ctx context.Context, g FlowGroup) context.Context {
	return context.WithValue(ctx, groupKey{}, g)
}

func MethodFrom(ctx context.Context) string {
	m, _ := ctx.Value(methodKey{}).(string)
	return m
}

func GroupForMethod(method string) FlowGroup {
	switch method {
	case "transcript":
		return GroupHistory
	case "attachment.read", "attachment.write", "attachment.begin", "attachment.finish", "attachment.abort", "attachment.status",
		"deviceLink.fileOpen", "deviceLink.fileBlock", "deviceLink.fileFinish", "deviceLink.fileAbort":
		return GroupTransfer
	case "preview.list", "preview.check", "preview.request", "preview.read", "preview.write", "preview.close":
		return GroupPreview
	case "terminal.open", "terminal.openProfile", "terminal.attach", "terminal.read",
		"terminal.input", "terminal.resize", "terminal.detach", "terminal.close", "terminal.closeStatus", "terminal.profiles":
		return GroupTerminal
	default:
		return GroupDefault
	}
}

func GroupFor(ctx context.Context) FlowGroup {
	if g, ok := ctx.Value(groupKey{}).(FlowGroup); ok {
		return g
	}
	if m := MethodFrom(ctx); m != "" {
		return GroupForMethod(m)
	}
	return GroupDefault
}

func FlowFor(ctx context.Context) string {
	f, _ := ctx.Value(flowKey{}).(string)
	return f
}

func PriorityFor(ctx context.Context, size int) Priority {
	if p, ok := ctx.Value(priorityKey{}).(Priority); ok && p < priorityCount {
		return p
	}
	method := MethodFrom(ctx)
	if method == "" {
		if size > 16<<10 {
			return Bulk
		}
		return Interactive
	}
	isRequest, _ := ctx.Value(requestKey{}).(bool)
	switch method {
	case "network", "peer.select", "request.cancel":
		return Critical
	case "terminal.open", "terminal.openProfile", "terminal.attach":
		if isRequest || size <= 32<<10 {
			return Interactive
		}
		if size <= 256<<10 {
			return Normal
		}
		return Bulk
	case "terminal.input", "terminal.resize", "terminal.detach", "terminal.close", "terminal.closeStatus", "terminal.profiles",
		"send", "steer", "interrupt", "decide", "create", "session.createMatched",
		"queue.add", "queue.remove", "queue.resume", "quota.schedule", "quota.cancel", "composer.configure",
		"session.rename", "session.fork", "session.detach", "session.delete",
		"project.save", "project.sync", "directory.create", "directory.workspace":
		return Interactive
	case "terminal.read":
		if isRequest || size <= 16<<10 {
			return Normal
		}
		return Bulk
	case "transcript":
		if isRequest && size <= 4<<10 {
			return Normal
		}
		return Bulk
	case "preview.request", "preview.read":
		if isRequest && size <= 4<<10 {
			return Normal
		}
		return Bulk
	case "attachment.read":
		if isRequest && size <= 4<<10 {
			return Normal
		}
		return Bulk
	case "preview.write", "attachment.write", "deviceLink.fileBlock":
		return Bulk
	case "providers", "sessions", "sync", "models", "approvals", "turn.status", "composer.settings",
		"projects", "project.read", "project.match", "directory.list", "usage", "attachment.resolve",
		"watch", "host.agentActivity.watch", "peer.info",
		"preview.list", "preview.check", "preview.close",
		"attachment.begin", "attachment.finish", "attachment.abort", "attachment.status",
		"deviceLink.exec", "deviceLink.fileOpen", "deviceLink.fileFinish", "deviceLink.fileAbort":
		return Normal
	default:
		if size > 16<<10 {
			return Bulk
		}
		return Normal
	}
}

// TerminalPacer keeps interactive terminal echo responsive while demoting
// sustained terminal floods to Bulk so they cannot starve chats or control.
type TerminalPacer struct {
	mu      sync.Mutex
	burst   int64
	rate    int64 // bytes per second
	maxEcho int
	tokens  int64
	last    time.Time
}

func NewTerminalPacer() *TerminalPacer {
	const burst = 64 << 10
	return &TerminalPacer{
		burst:   burst,
		rate:    64 << 10,
		maxEcho: 16 << 10,
		tokens:  burst,
	}
}

// AllowNormal reports whether a terminal.read response of size bytes qualifies
// for Normal priority. Sustained output beyond the burst/rate budget demotes to Bulk.
func (p *TerminalPacer) AllowNormal(now time.Time, size int) bool {
	if p == nil {
		return size <= 16<<10
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last.IsZero() {
		p.last = now
	} else if elapsed := now.Sub(p.last); elapsed > 0 {
		refill := int64(float64(p.rate) * elapsed.Seconds())
		p.tokens = min(p.burst, p.tokens+refill)
		p.last = now
	}
	cost := int64(max(size, 0))
	if size > p.maxEcho {
		p.tokens = max(0, p.tokens-cost)
		return false
	}
	if p.tokens < cost {
		p.tokens = 0
		return false
	}
	p.tokens -= cost
	return true
}

type frameJob struct {
	ctx      context.Context
	group    FlowGroup
	flow     string
	write    func() error
	done     chan error
	dequeued bool
}

type flowQueue struct {
	id   string
	jobs []*frameJob
}

type groupQueue struct {
	group     FlowGroup
	flows     []*flowQueue
	flowIndex map[string]*flowQueue
}

type priorityQueue struct {
	maxQueued  int
	queued     int
	groups     []*groupQueue
	groupIndex map[FlowGroup]*groupQueue
	spaceCh    chan struct{}
}

func (q *priorityQueue) push(j *frameJob) {
	if q.groupIndex == nil {
		q.groupIndex = make(map[FlowGroup]*groupQueue)
	}
	g := q.groupIndex[j.group]
	if g == nil {
		g = &groupQueue{group: j.group, flowIndex: make(map[string]*flowQueue)}
		q.groupIndex[j.group] = g
		q.groups = append(q.groups, g)
	}
	f := g.flowIndex[j.flow]
	if f == nil {
		f = &flowQueue{id: j.flow}
		g.flowIndex[j.flow] = f
		g.flows = append(g.flows, f)
	}
	f.jobs = append(f.jobs, j)
	q.queued++
}

func (q *priorityQueue) pop() *frameJob {
	for len(q.groups) > 0 {
		g := q.groups[0]
		copy(q.groups, q.groups[1:])
		q.groups[len(q.groups)-1] = nil
		q.groups = q.groups[:len(q.groups)-1]

		f := g.flows[0]
		copy(g.flows, g.flows[1:])
		g.flows[len(g.flows)-1] = nil
		g.flows = g.flows[:len(g.flows)-1]

		j := f.jobs[0]
		copy(f.jobs, f.jobs[1:])
		f.jobs[len(f.jobs)-1] = nil
		f.jobs = f.jobs[:len(f.jobs)-1]

		if len(f.jobs) > 0 {
			g.flows = append(g.flows, f)
		} else {
			delete(g.flowIndex, f.id)
		}
		if len(g.flows) > 0 {
			q.groups = append(q.groups, g)
		} else {
			delete(q.groupIndex, g.group)
		}
		q.queued--
		q.wakeSpace()
		j.dequeued = true
		if j.ctx.Err() != nil {
			j.done <- j.ctx.Err()
			continue
		}
		return j
	}
	return nil
}

func (q *priorityQueue) remove(target *frameJob) bool {
	if target.dequeued {
		return false
	}
	g := q.groupIndex[target.group]
	if g == nil {
		return false
	}
	f := g.flowIndex[target.flow]
	if f == nil {
		return false
	}
	for i, j := range f.jobs {
		if j != target {
			continue
		}
		copy(f.jobs[i:], f.jobs[i+1:])
		f.jobs[len(f.jobs)-1] = nil
		f.jobs = f.jobs[:len(f.jobs)-1]
		if len(f.jobs) == 0 {
			delete(g.flowIndex, f.id)
			for fi, candidate := range g.flows {
				if candidate == f {
					copy(g.flows[fi:], g.flows[fi+1:])
					g.flows[len(g.flows)-1] = nil
					g.flows = g.flows[:len(g.flows)-1]
					break
				}
			}
		}
		if len(g.flows) == 0 {
			delete(q.groupIndex, g.group)
			for gi, candidate := range q.groups {
				if candidate == g {
					copy(q.groups[gi:], q.groups[gi+1:])
					q.groups[len(q.groups)-1] = nil
					q.groups = q.groups[:len(q.groups)-1]
					break
				}
			}
		}
		q.queued--
		q.wakeSpace()
		target.dequeued = true
		return true
	}
	return false
}

func (q *priorityQueue) drain(err error) {
	for _, g := range q.groups {
		for _, f := range g.flows {
			for _, j := range f.jobs {
				j.dequeued = true
				j.done <- err
			}
		}
	}
	q.groups = nil
	q.groupIndex = nil
	q.queued = 0
	q.wakeSpace()
}

func (q *priorityQueue) waitSpace() <-chan struct{} {
	if q.spaceCh == nil {
		q.spaceCh = make(chan struct{})
	}
	return q.spaceCh
}

func (q *priorityQueue) wakeSpace() {
	if q.spaceCh != nil {
		close(q.spaceCh)
		q.spaceCh = nil
	}
}

// Sender schedules bounded outbound frames per connection across four priority
// tiers with anti-starvation and two-level fair round-robin (group then flow).
type Sender struct {
	// DeferBulk, if set, postpones Bulk frames while the transport send buffer
	// is already saturated with bulk bytes so interactive traffic does not wait
	// behind bulk backpressure.
	DeferBulk func() bool

	once             sync.Once
	mu               sync.Mutex
	notify           chan struct{}
	tiers            [priorityCount]priorityQueue
	lastHighPriority atomic.Int64
	closed           bool
	err              error
}

var tierCapacities = [priorityCount]int{
	Critical:    128,
	Interactive: 128,
	Normal:      256,
	Bulk:        128,
}

func (s *Sender) init(lifetime context.Context) {
	s.once.Do(func() {
		s.mu.Lock()
		s.notify = make(chan struct{}, 1)
		for i := range s.tiers {
			s.tiers[i].maxQueued = tierCapacities[i]
		}
		s.mu.Unlock()
		context.AfterFunc(lifetime, func() { s.close(lifetime.Err()) })
		go s.run(lifetime)
	})
}

func (s *Sender) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// Wake notifies the scheduler immediately when underlying transport
// backpressure clears (for example via WebRTC OnBufferedAmountLow).
func (s *Sender) Wake() {
	s.mu.Lock()
	ch := s.notify
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// HighPriorityActive reports whether any Critical or Interactive frame was sent
// within window, or any Critical, Interactive or Normal frame is currently
// queued. Routine Normal traffic (such as periodic watch heartbeats) only
// tightens bulk backpressure while actively queued rather than throttling bulk
// transfers for the full window afterwards.
func (s *Sender) HighPriorityActive(window time.Duration) bool {
	if last := s.lastHighPriority.Load(); last > 0 && time.Since(time.Unix(0, last)) < window {
		return true
	}
	s.mu.Lock()
	active := s.tiers[Critical].queued > 0 || s.tiers[Interactive].queued > 0 || s.tiers[Normal].queued > 0
	s.mu.Unlock()
	return active
}

func (s *Sender) close(err error) {
	if err == nil {
		err = context.Canceled
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.err = err
	for i := range s.tiers {
		s.tiers[i].drain(err)
	}
	s.mu.Unlock()
	s.signal()
}

func (s *Sender) queuedCount(p Priority) int {
	if p >= priorityCount {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tiers[p].queued
}

func (s *Sender) Send(ctx, lifetime context.Context, p Priority, write func() error) error {
	if p >= priorityCount {
		p = Bulk
	}
	if p <= Interactive {
		s.lastHighPriority.Store(time.Now().UnixNano())
	}
	s.init(lifetime)
	j := &frameJob{
		ctx:   ctx,
		group: GroupFor(ctx),
		flow:  FlowFor(ctx),
		write: write,
		done:  make(chan error, 1),
	}
	for {
		s.mu.Lock()
		if s.closed {
			err := s.err
			s.mu.Unlock()
			return err
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return err
		}
		if err := lifetime.Err(); err != nil {
			s.mu.Unlock()
			return err
		}
		q := &s.tiers[p]
		if q.queued < q.maxQueued {
			q.push(j)
			s.mu.Unlock()
			s.signal()
			break
		}
		wait := q.waitSpace()
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		case <-lifetime.Done():
			return lifetime.Err()
		}
	}
	select {
	case err := <-j.done:
		return err
	case <-ctx.Done():
		s.mu.Lock()
		s.tiers[p].remove(j)
		s.mu.Unlock()
		return ctx.Err()
	case <-lifetime.Done():
		s.mu.Lock()
		s.tiers[p].remove(j)
		s.mu.Unlock()
		return lifetime.Err()
	}
}

func (s *Sender) run(ctx context.Context) {
	sinceInteractive, sinceNormal, sinceBulk := 0, 0, 0
	var deferSince time.Time
	for {
		deferBulk := s.DeferBulk != nil && s.DeferBulk()
		s.mu.Lock()
		if s.closed || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		bulkDeferred := s.tiers[Bulk].queued > 0 && deferBulk
		if bulkDeferred {
			if deferSince.IsZero() {
				deferSince = time.Now()
			} else if time.Since(deferSince) >= 8*time.Second {
				// Let the underlying write report its backpressure timeout instead of
				// keeping a wedged transport queued forever.
				bulkDeferred = false
			}
		} else {
			deferSince = time.Time{}
		}
		job, picked := s.pickLocked(!bulkDeferred, sinceInteractive, sinceNormal, sinceBulk)
		hasDeferredBulk := job == nil && bulkDeferred && s.tiers[Bulk].queued > 0
		s.mu.Unlock()

		if job == nil {
			if hasDeferredBulk {
				timer := time.NewTimer(5 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-s.notify:
					timer.Stop()
				case <-timer.C:
				}
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-s.notify:
			}
			continue
		}

		if ctx.Err() != nil {
			job.done <- ctx.Err()
			return
		}
		if job.ctx.Err() != nil {
			job.done <- job.ctx.Err()
			continue
		}
		switch picked {
		case Critical:
			sinceInteractive++
			sinceNormal++
			sinceBulk++
		case Interactive:
			sinceInteractive = 0
			sinceNormal++
			sinceBulk++
		case Normal:
			sinceNormal = 0
			sinceBulk++
		case Bulk:
			sinceBulk = 0
			deferSince = time.Time{}
		}
		job.done <- job.write()
	}
}

func (s *Sender) pickLocked(bulkAllowed bool, sinceInteractive, sinceNormal, sinceBulk int) (*frameJob, Priority) {
	has := func(p Priority) bool { return s.tiers[p].queued > 0 }
	if bulkAllowed && has(Bulk) && sinceBulk >= 8 {
		if job := s.tiers[Bulk].pop(); job != nil {
			return job, Bulk
		}
	}
	if has(Normal) && sinceNormal >= 6 {
		if job := s.tiers[Normal].pop(); job != nil {
			return job, Normal
		}
	}
	if has(Interactive) && sinceInteractive >= 8 {
		if job := s.tiers[Interactive].pop(); job != nil {
			return job, Interactive
		}
	}
	for _, p := range [...]Priority{Critical, Interactive, Normal} {
		if job := s.tiers[p].pop(); job != nil {
			return job, p
		}
	}
	if bulkAllowed {
		if job := s.tiers[Bulk].pop(); job != nil {
			return job, Bulk
		}
	}
	return nil, 0
}
