package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func ensureSidebarMenu(app *nsgotest.App) {
	if !app.Exists("id:refresh-sessions") {
		activateTestControl(app, "sidebar-menu")
		app.WaitFor("id:refresh-sessions", time.Second)
	}
}
func sidebarMenuAction(app *nsgotest.App, id string) {
	ensureSidebarMenu(app)
	activateTestControl(app, id)
}

func openSessionFilters(app *nsgotest.App) {
	activateTestControl(app, "session-filters")
	app.WaitFor("id:session-filter-panel", time.Second)
}

func openFilterDimension(app *nsgotest.App, dimension string) {
	app.Press("id:filter-menu-" + dimension)
	app.WaitFor("id:filter-"+dimension+"-all", time.Second)
}

func leaveFilterDimension(app *nsgotest.App, dimension string) {
	if app.Exists("id:chat-input") && app.Find("id:chat-input").Focused {
		app.Focus("id:filter-" + dimension + "-all")
	}
	app.Key("Escape")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:filter-" + dimension + "-all") })
}

func closeSectionFilters(app *nsgotest.App) {
	// Escape first returns from a submenu; the second dismisses its menu.
	for range 2 {
		if !app.Exists("id:session-filter-panel") {
			break
		}
		if nsgotest.Target() == "android" {
			app.Back()
		} else {
			app.Key("Escape")
		}
		app.Settle()
	}
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-filter-panel") })
}

func activateTestControl(app *nsgotest.App, id string) {
	if nsgotest.Target() == "macos" {
		app.Focus("id:" + id)
		app.Key("Space")
	} else {
		app.Press("id:" + id)
	}
}

func TestToolbarFiltersApplyAcrossSidebar(t *testing.T) {
	for _, touch := range []bool{false, true} {
		t.Run(choose(touch, "touch", "pointer"), func(t *testing.T) {
			if touch && nsgotest.Target() != "" {
				t.Skip("desktop targets use their native pointer environment; the headless phone fixture covers touch")
			}
			var s *State
			env := core.Environment{Idiom: core.IdiomDesktop, OS: core.OSMacOS}
			if touch {
				env = core.Environment{Idiom: core.IdiomPhone, OS: core.OSAndroid}
			}
			app := startRenderedView(t, func(cx *core.Scope) core.Node { s = sidebarInteractionFixture(cx); return s.directory(cx) }, nsgotest.Size(390, 1000), nsgotest.Environment(env))
			if app.Find("id:session-filters").Style.Opacity == 0 {
				t.Fatal("global filters hidden")
			}
			openSessionFilters(app)
			app.Find("id:session-grouping")
			openFilterDimension(app, "device")
			app.Press("id:" + sessionFilterID("device", "remote"))
			app.WaitUntil(time.Second, func() bool { return app.Find("id:" + sessionFilterID("device", "remote")).Props.Checked })
			closeSectionFilters(app)
			app.WaitUntil(time.Second, func() bool {
				return !app.Exists("id:"+sessionRowID("all", s.sessions[0])) && !app.Exists("id:"+sessionRowID("working", s.sessions[0])) && !app.Exists("id:"+sessionRowID("pinned", s.sessions[2]))
			})
			app.Find("id:" + sessionRowID("all", s.sessions[1]))

		})
	}
}

func TestSidebarFooterAccountAndActions(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		return s.directory(cx)
	}, nsgotest.Size(340, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	if app.Exists("id:theme-toggle") || app.Exists("id:server-settings") || app.Exists("id:account-menu") {
		t.Fatal("secondary controls remain outside the menu")
	}
	footer := globalBounds(app.Find("id:sidebar-footer"))
	search := globalBounds(app.Find("id:session-search-surface"))
	devices := globalBounds(app.Find("id:sidebar-footer >> id:remote-devices"))
	if app.Exists("id:device-remote") || app.Exists("id:connect-device") || app.Exists("id:scan-qr") {
		t.Fatal("device controls occupy the resting sidebar")
	}
	newChat := globalBounds(app.Find("id:new-session"))
	filter := globalBounds(app.Find("id:session-filters"))
	if newChat.Size != filter.Size || newChat.Origin.Y != filter.Origin.Y || newChat.Origin.X+newChat.Size.Width > filter.Origin.X || filter.Origin.X != devices.Origin.X || filter.Size.Width != devices.Size.Width {
		t.Fatal("sidebar actions are off axis", newChat, filter, devices)
	}
	if buttonInk(t, app, "new-session") != buttonInk(t, app, "session-filters") {
		t.Fatal("persistent toolbar icons differ in color")
	}
	if newChat.Origin.Y >= footer.Origin.Y || search.Origin.X+search.Size.Width > newChat.Origin.X {
		t.Fatal("new session is not beside search above the directory")
	}
	app.Post(func() {
		s.cx.Post(func() {
			s.accountStatus = Object{"linked": true, "user": Object{"name": "Example account"}}
			s.changed()
		})
	})
	app.WaitFor("id:account-avatar >> text:E", time.Second)
	if app.Exists("text:Example account") || !strings.Contains(app.Find("id:sidebar-menu").Props.Label, "Example account") {
		t.Fatal("the resting footer should expose the full name only to assistive technology")
	}
	if nsgotest.Target() == "" {
		app.Hover("id:sidebar-menu")
		app.Advance(450 * time.Millisecond)
		app.WaitFor("text:Example account", time.Second)
		app.HoverOut()
	}
	app.Screenshot("sidebar-account-footer")
	ensureSidebarMenu(app)
	app.Find("id:server-settings")
	app.Find("id:account-menu")
	app.Screenshot("sidebar-account-menu")
}

func buttonInk(t *testing.T, app *nsgotest.App, id string) core.Color {
	t.Helper()
	node := app.Find("id:" + id)
	for len(node.Children) > 0 {
		node = node.Children[0]
	}
	for _, op := range node.Ops {
		if op.Color != 0 {
			return op.Color
		}
	}
	t.Fatalf("missing icon color for %s", id)
	return 0
}
