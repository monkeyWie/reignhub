package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestShortcutSettings(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.openSettings("general")
		return s.workspaceView(cx)
	}, nsgotest.Size(1160, 850), nsgotest.Environment(core.Environment{Idiom: core.IdiomDesktop, Locale: "zh-CN", OS: core.OSMacOS, AppleKeyboard: true}))
	app.Press("id:settings-nav-shortcuts")
	const chip = "id:shortcut-commands"
	app.WaitFor(chip, time.Second)
	app.Screenshot("shortcuts-light")
	app.Press(chip)
	app.Key("mod+shift+f")
	app.WaitUntil(time.Second, func() bool { return strings.Contains(app.Find("id:shortcut-feedback").Text, "搜索") })
	app.Key("escape")
	if app.Exists("id:shortcut-feedback") || !app.Exists(chip) {
		t.Fatal("Escape must cancel recording only")
	}
	app.Press(chip)
	app.Key("k")
	app.WaitFor("id:shortcut-feedback", time.Second)
	app.Key("mod+shift+j")
	app.WaitFor("id:shortcut-reset-commands", time.Second)
	var loaded string
	app.Post(func() { loaded = readShortcuts(s.cx).key(keyCommands); s.setAppearance("dark") })
	app.Settle()
	if loaded != "shift+meta+j" {
		t.Fatalf("stored shortcut=%q", loaded)
	}
	app.Screenshot("shortcuts-dark")
	app.Press("id:settings-close")
	app.Key("mod+k")
	if app.Exists("id:command-palette") {
		t.Fatal("old shortcut still live")
	}
	app.Key("mod+shift+j")
	app.WaitFor("id:command-palette", time.Second)
	app.Type("id:command-palette >> role:textbox", "快捷键")
	app.Key("enter")
	app.WaitFor(chip, time.Second)
	app.Press("id:shortcut-reset-commands")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:shortcut-reset-commands") })
	app.Press("id:settings-close")
	app.Key("mod+k")
	app.WaitFor("id:command-palette", time.Second)
	app.Type("id:command-palette >> role:textbox", "只有正文含有")
	app.Key("enter")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:session-search").Focused && s.sessionSearch == "只有正文含有" })
}

func TestSearchShortcutOpensSidebar(t *testing.T) {
	for _, width := range []core.Points{1100, 440} {
		t.Run(choose(width > 500, "wide", "narrow"), func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.sidebarHidden.Set(true)
				return s.workspaceView(cx)
			}, nsgotest.Size(width, 740), nsgotest.Environment(core.Environment{Idiom: core.IdiomDesktop, OS: core.OSWindows, Locale: "zh-CN"}))
			app.Key("mod+shift+f")
			app.WaitFor("id:session-search", time.Second)
			app.WaitUntil(time.Second, func() bool { return app.Find("id:session-search").Focused })
			if width < 500 {
				app.Post(func() { s.closeMobileSidebar(); s.openSettings("shortcuts") })
				app.WaitFor("id:shortcut-search", time.Second)
				app.Screenshot("shortcuts-narrow")
			}
		})
	}
}
