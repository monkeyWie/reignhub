package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMobileHeaderOverlaysMessages(t *testing.T)     { testMobileHeader(t, false) }
func TestMobileHeaderOverlaysMessagesDark(t *testing.T) { testMobileHeader(t, true) }

func testMobileHeader(t *testing.T, dark bool) {
	t.Helper()
	text := strings.Repeat("这是一段较长的回复。滚动时，消息应当从顶部悬浮导航下面经过，逐渐淡出，而不是被挤到下面。\n\n", 25)
	transcript := Object{"turns": []Object{{"id": "turn", "status": "completed", "items": []Object{{"id": "answer", "role": "assistant", "text": text}}}}}
	// Mount the workspace so the anchor and its popup share the production safe area.
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.selected = Object{"id": "header-test", "providerId": "codex-app", "title": "会话"}
		return s.workspaceView(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	initialFade := globalBounds(app.Find("id:conversation-header-fade"))
	app.Post(func() {
		s.cx.Post(func() {
			s.selected["title"] = "带有很长标题的多行会话不会把顶部按钮挤出屏幕"
			s.selected["cwd"] = "/Users/example/projects/long-project-name"
			if dark {
				s.dark = true
				s.cx.SetAppearance(core.AppearanceDark)
			}
			s.setTranscript(transcript)
			s.changed()
		})
	})
	app.Settle()
	conversation := globalBounds(app.Find("id:conversation"))
	timeline := globalBounds(app.Find("id:timeline"))
	header := globalBounds(app.Find("id:conversation-header"))
	if timeline.Origin.Y != conversation.Origin.Y || header.Origin.Y != timeline.Origin.Y {
		t.Fatalf("header displaced the list: conversation=%v timeline=%v header=%v", conversation, timeline, header)
	}
	for _, id := range []string{"mobile-menu", "conversation-title-pill", "conversation-more"} {
		b := globalBounds(app.Find("id:" + id))
		if b.Origin.X < conversation.Origin.X || b.Origin.X+b.Size.Width > conversation.Origin.X+conversation.Size.Width+.5 {
			t.Fatalf("%s exceeds phone width: %v", id, b)
		}
	}
	fade := app.Find("id:conversation-header-fade")
	fadeBounds := globalBounds(fade)
	title := globalBounds(app.Find("id:conversation-title-pill"))
	edgeDifference := (fadeBounds.Origin.Y + fadeBounds.Size.Height) - (title.Origin.Y + title.Size.Height)
	if initialFade != fadeBounds || fadeBounds.Size.Height == 0 || edgeDifference < -1 || edgeDifference > 1 {
		t.Fatalf("loading history must keep the fade within the controls: initial=%v loaded=%v title=%v", initialFade, fadeBounds, title)
	}
	if fade.Props.PointerEvents != core.PointerEventsNone {
		t.Fatal("fade intercepts message interactions")
	}
	if app.Find("id:conversation-header").Props.PointerEvents != core.PointerEventsBoxNone {
		t.Fatal("empty toolbar area intercepts scrolling")
	}
	list := app.Find("id:chat-message-list")
	distance := core.Points(140)
	if list.Offset.Y > 140 {
		distance = -140
	}
	app.Scroll("id:chat-message-list", distance)
	if globalBounds(app.Find("id:conversation-header")) != header {
		t.Fatal("toolbar moved with messages")
	}
	app.Screenshot(map[bool]string{false: "mobile-floating-header", true: "mobile-floating-header-dark"}[dark])
	if app.Exists("id:downloads") || app.Exists("id:attachment-cache") || title.Size.Width < 128 {
		t.Fatal("secondary controls crowded the title", title)
	}
	wifi := globalBounds(app.Find("id:connection-status-demo-device"))
	more := globalBounds(app.Find("id:conversation-more"))
	if wifi.Size.Width < 43 || wifi.Origin.X+wifi.Size.Width > more.Origin.X+1 {
		t.Fatal("connection target is not immediately before More", wifi, more)
	}
	if app.Exists("id:conversation-more-count") {
		t.Fatal("unused menu actions showed a badge")
	}
	app.Post(func() {
		s.downloads.count.Set(2)
		s.portMappings = []portMapping{{device: s.target}, {device: "another-device"}}
		s.changed()
	})
	total := "3"
	if isWeb() {
		total = "2"
	}
	app.WaitFor("id:conversation-more-count >> text:"+total, time.Second)
	if globalBounds(app.Find("id:conversation-more")) != more {
		t.Fatal("the badge moved the More button")
	}
	app.Screenshot(choose(dark, "mobile-more-count-dark", "mobile-more-count"))
	app.Press("id:conversation-more")
	app.Find("id:downloads-count >> text:2")
	if !isWeb() {
		app.Find("id:ports-count >> text:1")
	}
	caption := app.Find("id:conversation-actions-title")
	if caption.Text != str(s.selected, "title") {
		t.Fatal("menu heading does not identify conversation")
	}
	top := globalBounds(caption)
	if top.Origin.Y < more.Origin.Y-1 || top.Origin.Y+top.Size.Height > more.Origin.Y+more.Size.Height+1 || top.Origin.X <= more.Origin.X-270 {
		t.Fatal("menu heading must occupy the original More row", top, more)
	}
	app.Screenshot(choose(dark, "mobile-header-actions-dark", "mobile-header-actions"))
	app.Post(func() { s.downloads.count.Set(0) })
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:downloads-count") })
	if app.Exists("id:attachment-cache") {
		t.Fatal("device cache is in the conversation menu")
	}
	app.Press("id:downloads")
	app.WaitUntil(time.Second, func() bool { return s.dialog.GetUntracked() == "downloads" })
}

func waitCompactConnection(app *nsgotest.App, status string) {
	app.WaitUntil(time.Second, func() bool { return app.Find("id:connection-status-demo-device").Props.Label == status })
}
