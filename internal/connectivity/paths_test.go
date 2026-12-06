package connectivity

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSingleOpenButSilentPathIsWithdrawnAfterTwoPeerChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var silent atomic.Bool
		var probes atomic.Int32
		pool := NewPathPool(t.Context(), PathOps[int]{
			Name: func(int) string { return "Relay · WebSocket" },
			Probe: func(ctx context.Context, _ int) error {
				probes.Add(1)
				if silent.Load() {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			},
			Select: func(context.Context, int, uint64) error { return nil },
			Close:  func(int) {},
		})
		defer pool.Close()
		pool.Add(t.Context(), 1, time.Millisecond)
		pool.Seal()
		synctest.Wait()
		initial := probes.Load()
		time.Sleep(time.Minute)
		synctest.Wait()
		if probes.Load() != initial {
			t.Fatal("idle route was probed")
		}
		silent.Store(true)
		_, release := pool.Acquire()
		release()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if probes.Load() == initial || pool.Active() != 1 {
			t.Fatal("expected a check on use and tolerance of one missed reply")
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if pool.Active() != 0 {
			t.Fatal("open socket stayed active after repeated peer timeouts")
		}
		silent.Store(false)
		pool.Check()
		synctest.Wait()
		if pool.Active() != 1 {
			t.Fatal("responsive peer could not be selected again")
		}
	})
}

func TestPathPoolRanksLatencyAndRecoversFromTimeouts(t *testing.T) {
	type peer struct {
		name  string
		delay time.Duration
		fail  atomic.Bool
	}
	var generations atomic.Uint64
	pool := NewPathPool(t.Context(), PathOps[*peer]{
		Name: func(p *peer) string { return p.name },
		Probe: func(ctx context.Context, p *peer) error {
			if p.fail.Load() {
				return context.DeadlineExceeded
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(p.delay):
				return nil
			}
		},
		Select: func(ctx context.Context, p *peer, g uint64) error {
			if p.fail.Load() || g <= generations.Swap(g) {
				return errors.New("selection rejected")
			}
			return nil
		},
		Close: func(*peer) {},
	})
	defer pool.Close()
	slow := &peer{name: "Relay · WebSocket", delay: 80 * time.Millisecond}
	node := &peer{name: "Relay · WSS", delay: time.Millisecond}
	direct := &peer{name: "P2P · WebRTC", delay: 10 * time.Millisecond}
	expect := func(want *peer) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for pool.Active() != want {
			if time.Now().After(deadline) {
				t.Fatalf("selected %p, want %p", pool.Active(), want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	pool.Add(t.Context(), slow, slow.delay)
	expect(slow)
	pool.Add(t.Context(), node, node.delay)
	expect(node)
	pool.Add(t.Context(), direct, direct.delay)
	expect(direct)
	direct.fail.Store(true)
	pool.Check()
	expect(node)
	_, metrics := pool.Diagnostics()
	paths := metrics["paths"].(map[string]any)
	if paths[direct.name] != "unavailable" || paths[node.name] != "active" || paths[slow.name] != "standby" {
		t.Fatal("unhealthy direct route", paths)
	}
	direct.fail.Store(false)
	pool.Check()
	expect(direct)
}

func TestSelectionWindowReleasesOtherPeersAfterPendingCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct {
			name           string
			probes, closes atomic.Int32
		}
		relay := &peer{name: "Relay · WebSocket"}
		idle := &peer{name: "Relay · TCP"}
		direct := &peer{name: "P2P · TCP"}
		pool := NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(_ context.Context, p *peer) error { p.probes.Add(1); return nil },
			Select: func(context.Context, *peer, uint64) error { return nil },
			Close:  func(p *peer) { p.closes.Add(1) },
		})
		defer pool.Close()
		// Pairing time before the first usable peer is outside the window.
		time.Sleep(time.Minute)
		add := func(p *peer) {
			finish := pool.BeginDial(p.name, p.name, "direct", "")
			pool.AddRoute(t.Context(), p, time.Millisecond, p.name)
			finish(nil)
		}
		add(relay)
		held, release := pool.Acquire()
		if held != relay {
			t.Fatal("first verified peer did not serve immediately")
		}
		add(idle)
		time.Sleep(25 * time.Second)
		add(direct)
		if pool.Active() != direct {
			t.Fatal("late direct peer did not win inside the window")
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if idle.closes.Load() != 0 {
			t.Fatal("window closed early")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if relay.closes.Load() != 0 || idle.closes.Load() != 1 || direct.closes.Load() != 0 {
			t.Fatal("window must close only unused alternatives while a call drains")
		}
		_, metrics := pool.Diagnostics()
		paths := metrics["paths"].(map[string]any)
		if paths[relay.name] != "stopped" || paths[idle.name] != "stopped" || paths[direct.name] != "active" {
			t.Fatal("settled route states", paths)
		}
		retiredProbes := relay.probes.Load()
		late := &peer{name: "P2P · WebRTC"}
		add(late)
		for range 3 {
			_, done := pool.Acquire()
			done()
			pool.Check()
			time.Sleep(15 * time.Second)
			synctest.Wait()
		}
		if late.closes.Load() != 1 || late.probes.Load() != 0 || relay.probes.Load() != retiredProbes || pool.Active() != direct {
			t.Fatal("new traffic or a late candidate restarted selection")
		}
		release()
		if relay.closes.Load() != 1 {
			t.Fatal("old peer remained open after its last reply")
		}
	})
}
