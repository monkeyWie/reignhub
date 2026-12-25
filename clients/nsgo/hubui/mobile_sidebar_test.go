package hubui

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMobileSessionLongPressKeepsSidebar(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("requires touch layout")
	}
	var s *State
	var row, original, title string
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		source := s.sessions[1]
		source["providerId"] = "codex-app"
		object(s.workspace("remote").providers[0]["capabilities"])["sessionRename"] = true
		row, original, title = "id:"+sessionRowID("all", source), s.key(), str(source, "title")
		return s.workspaceView(cx)
	}, nsgotest.Size(360, 780), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	showSessionDirectory(t, app)
	openMenu := func() {
		t.Helper()
		app.LongPress(row)
		if nsgotest.Target() == "" {
			// Android can report the inner button's press on release even
			// after the outer context menu has recognized the hold.
			app.Report(nsgotest.Event{ID: app.Find(row).ID, Kind: nsgotest.EventPress})
		}
		app.Advance(350 * time.Millisecond)
		if !app.Exists("id:mobile-sidebar") || !app.Exists("id:session-rename-action") || previewValue(app, s.key) != original {
			t.Fatal("releasing a long press navigated away from the session menu")
		}
	}
	openMenu()
	app.Press("id:session-rename-action")
	app.WaitFor("id:session-name", time.Second)
	if app.Find("id:session-name").Text != title {
		t.Fatal("rename targeted the wrong session")
	}
	app.Press("id:cancel-rename-session")
	app.WaitForGone("id:dialog-rename-session", time.Second)
	openMenu()
	app.Press("id:session-remove-action")
	app.WaitFor("id:cancel-remove-session", time.Second)
	if previewValue(app, func() string { return str(s.removalTarget, "title") }) != title {
		t.Fatal("removal targeted the wrong session")
	}
	app.Press("id:cancel-remove-session")
	app.WaitForGone("id:dialog-remove-session", time.Second)
	app.Press(row)
	app.WaitForGone("id:mobile-sidebar", time.Second)
	if previewValue(app, s.key) == original {
		t.Fatal("a normal tap after dismissal did not select the session")
	}
}

func TestCompactSidebarPreservesConversation(t *testing.T) {
	testCompactSidebar(t, false)
}

func TestCompactSidebarPreservesConversationDark(t *testing.T) {
	testCompactSidebar(t, true)
}

func TestCompactSidebarKeepsWorkingExpansionAcrossSessions(t *testing.T) {
	var older, latest string
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.sessions[1]["status"] = "running"
		s.observeSessionActivity("remote", []Object{s.sessions[1]})
		older = "id:" + sessionRowID("working", s.sessions[0])
		latest = "id:" + sessionRowID("working", s.sessions[1])
		return s.workspaceView(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))

	const heading = "id:section:working"
	showSessionDirectory(t, app)
	app.WaitFor(latest, time.Second)
	if app.Find(heading).Props.Expanded || app.Exists(older) {
		t.Fatal("Working should start collapsed with the latest session")
	}
	app.Press(heading)
	app.WaitFor(older, time.Second)
	app.Press(older)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	showSessionDirectory(t, app)
	if !app.Find(heading).Props.Expanded || !app.Exists(older) || !app.Exists(latest) {
		t.Fatal("switching sessions collapsed Working")
	}
	app.Press(heading)
	app.WaitUntil(time.Second, func() bool { return !app.Exists(older) })
	app.Press(latest)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	showSessionDirectory(t, app)
	if app.Find(heading).Props.Expanded || app.Exists(older) || !app.Exists(latest) {
		t.Fatal("switching sessions lost the user's collapsed choice")
	}
}

func testCompactSidebar(t *testing.T, dark bool) {
	t.Helper()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &mobileDemo{newDemoAPI()})
		s.dark = dark
		s.applyColors()
		s.installWorkspaceNavigation()
		s.initialize()
		return s.workspaceView(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Dark: dark, Locale: "zh-CN"}))
	app.Find("id:mobile-menu")
	app.Find("id:home-input")
	if app.Exists("id:session-sidebar") {
		t.Fatal("compact launch displayed a directory page")
	}
	openDemoChat(t, app)
	app.Type("id:chat-input", "保留当前会话的草稿")
	input, list := app.Find("id:chat-input").ID, app.Find("id:chat-message-list").ID
	var generation uint64
	app.Post(func() { generation = s.sessionGeneration })
	app.Settle()
	app.PressAt("id:mobile-menu", core.Point{X: 22, Y: 22})
	app.WaitFor("id:session-sidebar", time.Second)
	app.Advance(time.Second)
	if (nsgotest.Target() == "" || nsgotest.Target() == "ios_simulator" || nsgotest.Target() == "android") && (app.Exists("id:close-mobile-sidebar") || app.Exists("id:toggle-sidebar")) {
		t.Fatal("mobile drawer includes a collapse button")
	}
	drawer := globalBounds(app.Find("id:mobile-sidebar"))
	if drawer.Size.Width > 390*.88 || drawer.Size.Width < 280 || drawer.Origin.X != 0 {
		t.Fatalf("drawer did not leave a reachable backdrop: %+v", drawer)
	}
	if app.Find("id:chat-input").ID != input || app.Find("id:chat-message-list").ID != list {
		t.Fatal("opening navigation replaced the conversation")
	}
	app.Screenshot(choose(dark, "compact-sidebar-dark", "compact-sidebar-light"))
	app.PressAt("id:compact-workspace", core.Point{X: 380, Y: 300})
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.Press("id:connect-device")
	app.WaitFor("id:dialog-connect", time.Second)
	pressWorkspaceBack(t, app)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-connect") })
	app.Find("id:dialog-devices")
	pressWorkspaceBack(t, app)
	app.Find("id:session-sidebar")
	pressWorkspaceBack(t, app)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	if app.Find("id:chat-input").ID != input || app.Find("id:chat-input").Text != "保留当前会话的草稿" {
		t.Fatal("closing navigation changed the editor or draft")
	}
	app.Post(func() {
		if s.sessionGeneration != generation || s.selected == nil {
			t.Error("drawer navigation changed session lifetime")
		}
	})
	app.Settle()
	showSessionDirectory(t, app)
	app.Press(sessionSelector("demo-device", "pi", "demo-pi"))
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	app.WaitFor("id:chat-input", time.Second)
	showSessionDirectory(t, app)
	app.Press(sessionSelector("demo-device", "codex-app", "demo-chat"))
	app.WaitUntil(time.Second, func() bool {
		return !app.Exists("id:mobile-sidebar") && app.Find("id:chat-input").Text == "保留当前会话的草稿"
	})
	app.Screenshot(choose(dark, "compact-workspace-dark", "compact-workspace-light"))
}
