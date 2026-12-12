package hubui

import (
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAndroidRootBackNeedsTwoPresses(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks platform exit requests with the simulated Android host")
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, &mobileDemo{newDemoAPI()}, false) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Back()
	hint := globalBounds(app.Find("id:exit-hint"))
	if math.Abs(float64(hint.Origin.X+hint.Size.Width/2-195)) > 1 || math.Abs(float64(hint.Origin.Y+hint.Size.Height/2-422)) > 1 {
		t.Fatalf("exit hint is off center: %v", hint)
	}
	if app.BackUnhandled != 0 {
		t.Fatal("first back exited the app")
	}
	app.Advance(rootBackInterval + time.Millisecond)
	if app.Exists("id:exit-hint") {
		t.Fatal("exit hint did not expire")
	}
	app.Back()
	if app.BackUnhandled != 0 {
		t.Fatal("expired confirmation was accepted")
	}
	app.Back()
	if app.BackUnhandled != 1 || app.Exists("id:exit-hint") {
		t.Fatal("second back did not leave the app")
	}
}

func TestAndroidBackConfirmationResetsAfterNavigation(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks platform exit requests with the simulated Android host")
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, &mobileDemo{newDemoAPI()}, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Back()
	app.Find("id:exit-hint")
	openDemoChat(t, app)
	app.Type("id:chat-input", "A draft")
	showSessionDirectory(t, app)
	pressDemoSession(app, "pi", "demo-pi")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "" })
	app.Back()
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "A draft" })
	if app.Exists("id:exit-hint") {
		t.Fatal("going back to the first conversation also armed exit")
	}
	if app.BackUnhandled != 0 {
		t.Fatal("session selection reused the previous exit confirmation")
	}
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.Press("id:connect-device")
	app.Back()
	app.Find("id:dialog-devices")
	app.Back()
	app.Find("id:session-sidebar")
	app.Back()
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	app.Find("id:chat-input")
	if app.BackUnhandled != 0 {
		t.Fatal("dismissing overlays exited the app")
	}
	app.Back()
	app.WaitFor("id:home-input", time.Second)
	app.Back()
	app.Find("id:exit-hint")
	if app.BackUnhandled != 0 {
		t.Fatal("drawer navigation reused an exit confirmation")
	}
}

func TestWorkspaceNavigationControls(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &mobileDemo{newDemoAPI()})
		s.installWorkspaceNavigation()
		s.initialize()
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 820), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	openDemoChat(t, app)
	app.Type("id:chat-input", "draft A")
	showSessionDirectory(t, app)
	pressDemoSession(app, "pi", "demo-pi")
	app.WaitUntil(3*time.Second, func() bool { return str(s.selected, "id") == "demo-pi" && !app.Exists("id:mobile-sidebar") })
	back := func() {
		if app.Exists("id:navigate-back") {
			app.Press("id:navigate-back")
		} else {
			pressWorkspaceBack(t, app)
		}
	}
	back()
	app.WaitUntil(3*time.Second, func() bool {
		return str(s.selected, "id") == "demo-chat" && app.Find("id:chat-input").Text == "draft A"
	})
	if nsgotest.Target() != "android" {
		app.Screenshot("workspace-history")
	}
	if app.Exists("id:navigate-forward") {
		toggleColor := buttonInk(t, app, "toggle-sidebar")
		for _, id := range []string{"navigate-back", "navigate-forward"} {
			v := app.Find("id:" + id)
			if v.Props.Disabled || buttonInk(t, app, id) != toggleColor {
				t.Fatalf("%s should match the sidebar toggle when available", id)
			}
		}
		app.Press("id:navigate-forward")
		app.WaitUntil(3*time.Second, func() bool { return str(s.selected, "id") == "demo-pi" })
		if v := app.Find("id:navigate-forward"); !v.Props.Disabled || v.Style.Opacity >= app.Find("id:toggle-sidebar").Style.Opacity {
			t.Fatal("forward should be dimmed at the end of history")
		}
		back()
		app.WaitUntil(3*time.Second, func() bool { return str(s.selected, "id") == "demo-chat" })
	}
	back()
	app.WaitFor("id:home-input", 3*time.Second)
	if nsgotest.Target() == "android" {
		app.Back()
		hint := globalBounds(app.WaitFor("id:exit-hint", time.Second))
		workspace := globalBounds(app.Find("id:agenthub"))
		if math.Abs(float64(hint.Origin.Y+hint.Size.Height/2-workspace.Origin.Y-workspace.Size.Height/2)) > 16 {
			t.Fatal("exit hint is not centered", hint, workspace)
		}
		app.Screenshot("android-workspace-exit")
	}
}
