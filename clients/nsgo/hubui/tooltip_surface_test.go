package hubui

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestHoverPreviewsRequireActiveWindow(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("drives simulated window lifecycle")
	}
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.sessions[0]["status"] = "idle"
		s.api = &staticWorkspaceAPI{s.api}
		return core.View{Style: fill, Children: []core.Node{
			labelledIconButton(cx, "test-hint", "Action hint", lucide.Plus, func() {}),
			core.View{Style: fill.Merge(core.Style{Width: core.Pt(360)}), Children: []core.Node{s.directory(cx)}},
		}}
	}, nsgotest.Size(900, 940), nsgotest.Environment(env))
	for _, tc := range []struct{ trigger, preview string }{
		{"id:" + sessionRowID("all", s.sessions[0]), "id:session-hover-card"},
		{"id:test-hint", "text:Action hint"},
	} {
		app.Hover(tc.trigger)
		app.Advance(450 * time.Millisecond)
		app.WaitFor(tc.preview, time.Second)
		env.Lifecycle = core.LifecycleInactive
		app.SetEnvironment(env)
		app.Settle()
		if app.Exists(tc.preview) {
			t.Fatalf("%s remained open after switching away", tc.preview)
		}
		app.HoverOut()
		app.Hover(tc.trigger)
		app.Advance(450 * time.Millisecond)
		if app.Exists(tc.preview) {
			t.Fatalf("%s opened on an inactive window", tc.preview)
		}
		env.Lifecycle = core.LifecycleActive
		app.SetEnvironment(env)
		app.Settle()
		if app.Exists(tc.preview) {
			t.Fatalf("%s reopened from a stale hover", tc.preview)
		}
		app.HoverOut()
		app.Hover(tc.trigger)
		app.Advance(100 * time.Millisecond)
		env.Lifecycle = core.LifecycleBackground
		app.SetEnvironment(env)
		app.Advance(time.Second)
		if app.Exists(tc.preview) {
			t.Fatalf("%s opened after the window entered the background", tc.preview)
		}
		app.HoverOut()
		env.Lifecycle = core.LifecycleActive
		app.SetEnvironment(env)
		app.Hover(tc.trigger)
		app.Advance(450 * time.Millisecond)
		app.WaitFor(tc.preview, time.Second)
		app.HoverOut()
		app.Advance(450 * time.Millisecond)
	}
}

func TestIconTooltipPrefersTopAndFallsBelowAtViewportEdge(t *testing.T) {
	for _, top := range []core.Points{10, 160} {
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			cx.SetTheme(core.DefaultTheme())
			button := labelledIconButton(cx, "tooltip-action", "Action hint", lucide.Plus, func() {}).(core.View)
			tip := button.Tooltip.(base.Tooltip)
			tip.Open = func() bool { return true }
			button.Tooltip = tip
			button.Style.Position, button.Style.Top, button.Style.Left = core.Absolute, core.Pt(top), core.Pt(160)
			return core.View{Style: fill, Children: []core.Node{button}}
		}, nsgotest.Size(360, 300), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
		app.WaitFor("text:Action hint", time.Second)
		trigger, hint := app.Find("id:tooltip-action").Bounds(), app.Find("text:Action hint").Bounds()
		if top == 10 && hint.Origin.Y < trigger.Origin.Y+trigger.Size.Height {
			t.Fatal("top-edge tooltip failed to flip below", trigger, hint)
		}
		if top == 160 && hint.Origin.Y+hint.Size.Height > trigger.Origin.Y {
			t.Fatal("tooltip ignored available top space", trigger, hint)
		}
		if hint.Origin.X < 0 || hint.Origin.X+hint.Size.Width > 360 {
			t.Fatal("tooltip left viewport", hint)
		}
	}
}

// Exercise the actual tooltip surface independently from the platform test
// harness's hover/focus delivery; native pointer behavior is checked separately.
func TestSessionTooltipSurfaceLightAndDark(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.sessions[0]["providerId"] = "pi"
		s.sessions[0]["model"] = `{"id":"gpt-6.2-astra","provider":"locus"}`
		s.sessions[0]["gitInfo"] = Object{"branch": "feature/sidebar-details"}
		s.sessions[0]["project"] = Object{"name": "Open Server", "roots": []any{str(s.sessions[0], "cwd"), "/work/admin-server", "/work/admin-server/"}}
		item := directoryRow{Title: str(s.sessions[0], "title"), Path: str(s.sessions[0], "cwd"), Session: s.sessions[0]}
		preview := core.NewSignal(cx, false)
		trigger := button(cx, "preview-session-hint", item.Title, nil, "ghost", func() { preview.Set(true) }).(core.View)
		tip := detailsHoverCard(cx, trigger, s.sessionInfo(cx, func() directoryRow { s.read(); return item }))
		tip.Open = preview.Get
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(300), Margin: core.Edges{Top: 100}}, Children: []core.Node{tip}},
		}}
	}, nsgotest.Size(800, 420), nsgotest.Environment(core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("id:preview-session-hint")
	app.WaitFor("id:session-hover-card", time.Second)
	if got := app.Find("id:session-info-model >> text:gpt-6.2-astra").Text; got != "gpt-6.2-astra" {
		t.Fatalf("session model label = %q", got)
	}
	app.Find("text:feature/sidebar-details")
	app.Find(`id:session-hover-card >> text:"/work/admin-server"`)
	if len(app.Query("id:session-info-path")) != 2 {
		t.Fatal("expected the work directory and the other project root, once each")
	}
	app.Screenshot("session-tooltip-surface-light")
	app.Post(func() { s.setAppearance("dark") })
	app.WaitUntil(time.Second, func() bool {
		return app.Find("id:session-hover-card").Parent.Style.Background == core.RGB(darkColors.elevated)
	})
	app.Screenshot("session-tooltip-surface-dark")
	card := app.Find("id:session-hover-card").ID
	app.Post(func() {
		s.cx.Post(func() { s.sessions[0]["gitInfo"] = Object{"commit": "abcdef1234567890"}; s.changed() })
	})
	app.WaitFor("text:分离的 HEAD · abcdef12", time.Second)
	if app.Find("id:session-hover-card").ID != card {
		t.Fatal("branch metadata remounted the open tooltip")
	}
	app.Post(func() { s.cx.Post(func() { delete(s.sessions[0], "gitInfo"); s.changed() }) })
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-info-branch") })
}
