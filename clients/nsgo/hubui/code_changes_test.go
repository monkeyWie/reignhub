package hubui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const fixturePatch = "@@ -18,5 +18,8 @@ func updateStatus()\n func updateStatus() {\n-    status = \"connecting\"\n+    status = \"online\"\n+    if connection.Latency() > reconnectThreshold {\n+        scheduleReconnect()\n+    }\n     refresh()\n }\n \n"

func diffFixtureTurn() Object {
	return Object{"id": "edit", "status": "completed", "items": []Object{
		{"role": "user", "type": "userMessage", "id": "u", "text": "连接恢复后，更新状态并刷新列表。"},
		{"role": "tool", "type": "fileChange", "id": "f", "status": "completed", "fileChanges": []Object{{"path": "internal/network/status.go", "hunks": fixturePatch, "added": 4, "deleted": 1}}},
		{"role": "assistant", "type": "agentMessage", "id": "a", "text": "连接恢复后会更新状态，延迟过高时会再尝试连接。"},
	}}
}

func TestTurnChangeReplacementAndPaging(t *testing.T) {
	edit := diffFixtureTurn()
	source := Object{"turns": []Object{edit}}
	event := Object{"kind": "item", "turnId": "edit", "itemId": "summary", "item": Object{"role": "system", "type": "turnDiff", "id": "summary", "fileChanges": []Object{{"path": "status.go", "added": 1}}}}
	for range 2 {
		source, _ = applyEvents(source, []Object{event})
	}
	if n, a, d, ok := changesForTurn(objects(source["turns"])[0]).counts(); n != 1 || a != 1 || d != 0 || !ok {
		t.Fatal(n, a, d, ok)
	}
	delete(object(event["item"]), "fileChanges")
	source, _ = applyEvents(source, []Object{event})
	if len(changesForTurn(objects(source["turns"])[0]).files) != 0 {
		t.Fatal("reverted change still shown")
	}
	page, _ := displayRecords(Object{"turns": []Object{edit}})
	rows := messagesWithQuestions(page, nil)
	if rows[len(rows)-1].Role != "assistant" {
		t.Fatal("historical changes inserted a list row")
	}
}

func TestTurnCodeReviewLight(t *testing.T) { testTurnCodeReview(t, false) }
func TestTurnCodeReviewDark(t *testing.T)  { testTurnCodeReview(t, true) }
func testTurnCodeReview(t *testing.T, dark bool) {
	var s *State
	width, height := core.Points(360), core.Points(640)
	if nsgotest.Target() == "macos" {
		width, height = 860, 660
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.selected = Object{"id": "demo", "title": "网络状态", "provider": "codex", "cwd": "/project"}
		s.transcript = Object{"session": s.selected, "turns": []Object{diffFixtureTurn()}}
		s.rebuildMessages()
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.conversation(cx, true), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(width, height), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: dark}))
	chip := "id:turn-changes-edit"
	app.WaitFor(chip, 2*time.Second)
	app.Screenshot(fmt.Sprintf("turn-changes-%t", dark))
	app.Press(chip)
	id := "id:diff-file-internal/network/status.go"
	app.WaitFor(id, 3*time.Second)
	app.WaitUntil(2*time.Second, func() bool { return app.Find("id:code-diff").Bounds().Size.Height > 200 })
	app.Screenshot(fmt.Sprintf("turn-review-%t", dark))
	if nsgotest.Target() == "" {
		line := "text:func updateStatus() {"
		app.SelectTextRange("id:diff-rows", line, 5, line, 17)
		app.Key("mod+c")
		if app.Clipboard != "updateStatus" {
			t.Fatalf("diff copied %q, keys %v", app.Clipboard, app.KeyCommands())
		}
	}
	if nsgotest.Target() == "android" {
		line := "id:diff-rows >> text:func updateStatus() {"
		app.LongPressAt(line, core.Point{X: 64, Y: 8})
		app.Key("ctrl+c")
		got := make(chan string, 1)
		app.Post(func() { s.cx.ReadClipboard(func(text string) { got <- text }) })
		app.Settle()
		select {
		case value := <-got:
			if value != "updateStatus" {
				t.Fatalf("long-press copy returned %q", value)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("clipboard did not answer")
		}
	}
	pressFile := func() {
		if nsgotest.Target() == "macos" {
			app.Focus(id)
			app.Key("space")
		} else {
			app.Press(id)
		}
	}
	pressFile()
	app.WaitUntil(time.Second, func() bool { return !app.Find(id).Props.Expanded })
	pressFile()
	app.WaitUntil(time.Second, func() bool { return app.Find(id).Props.Expanded })

	selector := "id:diff-select-internal/network/status.go"
	if nsgotest.Target() == "macos" {
		app.Focus(selector)
		app.Key("space")
	} else {
		app.Press(selector)
	}
	app.WaitFor("id:diff-source-code", time.Second)
	app.Screenshot(fmt.Sprintf("turn-review-source-%t", dark))
	if nsgotest.Target() == "" {
		line := "text:func updateStatus() {"
		app.SelectTextRange("id:diff-source-code", line, 5, line, 32)
		app.Key("mod+c")
		if app.Clipboard != "updateStatus() {\n    status" {
			t.Fatalf("source copied %q", app.Clipboard)
		}
		app.Press("id:diff-before")
		if strings.Contains(app.Find("id:diff-source-code >> text:func updateStatus").Text, "online") {
			t.Fatal("source retained the added line in the old version")
		}
		app.Press("id:diff-back")
		app.WaitFor(id, time.Second)
	}
}

func TestDiffExcerptsPreserveSource(t *testing.T) {
	hunks := "@@ -3,2 +3,3 @@\n-\told\n+\tnew line\n+\n context\n@@ -80 +81 @@\n-previous\n\\ No newline at end of file\n+final\n\\ No newline at end of file\n"
	for _, tc := range []struct {
		after       bool
		first, last string
	}{{false, "\told\ncontext\n", "previous"}, {true, "\tnew line\n\ncontext\n", "final"}} {
		got := diffExcerpts(hunks, tc.after)
		want := []sourceExcerpt{{"@@ -3,2 +3,3 @@", tc.first}, {"@@ -80 +81 @@", tc.last}}
		if !slices.Equal(got, want) {
			t.Fatalf("excerpts = %#v", got)
		}
	}
}

func TestChangesDockAndClearOnNextTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      core.Size
		env       core.Environment
		slimCheck bool
	}{
		{"phone-light", core.Size{Width: 390, Height: 844}, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}, true},
		{"phone-dark", core.Size{Width: 390, Height: 844}, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: true}, true},
		{"desktop", core.Size{Width: 960, Height: 720}, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s = newState(cx, newDemoAPI())
				s.applyColors()
				s.width.Set(tc.size.Width)
				s.selected = Object{"id": "demo", "providerId": "codex-app"}
				s.transcript = Object{"session": s.selected, "turns": []Object{diffFixtureTurn()}}
				s.rebuildMessages()
				return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.conversation(cx, tc.size.Width < compactBreakpoint)}}
			}, nsgotest.Size(tc.size.Width, tc.size.Height), nsgotest.Environment(tc.env))
			const chip = "id:turn-changes-edit"
			app.WaitFor(chip, time.Second)
			list := globalBounds(app.Find("id:timeline"))
			composer := globalBounds(app.Find("id:composer-card"))
			bar := globalBounds(app.Find(chip))
			// Docked between the message list and composer with zero overlap over messages.
			if bar.Origin.Y < list.Origin.Y+list.Size.Height-1 {
				t.Fatalf("diff bar overlapped timeline: bar=%v list=%v", bar, list)
			}
			if bar.Origin.Y+bar.Size.Height > composer.Origin.Y+1 {
				t.Fatalf("diff bar overlapped composer: bar=%v composer=%v", bar, composer)
			}
			if tc.slimCheck {
				if bar.Size.Height > 32 {
					t.Fatalf("mobile diff pill should stay compact (<=32pt), got %v", bar.Size.Height)
				}
				if bar.Size.Width >= composer.Size.Width-20 {
					t.Fatalf("mobile diff pill should stay content-sized centered pill, got width=%v composer=%v", bar.Size.Width, composer.Size.Width)
				}
			} else if bar.Size.Width >= composer.Size.Width-20 {
				t.Fatalf("desktop diff pill should stay content-sized centered pill, got width=%v composer=%v", bar.Size.Width, composer.Size.Width)
			}
			// Centered horizontally within the conversation column.
			centerDelta := (bar.Origin.X + bar.Size.Width/2) - (composer.Origin.X + composer.Size.Width/2)
			if centerDelta < -2 || centerDelta > 2 {
				t.Fatalf("diff pill not centered: bar=%v composer=%v", bar, composer)
			}
			app.Screenshot("turn-changes-docked-" + tc.name)
			app.Post(func() { s.queueOutgoing("next question", nil, ""); s.changed() })
			app.WaitUntil(time.Second, func() bool { return !app.Exists(chip) })
			afterList := globalBounds(app.Find("id:timeline"))
			afterComposer := globalBounds(app.Find("id:composer-card"))
			if afterList.Size.Height <= list.Size.Height {
				t.Fatalf("timeline did not reclaim docked bar space: before=%v after=%v", list, afterList)
			}
			if afterComposer != composer {
				t.Fatalf("hiding the docked review moved the composer: before=%v after=%v", composer, afterComposer)
			}
			app.Post(func() {
				delete(s.outgoing, s.key())
				s.selected["activeTurnId"] = "next"
				s.changed()
			})
			app.Settle()
			if app.Exists(chip) {
				t.Fatal("late previous turn restored the review")
			}
			app.Post(func() {
				s.transcript["turns"] = []Object{diffFixtureTurn(), {"id": "next", "items": []Object{}}}
				s.rebuildMessages()
				s.changed()
			})
			app.Settle()
			if app.Exists(chip) {
				t.Fatal("previous turn acquired a historical review row")
			}
		})
	}
}

type offloadedDiffAPI struct {
	API
	store   *assets.Store
	cache   *assets.Cache
	reads   atomic.Int32
	failAll atomic.Bool
}

func (a *offloadedDiffAPI) Call(ctx context.Context, method string, p Object, target string, req Object) (any, error) {
	switch method {
	case "client.assetCache.get":
		b, err := a.cache.Get(target, str(p, "key"))
		if err != nil || b == nil {
			return nil, err
		}
		return Object{"data": base64.StdEncoding.EncodeToString(b)}, nil
	case "client.assetCache.put":
		b, err := base64.StdEncoding.DecodeString(str(p, "data"))
		if err != nil {
			return nil, err
		}
		return nil, a.cache.Put(target, str(p, "key"), b)
	case "client.call":
		if str(req, "method") == "attachment.read" {
			a.reads.Add(1)
			if a.failAll.Load() {
				return nil, errors.New("temporary read failure")
			}
			params := object(req["params"])
			chunk, err := a.store.Handle(ctx, assets.Scope(str(req, "provider"), str(req, "session")), "attachment.read", assets.Params{
				ID:     str(params, "id"),
				Offset: number(params, "offset"),
			})
			if err != nil {
				return nil, err
			}
			c := chunk.(assets.Chunk)
			return Object{"data": c.Data, "offset": c.Offset, "size": c.Size, "sha256": c.SHA256, "eof": c.EOF}, nil
		}
	}
	return a.API.Call(ctx, method, p, target, req)
}

func TestOffloadedDiffLazyLoadCacheAndRetry(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless controller test")
	}
	store := assets.New(t.TempDir())
	cache := &assets.Cache{Root: t.TempDir()}
	scope := assets.Scope("antigravity", "chat-1")

	mediumHunks := "@@ -1,1 +1,200 @@\n-mediumOld\n+mediumLoadedMarker\n" + strings.Repeat("+medium body line for offload test\n", 199)
	medID, medSHA, medSize, err := store.StoreDiff(scope, mediumHunks)
	if err != nil {
		t.Fatal(err)
	}
	// Large file > 128 KiB stays deferred until user clicks its header.
	largeLine := "+largeDeferredMarker_" + strings.Repeat("x", 90) + "\n"
	largeCount := 1400
	largeHunks := fmt.Sprintf("@@ -1,1 +1,%d @@\n-largeOld\n%s", largeCount, strings.Repeat(largeLine, largeCount))
	largeID, largeSHA, largeSize, err := store.StoreDiff(scope, largeHunks)
	if err != nil || largeSize <= diffAutoLoadFileBytes {
		t.Fatalf("expected large diff > 128 KiB: size=%d err=%v", largeSize, err)
	}

	api := &offloadedDiffAPI{API: newDemoAPI(), store: store, cache: cache}
	api.failAll.Store(true)

	turn := Object{"id": "t1", "status": "completed", "items": []Object{
		{"role": "user", "type": "userMessage", "id": "u1", "text": "update files"},
		{"role": "system", "type": "turnDiff", "id": "reignhub:turn-diff:t1", "status": "completed", "fileChanges": []Object{
			{"path": "small.go", "hunks": "@@ -1,1 +1,1 @@\n-old\n+smallInline\n", "added": 1, "deleted": 1},
			{"path": "medium.go", "added": 200, "deleted": 1, "assetId": medID, "assetSize": medSize, "assetSha256": medSHA},
			{"path": "huge.go", "added": largeCount, "deleted": 1, "assetId": largeID, "assetSize": largeSize, "assetSha256": largeSHA},
		}},
		{"role": "assistant", "type": "agentMessage", "id": "a1", "text": "done"},
	}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, api)
		s.applyColors()
		s.target = "remote-host"
		s.selected = Object{"id": "chat-1", "providerId": "antigravity", "title": "ACP Diff"}
		s.transcript = Object{"session": s.selected, "turns": []Object{turn}}
		s.rebuildMessages()
		return core.View{Style: fill, Children: []core.Node{
			s.conversation(cx, true),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(960, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))

	chip := "id:turn-changes-t1"
	app.WaitFor(chip, 2*time.Second)
	// Exact total counts across inline + offloaded + deferred files appear immediately on the pill.
	app.Find(chip + " >> text:+1601")
	app.Find(chip + " >> text:−3")
	if api.reads.Load() != 0 {
		t.Fatal("diff body was fetched before opening review dialog")
	}

	app.Press(chip)
	app.WaitFor("id:diff-file-medium.go", 2*time.Second)
	// First auto-load failed -> retry control appears for medium.go while huge.go stays deferred.
	app.WaitFor("id:diff-retry-medium.go", 3*time.Second)
	if app.Find("id:diff-file-huge.go").Props.Expanded {
		t.Fatal("large offloaded file should start collapsed/deferred")
	}

	// Recover network: clicking huge.go loads it on demand and expands it.
	api.failAll.Store(false)
	app.Press("id:diff-file-huge.go")
	app.WaitFor("id:diff-select-huge.go", 3*time.Second)
	if !app.Find("id:diff-file-huge.go").Props.Expanded {
		t.Fatal("large file did not expand after on-demand load")
	}

	// Retry loads medium.go successfully and caches it.
	app.Press("id:diff-retry-medium.go")
	app.WaitForGone("id:diff-retry-medium.go", 3*time.Second)
	app.WaitFor("id:diff-select-medium.go", 3*time.Second)

	// Close and reopen: medium.go is served from controller cache with zero extra RPCs.
	readsAfterLoad := api.reads.Load()
	app.Press("id:diff-close")
	app.WaitForGone("id:dialog-code-changes", time.Second)
	app.Press(chip)
	app.WaitFor("id:diff-select-medium.go", 2*time.Second)
	if api.reads.Load() != readsAfterLoad {
		t.Fatalf("expected cached diff without RPCs, reads went %d -> %d", readsAfterLoad, api.reads.Load())
	}
}
