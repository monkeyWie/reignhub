package hubui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type usageAPI struct {
	API
	offline    atomic.Bool
	reads      atomic.Int32
	otherReads atomic.Int32
	denied     atomic.Bool
	hold       map[string]chan struct{}
}

func (a *usageAPI) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if str(r, "method") != "usage" {
		return a.API.Call(ctx, method, params, target, r)
	}
	if gate := a.hold[str(r, "provider")]; gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if a.offline.Load() {
		return nil, errors.New("offline")
	}
	if str(r, "provider") == "zcode" {
		a.otherReads.Add(1)
		return Object{"accountKey": "zcode-account", "account": "z•••@example.com", "plan": "Pro", "observedAt": time.Now().UnixMilli(), "windows": []Object{
			{"minutes": 300, "usedPercent": 0},
			{"minutes": 10080, "usedPercent": 21, "resetsAt": time.Now().Add(4 * 24 * time.Hour).Unix()},
			{"name": "MCP", "monthly": true, "minutes": 0, "usedPercent": 1, "resetsAt": time.Now().Add(12 * 24 * time.Hour).Unix()},
		}}, nil
	}
	if str(r, "provider") == "antigravity" {
		options := object(r["params"])
		if a.denied.Load() {
			return Object{"issue": provider.UsageDenied, "accountKey": "google"}, nil
		}
		if flag(options, "identify") {
			return Object{"accountKey": "google", "needsRead": true}, nil
		}
		a.reads.Add(1)
		return Object{"accountKey": "google", "account": "m•••@gmail.com", "observedAt": time.Now().UnixMilli(), "cooldown": flag(options, "manual"), "windows": []Object{
			{"name": "Gemini", "minutes": 300, "usedPercent": 12, "resetsAt": time.Now().Add(time.Hour).Unix()},
			{"name": "Gemini", "minutes": 10080, "usedPercent": 56.7, "resetsAt": time.Now().Add(2 * 24 * time.Hour).Unix()},
			{"name": "Claude / GPT", "minutes": 300, "usedPercent": 85, "resetsAt": time.Now().Add(2 * time.Hour).Unix()},
			{"name": "Claude / GPT", "minutes": 10080, "usedPercent": 29},
		}}, nil
	}
	claude := str(r, "provider") == "claude-code"
	a.otherReads.Add(1)
	if target == "remote" && !claude {
		return Object{"accountKey": "codex-app", "plan": "Plus", "observedAt": time.Now().Add(-time.Minute).UnixMilli(), "windows": []Object{{"minutes": 300, "usedPercent": 100}}}, nil
	}
	return Object{"accountKey": str(r, "provider"), "plan": choose(claude, "Max 20x", "Pro"), "account": choose(claude, "a•••@example.com", "l•••@gmail.com"), "observedAt": time.Now().UnixMilli(), "windows": []Object{
		{"minutes": 300, "usedPercent": choose(claude, 84, 18), "resetsAt": time.Now().Add(time.Hour * 2).Unix()},
		{"minutes": 10080, "usedPercent": choose(claude, 24, 47), "resetsAt": time.Now().Add(time.Hour * 75).Unix()},
	}}, nil
}
func TestUsagePanelLight(t *testing.T) { testUsagePanel(t, "light") }
func TestUsagePanelDark(t *testing.T)  { testUsagePanel(t, "dark") }
func TestUsagePanelPhone(t *testing.T) { testUsagePanel(t, "phone") }
func testUsagePanel(t *testing.T, theme string) {
	api := &usageAPI{API: newDemoAPI()}
	env := core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}
	size := nsgotest.Size(800, 700)
	if theme == "phone" {
		size = nsgotest.Size(320, 568)
		env.OS = core.OSAndroid
		env.Idiom = core.IdiomPhone
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = api
		s.setAppearance(choose(theme == "dark", "dark", "light"))
		for _, id := range []string{"local", "remote"} {
			s.workspaces[id] = workspaceCache{providers: []Object{
				{"id": "zcode", "name": "ZCode", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "antigravity", "name": "Antigravity", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "codex-app", "name": "Codex", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "claude-code", "name": "Claude Code", "state": "ready", "capabilities": Object{"usage": true}},
			}}
		}
		return core.View{Style: fill.Merge(core.Style{Direction: core.Row, Background: palette(cx).background}), Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(320)}, Children: []core.Node{s.directory(cx)}}, spacer()}}
	}, size, nsgotest.Environment(env))
	activateTestControl(app, "usage")
	app.WaitFor("id:usage-plan-codex-app", time.Second*3)
	app.WaitFor("id:usage-plan-claude-code", time.Second*3)
	app.WaitFor("text:剩余 82%", time.Second)
	if app.Exists("text:Plus") {
		t.Fatal("stale plan duplicated")
	}
	app.WaitUntil(time.Second, func() bool {
		return !app.Find("id:usage-refresh").Props.Disabled && !app.Exists("id:usage-skeleton-antigravity")
	})
	if app.Exists("id:usage-spinner") {
		t.Fatal("refresh icon must not enter a spinner loading state")
	}
	app.WaitFor("text:Claude / GPT", time.Second)
	app.WaitFor("text:MCP · 每月", time.Second)
	app.WaitFor("text:剩余 99%", time.Second)
	if api.reads.Load() != 1 {
		t.Fatal("duplicate quota request")
	}
	app.Advance(300 * time.Millisecond)
	app.Screenshot("usage-" + theme)
	notice := func(revision int) {
		app.Post(func() {
			s.cx.Post(func() {
				for _, p := range s.workspaces["local"].providers {
					p["usageRevision"] = revision
				}
				s.changed()
			})
		})
	}
	api.denied.Store(true)
	notice(1)
	app.WaitFor("id:usage-status-antigravity", time.Second)
	if app.Exists("id:usage-updated-antigravity") || app.Exists("text:访问受限，已暂停自动查询。请检查账号后手动刷新。") {
		t.Fatal("denied account still visible or warning was expanded by default")
	}
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:usage-refresh").Props.Disabled })
	api.denied.Store(false)
	app.Advance(400 * time.Millisecond)
	app.Settle()
	beforeOther := api.otherReads.Load()
	app.Press("id:usage-refresh")
	app.WaitForGone("id:usage-status-antigravity", time.Second)
	app.WaitFor("text:Claude / GPT", time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:usage-refresh").Props.Disabled })
	if api.otherReads.Load() != beforeOther {
		t.Fatalf("manual refresh re-read cached providers within cooldown: before=%d after=%d", beforeOther, api.otherReads.Load())
	}
	if app.Exists("id:usage-status-antigravity") || app.Exists("id:usage-status-codex-app") || app.Exists("id:usage-status-zcode") || app.Exists("id:usage-status-claude-code") {
		t.Fatal("manual refresh displayed an unexpected cooldown status")
	}
	api.offline.Store(true)
	notice(2)
	app.WaitFor("id:usage-status-codex-app", time.Second)
	if !app.Exists("text:剩余 82%") || app.Exists("text:部分套餐未能刷新") {
		t.Fatal("transport failure lost last snapshot or showed a duplicate warning")
	}
}

func TestUsageWarningDesktop(t *testing.T) { testUsageWarning(t, false) }
func TestUsageWarningPhone(t *testing.T)   { testUsageWarning(t, true) }

func testUsageWarning(t *testing.T, phone bool) {
	api := &cachedPlanAPI{API: newDemoAPI(), result: make(chan provider.Usage, 1)}
	route := usageRoute{"local", "antigravity"}
	cached := quotaSample(54, time.Now().Add(time.Hour).Unix())
	cached.ObservedAt = time.Now().Add(-time.Hour).UnixMilli()
	cached.Windows[0].Name = "Gemini"
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = api
		s.devices = s.devices[:1]
		s.workspaces["local"] = workspaceCache{providers: []Object{{"id": "antigravity", "name": "Antigravity", "state": "ready", "capabilities": Object{"usage": true}}}}
		s.setAppearance(choose(phone, "light", "dark"))
		s.observeUsage(route, cached)
		return core.View{Style: fill.Merge(core.Style{Background: palette(cx).background}), Children: []core.Node{s.directory(cx)}}
	}, nsgotest.Size(choose(phone, core.Points(320), 800), 600), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	const warning, reason, update = "id:usage-status-antigravity", "当前版本或登录方式不支持查询额度", "id:usage-updated-antigravity"
	activateTestControl(app, "usage")
	app.WaitFor("id:usage-refreshing-antigravity", time.Second)
	stamp := app.Find(update).Text
	api.result <- provider.Usage{Issue: provider.UsageUnsupported, AccountKey: choose(phone, "", cached.AccountKey)}
	app.WaitFor(warning, time.Second)
	app.Advance(350 * time.Millisecond)
	check := func() {
		t.Helper()
		app.Find("text:剩余 46%")
		if app.Find(update).Text != stamp || app.Exists("text:"+reason) || app.Exists("id:usage-skeleton-antigravity") {
			t.Fatal("unsupported refresh lost cached reading or displayed the reason inline")
		}
	}
	check()
	app.Screenshot("usage-warning-" + choose(phone, "phone", "desktop"))
	// Background macOS test windows intentionally suppress hover previews.
	if !phone && nsgotest.Target() != "macos" {
		app.Hover(warning)
		app.Advance(500 * time.Millisecond)
		app.WaitFor("text:"+reason, time.Second)
		app.HoverOut()
		app.Advance(300 * time.Millisecond)
		app.WaitForGone("text:"+reason, time.Second)
	}
	app.Press(warning)
	app.WaitFor("id:usage-reason-antigravity", time.Second)
	app.Advance(300 * time.Millisecond)
	if app.Find("id:usage-reason-antigravity").Text != reason {
		t.Fatal("incorrect refresh warning")
	}
	app.Screenshot("usage-reason-" + choose(phone, "phone", "desktop"))
	app.Key("escape")
	app.WaitForGone("id:usage-reason-antigravity", time.Second)
	app.Press("id:usage-close")
	app.WaitForGone("id:usage-plan-antigravity", time.Second)
	app.Post(func() { s.cx.Post(s.loadUsageSnapshots) })
	app.Settle()
	activateTestControl(app, "usage")
	app.WaitFor(warning, time.Second)
	check()
	if api.calls.Load() != 1 || usageForSchedule(s.usageSnapshots[route], "gemini").Known {
		t.Fatal("unsupported data triggered another read or a quota decision")
	}
	app.Press("id:usage-refresh")
	app.WaitFor("id:usage-refreshing-antigravity", time.Second)
	api.result <- quotaSample(12, time.Now().Add(time.Hour).Unix())
	app.WaitFor("text:剩余 88%", time.Second)
	if app.Exists(warning) || app.Find(update).Text == stamp {
		t.Fatal("successful refresh did not replace warning and timestamp")
	}
}

func TestUsagePanelSkeletonLight(t *testing.T) { testUsagePanelSkeleton(t, "light") }
func TestUsagePanelSkeletonDark(t *testing.T)  { testUsagePanelSkeleton(t, "dark") }

func testUsagePanelSkeleton(t *testing.T, theme string) {
	release := make(chan struct{})
	api := &usageAPI{
		API:  newDemoAPI(),
		hold: map[string]chan struct{}{"antigravity": release, "claude-code": release},
	}
	env := core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = api
		s.setAppearance(theme)
		for _, id := range []string{"local", "remote"} {
			s.workspaces[id] = workspaceCache{providers: []Object{
				{"id": "zcode", "name": "ZCode", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "antigravity", "name": "Antigravity", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "codex-app", "name": "Codex", "state": "ready", "capabilities": Object{"usage": true}},
				{"id": "claude-code", "name": "Claude Code", "state": "ready", "capabilities": Object{"usage": true}},
			}}
		}
		return core.View{Style: fill.Merge(core.Style{Direction: core.Row, Background: palette(cx).background}), Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(320)}, Children: []core.Node{s.directory(cx)}}, spacer()}}
	}, nsgotest.Size(800, 700), nsgotest.Environment(env))
	activateTestControl(app, "usage")
	// Fast Agents resolve immediately while slow Agents stay visible with skeletons.
	app.WaitFor("id:usage-plan-zcode", 3*time.Second)
	app.WaitFor("id:usage-plan-antigravity", 3*time.Second)
	app.WaitFor("id:usage-skeleton-antigravity", 3*time.Second)
	app.WaitFor("text:剩余 99%", 3*time.Second)
	if app.Exists("id:usage-skeleton-zcode") {
		t.Fatal("loaded Agent kept its skeleton")
	}
	if app.Exists("id:usage-spinner") {
		t.Fatal("refresh icon showed a spinner instead of staying disabled")
	}
	reload := app.Find("id:usage-refresh")
	if !reload.Props.Disabled || reload.Props.Busy {
		t.Fatalf("refresh button while loading: disabled=%t busy=%t", reload.Props.Disabled, reload.Props.Busy)
	}
	app.Advance(240 * time.Millisecond)
	app.Screenshot("usage-loading-" + theme)
	close(release)
	app.WaitUntil(3*time.Second, func() bool {
		return !app.Exists("id:usage-skeleton-antigravity") && !app.Find("id:usage-refresh").Props.Disabled
	})
	app.WaitFor("text:Claude / GPT", time.Second)
}

type usageLookupAPI struct {
	API
	remote                  provider.Usage
	local                   provider.Usage
	localReads, remoteReads atomic.Int32
}

func (a *usageLookupAPI) Call(ctx context.Context, _ string, _ Object, target string, r Object) (any, error) {
	if !flag(r, "fresh") || str(r, "method") != "usage" {
		return nil, errors.New("unexpected request")
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return nil, errors.New("usage UI added a redundant timeout")
	}
	u, reads := a.local, &a.localReads
	if target == "remote" {
		u, reads = a.remote, &a.remoteReads
	}
	if !flag(object(r["params"]), "identify") {
		reads.Add(1)
		u.NeedsRead = false
		u.Plan = "Plus"
	}
	return u, nil
}

func TestUsageDiscovery(t *testing.T) {
	cold := provider.Usage{AccountKey: "A", NeedsRead: true}
	unknown := provider.Usage{NeedsRead: true}
	for _, tc := range []struct {
		name                    string
		local, remote           provider.Usage
		localReads, remoteReads int32
		plans                   int
	}{
		{"one request", cold, cold, 1, 0, 1},
		{"different accounts", cold, provider.Usage{AccountKey: "B", NeedsRead: true}, 1, 1, 2},
		{"missing identity", unknown, unknown, 1, 1, 2},
		{"warm remote", cold, provider.Usage{AccountKey: "A", Plan: "Pro"}, 0, 0, 1},
		{"turn on remote", provider.Usage{AccountKey: "A", Plan: "Pro"}, provider.Usage{AccountKey: "A", Changed: true, NeedsRead: true}, 0, 1, 1},
		{"blocked remote", cold, provider.Usage{AccountKey: "A", Issue: provider.UsageDenied}, 0, 0, 1},
		{"limited remote", cold, provider.Usage{AccountKey: "A", Issue: provider.UsageLimited}, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &usageLookupAPI{local: tc.local, remote: tc.remote}
			sources := []usageSource{{target: "remote", id: "codex-app"}, {target: "local", id: "codex-app"}}
			v := usageView{entries: make([]usageEntry, len(sources))}
			readUsage(t.Context(), api, []usageEntry{{usageSource: sources[0], loading: true}, {usageSource: sources[1], loading: true}}, false, func(i int, u provider.Usage, ok bool) {
				v.entries[i] = usageEntry{usageSource: sources[i], Usage: u, failed: !ok}
			})
			plans, failed := v.plans()
			if failed || len(plans) != tc.plans || api.localReads.Load() != tc.localReads || api.remoteReads.Load() != tc.remoteReads {
				t.Fatalf("local %d remote %d plans %d", api.localReads.Load(), api.remoteReads.Load(), len(plans))
			}
		})
	}
}

func TestUsageKeepsPositionWhenRemoteHasNewerQuota(t *testing.T) {
	v := usageView{entries: []usageEntry{
		{Usage: provider.Usage{AccountKey: "first"}},
		{Usage: provider.Usage{AccountKey: "other", Plan: "Plus"}},
		{Usage: provider.Usage{AccountKey: "first", Plan: "Pro", ObservedAt: 2}},
	}}
	plans, _ := v.plans()
	if len(plans) != 2 || plans[0].Plan != "Pro" || plans[1].Plan != "Plus" {
		t.Fatal("device choice reordered subscriptions")
	}
}

func TestUsageDisplayPlansCollapsesMultiDeviceSkeletonAndManualRefresh(t *testing.T) {
	v := usageView{
		pending: 3,
		entries: []usageEntry{
			{usageSource: usageSource{target: "local", id: "codex-app", name: "Codex"}, loading: false, Usage: provider.Usage{AccountKey: "a", Plan: "Pro", Windows: []provider.UsageWindow{{Minutes: 300, UsedPercent: 20}}}},
			{usageSource: usageSource{target: "local", id: "antigravity", name: "Antigravity"}, loading: true},
			{usageSource: usageSource{target: "remote", id: "antigravity", name: "Antigravity"}, loading: true},
		},
	}
	items, failed := v.displayPlans()
	if failed || len(items) != 2 || items[0].id != "codex-app" || items[0].loading || items[1].id != "antigravity" || !items[1].loading {
		t.Fatalf("unexpected display items while loading: %+v failed=%t", items, failed)
	}
	// Refresh keeps populated meters visible.
	v.entries[0].loading = true
	items, _ = v.displayPlans()
	if len(items) != 2 || !items[0].loading || len(items[0].Windows) != 1 || items[0].Plan != "Pro" || !items[1].loading {
		t.Fatalf("manual refresh lost cached data: %+v", items)
	}
}

type cachedPlanAPI struct {
	API
	calls  atomic.Int32
	result chan provider.Usage
}

func (a *cachedPlanAPI) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if str(r, "method") != "usage" {
		return a.API.Call(ctx, method, params, target, r)
	}
	a.calls.Add(1)
	select {
	case u := <-a.result:
		return u, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestUsagePersistentRefresh(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			api := &cachedPlanAPI{API: newDemoAPI(), result: make(chan provider.Usage, 1)}
			route := usageRoute{"local", "codex-app"}
			cached := quotaSample(54, time.Now().Add(time.Hour).Unix())
			cached.Plan, cached.Account = "Plus", "l•••@gmail.com"
			cached.ObservedAt = time.Now().Add(-provider.UsageTTL - time.Minute).UnixMilli()
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				prior := sidebarInteractionFixture(cx)
				prior.observeUsage(route, cached)
				s = sidebarInteractionFixture(cx)
				s.devices = s.devices[:1]
				s.workspaces["local"] = workspaceCache{providers: []Object{{"id": "codex-app", "state": "ready", "name": "Codex", "capabilities": Object{"usage": true}}}}
				s.api = api
				s.setAppearance(theme)
				return core.View{Style: fill.Merge(core.Style{Background: palette(cx).background}), Children: []core.Node{s.directory(cx)}}
			}, nsgotest.Size(320, 640), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: choose(theme == "dark", "zh-CN", "en-US")}))
			activateTestControl(app, "usage")
			app.WaitFor("id:usage-refreshing-codex-app", time.Second)
			initial := app.Find("id:usage-updated-codex-app").Text
			app.Find("text:Plus")
			if app.Exists("id:usage-skeleton-codex-app") {
				t.Fatal("warm cache entered skeleton")
			}
			app.Advance(300 * time.Millisecond)
			app.Screenshot("usage-refreshing-" + theme)
			limited := provider.Usage{Issue: provider.UsageLimited, RetryAt: time.Now().Add(5 * time.Minute).UnixMilli()}
			api.result <- limited
			app.WaitFor("id:usage-status-codex-app", time.Second)
			if app.Find("id:usage-updated-codex-app").Text != initial || app.Exists("id:usage-refreshing-codex-app") {
				t.Fatal("failed query advanced last updated time")
			}
			app.Find("text:Plus")
			app.Screenshot("usage-limited-" + theme)
			app.Press("id:usage-refresh")
			app.Settle()
			if api.calls.Load() != 1 || app.Exists("id:usage-skeleton-codex-app") {
				t.Fatal("refresh bypassed backoff")
			}
			app.Press("id:usage-close")
			app.WaitForGone("id:usage-plan-codex-app", time.Second)
			app.Post(func() {
				s.cx.Post(func() {
					newest := cached
					newest.ObservedAt = time.Now().UnixMilli()
					s.observeUsage(route, newest)
					s.loadUsageSnapshots()
				})
			})
			app.Settle()
			activateTestControl(app, "usage")
			app.WaitFor("text:Plus", time.Second)
			if app.Exists("id:usage-refreshing-codex-app") || app.Exists("id:usage-status-codex-app") || api.calls.Load() != 1 {
				t.Fatal("fresh cache requested again")
			}
			app.Press("id:usage-refresh")
			app.Settle()
			if app.Exists("id:usage-refreshing-codex-app") || app.Exists("id:usage-status-codex-app") || api.calls.Load() != 1 {
				t.Fatal("manual refresh disturbed cache within 30-second cooldown")
			}
			app.Press("id:usage-close")
			app.WaitForGone("id:usage-plan-codex-app", time.Second)
			app.Post(func() {
				s.cx.Post(func() {
					warm := cached
					warm.ObservedAt = time.Now().Add(-time.Minute).UnixMilli()
					s.forgetUsage("local", "codex-app")
					s.observeUsage(route, warm)
					s.loadUsageSnapshots()
				})
			})
			app.Settle()
			activateTestControl(app, "usage")
			app.WaitFor("text:Plus", time.Second)
			if app.Exists("id:usage-refreshing-codex-app") || api.calls.Load() != 1 {
				t.Fatal("warm cache auto-refreshed before TTL")
			}
			app.Press("id:usage-refresh")
			app.WaitFor("id:usage-refreshing-codex-app", time.Second)
			if app.Exists("id:usage-skeleton-codex-app") {
				t.Fatal("manual refresh discarded meters")
			}
			api.result <- provider.Usage{Issue: provider.UsageDenied, AccountKey: cached.AccountKey}
			app.WaitFor("id:usage-status-codex-app", time.Second)
			if app.Exists("text:Plus") || app.Exists("id:usage-updated-codex-app") {
				t.Fatal("rejected account retained old data")
			}
		})
	}
}

func TestUsageSnapshotIdentityAndRemoval(t *testing.T) {
	route := usageRoute{"https://example.org|host/a", "codex-app"}
	app, s := conversationFixture(t, newDemoAPI(), 390, Object{}, true)
	app.Post(func() {
		u := quotaSample(100, time.Now().Add(time.Hour).Unix())
		u.ObservedAt = time.Now().Add(-48 * time.Hour).UnixMilli()
		s.observeUsage(route, u)
		s.loadUsageSnapshots()
		if s.usageSnapshots[route].ObservedAt != u.ObservedAt {
			t.Error("expired snapshot removed")
		}
		s.observeUsage(route, provider.Usage{AccountKey: "different", Issue: provider.UsageLimited})
		if len(s.usageSnapshots[route].Windows) != 0 {
			t.Error("account retained another user's meters")
		}
		s.forgetUsage(route.target, "")
		s.loadUsageSnapshots()
		if _, ok := s.usageSnapshots[route]; ok {
			t.Error("removed device restored")
		}
	})
	app.Settle()
}
