package hubui

import (
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func assertSearchMessageCentered(t *testing.T, app *nsgotest.App, area, message string) {
	t.Helper()
	box := globalBounds(app.Find("id:" + area))
	text := globalBounds(app.Find("text:" + message))
	dx := text.Origin.X + text.Size.Width/2 - box.Origin.X - box.Size.Width/2
	dy := text.Origin.Y + text.Size.Height/2 - box.Origin.Y - box.Size.Height/2
	if box.Size.Height <= text.Size.Height || math.Abs(float64(dx)) > 1.5 || math.Abs(float64(dy)) > 1.5 {
		t.Fatalf("search message %q is not centered in %s: area=%v text=%v", message, area, box, text)
	}
}

func TestSidebarEmptyGuidanceAndRecovery(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &localDemo{newDemoAPI()})
		s.applyColors()
		s.target = "local"
		s.devices = []Object{{"id": "local", "local": true, "connected": true}}
		s.catalogue("local").loaded = true
		return s.directory(cx)
	}, nsgotest.Size(300, 760), nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Find("id:empty-sessions-action")
	if app.Exists("id:section:all") || app.Exists("id:section:working") || app.Exists("id:section:pinned") {
		t.Fatal("repeated global empty states")
	}
	app.Screenshot("sidebar-first-use-light")
	sidebarMenuAction(app, "theme-toggle")
	app.Screenshot("sidebar-first-use-dark")
	app.Press("id:empty-sessions-action")
	if s.dialog.GetUntracked() != "local" {
		t.Fatal("onboarding did not lead to local Agents")
	}
	app.Post(func() {
		s.cx.Post(func() {
			s.catalogue("local").polling, s.polling = true, true
			s.changed()
		})
	})
	app.Settle()
	if app.Exists("id:sessions-loading") {
		t.Fatal("periodic refresh flickered the settled empty state")
	}
	app.Post(func() {
		s.cx.Post(func() {
			s.connection("local").issues["catalogue"] = "fixture unavailable"
			s.changed()
		})
	})
	app.WaitFor("text:暂时无法获取会话", time.Second)
	app.Press("id:empty-sessions-action")
	if s.dialog.GetUntracked() != "connection-status" {
		t.Fatal("failure had no recovery path")
	}
	app.Post(func() {
		s.cx.Post(func() {
			delete(s.connection("local").issues, "catalogue")
			s.sessions = []Object{{"id": "first", "providerId": "codex-app", "deviceId": "local", "title": "First session", "cwd": "/fixture"}}
			s.catalogueVersion++
			s.changed()
		})
	})
	app.WaitFor("text:First session", time.Second)
	if app.Exists("id:section:working") {
		t.Fatal("idle catalogue showed Working")
	}
	if app.Exists("id:session-list-placeholder") {
		t.Fatal("empty guidance covered recovered sessions")
	}
	app.Post(func() { s.cx.Post(func() { s.filters.Agents = map[string]bool{"other": true}; s.filtersChanged() }) })
	app.WaitFor("id:all-filter-empty", time.Second)
	if app.Exists("id:session-list-placeholder") || app.Exists("id:section:working") {
		t.Fatal("filtered result became onboarding or duplicate empty state")
	}
	assertSearchMessageCentered(t, app, "sidebar-session-area", "没有匹配的会话，可以清除筛选后重试。")
	openSessionFilters(app)
	app.Press("id:reset-session-filters")
	app.WaitFor(sessionSelector("local", "codex-app", "first"), time.Second)
	if app.Exists("id:session-filter-panel") {
		closeSectionFilters(app)
	}
	app.Press("id:session-search")
	app.Type("id:session-search", "not-a-session")
	app.WaitFor("id:search-empty", time.Second)
	assertSearchMessageCentered(t, app, "sidebar-session-area", "没有匹配的会话")
	app.Screenshot("session-search-empty-dark")
	app.Press("id:session-search-clear")
	app.WaitFor(sessionSelector("local", "codex-app", "first"), time.Second)
}
