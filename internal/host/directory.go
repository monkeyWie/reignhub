package host

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"
)

// A single pending wake per read retains changes that arrive during a snapshot.
type hostDirectory struct {
	online                          atomic.Bool
	pairings, presence, revocations chan struct{}
}

func newHostDirectory() *hostDirectory {
	return &hostDirectory{pairings: make(chan struct{}, 1), presence: make(chan struct{}, 1), revocations: make(chan struct{}, 1)}
}

func wakeDirectory(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (d *hostDirectory) refresh() {
	wakeDirectory(d.presence)
	wakeDirectory(d.pairings)
}

func (d *hostDirectory) signal(online bool) {
	d.online.Store(online)
	d.refresh()
}

func (d *hostDirectory) start(ctx context.Context, m *Manager, group *sync.WaitGroup) {
	group.Go(func() { syncOnChange(ctx, d.presence, m.syncPresence) })
	group.Go(func() { syncOnChange(ctx, d.pairings, m.syncPairings) })
	group.Go(func() { syncOnChange(ctx, d.revocations, m.syncRevocations) })
	wakeDirectory(d.revocations)
	d.refresh()
	// A reachable HTTP control can still reconcile access while WSS is unavailable.
	group.Go(func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !d.online.Load() {
					d.refresh()
				}
			}
		}
	})
}

func syncOnChange(ctx context.Context, wake <-chan struct{}, syncState func(context.Context) error) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		for delay := time.Second; ctx.Err() == nil; delay = min(30*time.Second, 2*delay) {
			attempt, cancel := context.WithTimeout(ctx, connectivity.StageTimeout)
			err := syncState(attempt)
			cancel()
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}
}
