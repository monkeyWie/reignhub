package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCachedOnlyUsageDoesNotJoinRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		peek := func() Usage {
			t.Helper()
			var req UsageRequest
			if err := json.Unmarshal([]byte(`{"cachedOnly":true,"manual":true,"forSend":true}`), &req); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			u, err := c.Read(ctx, req, func(context.Context, bool) (Usage, error) {
				t.Fatal("cached-only lookup called the provider")
				return Usage{}, nil
			})
			if err != nil {
				t.Fatal("cached-only lookup waited for a refresh", err)
			}
			return u
		}
		if u := peek(); u.AccountKey != "" || u.ObservedAt != 0 {
			t.Fatal("expected a cold cache")
		}
		read := func(context.Context, bool) (Usage, error) {
			return Usage{AccountKey: "fixture", ObservedAt: time.Now().UnixMilli(), Windows: []UsageWindow{{UsedPercent: 100}}}, nil
		}
		if _, err := c.Read(t.Context(), UsageRequest{}, read); err != nil {
			t.Fatal(err)
		}
		peek().Windows[0].UsedPercent = 0
		time.Sleep(UsageTTL)
		started, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := c.Read(t.Context(), UsageRequest{}, func(ctx context.Context, identify bool) (Usage, error) {
				close(started)
				<-release
				return read(ctx, identify)
			})
			done <- err
		}()
		<-started
		if u := peek(); len(u.Windows) != 1 || u.Windows[0].UsedPercent != 100 {
			t.Fatal("missing or mutated previous observation")
		}
		c.Invalidate()
		if u := peek(); u.AccountKey != "" || len(u.Windows) != 0 {
			t.Fatal("invalidated account exposed")
		}
		close(release)
		if !errors.Is(<-done, ErrUnavailable) || peek().AccountKey != "" {
			t.Fatal("late reply restored a different account")
		}
	})
}

func TestUnsupportedUsagePreservesVerifiedObservation(t *testing.T) {
	for _, key := range []string{"same", "changed", ""} {
		t.Run("account-"+key, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var c UsageCache
				before := Usage{AccountKey: "same", Plan: "Pro", ObservedAt: time.Now().UnixMilli(), Windows: []UsageWindow{{UsedPercent: 73}}}
				if _, err := c.Read(t.Context(), UsageRequest{}, func(context.Context, bool) (Usage, error) { return before, nil }); err != nil {
					t.Fatal(err)
				}
				time.Sleep(UsageTTL)
				u, err := c.Read(t.Context(), UsageRequest{}, func(context.Context, bool) (Usage, error) {
					return Usage{AccountKey: key}, &UsageError{Reason: UsageUnsupported}
				})
				if err != nil || u.Issue != UsageUnsupported || u.RetryAt <= time.Now().UnixMilli() {
					t.Fatal("unsupported lookup lost its status or backoff")
				}
				if key == before.AccountKey {
					if u.ObservedAt != before.ObservedAt || u.Plan != before.Plan || len(u.Windows) != 1 || u.Windows[0].UsedPercent != 73 || u.Quota("").Known {
						t.Fatal("failed measurement replaced the reading or authorized a send")
					}
				} else if len(u.Windows) != 0 || u.Plan != "" || u.ObservedAt != 0 {
					t.Fatal("offered an unverified account's previous reading to another controller")
				}
			})
		})
	}
}

func TestUsageCacheOnDemand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		var ids, reads int
		fetch := func(_ context.Context, identify bool) (Usage, error) {
			u := Usage{AccountKey: "a"}
			if identify {
				ids++
			} else {
				reads++
				u.ObservedAt = time.Now().UnixMilli()
			}
			return u, nil
		}
		check := func(req UsageRequest, want int) Usage {
			t.Helper()
			u, err := c.Read(t.Context(), req, fetch)
			if reads != want || err != nil || u.AccountKey != "a" {
				t.Fatalf("reads %d, want %d, issue %q, error %v", reads, want, u.Issue, err)
			}
			return u
		}
		for range 2 {
			if !check(UsageRequest{Identify: true}, 0).NeedsRead {
				t.Fatal("missing read")
			}
			time.Sleep(time.Minute)
		}
		if ids != 1 {
			t.Fatal("repeated discovery")
		}
		check(UsageRequest{}, 1)
		if !check(UsageRequest{Manual: true}, 1).Cooldown {
			t.Fatal("missing cooldown")
		}
		time.Sleep(4 * time.Minute)
		if check(UsageRequest{Identify: true}, 1).NeedsRead {
			t.Fatal("lost warm snapshot")
		}
		time.Sleep(time.Minute)
		check(UsageRequest{}, 2)
		c.Changed(nil)
		check(UsageRequest{}, 2)
		time.Sleep(UsageCooldown)
		check(UsageRequest{}, 3)
		c.Changed(func(u Usage) Usage { u.Plan = "current"; return u })
		c.Changed(nil)
		time.Sleep(time.Minute)
		if check(UsageRequest{}, 3).Plan != "current" {
			t.Fatal("missed push")
		}
		check(UsageRequest{Manual: true}, 4)
	})
}

func TestUsageCacheBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		var calls int
		var failure error
		check := func(manual bool, want int, issue string) Usage {
			t.Helper()
			u, err := c.Read(t.Context(), UsageRequest{Manual: manual}, func(context.Context, bool) (Usage, error) {
				calls++
				if failure != nil {
					return Usage{AccountKey: "a"}, failure
				}
				return Usage{AccountKey: "a", ObservedAt: time.Now().UnixMilli(), Windows: []UsageWindow{{Minutes: 300}}}, nil
			})
			if calls != want || err != nil || u.Issue != issue || u.AccountKey != "a" {
				t.Fatalf("calls %d, want %d, issue %q, error %v", calls, want, u.Issue, err)
			}
			return u
		}
		check(false, 1, "")
		time.Sleep(UsageCooldown)
		failure = UsageFailure("429 Retry-After: 175")
		u := check(true, 2, UsageLimited)
		if len(u.Windows) != 1 || u.RetryAt != time.Now().Add(175*time.Second).UnixMilli() {
			t.Fatal("lost quota or retry time")
		}
		c.Changed(nil)
		time.Sleep(174 * time.Second)
		check(true, 2, UsageLimited)
		time.Sleep(time.Second)
		failure = UsageFailure("RESOURCE_EXHAUSTED")
		u = check(false, 3, UsageLimited)
		if u.RetryAt != time.Now().Add(2*time.Minute).UnixMilli() {
			t.Fatal("missing exponential backoff")
		}
		time.Sleep(2 * time.Minute)
		failure = UsageFailure("403 account suspended")
		if len(check(false, 4, UsageDenied).Windows) != 0 {
			t.Fatal("denied account visible")
		}
		check(true, 4, UsageDenied)
		time.Sleep(24 * time.Hour)
		c.Changed(nil)
		check(false, 4, UsageDenied)
		failure = nil
		check(true, 5, "")
		check(false, 5, "")
	})
}

func TestUsageCacheSimultaneousAndCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		var calls atomic.Int32
		fetch := func(ctx context.Context, _ bool) (Usage, error) {
			calls.Add(1)
			time.Sleep(time.Second)
			return Usage{Plan: "Pro"}, ctx.Err()
		}
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				u, err := c.Read(t.Context(), UsageRequest{}, fetch)
				if err != nil || u.Plan != "Pro" {
					t.Error("concurrent read failed", err)
				}
			})
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if _, err := c.Read(ctx, UsageRequest{}, fetch); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		wg.Wait()
		if calls.Load() != 1 {
			t.Fatal("duplicate calls")
		}
		c.Invalidate()
		if _, err := c.Read(t.Context(), UsageRequest{}, func(context.Context, bool) (Usage, error) {
			c.Invalidate()
			return Usage{Plan: "old"}, nil
		}); !errors.Is(err, ErrUnavailable) || c.value.Plan != "" {
			t.Fatal("accepted old account")
		}
		ctx, stop := context.WithCancel(t.Context())
		if _, err := c.Read(ctx, UsageRequest{}, func(context.Context, bool) (Usage, error) { stop(); return Usage{}, ctx.Err() }); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if u, _ := c.Read(t.Context(), UsageRequest{}, fetch); u.Issue != UsageFailed || calls.Load() != 1 {
			t.Fatal("replayed canceled read")
		}
	})
}

func TestUsageFailure(t *testing.T) {
	for input, want := range map[string]time.Duration{
		"429 Retry-After: 45":                                                         45 * time.Second,
		`{"code":429,"retryAfterMs":63000}`:                                           63 * time.Second,
		`{"status":"RESOURCE_EXHAUSTED","retryDelay":"90s"}`:                          90 * time.Second,
		"429 Retry-After: " + time.Now().UTC().Add(time.Hour).Format(http.TimeFormat): time.Hour,
	} {
		var e *UsageError
		if !errors.As(UsageFailure(input), &e) || e.Reason != UsageLimited || e.After > want || e.After < want-time.Second {
			t.Errorf("failed retry instruction %q", input)
		}
	}
}
