package hubui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsThemePreservesWorkspace(t *testing.T) {
	app := startDemo(t, 1320, 880)
	app.WaitFor("id:session-sidebar", 3*time.Second)
	if app.Exists("id:add-agent") || app.Exists("id:configure-agent-claude-code") {
		t.Fatal("Agent controls remain on dashboard")
	}
	openDemoChat(t, app)
	app.Type("id:chat-input", "设置切换不丢草稿")
	sidebarMenuAction(app, "server-settings")
	app.Find("id:appearance-settings")
	app.Press("id:appearance-light")
	if !app.Find("id:appearance-light").Props.Checked {
		t.Fatal("light theme was not selected")
	}
	app.Screenshot("settings-light")
	app.Press("id:appearance-dark")
	if !app.Find("id:appearance-dark").Props.Checked {
		t.Fatal("dark theme was not selected")
	}
	app.Screenshot("settings-dark")
	app.Press("id:settings-close")
	if text := app.Find("id:chat-input").Text; text != "设置切换不丢草稿" {
		t.Fatalf("theme lost draft: %q", text)
	}
	app.Screenshot("workspace-new-dark")
	sidebarMenuAction(app, "theme-toggle")
	app.Screenshot("workspace-new-light")
	sidebarMenuAction(app, "server-settings")
	app.Press("id:settings-nav-agents")
	app.WaitFor("id:agent-settings-list", 3*time.Second)
	list := app.Find("id:agent-settings-list").ID
	app.Press("id:add-agent")
	if app.Find("id:agent-settings-list").ID != list {
		t.Fatal("adding replaced settings")
	}
	app.Find("id:dialog-agent-config")
	var template Object
	if json.Unmarshal([]byte(app.Find("id:agent-settings").Text), &template) != nil || str(template, "protocol") != "acp" || template["command"] == nil {
		t.Fatal("new Agent did not start with an ACP template")
	}
	app.Screenshot("settings-agent-add")
	app.Press("id:dialog-cancel")
	if app.Find("id:agent-settings-list").ID != list {
		t.Fatal("cancel rebuilt settings")
	}
	app.Screenshot("settings-agents")
	app.Press("id:settings-nav-connection")
	scroll := app.Find("id:settings-scroll").ID
	app.Press("id:settings-service")
	app.Find("id:server-url")
	app.Press("id:dialog-cancel")
	app.Find("id:settings-service")
	app.Press("id:settings-password")
	app.Find("id:dialog-password")
	app.Key("escape")
	app.WaitForGone("id:dialog-password", time.Second)
	if app.Find("id:settings-scroll").ID != scroll {
		t.Fatal("connection dialog replaced settings")
	}
	app.Press("id:settings-close")
}
func TestSettingsNarrowNavigationAndSearch(t *testing.T) {
	app := startDemo(t, 390, 844)
	app.WaitFor("id:sidebar-menu", 3*time.Second)
	sidebarMenuAction(app, "server-settings")
	panel := globalBounds(app.Find("id:settings-navigation"))
	app.Type("id:settings-search", "no-such-setting")
	app.WaitFor("id:settings-search-empty", time.Second)
	assertSearchMessageCentered(t, app, "settings-results", "没有匹配的设置")
	app.Screenshot("settings-search-empty-narrow")
	app.Clear("id:settings-search")
	app.Type("id:settings-search", "Agent")
	app.Find("id:settings-nav-agents >> text:Agent 管理")
	app.Find("id:settings-nav-swarm >> text:Agent 协同")
	if app.Exists("id:settings-nav-general") {
		t.Fatal("search did not filter menu")
	}
	app.Press("id:settings-nav-agents")
	app.WaitFor("id:configure-agent-claude-code", 3*time.Second)
	app.Find("id:settings-content >> text:Agent 管理")
	for _, id := range []string{"settings-content", "agent-settings-list", "add-agent", "configure-agent-claude-code"} {
		b := globalBounds(app.Find("id:" + id))
		if b.Origin.X < panel.Origin.X-.5 || b.Origin.X+b.Size.Width > panel.Origin.X+panel.Size.Width+.5 {
			t.Fatalf("%s overflows: %v", id, b)
		}
	}
	app.Screenshot("settings-narrow-agents")
	scroll := app.Find("id:settings-scroll").ID
	app.Press("id:add-agent")
	app.Find("id:dialog-agent-config")
	app.Press("id:dialog-cancel")
	if app.Find("id:settings-scroll").ID != scroll {
		t.Fatal("narrow settings remounted")
	}
	app.Press("id:settings-back")
	if app.Find("id:settings-search").Text != "Agent" {
		t.Fatal("lost settings search")
	}
	app.Clear("id:settings-search")
	app.Press("id:settings-nav-general")
	app.Screenshot("settings-narrow-appearance")
	app.Press("id:settings-close")
	app.Find("id:session-sidebar")
}

func TestControllerSettingsHideHostOnlySections(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, &mobileDemo{newDemoAPI()})
		s.setAppearance("light")
		return s.preferences(cx, "general")
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.WaitFor("id:settings-navigation", time.Second)
	if app.Exists("id:settings-nav-agents") || app.Exists("id:settings-nav-swarm") {
		t.Fatal("controller settings exposed local Agent management")
	}
	app.Press("id:settings-nav-connection")
	app.Find("id:settings-service")
	app.Find("id:settings-connect")
	for _, id := range []string{"delegation-enabled", "direct-enabled", "remote-terminal-enabled", "remote-preview-enabled"} {
		if app.Exists("id:" + id) {
			t.Fatalf("controller settings exposed host-only control %s", id)
		}
	}
}

func TestAppearancePreferencesPersist(t *testing.T) {
	var state *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		state = newState(cx, newDemoAPI())
		state.loadAppearance()
		return button(cx, "save-preferences", "设置外观", nil, "ghost", func() {
			state.setAppearance("dark")
		})
	}, nsgotest.Size(390, 844))
	app.Press("id:save-preferences")
	app.Post(func() {
		state.cx.Post(func() {
			next := newState(state.cx, newDemoAPI())
			next.loadAppearance()
			if next.appearance != "dark" || !next.cx.Dark() {
				t.Error("appearance preferences did not persist")
			}
		})
	})
	app.Settle()
}

// Hold the configuration read until the test has either left the page or
// checked the pending control.
type settingsAgentFixture struct {
	*staticWorkspaceAPI
	reads chan chan Object
}

func (f *settingsAgentFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "host.agents" {
		return f.staticWorkspaceAPI.Call(ctx, method, p, target, r)
	}
	reply := make(chan Object, 1)
	select {
	case f.reads <- reply:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case defs := <-reply:
		return defs, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestAgentGuideDestinations(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects external links in the headless host")
	}
	for _, tc := range []struct{ locale, prefix string }{{"zh-CN", "/zh-CN"}, {"en-US", ""}} {
		t.Run(tc.locale, func(t *testing.T) {
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s := workspaceLayoutFixture(cx)
				s.localProviders = []Object{
					{"id": "antigravity", "name": "Antigravity", "installed": false},
					{"id": "zcode", "name": "ZCode", "installed": true, "lastError": "setup required", "state": "unavailable"},
				}
				s.openSettings("agents")
				return s.workspaceView(cx)
			}, nsgotest.Size(900, 690), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: tc.locale}))
			app.WaitFor("id:settings-install-antigravity", time.Second)
			app.Press("id:settings-install-antigravity")
			app.Press("id:settings-configure-zcode")
			app.WaitFor("id:agent-setup-guide", time.Second)
			app.Press("id:agent-setup-guide")
			base := "https://reignhub.app" + tc.prefix + "/docs/agents/"
			if got := app.OpenedURLs; len(got) != 2 || got[0] != base+"antigravity" || got[1] != base+"zcode" {
				t.Fatalf("unexpected install and setup guides: %v", got)
			}
		})
	}
}

func TestSettingsAgentActions(t *testing.T) {
	f := &settingsAgentFixture{&staticWorkspaceAPI{newDemoAPI()}, make(chan chan Object, 2)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		s.localProviders = []Object{
			{"id": "pi", "name": "Pi", "state": "ready", "installed": true},
			{"id": "gemini", "name": "Gemini CLI", "installed": false},
		}
		s.openSettings("agents")
		return s.workspaceView(cx)
	}, nsgotest.Size(760, 640), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	waitRead := func() chan Object {
		t.Helper()
		select {
		case done := <-f.reads:
			return done
		case <-time.After(3 * time.Second):
			t.Fatal("agent configuration was not requested")
			return nil
		}
	}
	app.WaitFor("id:settings-install-gemini", time.Second)
	if app.Exists("id:settings-agent-switch-gemini") {
		t.Fatal("uninstalled Agent has a switch")
	}
	const row = "id:settings-agent-pi"
	const toggle = "id:settings-agent-switch-pi"
	const edit = "id:configure-agent-pi"
	before := globalBounds(app.Find(toggle))
	app.Hover(row)
	app.Press(edit)
	first := waitRead()
	app.WaitFor(edit+"-loading", time.Second)
	if !app.Find(edit).Props.Disabled || globalBounds(app.Find(toggle)) != before {
		t.Fatal("pending configuration moved the switch or allowed a duplicate read")
	}
	app.Press("id:settings-nav-general")
	first <- Object{}
	app.WaitUntil(time.Second, func() bool { return !s.actionPending("configure-agent-pi") })
	app.Find("id:appearance-settings")
	app.Press("id:settings-nav-agents")
	list := app.Find("id:agent-settings-list").ID
	app.RightClick(row)
	app.WaitFor("id:agent-menu-config-pi", time.Second)
	app.Press("id:agent-menu-config-pi")
	waitRead() <- Object{"pi": Object{"name": "Pi", "protocol": "pi"}}
	app.WaitFor("id:agent-id", time.Second)
	if app.Find("id:agent-settings-list").ID != list {
		t.Fatal("config replaced agent list")
	}
	var current Object
	if app.Find("id:agent-id").Text != "pi" || json.Unmarshal([]byte(app.Find("id:agent-settings").Text), &current) != nil || str(current, "protocol") != "pi" {
		t.Fatal("opened the wrong Agent")
	}
	app.Press("id:dialog-cancel")
	app.WaitFor(toggle, time.Second)
	app.Post(func() {
		s.localProviders[1] = Object{"id": "gemini", "name": "Gemini CLI", "installed": true, "state": "ready"}
		s.changed()
	})
	app.WaitFor("id:settings-agent-switch-gemini", time.Second)
	if app.Exists("id:settings-install-gemini") {
		t.Fatal("install action remained after detection")
	}
}

func checkVisualSettings(t *testing.T, app *nsgotest.App) {
	t.Helper()
	left := globalBounds(app.Find("id:appearance-select-heading")).Origin.X
	for _, pair := range [][2]string{{"appearance-select-heading", "appearance-dark"}, {"settings-accent-heading", "accent-ring-green"}} {
		header := globalBounds(app.Find("id:" + pair[0]))
		start := globalBounds(app.Find("id:" + pair[1]))
		if header.Origin.X != left || start.Origin.X != left || start.Origin.Y < header.Origin.Y+header.Size.Height {
			t.Fatalf("%s should start at %v under %v, got %v", pair[1], left, header, start)
		}
	}
}

func TestGeneralSettingsDesktopChoices(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.openSettings("general")
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 850), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.WaitFor("id:settings-accent", time.Second)
	checkVisualSettings(t, app)
	app.Screenshot("general-desktop")
}

func TestGeneralSettingsPhoneDark(t *testing.T)  { checkPhoneSettings(t, 360, "zh-CN", "dark") }
func TestGeneralSettingsPhoneLight(t *testing.T) { checkPhoneSettings(t, 320, "en-US", "light") }

func checkPhoneSettings(t *testing.T, width core.Points, locale, mode string) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = &mobileDemo{newDemoAPI()}
		s.mobileClient = true
		s.loadLocale()
		s.setAppearance(mode)
		s.dialog.Set("settings:general")
		return s.workspaceView(cx)
	}, nsgotest.Size(width, 800), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: locale}))
	app.WaitFor("id:settings-accent", time.Second)
	checkVisualSettings(t, app)
	group := globalBounds(app.Find("id:settings-font-size"))
	for _, id := range []string{"settings-language", "settings-default-device"} {
		b := globalBounds(app.Find("id:" + id))
		if b.Origin.X != group.Origin.X || b.Size.Width != group.Size.Width || b.Size.Height < 44 || b.Origin.X+b.Size.Width > width {
			t.Fatalf("%s not aligned: %v vs %v", id, b, group)
		}
	}
	app.Screenshot("general-phone-" + mode)

	app.WaitFor("id:appearance-system", time.Second)
	app.Press("id:appearance-system")
	app.WaitUntil(time.Second, func() bool { return previewValue(app, func() string { return s.appearance }) == "system" })

	app.WaitFor("id:accent-blue", time.Second)
	app.Press("id:accent-blue")
	app.WaitUntil(time.Second, func() bool { return previewValue(app, func() string { return s.accent }) == "blue" })
}

func TestGeneralSettingsDefaultsToDarkAndFollowsSystemLocale(t *testing.T) {
	for _, tc := range []struct {
		locale   string
		langText string
		sysText  string
	}{
		{"en-US", "Interface language", "Follow system"},
		{"zh-CN", "界面语言", "跟随系统"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = newState(cx, &localDemo{newDemoAPI()})
				s.loadLocale()
				s.loadAppearance()
				s.openSettings("general")
				return s.workspaceView(cx)
			}, nsgotest.Size(1100, 820), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: tc.locale}))
			app.WaitFor("id:appearance-settings", time.Second)
			if s.appearance != "dark" || !s.cx.Dark() || !app.Find("id:appearance-dark").Props.Checked {
				t.Fatalf("fresh install did not default to dark: appearance=%q dark=%v", s.appearance, s.cx.Dark())
			}
			if s.accent != "green" || !app.Find("id:accent-green").Props.Checked {
				t.Fatalf("fresh install did not default to green accent: %q", s.accent)
			}
			app.Find("text:" + tc.langText)
			app.Find("id:settings-language >> text:" + tc.sysText)
			if globalBounds(app.Find("id:appearance-select")).Origin.Y >= globalBounds(app.Find("id:settings-language")).Origin.Y {
				t.Fatal("Appearance must appear above Language in General settings")
			}
			if app.Exists("id:settings-open-data-dir") {
				t.Fatal("General settings must not expose internal data directory path")
			}
		})
	}
}

func TestGeneralSettingsLiveLocaleSwitchPreservesSectionAndDraft(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &localDemo{newDemoAPI()})
		s.loadLocale()
		s.loadAppearance()
		s.initialize()
		return s.workspaceView(cx)
	}, nsgotest.Size(1280, 860), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	openDemoChat(t, app)
	app.Type("id:chat-input", "切换语言不丢草稿")
	sidebarMenuAction(app, "server-settings")
	app.WaitFor("id:settings-language", time.Second)
	app.Find("text:界面语言")

	// Switch live from Simplified Chinese to English.
	app.Press("id:settings-language")
	app.WaitFor("id:locale-en", time.Second)
	app.Press("id:locale-en")
	app.WaitFor("text:Interface language", time.Second)
	app.Find("text:Accent color")
	app.Find("text:Storage")
	if got, _ := s.cx.Storage().GetItem("locale"); got != "en" {
		t.Fatalf("persisted locale = %q, want en", got)
	}

	// Switch live back to Simplified Chinese.
	app.Press("id:settings-language")
	app.WaitFor("id:locale-zh-Hans", time.Second)
	app.Press("id:locale-zh-Hans")
	app.WaitFor("text:界面语言", time.Second)
	app.Find("text:强调色")
	app.Find("text:本地存储")
	if got, _ := s.cx.Storage().GetItem("locale"); got != "zh-Hans" {
		t.Fatalf("persisted locale = %q, want zh-Hans", got)
	}

	// Close Settings and verify the workspace draft survived both live switches.
	app.Press("id:settings-close")
	app.WaitFor("id:chat-input", time.Second)
	if text := app.Find("id:chat-input").Text; text != "切换语言不丢草稿" {
		t.Fatalf("live locale switch lost draft: %q", text)
	}
}

func TestGeneralSettingsAppearanceAccentFontAndBehaviorPersist(t *testing.T) {
	var s *State
	var sidebarScope *core.Scope
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &localDemo{newDemoAPI()})
		s.loadLocale()
		s.loadAppearance()
		s.openSettings("general")
		return core.View{Style: fill, Children: []core.Node{
			core.Func(func(cx *core.Scope) core.Node {
				useSidebarTheme(cx)
				sidebarScope = cx
				return core.View{}
			}),
			s.workspaceView(cx),
		}}
	}, nsgotest.Size(1100, 860), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:appearance-settings", time.Second)

	// Accent color updates theme immediately, including derived sidebar scopes.
	app.Press("id:accent-blue")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:accent-blue").Props.Checked })
	wantDarkBlue := core.RGB(accentByID("blue").darkBrand)
	if got := s.cx.Theme().Dark.Accent; got != wantDarkBlue {
		t.Fatalf("root theme accent = %x, want %x", got, wantDarkBlue)
	}
	if sidebarScope == nil || sidebarScope.Theme().Dark.Accent != wantDarkBlue {
		t.Fatalf("derived sidebar scope did not receive updated accent color")
	}

	// Font scale.
	app.Press("id:settings-font-size")
	app.WaitFor("id:font-scale-1.1", time.Second)
	app.Press("id:font-scale-1.1")
	app.WaitUntil(time.Second, func() bool { return s.fontScale == "1.1" })

	// Code font.
	app.Press("id:settings-code-font")
	app.WaitFor("id:mono-font-jetbrains-mono", time.Second)
	app.Press("id:mono-font-jetbrains-mono")
	app.WaitUntil(time.Second, func() bool { return strings.Contains(s.cx.Theme().Mono, "JetBrains Mono") })
	if !strings.Contains(sidebarScope.Theme().Mono, "JetBrains Mono") {
		t.Fatalf("derived scope did not receive updated mono font: %q", sidebarScope.Theme().Mono)
	}

	// Send shortcut.
	if s.composerSubmitBehavior(s.cx) != core.SubmitBehaviorSubmit {
		t.Fatal("default desktop submit behavior should be Enter")
	}
	app.Press("id:settings-send-key")
	app.WaitFor("id:send-key-mod-enter", time.Second)
	app.Press("id:send-key-mod-enter")
	app.WaitUntil(time.Second, func() bool { return s.sendKey == "mod+enter" })
	if s.composerSubmitBehavior(s.cx) != core.SubmitBehaviorNewline {
		t.Fatal("mod+enter send mode must disable bare Return submission")
	}

	// Close behavior (desktop native).
	app.Press("id:settings-close-behavior")
	app.WaitFor("id:close-behavior-quit", time.Second)
	app.Press("id:close-behavior-quit")
	app.WaitUntil(time.Second, func() bool { return s.closeBehavior == "quit" })

	// Reload preferences into a new State backed by the same storage.
	app.Post(func() {
		next := newState(s.cx, newDemoAPI())
		next.loadAppearance()
		if next.accent != "blue" || next.fontScale != "1.1" || next.monoFont != "JetBrains Mono" || next.sendKey != "mod+enter" || next.closeBehavior != "quit" {
			t.Errorf("preferences did not persist: accent=%q fontScale=%q mono=%q sendKey=%q close=%q",
				next.accent, next.fontScale, next.monoFont, next.sendKey, next.closeBehavior)
		}
	})
	app.Settle()
}

func TestGeneralSettingsMobileNarrowLayoutAndKeepAwake(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(choose(dark, "dark", "light"), func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.api = &mobileDemo{newDemoAPI()}
				s.mobileClient = true
				s.loadLocale()
				s.loadAppearance()
				s.setAppearance(choose(dark, "dark", "light"))
				s.openSettings("general")
				return s.workspaceView(cx)
			}, nsgotest.Size(320, 700), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "en-US", Dark: dark}))
			app.WaitFor("id:settings-language", time.Second)
			panel := globalBounds(app.Find("id:settings-content"))
			for _, hidden := range []string{"settings-code-font", "settings-send-key", "settings-launch-at-login", "settings-close-behavior"} {
				if app.Exists("id:" + hidden) {
					t.Fatalf("mobile General settings exposed desktop-only control %s", hidden)
				}
			}
			for _, id := range []string{"settings-language", "settings-accent", "settings-font-size", "settings-keep-awake", "settings-clear-cache"} {
				b := globalBounds(app.Find("id:" + id))
				if b.Origin.X < panel.Origin.X-1 || b.Origin.X+b.Size.Width > panel.Origin.X+panel.Size.Width+1 {
					t.Fatalf("%s overflows 320pt mobile viewport: %v in %v", id, b, panel)
				}
			}
			if !app.Find("id:settings-keep-awake").Props.Checked {
				t.Fatal("keep screen awake should default to enabled")
			}
			app.Press("id:settings-keep-awake")
			app.WaitUntil(time.Second, func() bool { return !app.Find("id:settings-keep-awake").Props.Checked })
			if got, _ := s.cx.Storage().GetItem("keep-awake"); got != "false" {
				t.Fatalf("keep-awake storage = %q, want false", got)
			}
		})
	}
}

func TestAboutSettingsShowsVersionAndCopiesToClipboard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects clipboard and opened URLs in the headless host")
	}
	for _, tc := range []struct {
		locale  string
		docsURL string
	}{
		{"en-US", DefaultService + "/docs"},
		{"zh-CN", DefaultService + "/zh-CN/docs"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s := newState(cx, &localDemo{newDemoAPI()})
				s.loadLocale()
				s.loadAppearance()
				s.openSettings("about")
				return s.workspaceView(cx)
			}, nsgotest.Size(960, 680), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: tc.locale}))
			ver := appVersionLabel()
			app.WaitFor("id:settings-version", time.Second)
			app.Find("id:settings-version >> text:" + ver)
			app.Press("id:settings-version")
			if app.Clipboard != ver {
				t.Fatalf("copied version = %q, want %q", app.Clipboard, ver)
			}
			app.Press("id:settings-docs")
			if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != tc.docsURL {
				t.Fatalf("docs URL = %v, want [%s]", app.OpenedURLs, tc.docsURL)
			}
		})
	}
}
