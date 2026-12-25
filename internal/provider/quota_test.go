package provider

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestQuotaScopeAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		soon, later := now.Add(time.Hour).Unix(), now.Add(7*24*time.Hour).Unix()
		u := UsageIdentity("fixture", "private-id", "private@example.org", "")
		u.ObservedAt = now.UnixMilli()
		u.Windows = []UsageWindow{
			{UsedPercent: 100, ResetsAt: soon},
			{Name: "Opus", UsedPercent: 100, ResetsAt: later},
			{Name: "Sonnet", UsedPercent: 99.9, ResetsAt: later},
			{Name: "MCP", Monthly: true, UsedPercent: 100, ResetsAt: later + 1},
		}
		if q := u.Quota("claude-opus-4-6"); !q.Known || !q.Exhausted || q.ResetsAt != later || q.AccountKey != u.AccountKey {
			t.Fatal("missing shared + Opus limits", q)
		}
		for _, model := range []string{"", "claude-sonnet-4.6", "octopus"} {
			if q := u.Quota(model); !q.Known || !q.Exhausted || q.ResetsAt != soon {
				t.Fatal("unrelated bucket blocked the model", q)
			}
		}
		u.Windows[0].ResetsAt = 0
		if q := u.Quota("opus"); !q.Known || !q.Exhausted || q.ResetsAt != 0 {
			t.Fatal("unknown shared reset was invented", q)
		}
		u.Windows[0].ResetsAt = soon
		time.Sleep(time.Hour)
		if q := u.Quota("sonnet"); q.Known || !q.Exhausted || q.ResetsAt != 0 {
			t.Fatal("an expired window still needs a fresh check", q)
		}
		if q := u.Quota("opus"); !q.Known || !q.Exhausted || q.ResetsAt != later {
			t.Fatal("expired window suppressed a live limit", q)
		}
		u.Windows = u.Windows[1:]
		if q := u.Quota("sonnet"); !q.Known || q.Exhausted || q.ResetsAt != 0 {
			t.Fatal("a nonempty Sonnet window was rounded up", q)
		}
		u.AccountKey = "private@example.org"
		u.Issue = UsageLimited
		if q := u.Quota("opus"); q != (QuotaStatus{}) {
			t.Fatal("a throttled lookup produced a decision or exposed private data")
		}
	})
}

func TestQuotaModelGroupsAcrossJSON(t *testing.T) {
	for _, tc := range []struct {
		window       UsageWindow
		match, other string
	}{
		{UsageWindow{Name: "Gemini"}, "gemini-4-hydrogen", "gpt-5.4"},
		{UsageWindow{Name: "Claude / GPT"}, "claude-opus-4", "gemini-4"},
		{UsageWindow{Name: "Claude / GPT"}, "gpt-5.4", "o3"},
		{UsageWindow{Name: "Spark", Model: "gpt-5.3-codex-spark"}, "gpt-5.3-codex-spark", "gpt-5.3-codex"},
	} {
		tc.window.UsedPercent = 100
		u := Usage{ObservedAt: time.Now().UnixMilli(), Windows: []UsageWindow{tc.window}}
		raw, _ := json.Marshal(u)
		var wire Usage
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if !wire.Quota(tc.match).Exhausted || wire.Quota(tc.other).Known || wire.Quota("").Known {
			t.Fatal("inaccurate group after serialization", tc.window.Name)
		}
	}
}

func TestUsageCacheForSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		var calls atomic.Int32
		fetch := func(context.Context, bool) (Usage, error) {
			n := calls.Add(1)
			time.Sleep(10 * time.Millisecond)
			if n == 4 {
				return Usage{}, UsageFailure("429 Retry-After: 90")
			}
			return Usage{ObservedAt: time.Now().UnixMilli(), Windows: []UsageWindow{{UsedPercent: float64(n)}}}, nil
		}
		if _, err := c.Read(t.Context(), UsageRequest{}, fetch); err != nil {
			t.Fatal(err)
		}
		check := func(want int32, issue string) {
			u, err := c.Read(t.Context(), UsageRequest{ForSend: true}, fetch)
			if err != nil || calls.Load() != want || u.Issue != issue || issue == "" && u.Windows[0].UsedPercent != float64(want) {
				t.Errorf("calls = %d, want %d, issue = %s, err = %v", calls.Load(), want, u.Issue, err)
			}
		}
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() { check(2, "") })
		}
		wg.Wait()
		check(2, "")
		c.Changed(nil)
		check(3, "")
		time.Sleep(2 * time.Second)
		check(4, UsageLimited)
		time.Sleep(89 * time.Second)
		check(4, UsageLimited)
		time.Sleep(time.Second)
		check(5, "")
	})
}

func TestSendCheckAtQuotaReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c UsageCache
		time.Sleep(900 * time.Millisecond)
		reset := time.Now().Unix() + 1
		reads := 0
		fetch := func(context.Context, bool) (Usage, error) {
			reads++
			if reads == 1 {
				return Usage{Windows: []UsageWindow{{ResetsAt: reset, UsedPercent: 100}}}, nil
			}
			return Usage{Windows: []UsageWindow{{ResetsAt: reset + 3600, UsedPercent: 0}}}, nil
		}
		for _, exhausted := range []bool{true, false} {
			u, err := c.Read(t.Context(), UsageRequest{ForSend: true}, fetch)
			if q := u.Quota(""); err != nil || !q.Known || q.Exhausted != exhausted {
				t.Fatal("reset should trigger a new quota measurement", err)
			}
			time.Sleep(150 * time.Millisecond)
		}
	})
}
