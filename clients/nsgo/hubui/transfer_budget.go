package hubui

import (
	"context"
	"sync"

	"github.com/monkeyWie/reignhub/internal/control"
)

const (
	maxTransferChunksPerFile  = 8
	maxTransferChunksPerConn  = 8
	maxPreviewChunksPerFile   = 2
	maxActiveDownloadsPerConn = 2
	maxActiveUploadsPerConn   = 2
)

// transferBudget shares a bounded per-connection chunk budget across downloads,
// uploads and remote previews. A lone idle transfer saturates up to 8 chunks
// per connection; concurrent flows rotate fairly with an interactive preference
// for uploads and previews while avoiding starvation.
type transferBudget struct {
	mu    sync.Mutex
	conns map[string]*connTransferBudget
}

type connTransferBudget struct {
	active         int
	perFlow        map[string]int
	interactive    []*transferFlowQueue
	background     []*transferFlowQueue
	interactiveMap map[string]*transferFlowQueue
	backgroundMap  map[string]*transferFlowQueue
	priorityStreak int
}

type transferFlowQueue struct {
	id      string
	waiters []*transferWaiter
}

type transferWaiter struct {
	flow        string
	perFile     int
	interactive bool
	granted     chan struct{}
	done        bool
}

func (b *transferBudget) acquire(ctx context.Context, target, flow string, perFile int, interactive bool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil || target == "" || target == control.LocalTarget {
		return func() {}, nil
	}
	if perFile < 1 {
		perFile = 1
	}
	if perFile > maxTransferChunksPerFile {
		perFile = maxTransferChunksPerFile
	}
	if flow == "" {
		flow = "default"
	}

	b.mu.Lock()
	if b.conns == nil {
		b.conns = make(map[string]*connTransferBudget)
	}
	c := b.conns[target]
	if c == nil {
		c = &connTransferBudget{
			perFlow:        make(map[string]int),
			interactiveMap: make(map[string]*transferFlowQueue),
			backgroundMap:  make(map[string]*transferFlowQueue),
		}
		b.conns[target] = c
	}

	w := &transferWaiter{
		flow:        flow,
		perFile:     perFile,
		interactive: interactive,
		granted:     make(chan struct{}),
	}
	c.enqueue(w)
	c.dispatch()
	if w.done {
		b.mu.Unlock()
		return b.releaser(target, flow), nil
	}
	b.mu.Unlock()

	select {
	case <-w.granted:
		return b.releaser(target, flow), nil
	case <-ctx.Done():
		b.mu.Lock()
		if w.done {
			// A release granted us the slot concurrently with cancellation.
			b.mu.Unlock()
			b.releaser(target, flow)()
			return nil, ctx.Err()
		}
		w.done = true
		if c := b.conns[target]; c != nil {
			c.remove(w)
			b.cleanupLocked(target, c)
		}
		b.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (b *transferBudget) releaser(target, flow string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			c := b.conns[target]
			if c != nil {
				if c.active > 0 {
					c.active--
				}
				if n := c.perFlow[flow]; n <= 1 {
					delete(c.perFlow, flow)
				} else {
					c.perFlow[flow] = n - 1
				}
				c.dispatch()
				b.cleanupLocked(target, c)
			}
			b.mu.Unlock()
		})
	}
}

func (b *transferBudget) cleanupLocked(target string, c *connTransferBudget) {
	if c.active == 0 && len(c.interactive) == 0 && len(c.background) == 0 {
		delete(b.conns, target)
	}
}

func (c *connTransferBudget) enqueue(w *transferWaiter) {
	ring := &c.background
	index := c.backgroundMap
	if w.interactive {
		ring = &c.interactive
		index = c.interactiveMap
	}
	q := index[w.flow]
	if q == nil {
		q = &transferFlowQueue{id: w.flow}
		index[w.flow] = q
		*ring = append(*ring, q)
	}
	q.waiters = append(q.waiters, w)
}

func (c *connTransferBudget) remove(target *transferWaiter) {
	ring := &c.background
	index := c.backgroundMap
	if target.interactive {
		ring = &c.interactive
		index = c.interactiveMap
	}
	q := index[target.flow]
	if q == nil {
		return
	}
	for i, w := range q.waiters {
		if w != target {
			continue
		}
		copy(q.waiters[i:], q.waiters[i+1:])
		q.waiters[len(q.waiters)-1] = nil
		q.waiters = q.waiters[:len(q.waiters)-1]
		if len(q.waiters) == 0 {
			delete(index, q.id)
			for qi, candidate := range *ring {
				if candidate == q {
					copy((*ring)[qi:], (*ring)[qi+1:])
					(*ring)[len(*ring)-1] = nil
					*ring = (*ring)[:len(*ring)-1]
					break
				}
			}
		}
		return
	}
}

func (c *connTransferBudget) dispatch() {
	for c.active < maxTransferChunksPerConn {
		var granted bool
		if len(c.interactive) > 0 && (len(c.background) == 0 || c.priorityStreak < 3) {
			if c.grantFrom(&c.interactive, c.interactiveMap) {
				c.priorityStreak++
				granted = true
			}
		}
		if !granted && len(c.background) > 0 {
			if c.grantFrom(&c.background, c.backgroundMap) {
				c.priorityStreak = 0
				granted = true
			}
		}
		if !granted && len(c.interactive) > 0 {
			if c.grantFrom(&c.interactive, c.interactiveMap) {
				c.priorityStreak++
				granted = true
			}
		}
		if !granted {
			return
		}
	}
}

func (c *connTransferBudget) grantFrom(ring *[]*transferFlowQueue, index map[string]*transferFlowQueue) bool {
	n := len(*ring)
	for i := 0; i < n; i++ {
		q := (*ring)[i]
		for len(q.waiters) > 0 && q.waiters[0].done {
			q.waiters = q.waiters[1:]
		}
		if len(q.waiters) == 0 {
			delete(index, q.id)
			copy((*ring)[i:], (*ring)[i+1:])
			(*ring)[len(*ring)-1] = nil
			*ring = (*ring)[:len(*ring)-1]
			i--
			n--
			continue
		}
		w := q.waiters[0]
		if c.perFlow[w.flow] >= w.perFile {
			continue
		}
		// Pop waiter and rotate this flow to the back of the ring for fair round-robin.
		copy(q.waiters, q.waiters[1:])
		q.waiters[len(q.waiters)-1] = nil
		q.waiters = q.waiters[:len(q.waiters)-1]
		copy((*ring)[i:], (*ring)[i+1:])
		if len(q.waiters) > 0 {
			(*ring)[len(*ring)-1] = q
		} else {
			(*ring)[len(*ring)-1] = nil
			*ring = (*ring)[:len(*ring)-1]
			delete(index, q.id)
		}
		c.active++
		c.perFlow[w.flow]++
		w.done = true
		close(w.granted)
		return true
	}
	return false
}
