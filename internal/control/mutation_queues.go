package control

import (
	"container/list"
	"context"
	"sync"
)

// One dispatcher belongs to one host. Controllers sharing the same session
// must serialize writes, even when a request moves to a different transport.
type mutationKey struct{ provider, session string }
type mutationQueues struct {
	mu     sync.Mutex
	active map[mutationKey]*list.List
}

func (q *mutationQueues) acquire(ctx context.Context, key mutationKey) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	if q.active == nil {
		q.active = make(map[mutationKey]*list.List)
	}
	waiters := q.active[key]
	if waiters == nil {
		waiters = list.New()
		q.active[key] = waiters
	}
	ready := make(chan struct{})
	entry := waiters.PushBack(ready)
	if waiters.Front() == entry {
		close(ready)
	}
	q.mu.Unlock()
	release := func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		owner := waiters.Front() == entry
		waiters.Remove(entry)
		if waiters.Len() == 0 {
			delete(q.active, key)
		} else if owner {
			close(waiters.Front().Value.(chan struct{}))
		}
	}
	select {
	case <-ctx.Done():
	case <-ready:
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}
