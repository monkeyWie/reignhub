package connectivity

import (
	"context"
	"sync"

	qroute "github.com/monkeyWie/qent/route"
)

// RouteMode belongs to a controller connection attempt. Changing it interrupts
// only transport setup, allowing a pending pairing approval to finish once.
type RouteMode struct {
	mu         sync.Mutex
	relayOnly  bool
	cancel     context.CancelFunc
	generation uint64
}

type routeModeKey struct{}

func WithRouteMode(ctx context.Context, relayOnly bool) (context.Context, *RouteMode) {
	m := &RouteMode{relayOnly: relayOnly}
	return context.WithValue(ctx, routeModeKey{}, m), m
}

func RequestedRelayOnly(ctx context.Context, fallback bool) bool {
	if m, _ := ctx.Value(routeModeKey{}).(*RouteMode); m != nil {
		return m.RelayOnly()
	}
	return fallback
}

func (m *RouteMode) RelayOnly() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.relayOnly
}

func (m *RouteMode) Set(relayOnly bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.relayOnly == relayOnly {
		return
	}
	m.relayOnly = relayOnly
	m.generation++
	if m.cancel != nil {
		m.cancel()
	}
}

// DialRoutes never retries pairing or application requests. A late result from
// a superseded route race is closed before dialing with the latest preference.
func DialRoutes[T any](ctx context.Context, fallback bool, dial func(context.Context, bool) (T, error), closePeer func(T)) (T, bool, error) {
	m, _ := ctx.Value(routeModeKey{}).(*RouteMode)
	if m == nil {
		v, err := dial(ctx, fallback)
		return v, fallback, err
	}
	for {
		m.mu.Lock()
		mode, g := m.relayOnly, m.generation
		setup, stop := context.WithCancel(ctx)
		m.cancel = stop
		m.mu.Unlock()
		if report := qroute.Observer(ctx); report != nil {
			setup = qroute.WithProgress(setup, func(event qroute.Progress) {
				m.mu.Lock()
				current := m.generation == g
				m.mu.Unlock()
				if current {
					report(event)
				}
			})
		}
		v, err := dial(setup, mode)
		stop()
		m.mu.Lock()
		m.cancel = nil
		changed := m.generation != g
		m.mu.Unlock()
		if !changed {
			return v, mode, err
		}
		if err == nil {
			closePeer(v)
		}
		if ctx.Err() != nil {
			var zero T
			return zero, mode, ctx.Err()
		}
	}
}
