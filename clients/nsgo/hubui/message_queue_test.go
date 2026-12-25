package hubui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func queueViewFixture() Object {
	return Object{"state": "ready", "messages": []Object{
		{"id": "next", "text": "然后更新文档，并同步类型。\n保留这一段完整说明。", "status": "queued", "attachments": []Object{{"name": "界面示意.png", "kind": "image"}}},
		{"id": "same-text", "text": "然后更新文档，并同步类型。\n保留这一段完整说明。", "status": "queued"},
	}}
}

func TestMessageQueueLayoutPreviewAndEditorStability(t *testing.T) {
	for _, width := range []core.Points{390, 1100} {
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%g-dark-%t", width, dark), func(t *testing.T) {
				var s *State
				app := startRenderedView(t, func(cx *core.Scope) core.Node {
					s = newState(cx, newDemoAPI())
					s.applyColors()
					s.width.Set(width)
					s.devices = []Object{{"id": "demo-device", "connected": true}}
					s.target = "demo-device"
					s.selected = Object{"id": "demo-chat", "providerId": "codex-app", "title": "文档更新"}
					s.setTranscript(Object{"queue": queueViewFixture(), "turns": []Object{{"id": "active", "status": "inProgress", "items": []Object{{"id": "answer", "role": "assistant", "phase": "commentary", "text": "明白，我会整理文档并更新相关说明。"}}}}})
					s.draft.Set("保留当前草稿")
					return s.conversation(cx, false)
				}, nsgotest.Size(width, 844), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Dark: dark, Locale: "zh-CN"}))
				editor := app.Find("id:chat-input").ID
				queue := globalBounds(app.Find("id:message-queue"))
				composer := globalBounds(app.Find("id:composer-card"))
				if queue.Origin.X < 0 || queue.Origin.X+queue.Size.Width > width || queue.Origin.Y+queue.Size.Height > composer.Origin.Y+1 {
					t.Fatalf("queue layout: %+v composer %+v", queue, composer)
				}
				app.Find("id:queued-message-next")
				app.Find("id:queued-message-same-text")
				app.Screenshot(fmt.Sprintf("message-queue-%g-dark-%t", width, dark))
				app.Press("id:queued-message-next")
				app.WaitFor("id:queued-message-preview-next", time.Second)
				app.Find("text:界面示意.png")
				popup := app.Find("id:queued-message-preview-next").ID
				for i := 0; i < 3; i++ {
					app.Post(func() {
						s.cx.Post(func() {
							s.transcript, _ = applyEvents(s.transcript, []Object{{"kind": "queue", "queue": queueViewFixture()}})
							s.changed()
						})
					})
					app.Settle()
					if app.Find("id:queued-message-preview-next").ID != popup {
						t.Fatal("queue refresh replaced open preview")
					}
				}
				app.Screenshot(fmt.Sprintf("message-queue-preview-%g-dark-%t", width, dark))
				app.Press("id:queued-message-close-next")
				app.Post(func() {
					s.cx.Post(func() {
						s.transcript, _ = applyEvents(s.transcript, []Object{{"kind": "queue", "queue": Object{"state": "unknown"}}})
						s.changed()
					})
				})
				app.WaitFor("text:待发送 · 等待同步", time.Second)
				app.Find("id:queued-message-next")
				app.Post(func() {
					s.cx.Post(func() {
						s.transcript, _ = applyEvents(s.transcript, []Object{{"kind": "queue", "queue": Object{"state": "ready", "messages": []Object{}}}})
						s.changed()
					})
				})
				app.WaitUntil(time.Second, func() bool { return !app.Exists("id:message-queue") })
				if v := app.Find("id:chat-input"); v.ID != editor || v.Text != "保留当前草稿" {
					t.Fatal("queue consumed draft or rebuilt editor")
				}
			})
		}
	}
}

func TestMessageQueueLongListAndCachedState(t *testing.T) {
	q := queueViewFixture()
	rows := objects(q["messages"])
	for i := 0; i < 18; i++ {
		rows = append(rows, Object{"id": fmt.Sprint(i), "text": strings.Repeat("长消息🙂", 100), "status": "queued"})
	}
	q["messages"] = rows
	app, s := conversationFixture(t, newDemoAPI(), 390, Object{"queue": q}, false)
	app.Find("text:待发送 · 等待同步")
	if b := globalBounds(app.Find("id:message-queue-scroll")); b.Size.Height > 145 {
		t.Fatal("queue pushed composer out of viewport", b)
	}
	if len(objects(object(s.snapshotProjection()["queue"])["messages"])) != 20 {
		t.Fatal("queue lost from cache")
	}
	app.Post(func() { s.cx.Post(func() { s.transcript = Object{}; s.changed() }) })
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:message-queue") })
}

func longTranscriptFixture(turnCount int) []Object {
	turns := make([]Object, 0, turnCount)
	for i := range turnCount {
		turns = append(turns, Object{"id": fmt.Sprintf("t%d", i), "status": "completed", "items": []Object{
			{"id": fmt.Sprintf("u%d", i), "role": "user", "text": fmt.Sprintf("user prompt %d\nsecond line\nthird line", i)},
			{"id": fmt.Sprintf("a%d", i), "role": "assistant", "text": strings.Repeat("assistant response content ", 18)},
		}})
	}
	return turns
}

func largeQueueFixture(extra int) Object {
	q := queueViewFixture()
	rows := objects(q["messages"])
	for i := range extra {
		rows = append(rows, Object{"id": fmt.Sprintf("q-%d", i), "text": fmt.Sprintf("queued follow-up %d", i), "status": "queued"})
	}
	q["messages"] = rows
	return q
}

func TestMessageQueueKeepsComposerVisibleWithLongHistory(t *testing.T) {
	t.Run("desktop-long-history-delegation-and-terminal", func(t *testing.T) {
		const winW, winH core.Points = 1100, 720
		var s *State
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			s = workspaceLayoutFixture(cx)
			s.setAppearance("dark")
			s.selected = s.sessions[0]
			s.devices[0]["terminal"] = true
			s.selected["cwd"] = "/work/reign"
			s.setTranscript(Object{"turns": longTranscriptFixture(30)})
			return s.workspaceView(cx)
		}, nsgotest.Size(winW, winH), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
		app.Settle()

		assertComposerInBounds := func(stage string, maxBottom core.Points, expectQueue bool) {
			t.Helper()
			composer := globalBounds(app.Find("id:composer-card"))
			input := globalBounds(app.Find("id:chat-input"))
			if composer.Origin.Y < 40 || composer.Origin.Y+composer.Size.Height > maxBottom+1 {
				t.Fatalf("%s: composer pushed out of bounds %+v (limit %.1f)", stage, composer, maxBottom)
			}
			if input.Origin.Y < composer.Origin.Y || input.Origin.Y+input.Size.Height > composer.Origin.Y+composer.Size.Height+1 {
				t.Fatalf("%s: input %+v outside composer %+v", stage, input, composer)
			}
			if expectQueue {
				queue := globalBounds(app.Find("id:message-queue"))
				scroll := globalBounds(app.Find("id:message-queue-scroll"))
				if queue.Size.Height < 40 || scroll.Size.Height < 20 || queue.Origin.Y+queue.Size.Height > composer.Origin.Y+1 {
					t.Fatalf("%s: queue collapsed or overlapped composer: queue=%+v scroll=%+v composer=%+v", stage, queue, scroll, composer)
				}
			}
		}

		assertComposerInBounds("baseline", winH, false)

		app.Post(func() {
			s.cx.Post(func() {
				next := copyObject(s.transcript)
				next["queue"] = largeQueueFixture(10)
				s.setTranscript(next)
				s.setDelegationLinks([]Object{
					{"id": "parent-link", "parentTarget": "local", "parentAgent": "codex-app", "parentSession": "parent-1", "parentTurn": "t1", "target": "local", "agent": "codex-app", "session": str(s.selected, "id"), "state": "inProgress", "active": true},
				})
				s.changed()
			})
		})
		app.WaitFor("id:message-queue", 2*time.Second)
		app.WaitFor("id:delegation-parent-link", 2*time.Second)
		app.Settle()
		assertComposerInBounds("queue-and-delegation", winH, true)
		bar := globalBounds(app.Find("id:delegation-bar-"))
		queue := globalBounds(app.Find("id:message-queue"))
		if bar.Origin.Y+bar.Size.Height > queue.Origin.Y+1 {
			t.Fatalf("delegation bar %+v overlapped queue %+v", bar, queue)
		}
		// Queue preview popover must still open cleanly when message-queue clips overflow.
		app.Press("id:queued-message-next")
		app.WaitFor("id:queued-message-preview-next", time.Second)
		app.Press("id:queued-message-close-next")
		app.WaitForGone("id:queued-message-preview-next", time.Second)

		// Opening the terminal reduces chat height; queue yields space so the composer stays visible.
		app.Post(func() {
			s.cx.Post(func() {
				s.toggleTerminal()
			})
		})
		app.WaitFor("id:conversation-split-handle-0", 2*time.Second)
		app.Settle()
		handle := globalBounds(app.Find("id:conversation-split-handle-0"))
		assertComposerInBounds("terminal-open", handle.Origin.Y, true)
	})

	t.Run("phone-long-history-with-keyboard", func(t *testing.T) {
		const winW, winH core.Points = 390, 760
		env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
		var s *State
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			s = workspaceLayoutFixture(cx)
			s.width.Set(winW)
			s.selected = s.sessions[0]
			s.setTranscript(Object{"turns": longTranscriptFixture(24), "queue": largeQueueFixture(10)})
			return s.workspaceView(cx)
		}, nsgotest.Size(winW, winH), nsgotest.Environment(env))
		app.WaitFor("id:message-queue", 2*time.Second)
		app.Settle()

		check := func(stage string, maxBottom core.Points) {
			t.Helper()
			composer := globalBounds(app.Find("id:composer-card"))
			queue := globalBounds(app.Find("id:message-queue"))
			if composer.Origin.Y+composer.Size.Height > maxBottom+1 {
				t.Fatalf("%s: phone composer pushed below limit %.1f: %+v", stage, maxBottom, composer)
			}
			if queue.Size.Height < 30 || queue.Origin.Y+queue.Size.Height > composer.Origin.Y+1 {
				t.Fatalf("%s: phone queue collapsed or overlapped composer: queue=%+v composer=%+v", stage, queue, composer)
			}
		}
		check("keyboard-closed", winH)
		if nsgotest.Target() == "" || nsgotest.Target() == "headless" {
			env.KeyboardHeight = 300
			app.SetEnvironment(env)
			app.Settle()
			check("keyboard-open", winH-env.KeyboardHeight)
		}
	})

	t.Run("locked-composer-long-history", func(t *testing.T) {
		const winW, winH core.Points = 1100, 720
		var s *State
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			s = workspaceLayoutFixture(cx)
			s.selected = s.sessions[0]
			s.recordWriteAccess("local", "codex-app", str(s.selected, "id"), writeLocked)
			s.setTranscript(Object{"turns": longTranscriptFixture(30), "queue": largeQueueFixture(10)})
			return s.workspaceView(cx)
		}, nsgotest.Size(winW, winH), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
		app.WaitFor("id:locked-composer", 2*time.Second)
		app.WaitFor("id:message-queue", 2*time.Second)
		app.Settle()
		locked := globalBounds(app.Find("id:locked-composer"))
		queue := globalBounds(app.Find("id:message-queue"))
		if locked.Origin.Y+locked.Size.Height > winH+1 {
			t.Fatalf("locked composer pushed out of viewport: %+v", locked)
		}
		if queue.Size.Height < 40 || queue.Origin.Y+queue.Size.Height > locked.Origin.Y+1 {
			t.Fatalf("locked queue collapsed or overlapped card: queue=%+v locked=%+v", queue, locked)
		}
	})
}

func TestMessageQueueStreamReplaysOverStaleSnapshot(t *testing.T) {
	f := &independentStreamAPI{demoAPI: newDemoAPI(), snapshots: make(chan snapshotRequest, 4), events: make(chan Object, 8), approvalsStarted: make(chan struct{})}
	cached := Object{"queue": queueViewFixture(), "turns": []Object{{"id": "reply", "status": "inProgress", "items": []Object{}}}}
	app, s := conversationFixture(t, f, 390, cached, true)
	app.Post(func() { s.cx.Post(s.startSessionWatch) })
	app.WaitUntil(time.Second, func() bool { return len(f.snapshots) > 0 })
	request := <-f.snapshots
	request.reply <- Object{"streamEpoch": "live", "streamCursor": 0, "queue": queueViewFixture(), "turns": cached["turns"]}
	app.WaitUntil(time.Second, func() bool { app.Settle(); return s.stream.baseline })
	f.events <- Object{"epoch": "live", "cursor": 0, "events": []Object{{"kind": "snapshot"}}}
	app.WaitUntil(time.Second, func() bool { return len(f.snapshots) > 0 })
	request = <-f.snapshots
	f.events <- Object{"epoch": "live", "cursor": 1, "events": []Object{{"id": 1, "kind": "queue", "queue": Object{"state": "ready", "messages": []Object{}}}}}
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:message-queue") })
	request.reply <- Object{"streamEpoch": "live", "streamCursor": 0, "queue": queueViewFixture(), "turns": cached["turns"]}
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:transcript-syncing") })
	if app.Exists("id:message-queue") {
		t.Fatal("stale history resurrected consumed queue")
	}
	if len(s.messageRows) != 0 {
		t.Fatal("queued messages leaked into transcript", s.messageRows)
	}
}

func TestMessageQueuePartialSourceFailureRetainsOtherMessages(t *testing.T) {
	old := Object{"state": "ready", "messages": []Object{{"id": "server", "text": "server input"}, {"id": "local", "text": "old"}}}
	next := Object{"state": "unknown", "messages": []Object{{"id": "local", "text": "new"}}}
	merged := mergeMessageQueue(old, next)
	rows := objects(merged["messages"])
	if str(merged, "state") != "unknown" || len(rows) != 2 || str(rows[0], "text") != "new" || str(rows[1], "id") != "server" {
		t.Fatal("partial read erased known queue", merged)
	}
	if len(objects(mergeMessageQueue(merged, Object{"state": "ready", "messages": []Object{}})["messages"])) != 0 {
		t.Fatal("ready empty queue did not clear stale rows")
	}
}

func TestCachedMessageQueueClearsOnCompletedSnapshot(t *testing.T) {
	cached := Object{"queue": queueViewFixture()}
	page := Object{"turns": []Object{{"id": "t"}}}
	if len(objects(object(previewTranscript(cached, page)["queue"])["messages"])) != 2 {
		t.Fatal("a history fragment discarded the cached queue")
	}
	if _, present := mergeLatest(cached, page)["queue"]; present {
		t.Fatal("a complete snapshot with no queue resurrected cached messages")
	}
}

func TestZCodeComposerQueue(t *testing.T) {
	f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 2)}
	var s *State
	active := Object{"id": "current", "status": "inProgress", "items": []Object{{"id": "answer", "role": "assistant", "text": "正在检查这个项目。"}}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		s.width.Set(340)
		s.devices = []Object{{"id": "demo-device", "connected": true}}
		s.target = "demo-device"
		s.providers = []Object{{"id": "zcode", "name": "ZCode", "capabilities": Object{"send": true, "queueInput": true, "interrupt": true, "imageInput": true}}}
		s.selected = Object{"id": "example", "providerId": "zcode", "model": "GLM-5.4", "title": "消息队列"}
		s.recordWriteAccess(s.target, "zcode", "example", writeAllowed)
		s.model = "GLM-5.4"
		s.models = []Object{{"id": s.model, "name": s.model}}
		s.setTranscript(Object{"session": s.selected, "turns": []Object{active}})
		return s.conversation(cx, false)
	}, nsgotest.Size(340, 760), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	editor := app.Find("id:chat-input").ID
	app.Type("id:chat-input", "再检查一下移动端")
	app.WaitFor("id:model-agent-zcode", time.Second)
	b := app.Find("id:send-message")
	if b.Props.Disabled || !strings.Contains(b.Props.Label, "队列") {
		t.Fatal("missing queue button", b.Props.Label)
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
	r := <-f.requests
	if str(r.params, "method") != "queue.add" || str(r.params, "turn") != "current" || str(r.params, "text") != "再检查一下移动端" {
		t.Fatal(r.params)
	}
	r.result <- nil
	app.WaitForGone("id:send-loading", time.Second)
	app.Post(func() {
		s.setTranscript(Object{"session": s.selected, "turns": []Object{active}, "queue": queueViewFixture()})
		s.changed()
	})
	app.WaitFor("id:queued-message-next", time.Second)
	if v := app.Find("id:chat-input"); v.ID != editor || v.Text != "" || len(s.outgoing[s.key()]) != 0 {
		t.Fatal("queued input duplicated or editor changed")
	}
	app.Type("id:chat-input", "还有一件事")
	app.Settle()
	app.Screenshot("zcode-queue")
	app.Press("id:queued-message-next")
	app.WaitFor("id:queue-remove-next", time.Second)
	app.Press("id:queue-remove-next")
	app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
	r = <-f.requests
	if str(r.params, "method") != "queue.remove" || str(object(r.params["params"]), "id") != "next" {
		t.Fatal(r.params)
	}
	r.result <- nil
}

func TestMessageQueueDesktopInlineActionsAndCompactPreview(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark-%t", dark), func(t *testing.T) {
			f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 4)}
			var s *State
			queue := Object{"state": "ready", "messages": []Object{
				{"id": "paused-head", "text": "测试2下", "status": "paused"},
				{"id": "second", "text": "然后更新文档，并同步类型。\n保留这一段完整说明。", "status": "queued", "attachments": []Object{{"name": "界面示意.png", "kind": "image"}}},
			}}
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = newState(cx, f)
				s.applyColors()
				s.setAppearance(choose(dark, "dark", "light"))
				s.width.Set(900)
				s.devices = []Object{{"id": "demo-device", "connected": true}}
				s.target = "demo-device"
				s.providers = []Object{{"id": "zcode", "name": "ZCode", "capabilities": Object{"send": true, "queueInput": true, "interrupt": true}}}
				s.selected = Object{"id": "example", "providerId": "zcode", "model": "GLM-5.4", "title": "消息队列"}
				s.recordWriteAccess(s.target, "zcode", "example", writeAllowed)
				s.setTranscript(Object{"session": s.selected, "queue": queue, "turns": []Object{{"id": "t1", "status": "completed", "items": []Object{{"id": "a1", "role": "assistant", "text": "正在处理上一轮输出。"}}}}})
				return s.conversation(cx, false)
			}, nsgotest.Size(900, 520), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: dark, Locale: "zh-CN"}))
			app.WaitFor("id:queued-message-paused-head", time.Second)
			app.Settle()

			// Short queued message should open a compact popover rather than an oversized card.
			app.Press("id:queued-message-paused-head")
			app.WaitFor("id:queued-message-preview-paused-head", time.Second)
			app.WaitFor("id:queue-remove-paused-head", time.Second)
			app.WaitFor("id:queue-resume-paused-head", time.Second)
			preview := globalBounds(app.Find("id:queued-message-preview-paused-head"))
			if preview.Size.Width > 382 || preview.Size.Width < 200 {
				t.Fatalf("unexpected short preview width: %+v", preview)
			}
			app.Screenshot(fmt.Sprintf("queue-paused-preview-dark-%t", dark))
			app.Press("id:queued-message-close-paused-head")
			app.WaitForGone("id:queued-message-preview-paused-head", time.Second)

			// Inline resume on paused head triggers queue.resume directly without opening the preview.
			app.Press("id:queue-row-resume-paused-head")
			app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
			r := <-f.requests
			if str(r.params, "method") != "queue.resume" || str(object(r.params["params"]), "id") != "paused-head" {
				t.Fatalf("unexpected inline resume RPC: %+v", r.params)
			}
			app.WaitFor("id:queue-loading-paused-head", time.Second)
			if app.Exists("id:queued-message-preview-paused-head") {
				t.Fatal("inline resume should not open preview popover")
			}
			r.result <- nil
			app.WaitForGone("id:queue-loading-paused-head", time.Second)

			// Inline remove triggers queue.remove directly without opening the preview.
			app.Hover("id:queued-message-second")
			app.Settle()
			app.Press("id:queue-row-remove-second")
			app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
			r = <-f.requests
			if str(r.params, "method") != "queue.remove" || str(object(r.params["params"]), "id") != "second" {
				t.Fatalf("unexpected inline remove RPC: %+v", r.params)
			}
			app.WaitFor("id:queue-loading-second", time.Second)
			if app.Exists("id:queued-message-preview-second") {
				t.Fatal("inline remove should not open preview popover")
			}
			r.result <- nil
			app.WaitForGone("id:queue-loading-second", time.Second)
		})
	}
}

func TestSendButtonDefaultSteerAndDeliveryMenuDesktop(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark-%t", dark), func(t *testing.T) {
			f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 4)}
			var s *State
			active := Object{"id": "current", "status": "inProgress", "items": []Object{{"id": "answer", "role": "assistant", "text": "正在处理当前任务。"}}}
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = newState(cx, f)
				s.applyColors()
				s.setAppearance(choose(dark, "dark", "light"))
				s.width.Set(960)
				s.devices = []Object{{"id": "demo-device", "connected": true}}
				s.target = "demo-device"
				s.providers = []Object{{"id": "zcode", "name": "ZCode", "capabilities": Object{"send": true, "steer": true, "queueInput": true, "interrupt": true}}}
				s.selected = Object{"id": "example", "providerId": "zcode", "model": "GLM-5.4", "title": "发送模式"}
				s.recordWriteAccess(s.target, "zcode", "example", writeAllowed)
				s.model = "GLM-5.4"
				s.models = []Object{{"id": s.model, "name": s.model}}
				s.setTranscript(Object{"session": s.selected, "turns": []Object{active}})
				return s.conversation(cx, false)
			}, nsgotest.Size(960, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: dark, Locale: "zh-CN"}))

			// Empty draft shows Stop; right-clicking Stop must not open the send delivery menu.
			app.RightClick("id:send-message")
			app.Settle()
			if app.Exists("id:send-delivery-direct") {
				t.Fatal("stop button opened delivery menu")
			}

			// Default click during an active turn steers immediately when supported.
			app.Type("id:chat-input", "先直接插话")
			app.Settle()
			b := app.Find("id:send-message")
			if b.Props.Disabled || b.Props.Label != "发送消息" {
				t.Fatalf("expected steer send button, got disabled=%t label=%q", b.Props.Disabled, b.Props.Label)
			}
			app.Press("id:send-message")
			app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
			r := <-f.requests
			if str(r.params, "method") != "steer" || str(r.params, "turn") != "current" || str(r.params, "text") != "先直接插话" {
				t.Fatalf("default click should steer, got %+v", r.params)
			}
			r.result <- nil
			app.WaitForGone("id:send-loading", time.Second)

			// Right-clicking send button opens the delivery menu with direct send & enqueue.
			app.Type("id:chat-input", "放到队列后面")
			app.Settle()
			app.RightClick("id:send-message")
			app.WaitFor("id:send-delivery-direct", time.Second)
			app.WaitFor("id:send-delivery-queue", time.Second)
			if app.Find("id:send-delivery-direct").Props.Disabled || app.Find("id:send-delivery-queue").Props.Disabled {
				t.Fatal("expected both direct send and queue items enabled for steer+queueInput agent")
			}
			app.Screenshot(fmt.Sprintf("send-delivery-menu-desktop-dark-%t", dark))
			app.Press("id:send-delivery-queue")
			app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
			r = <-f.requests
			if str(r.params, "method") != "queue.add" || str(r.params, "turn") != "current" || str(r.params, "text") != "放到队列后面" {
				t.Fatalf("queue menu item should enqueue, got %+v", r.params)
			}
			// Explicit queue.add must not leak a user bubble into messageRows.
			for _, row := range s.messageRows {
				if row.Text == "放到队列后面" {
					t.Fatal("queued message leaked into transcript rows")
				}
			}
			r.result <- nil
			app.WaitForGone("id:send-loading", time.Second)

			// Right-clicking again and choosing direct send steers immediately.
			app.Type("id:chat-input", "再次直接发送")
			app.Settle()
			app.RightClick("id:send-message")
			app.WaitFor("id:send-delivery-direct", time.Second)
			app.Press("id:send-delivery-direct")
			app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
			r = <-f.requests
			if str(r.params, "method") != "steer" || str(r.params, "text") != "再次直接发送" {
				t.Fatalf("direct menu item should steer, got %+v", r.params)
			}
			r.result <- nil
			app.WaitForGone("id:send-loading", time.Second)
		})
	}
}

func TestSendButtonDeliveryMenuPhoneLongPress(t *testing.T) {
	f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 4)}
	var s *State
	const winW, winH, kbH core.Points = 390, 760, 300
	active := Object{"id": "current", "status": "inProgress", "items": []Object{{"id": "answer", "role": "assistant", "text": "正在执行移动端任务。"}}}
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
	if nsgotest.Target() == "" {
		env.KeyboardHeight = kbH
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		s.width.Set(winW)
		s.devices = []Object{{"id": "demo-device", "connected": true}}
		s.target = "demo-device"
		s.providers = []Object{{"id": "zcode", "name": "ZCode", "capabilities": Object{"send": true, "steer": true, "queueInput": true, "interrupt": true}}}
		s.selected = Object{"id": "example", "providerId": "zcode", "model": "GLM-5.4", "title": "移动端菜单"}
		s.recordWriteAccess(s.target, "zcode", "example", writeAllowed)
		s.model = "GLM-5.4"
		s.models = []Object{{"id": s.model, "name": s.model}}
		s.setTranscript(Object{"session": s.selected, "turns": []Object{active}})
		return s.conversation(cx, false)
	}, nsgotest.Size(winW, winH), nsgotest.Environment(env))

	app.Type("id:chat-input", "手机端长按入队")
	app.Settle()
	if nsgotest.Target() == "" {
		app.LongPress("id:send-message")
	} else {
		app.RightClick("id:send-message")
	}
	app.WaitFor("id:send-delivery-direct", time.Second)
	app.WaitFor("id:send-delivery-queue", time.Second)
	if len(f.requests) != 0 {
		t.Fatal("opening delivery menu also sent the message")
	}
	menuBounds := globalBounds(app.Find("id:send-delivery-menu"))
	sendBounds := globalBounds(app.Find("id:send-message"))
	if menuBounds.Origin.Y+menuBounds.Size.Height > sendBounds.Origin.Y+1 {
		t.Fatalf("delivery menu placed below or overlapping send button: menu=%+v send=%+v", menuBounds, sendBounds)
	}
	if env.KeyboardHeight > 0 && menuBounds.Origin.Y+menuBounds.Size.Height > winH-env.KeyboardHeight+1 {
		t.Fatalf("delivery menu covered by software keyboard (limit %.1f): menu=%+v", winH-env.KeyboardHeight, menuBounds)
	}
	app.Screenshot("send-delivery-menu-phone")
	app.Press("id:send-delivery-queue")
	app.WaitUntil(time.Second, func() bool { return len(f.requests) > 0 })
	r := <-f.requests
	if str(r.params, "method") != "queue.add" || str(r.params, "text") != "手机端长按入队" {
		t.Fatalf("mobile queue action sent %+v", r.params)
	}
	r.result <- nil
	app.WaitForGone("id:send-loading", time.Second)
}
