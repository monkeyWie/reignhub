package route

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

func TestPathPoolUpgradesRelayToP2PInBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct {
			name   string
			closes atomic.Int32
		}
		relay := &peer{name: "Relay · QUIC"}
		direct := &peer{name: "P2P · QUIC"}
		var attempts atomic.Int32
		var directOnlySeen atomic.Bool
		var pool *PathPool[*peer]
		pool = NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(context.Context, *peer) error { return nil },
			Select: func(context.Context, *peer, uint64) error { return nil },
			Close:  func(p *peer) { p.closes.Add(1) },
			Recover: func(ctx context.Context, directOnly bool) {
				n := attempts.Add(1)
				if directOnly {
					directOnlySeen.Store(true)
				}
				if n == 2 {
					pool.AddRoute(ctx, direct, 5*time.Millisecond, "signal/QUIC")
				}
			},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), relay, 20*time.Millisecond, "Relay/QUIC")
		pool.Seal()
		// Let the initial 30s selection window settle on Relay.
		time.Sleep(selectionWindow + time.Second)
		synctest.Wait()
		if pool.Active() != relay {
			t.Fatal("expected relay active after initial window")
		}
		// Hold an in-flight call on Relay across the background P2P upgrade.
		held, release := pool.Acquire()
		if held != relay {
			t.Fatal("unexpected acquired peer")
		}
		// 1st background upgrade after 30s yields nothing -> backoff to 60s.
		time.Sleep(initialUpgradeDelay + 2*time.Second)
		synctest.Wait()
		if attempts.Load() != 1 || !directOnlySeen.Load() || pool.Active() != relay || relay.closes.Load() != 0 {
			t.Fatalf("after 1st upgrade: attempts=%d active=%v closes=%d", attempts.Load(), pool.Active(), relay.closes.Load())
		}
		// 2nd background upgrade after 60s succeeds with P2P · QUIC.
		time.Sleep(2*initialUpgradeDelay + 2*time.Second)
		synctest.Wait()
		if attempts.Load() != 2 || pool.Active() != direct {
			t.Fatalf("after 2nd upgrade: attempts=%d active=%v", attempts.Load(), pool.Active())
		}
		// Settle the upgrade window; relay must wait for the in-flight call to finish.
		time.Sleep(selectionWindow + time.Second)
		synctest.Wait()
		if relay.closes.Load() != 0 {
			t.Fatal("old relay closed while in-flight call still held it")
		}
		release()
		if relay.closes.Load() != 1 {
			t.Fatal("old relay did not close after in-flight call drained")
		}
	})
}

func TestPathPoolRecoversLostP2PWithoutClosingPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct {
			name   string
			closed atomic.Bool
			closes atomic.Int32
		}
		first := &peer{name: "P2P · QUIC"}
		fallback := &peer{name: "Relay · QUIC"}
		rebuilt := &peer{name: "P2P · QUIC"}
		var fullRecoveries atomic.Int32
		var pool *PathPool[*peer]
		pool = NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(context.Context, *peer) error { return nil },
			Select: func(context.Context, *peer, uint64) error { return nil },
			Closed: func(p *peer) bool { return p.closed.Load() },
			Close:  func(p *peer) { p.closed.Store(true); p.closes.Add(1) },
			Recover: func(ctx context.Context, directOnly bool) {
				if directOnly {
					return
				}
				n := fullRecoveries.Add(1)
				if n == 1 {
					time.Sleep(100 * time.Millisecond)
					pool.AddRoute(ctx, fallback, 25*time.Millisecond, "Relay/QUIC")
					time.Sleep(200 * time.Millisecond)
					pool.AddRoute(ctx, rebuilt, 8*time.Millisecond, "signal/QUIC")
				}
			},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), first, 5*time.Millisecond, "signal/QUIC")
		pool.Seal()
		time.Sleep(selectionWindow + time.Second)
		synctest.Wait()
		if pool.Active() != first {
			t.Fatal("expected initial P2P active")
		}
		// Simulate active P2P socket dying mid-session.
		first.closed.Store(true)
		pool.Check()
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		if !pool.Recovering() {
			t.Fatal("expected pool to enter automatic recovery instead of closing")
		}
		// AcquireContext waits for the recovered route without erroring.
		gotCh := make(chan *peer, 1)
		go func() {
			p, release := pool.AcquireContext(t.Context())
			release()
			gotCh <- p
		}()
		time.Sleep(400 * time.Millisecond)
		synctest.Wait()
		select {
		case got := <-gotCh:
			if got != fallback && got != rebuilt {
				t.Fatalf("unexpected recovered peer: %v", got)
			}
		default:
			t.Fatal("AcquireContext did not wake on recovery")
		}
		if pool.Active() != rebuilt || pool.Context().Err() != nil {
			t.Fatalf("expected pool healed to rebuilt P2P, got %v (err=%v)", pool.Active(), pool.Context().Err())
		}
		// Settle the recovery window so standby fallback closes, then drop the sole active peer.
		time.Sleep(selectionWindow + time.Second)
		synctest.Wait()
		if fallback.closes.Load() != 1 {
			t.Fatalf("expected standby fallback closed after recovery window, got %d", fallback.closes.Load())
		}
		rebuilt.closed.Store(true)
		pool.Check()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if fullRecoveries.Load() != 2 || pool.Context().Err() == nil {
			t.Fatalf("pool stayed open after recovery found no reachable routes: recoveries=%d err=%v", fullRecoveries.Load(), pool.Context().Err())
		}
	})
}

func TestPathPoolNetworkChangeTriggersImmediateUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct {
			name string
		}
		relay := &peer{name: "Relay · WebSocket"}
		direct := &peer{name: "P2P · QUIC"}
		var netKey atomic.Value
		netKey.Store("wifi-a")
		var pool *PathPool[*peer]
		pool = NewPathPool(t.Context(), PathOps[*peer]{
			Name:       func(p *peer) string { return p.name },
			Probe:      func(context.Context, *peer) error { return nil },
			Select:     func(context.Context, *peer, uint64) error { return nil },
			Close:      func(*peer) {},
			NetworkKey: func() string { return netKey.Load().(string) },
			Recover: func(ctx context.Context, directOnly bool) {
				if directOnly && netKey.Load().(string) == "wifi-b" {
					pool.AddRoute(ctx, direct, 5*time.Millisecond, "signal/QUIC")
				}
			},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), relay, 20*time.Millisecond, "signal/relay")
		pool.Seal()
		time.Sleep(selectionWindow + time.Second)
		synctest.Wait()
		if pool.Active() != relay {
			t.Fatal("expected relay active")
		}
		// Switch network well before the 30s upgrade timer; upgrade should fire within ~3s.
		netKey.Store("wifi-b")
		time.Sleep(networkCheckPeriod + 2*time.Second)
		synctest.Wait()
		if pool.Active() != direct {
			t.Fatalf("expected immediate P2P upgrade after network change, got %v", pool.Active())
		}
	})
}

func TestPathPoolPrefersQUICOverWebRTCWithoutFlapping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct{ name string }
		rtc := &peer{name: "P2P · WebRTC"}
		quic := &peer{name: "P2P · QUIC"}
		var selects atomic.Int32
		pool := NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(context.Context, *peer) error { return nil },
			Select: func(context.Context, *peer, uint64) error { selects.Add(1); return nil },
			Close:  func(*peer) {},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), rtc, 20*time.Millisecond, "signal/WebRTC")
		if pool.Active() != rtc {
			t.Fatal("expected WebRTC active first")
		}
		pool.AddRoute(t.Context(), quic, 22*time.Millisecond, "signal/QUIC")
		if pool.Active() != quic {
			t.Fatal("expected P2P · QUIC preferred over comparable P2P · WebRTC")
		}
		before := selects.Load()
		for range 3 {
			pool.Check()
			time.Sleep(time.Second)
			synctest.Wait()
		}
		if pool.Active() != quic || selects.Load() != before {
			t.Fatalf("unexpected flapping: active=%v selects=%d->%d", pool.Active(), before, selects.Load())
		}
	})
}

func TestPathPoolPrefersNativeRelaysOverWebSocketUnlessMuchSlower(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type peer struct{ name string }
		ws := &peer{name: "Relay · WebSocket"}
		tcp := &peer{name: "Relay · TCP"}
		quic := &peer{name: "Relay · QUIC"}
		pool := NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(context.Context, *peer) error { return nil },
			Select: func(context.Context, *peer, uint64) error { return nil },
			Close:  func(*peer) {},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), ws, 60*time.Millisecond, "signal/relay")
		if pool.Active() != ws {
			t.Fatal("expected WebSocket active first")
		}
		// Comparable TCP relay promotes over WebSocket immediately.
		pool.AddRoute(t.Context(), tcp, 65*time.Millisecond, "Relay/TCP")
		if pool.Active() != tcp {
			t.Fatalf("expected Relay · TCP over comparable WebSocket, got %v", pool.Active())
		}
		// Comparable QUIC relay promotes over TCP immediately.
		pool.AddRoute(t.Context(), quic, 68*time.Millisecond, "Relay/QUIC")
		if pool.Active() != quic {
			t.Fatalf("expected Relay · QUIC over comparable TCP, got %v", pool.Active())
		}
	})

	synctest.Test(t, func(t *testing.T) {
		type peer struct{ name string }
		fastWS := &peer{name: "Relay · WebSocket"}
		slowQUIC := &peer{name: "Relay · QUIC"}
		pool := NewPathPool(t.Context(), PathOps[*peer]{
			Name:   func(p *peer) string { return p.name },
			Probe:  func(context.Context, *peer) error { return nil },
			Select: func(context.Context, *peer, uint64) error { return nil },
			Close:  func(*peer) {},
		})
		defer pool.Close()
		pool.AddRoute(t.Context(), fastWS, 25*time.Millisecond, "signal/relay")
		pool.AddRoute(t.Context(), slowQUIC, 120*time.Millisecond, "Relay/QUIC")
		if pool.Active() != fastWS {
			t.Fatalf("slow native relay overrode much faster WebSocket: got %v", pool.Active())
		}
	})
}
