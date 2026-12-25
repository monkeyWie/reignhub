package hubui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEffortToggleLabels(t *testing.T) {
	for _, tc := range []struct{ language, off, on, adaptive, auto, xhigh, high, max, ultra, persistent string }{
		{"zh-Hans", "关闭", "开启", "自适应", "自动", "极高", "高", "最高", "极致", "持续执行"},
		{"en", "Off", "On", "Adaptive", "Auto", "Extra high", "High", "Maximum", "Ultra", "Persistent"},
	} {
		l := locales.In(tc.language)
		if effortLabel(l, "", "disabled", "disabled") != tc.off ||
			effortLabel(l, "", "enabled", "enabled") != tc.on ||
			effortLabel(l, "", "enabled", "Adaptive") != tc.adaptive ||
			effortLabel(l, "", "auto", "Auto") != tc.auto ||
			effortLabel(l, "", "xhigh", "Extra High") != tc.xhigh ||
			effortLabel(l, "xhigh", "extra_high", "Extra High") != tc.xhigh ||
			effortLabel(l, "", "high", "High Thinking") != tc.high ||
			effortLabel(l, "", "max", "max") != tc.max ||
			effortLabel(l, "", "ultra", "ultra") != tc.ultra ||
			effortLabel(l, "", "persistent", "persistent") != tc.persistent ||
			effortLabel(l, "", "custom-mode", "Turbo") != "Turbo" {
			t.Errorf("unexpected effort labels for %s", tc.language)
		}
	}
}

func TestPermissionLabelsAndDescriptionsLocalized(t *testing.T) {
	for _, tc := range []struct{ language, plan, guarded, full, fullHint string }{
		{"zh-Hans", "计划模式", "自主模式", "完全访问", "直接运行命令和修改文件，无需逐次批准"},
		{"en", "Plan mode", "Guarded", "Full access", "Run commands and edit files without asking for approval"},
	} {
		l := locales.In(tc.language)
		if permissionLabel(l, "plan", "Plan") != tc.plan ||
			permissionLabel(l, "guarded", "Guarded") != tc.guarded ||
			permissionLabel(l, "full", "Full") != tc.full ||
			permissionDescription(l, "full", "English raw") != tc.fullHint ||
			permissionLabel(l, "", "Custom Policy") != "Custom Policy" {
			t.Errorf("unexpected permission localization for %s", tc.language)
		}
	}
}

type composerSettingsAPI struct {
	*demoAPI
	mu                          sync.Mutex
	effort                      string
	permission, permissionLabel string
	writes                      chan Object
	result                      chan error
}

func (a *composerSettingsAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" {
		switch str(r, "method") {
		case "composer.settings":
			if _, hasDeadline := ctx.Deadline(); hasDeadline {
				return nil, errors.New("composer.settings UI added a redundant timeout")
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			controls := []Object{{"id": "permission", "kind": "permission", "duringTurn": true, "label": "权限", "selected": a.permission, "selectedLabel": a.permissionLabel, "choices": []Object{{"id": "ask", "label": "请求批准"}, {"id": "full", "label": "完全访问", "permissionMode": "full"}}}}
			if str(r, "model") == "test-model" {
				controls = append(controls, Object{"id": "effort", "label": "推理级别", "selected": a.effort, "choices": []Object{{"id": "low", "label": "低"}, {"id": "medium", "label": "中"}, {"id": "high", "label": "高"}, {"id": "max", "label": "最高"}}})
			}
			return controls, nil
		case "composer.configure":
			if _, hasDeadline := ctx.Deadline(); hasDeadline {
				return nil, errors.New("composer.configure UI added a redundant timeout")
			}
			params := object(r["params"])
			a.writes <- params
			select {
			case err := <-a.result:
				if err == nil && str(params, "control") == "effort" {
					a.mu.Lock()
					a.effort = str(params, "value")
					a.mu.Unlock()
				}
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return a.demoAPI.Call(ctx, method, p, target, r)
}

func TestComposerSettingsApplyAndFollowModel(t *testing.T) {
	testComposerControls(t, false)
}

func TestComposerSettingsKeyboard(t *testing.T) {
	testComposerControls(t, true)
}

func assertModelIconAlignment(t *testing.T, app *nsgotest.App, action string) {
	t.Helper()
	header := globalBounds(app.Find("id:" + action))
	check := globalBounds(app.Find("id:model-selection-check"))
	delta := header.Origin.X + header.Size.Width/2 - check.Origin.X - check.Size.Width/2
	if delta < -1 || delta > 1 {
		t.Fatalf("model header icon and check are misaligned: %v vs %v", header, check)
	}
}

func TestModelPickerKeepsBoundAgent(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.target = "demo-device"
		s.selected = Object{"id": "saved-session", "deviceId": s.target, "providerId": "codex-app"}
		// The saved session is available before its Agent appears in discovery.
		s.providers = []Object{{"id": "pi", "name": "Pi", "enabled": true}}
		s.model = "first"
		s.models = []Object{{"id": "first", "name": "First model"}, {"id": "second", "name": "Second model"}}
		return s.windowFrame(cx, core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignEnd}), Children: []core.Node{spacer(), s.composerModelPicker(cx, func() bool { return false }, core.NewSignal(cx, false))}})
	}, nsgotest.Size(390, 420), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.Press("id:model-selector")
	const bound = "id:project-agent-codex-app"
	const other = "id:project-agent-pi"
	app.WaitFor(bound, time.Second)
	current, pi := app.Find(bound), app.Find(other)
	if !current.Props.Selected || pi.Props.Selected || !pi.Props.Disabled || pi.Style.Opacity >= current.Style.Opacity {
		t.Fatal("the picker should highlight the bound Agent and dim the other Agent")
	}
	if !strings.Contains(pi.Props.Label, "设备离线") {
		t.Fatal("missing reason for the disabled Agent", pi.Props.Label)
	}
	assertModelIconAlignment(t, app, "refresh-models")
	app.Find("id:effort-heading >> text:默认")
	if !app.Find("id:composer-setting-effort").Props.Disabled {
		t.Fatal("missing Agent settings enabled the effort slider")
	}
	app.Screenshot("bound-session-model-picker")
	app.Type("id:model-search", "Second")
	app.MouseDown(other, core.MouseButtonLeft)
	app.MouseUp(other, core.MouseButtonLeft)
	if !app.Find(bound).Props.Selected || app.Find("id:model-search").Text != "Second" || app.Exists("role:dialog >> role:button First model") {
		t.Fatal("pressing another Agent disturbed the bound session or model search")
	}
}

func TestModelPickerEffortDuringRefresh(t *testing.T) {
	var scope *core.Scope
	var browse *core.Signal[*modelBrowse]
	var models []Object
	for _, name := range []string{"Astra", "Sol", "Terra", "Lite", "Pro", "Mini", "Nano", "Core"} {
		models = append(models, Object{"id": name, "name": name, "imageInput": true})
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.applyColors()
		cx.SetAppearance(core.AppearanceDark)
		scope = cx
		s.target = "fixture"
		for _, id := range []string{"codex-app", "pi", "zcode", "antigravity", "claude-code", "cursor", "deepseek-harness", "gemini", "opencode", "kiro"} {
			s.providers = append(s.providers, Object{"id": id, "installed": true, "state": "ready", "capabilities": Object{"create": true}})
		}
		s.devices = []Object{{"id": s.target, "connected": true}}
		browse = core.NewSignal(cx, &modelBrowse{agent: "codex-app", model: "Astra", models: models})
		picker := s.modelPicker(cx, s.target, func() bool { return false }, core.NewSignal(cx, false), browse, func(string) {}, func() {}, func() {
			next := *browse.GetUntracked()
			next.loading = true
			browse.Set(&next)
		})
		return s.windowFrame(cx, core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignEnd}), Children: []core.Node{spacer(), picker}})
	}, nsgotest.Size(640, 540), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Press("id:model-selector")
	app.WaitFor("id:refresh-models", time.Second)
	assertModelIconAlignment(t, app, "refresh-models")
	track := globalBounds(app.Find("id:composer-setting-effort"))
	list := globalBounds(app.Find("id:model-results"))
	app.Press("id:refresh-models")
	app.WaitFor("id:models-refreshing", time.Second)
	assertModelIconAlignment(t, app, "models-refreshing")
	app.Find("id:effort-heading >> text:默认")
	if !app.Find("id:composer-setting-effort").Props.Disabled || len(app.Find("id:effort-placeholder").Children) != 4 {
		t.Fatal("loading enabled a placeholder level")
	}
	app.MouseDown("id:effort-placeholder", core.MouseButtonLeft)
	app.MouseUp("id:effort-placeholder", core.MouseButtonLeft)
	app.Drag("id:effort-placeholder", core.Point{X: 72})
	app.Key("ctrl+t")
	if browse.GetUntracked().effort != "" || app.Exists("id:effort-stop-low") {
		t.Fatal("interacting with the placeholder chose an effort level")
	}
	resolve := func(choices []Object) {
		app.Post(func() {
			next := *browse.GetUntracked()
			next.loading = false
			next.models = slices.Clone(models)
			next.models[0] = copyObject(models[0])
			next.models[0]["effort"] = Object{"id": "effort", "selected": "high", "choices": choices}
			browse.Set(&next)
		})
		app.Settle()
		if globalBounds(app.Find("id:composer-setting-effort")) != track || globalBounds(app.Find("id:model-results")) != list {
			t.Fatal("model discovery moved the list or the effort control")
		}
	}
	resolve(nil)
	app.Find("id:effort-heading >> text:默认")
	app.Screenshot("desktop-model-default")
	resolve([]Object{{"id": "high"}})
	app.Find("id:effort-heading >> text:高")
	if !app.Find("id:composer-setting-effort").Props.Disabled {
		t.Fatal("single effort level should be read-only")
	}
	resolve([]Object{{"id": "low"}, {"id": "medium"}, {"id": "high"}, {"id": "max"}})
	if app.Find("id:composer-setting-effort").Props.Disabled || app.Exists("id:effort-placeholder") || browse.GetUntracked().effort != "" {
		t.Fatal("refresh should enable choices without making a selection")
	}
	app.Find("id:effort-stop-max")
	app.Screenshot("desktop-model-ready")
	panel := globalBounds(app.Find("id:model-panel"))
	app.Scroll("id:project-agents", app.Find("id:project-agents").Content.Height)
	app.WaitUntil(time.Second, func() bool {
		last := globalBounds(app.Find("id:project-agent-kiro"))
		return last.Origin.Y+last.Size.Height <= panel.Origin.Y+panel.Size.Height
	})
	last := globalBounds(app.Find("id:project-agent-kiro"))
	if app.Find("id:project-agents").Offset.Y <= 0 || last.Size.Height < 36 {
		t.Fatal("last Agent should scroll fully into view", last, panel)
	}
	if globalBounds(app.Find("id:model-results")) != list || app.Find("id:model-results").Offset.Y != 0 {
		t.Fatal("scrolling Agents moved model results")
	}
	stable := func() {
		t.Helper()
		app.Settle()
		if globalBounds(app.Find("id:model-panel")) != panel || globalBounds(app.Find("id:composer-setting-effort")) != track {
			t.Fatal("model count changed picker height or slider position")
		}
	}
	app.Post(func() { browse.Set(&modelBrowse{agent: "zcode", loading: true}) })
	spinner := globalBounds(app.WaitFor("id:loading-agent-models", time.Second))
	stable()
	delta := spinner.Origin.X + spinner.Size.Width/2 - (list.Origin.X + list.Size.Width/2)
	dy := spinner.Origin.Y + spinner.Size.Height/2 - (list.Origin.Y + list.Size.Height/2)
	if delta < -1 || delta > 1 || dy < -1 || dy > 1 || app.Exists("id:models-refreshing") || !app.Find("id:refresh-models").Props.Disabled {
		t.Fatal("expected a single centered loading indicator", spinner, list)
	}
	app.Screenshot("desktop-model-loading")
	app.Post(func() { browse.Set(&modelBrowse{agent: "zcode", model: "Astra", models: models[:1]}) })
	app.WaitFor("id:model-results", time.Second)
	stable()
	app.Type("id:model-search", "missing")
	app.WaitFor("id:model-search-empty", time.Second)
	stable()
	app.Post(func() { scope.SetAppearance(core.AppearanceLight) })
	app.Clear("id:model-search")
	stable()
	app.Screenshot("desktop-model-single")
}

func TestModelPickerHeight(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.target = "fixture"
		s.selected = Object{"id": "fixture-chat", "deviceId": s.target, "providerId": "kiro"}
		for _, id := range []string{"codex-app", "pi", "zcode", "antigravity", "claude-code", "cursor", "deepseek-harness", "gemini", "opencode"} {
			s.providers = append(s.providers, Object{"id": id})
		}
		picker := s.composerModelPicker(cx, func() bool { return false }, core.NewSignal(cx, false))
		return s.windowFrame(cx, core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignEnd}), Children: []core.Node{spacer(), picker}})
	}, nsgotest.Size(640, 540), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("id:model-selector")
	app.WaitFor("id:project-agent-kiro", time.Second)
	checkHeight := func(want core.Points) {
		t.Helper()
		app.Settle()
		if got := app.Find("id:model-panel").Frame.Size.Height + 2; got != want {
			t.Fatalf("picker height including borders = %v, want %v", got, want)
		}
	}
	checkHeight(321)
	rail := app.Find("id:project-agents")
	current := globalBounds(app.Find("id:project-agent-kiro"))
	if rail.Offset.Y <= 0 || current.Origin.Y+current.Size.Height > globalBounds(rail).Origin.Y+rail.Frame.Size.Height {
		t.Fatal("the bound Agent should be visible on open", current, globalBounds(rail))
	}
	app.Scroll("id:project-agents", -rail.Content.Height)
	firstVisible := func() bool {
		return globalBounds(app.Find("id:project-agent-codex-app")).Origin.Y >= globalBounds(app.Find("id:project-agents")).Origin.Y
	}
	app.WaitUntil(time.Second, firstVisible)
	last := core.Points(-1)
	for _, id := range []string{"codex-app", "claude-code", "antigravity", "cursor"} {
		y := globalBounds(app.Find("id:project-agent-" + id)).Origin.Y
		if y <= last {
			t.Fatalf("unexpected Agent order at %s", id)
		}
		last = y
	}
	app.Post(s.changed)
	app.Settle()
	if !firstVisible() {
		t.Fatal("a background update reset manual scrolling")
	}
	// The bound Agent occupies one additional row outside the catalogue.
	app.Post(func() { s.providers = s.providers[:6]; s.changed() })
	checkHeight(282)
	app.Post(func() { s.providers = s.providers[:1]; s.changed() })
	checkHeight(243)
	app.Resize(640, 300)
	checkHeight(220)
}

func testComposerControls(t *testing.T, keyboard bool) {
	for _, width := range []core.Points{390, 1100} {
		t.Run(choose(width < 500, "phone", "desktop"), func(t *testing.T) {
			a := &composerSettingsAPI{demoAPI: newDemoAPI(), permission: "ask", effort: choose(keyboard, "high", "low"), writes: make(chan Object, 1), result: make(chan error, 1)}
			var effortShortcut string
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s := newState(cx, a)
				effortShortcut = "id:effort-heading >> text:" + cx.KeyLabel("ctrl+t")
				s.applyColors()
				if keyboard {
					cx.SetAppearance(core.AppearanceDark)
				}
				s.width.Set(width)
				s.devices = []Object{{"id": "demo-device", "connected": true}}
				s.target = "demo-device"
				s.selected = Object{"id": "demo-chat", "providerId": "codex-app"}
				s.model = "test-model"
				s.providers = []Object{{"id": "codex-app", "capabilities": Object{"composerSettings": true}}}
				s.applyCataloguePage("codex-app", []Object{s.selected}, false)
				s.models = []Object{{"id": "test-model", "name": "First model", "imageInput": true}, {"id": "model-b", "name": "Second model"}}
				return s.windowFrame(cx, core.View{Style: core.Style{Padding: core.Edges{Top: 84}}, Children: []core.Node{s.composer(cx)}})
			}, nsgotest.PendingAlerts(), nsgotest.Size(width, 380), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
			if width < compactBreakpoint {
				app.Type("id:chat-input", "保留草稿")
			}
			app.WaitFor("text:First model "+choose(keyboard, "高", "低"), 3*time.Second)
			if keyboard {
				app.Screenshot("composer-model-caption-" + choose(width < 500, "narrow", "wide"))
			}
			if width >= compactBreakpoint {
				app.Type("id:chat-input", "保留草稿")
			}

			editor := app.Find("id:chat-input").ID
			activate := func(selector string) {
				t.Helper()
				if keyboard {
					app.Focus(selector)
					app.Key("enter")
				} else {
					app.Press(selector)
				}
			}
			activate("id:model-selector")
			app.WaitFor("id:effort-thumb", 2*time.Second)
			app.Find("text:视觉")
			app.Type("id:model-search", "SECOND")
			if app.Exists("role:dialog >> role:button First model") || !app.Exists("role:dialog >> role:button Second model") {
				t.Fatal("model search did not filter the list")
			}
			app.Type("id:model-search", "unlisted")
			assertSearchMessageCentered(t, app, "model-search-empty", "没有匹配的模型")
			app.Key("escape")
			app.WaitUntil(2*time.Second, func() bool { return !app.Exists("id:model-search") })
			activate("id:model-selector")
			app.WaitFor("id:effort-thumb", 2*time.Second)
			heading := app.Find("id:effort-heading").Frame
			rail := app.Find("id:composer-setting-effort").Frame
			if rail.Origin.Y < heading.Origin.Y+heading.Size.Height || rail.Size.Width < 200 {
				t.Fatal("effort slider needs its own full row", heading, rail)
			}
			if keyboard {
				dot := "id:effort-stop-medium"
				app.Screenshot("composer-effort-rest-" + choose(width < 500, "narrow", "wide"))
				app.Hover(dot)
				app.Advance(220 * time.Millisecond)
				// The headless driver exposes animated values. Native targets capture the rendered frames.
				v := app.Find(dot).Animated
				if v.Set != 0 && v.Scale <= 1.4 {
					t.Fatal("hover did not enlarge the stop", v.Scale)
				}
				app.Screenshot("composer-effort-hover-" + choose(width < 500, "narrow", "wide"))
				app.Advance(450 * time.Millisecond)
				if v.Set != 0 && app.Find(dot).Animated.Scale == v.Scale {
					t.Fatal("the hovered stop stayed at a fixed scale")
				}
				app.HoverOut()
				app.Advance(200 * time.Millisecond)
				if v := app.Find(dot).Animated; (v.Set != 0 && v.Scale != 1) || len(a.writes) != 0 {
					t.Fatal("hover changed the effort or left an enlarged stop", v.Scale)
				}
				app.Focus("id:effort-thumb")
				app.Key("end")
			} else {
				track := app.Find("id:composer-setting-effort").Frame.Size.Width
				thumb := app.Find("id:effort-thumb").Frame.Size.Width
				app.Drag("id:effort-thumb", core.Point{X: track - thumb})
			}
			app.WaitFor("id:composer-setting-saving", time.Second)
			app.Find("id:model-selector >> text:选择模型")
			for _, level := range []string{"low", "medium", "high", "max"} {
				app.Find("id:effort-stop-" + level)
			}
			change := <-a.writes
			if str(change, "model") != "test-model" || str(change, "control") != "effort" || str(change, "value") != "max" || !app.Find("id:send-message").Props.Disabled {
				t.Fatal("incorrect in-flight change", change)
			}
			a.result <- nil
			app.WaitUntil(time.Second, func() bool { return !app.Exists("id:model-effort-saving") && app.Exists("text:最高") })
			app.Screenshot("composer-model-picker-" + choose(keyboard, "keyboard", "drag") + "-" + choose(width < 500, "narrow", "wide"))
			if keyboard {
				if app.Exists(effortShortcut) {
					app.Key("ctrl+t")
				} else {
					app.MouseDown("id:effort-stop-low", core.MouseButtonLeft)
					app.MouseUp("id:effort-stop-low", core.MouseButtonLeft)
				}
				app.WaitFor("id:model-effort-saving", time.Second)
				if change := <-a.writes; str(change, "value") != "low" {
					t.Fatal("the picker requested the wrong level", change)
				}
				a.result <- errors.New("Agent declined the change")
				app.WaitUntil(time.Second, func() bool { return !app.Exists("id:model-effort-saving") && app.Exists("text:最高") })
			}
			app.Key("escape")
			app.WaitUntil(time.Second, func() bool { return !app.Exists("id:model-search") })
			app.Find("text:First model 最高")
			if keyboard {
				app.Press("id:dismiss-error")
				app.Press("id:chat-input")
			}
			activate("id:composer-setting-permission")
			app.WaitFor("role:button 完全访问", 2*time.Second)
			activate("role:button 完全访问")
			app.WaitUntil(time.Second, func() bool { return len(app.Alerts()) == 1 })
			if len(a.writes) != 0 || app.Alerts()[0].Actions[0].Role != core.AlertCancel {
				t.Fatal("selecting full access wrote before confirmation or omitted Cancel")
			}
			app.Answer(0)
			if len(a.writes) != 0 || app.Exists("id:composer-setting-saving") {
				t.Fatal("cancelling changed the session permission")
			}
			app.Press("id:chat-input")
			activate("id:composer-setting-permission")
			activate("role:button 完全访问")
			app.WaitUntil(time.Second, func() bool { return len(app.Alerts()) == 1 })
			app.Answer(1)
			app.WaitFor("id:composer-setting-saving", time.Second)
			<-a.writes
			a.result <- errors.New("Agent 拒绝了所选权限")
			app.WaitUntil(time.Second, func() bool { return !app.Exists("id:composer-setting-saving") })
			app.Find("role:button 请求批准")
			// Resume keyboard navigation in the fixture window after the simulated system alert.
			app.Press("id:chat-input")
			activate("id:model-selector")
			app.WaitFor("role:button Second model", 2*time.Second)
			activate("role:button Second model")
			app.WaitUntil(time.Second, func() bool {
				return app.Exists("id:composer-setting-permission") && app.Exists("id:effort-heading >> text:默认") && app.Find("id:composer-setting-effort").Props.Disabled
			})
			if app.Exists("id:effort-stop-max") || app.Exists(effortShortcut) || len(a.writes) != 0 {
				t.Fatal("model without effort settings retained controls or submitted a default")
			}
			app.Key("escape")
			app.WaitFor("role:button Second model", time.Second)
			if app.Exists("text:Second model 最高") {
				t.Fatal("model inherited the previous reasoning level")
			}
			if v := app.Find("id:chat-input"); v.Text != "保留草稿" || v.ID != editor {
				t.Fatal("settings replaced draft or editor")
			}
		})
	}
}

func TestComposerPermissionFollowsOwnerSnapshot(t *testing.T) {
	a := &composerSettingsAPI{demoAPI: newDemoAPI()}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, a)
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.selected = Object{"id": "demo-chat", "providerId": "codex-app"}
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"composerSettings": true}}}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.stream = &sessionStream{s: s, ctx: s.ctx, key: s.key(), epoch: "owner", baseline: true}
		s.transcript = Object{"turns": []Object{{"id": "in-progress", "status": "inProgress"}}}
		s.watchComposerControls(cx)
		return s.composerSettingsRow(cx)
	}, nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.WaitFor("text:权限未同步", time.Second)
	a.mu.Lock()
	a.permissionLabel = "团队沙箱"
	a.mu.Unlock()
	app.Post(func() {
		s.stream.batch(Object{"epoch": "owner", "cursor": 1, "events": []Object{{"kind": "composerSettings"}}})
	})
	app.WaitFor("id:composer-setting-permission >> text:团队沙箱", time.Second)
	app.Press("id:composer-setting-permission")
	app.WaitFor("role:button 请求批准", time.Second)
	if app.Exists("role:dialog >> role:button 团队沙箱") {
		t.Fatal("a display-only permission was offered as a writable choice")
	}
}

func TestFullAccessConsentBelongsToTheSelectedSession(t *testing.T) {
	a := &composerSettingsAPI{demoAPI: newDemoAPI(), writes: make(chan Object, 2), result: make(chan error, 1)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, a)
		s.target, s.model = "fixture", "model"
		s.selected = Object{"id": "first", "providerId": "example-acp"}
		s.devices = []Object{{"id": "fixture", "name": "Test Mac", "connected": true}}
		s.providers = []Object{{"id": "example-acp", "name": "Test Agent", "capabilities": Object{"composerSettings": true}}}
		s.applyCataloguePage("example-acp", []Object{s.selected, {"id": "second", "providerId": "example-acp"}}, true)
		s.composerControlsModel = s.model
		s.composerControls = []Object{{"id": "acp:trust", "label": "Mode", "selected": "ask", "choices": []Object{
			{"id": "ask", "label": "Ask"}, {"id": "bypassPermissions", "label": "Full access", "fullAccess": true},
		}}}
		return s.composerSettingsRow(cx)
	}, nsgotest.PendingAlerts(), nsgotest.Environment(core.Environment{Locale: "en"}))
	selectFull := func() {
		app.Press("id:composer-setting-acp:trust")
		app.WaitFor("role:button Full access", time.Second)
		app.Press("role:button Full access")
		app.WaitUntil(time.Second, func() bool { return len(app.Alerts()) == 1 })
		msg := app.Alerts()[0].Message
		if !strings.Contains(msg, "Test Agent") || !strings.Contains(msg, "Test Mac") {
			t.Fatal("confirmation omitted its agent or device", msg)
		}
	}
	selectFull()
	app.Answer(-1)
	selectFull()
	app.Post(func() {
		s.selected = Object{"id": "second", "providerId": "example-acp"}
		s.sessionGeneration++
		s.changed()
	})
	app.Settle()
	app.Answer(1)
	if len(a.writes) > 0 {
		t.Fatal("dismissed or stale confirmation changed permissions")
	}
	selectFull()
	app.Answer(1)
	app.WaitUntil(time.Second, func() bool { return len(a.writes) == 1 })
	change := <-a.writes
	if str(change, "control") != "acp:trust" || str(change, "value") != "bypassPermissions" {
		t.Fatal("confirmed the wrong permission", change)
	}
	a.result <- nil
}

type delayedPermissionsAPI struct {
	*composerSettingsAPI
	requests chan chan string
}

func (a *delayedPermissionsAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.call" || str(r, "method") != "composer.settings" {
		return a.composerSettingsAPI.Call(ctx, method, p, target, r)
	}
	response := make(chan string, 1)
	select {
	case a.requests <- response:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case value := <-response:
		return []Object{{"id": "permission", "selectedLabel": value}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSessionEntryDisplaysCachedPermissionBeforeOwnerReplies(t *testing.T) {
	api := &delayedPermissionsAPI{&composerSettingsAPI{demoAPI: newDemoAPI()}, make(chan chan string, 12)}
	var s *State
	selectChat := func(id string) {
		s.selectSession(Object{"deviceId": "demo-device", "id": id, "providerId": "codex-app"})
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, api)
		s.target = "demo-device"
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"composerSettings": true}}}
		s.devices = []Object{{"id": s.target, "connected": true}}
		selectChat("first")
		gen := core.NewMemo(cx, func() uint64 { s.read(); return s.sessionGeneration })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			gen.Get()
			s.watchComposerControls(cx)
			return s.composerSettingsRow(cx)
		})
	})
	// A watch can invalidate the first request while the fixture joins.
	replyUntil := func(value string) {
		t.Helper()
		app.WaitUntil(2*time.Second, func() bool {
			select {
			case reply := <-api.requests:
				reply <- value
			default:
			}
			return app.Exists("text:" + value)
		})
	}
	replyUntil("权限甲")
	app.Post(func() { selectChat("second") })
	replyUntil("权限乙")
	app.Post(func() { selectChat("first") })
	app.WaitFor("text:权限甲", time.Second)
	if app.Exists("text:权限乙") {
		t.Fatal("another session's permission leaked into the composer")
	}
	replyUntil("权限甲更新")
}

func TestModelOptionsAvailableFirst(t *testing.T) {
	s := &State{
		model: "saved", composerControlsModel: "saved",
		models:           []Object{{"id": "z"}, {"id": "b", "imageInput": true}, {"id": "a"}, {"id": "c"}},
		composerControls: []Object{{"id": "model", "choices": []Object{{"id": "c", "label": "C"}, {"id": "b", "label": "B"}}}},
	}
	want := []modelOption{{id: "c", name: "C"}, {id: "b", name: "B", vision: true}, {id: "z", name: "z", unavailable: true}, {id: "a", name: "a", unavailable: true}, {id: "saved", name: "saved", unavailable: true}}
	if got := s.modelOptions(); !slices.Equal(got, want) {
		t.Fatalf("model options: got %+v, want %+v", got, want)
	}
}

func TestModelOptionsKeepProviderIdentity(t *testing.T) {
	const saved = `{"id":"gpt-6.2-astra","provider":"locus"}`
	const other = `{"id":"gpt-6.2-astra","provider":"other"}`
	const zcode = `{"providerId":"personal","modelId":"GLM-X"}`
	s := &State{
		model: saved, composerControlsModel: saved,
		models:           []Object{{"id": other, "name": "gpt-6.2-astra"}},
		composerControls: []Object{{"id": "model", "choices": []Object{{"id": other, "label": other}, {"id": zcode}}}},
	}
	want := []modelOption{
		{id: other, name: "gpt-6.2-astra"},
		{id: zcode, name: "GLM-X"},
		{id: saved, name: "gpt-6.2-astra", unavailable: true},
	}
	if got := s.modelOptions(); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMobileModelSheetKeyboardLight(t *testing.T) {
	testMobileModelSheetKeyboard(t, core.AppearanceLight)
}

func TestMobileModelSheetKeyboardDark(t *testing.T) {
	testMobileModelSheetKeyboard(t, core.AppearanceDark)
}

func testMobileModelSheetKeyboard(t *testing.T, appearance core.Appearance) {
	const first = `{"id":"gpt-6.2-astra","provider":"locus"}`
	const second = `{"id":"gpt-6.2-astra","provider":"studio"}`
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		cx.SetAppearance(appearance)
		s = newState(cx, newDemoAPI())
		s.width.Set(360)
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.providers = []Object{
			{"id": "antigravity", "state": "unavailable"}, {"id": "codex-app", "state": "ready", "capabilities": Object{"create": true}},
			{"id": "pi", "state": "ready", "capabilities": Object{"create": true, "composerSettings": true}},
		}
		d := &projectDraft{Target: s.target, ID: "picker", Agent: "pi", Path: "/fixture", Model: first}
		s.projectDrafts[d.ID] = d
		s.selected, s.model = s.draftSummary(d), d.Model
		effort := Object{"id": "effort", "selected": "low", "choices": []Object{{"id": "low"}, {"id": "high"}}}
		s.models = []Object{{"id": first, "name": "GPT-6.2 Astra", "imageInput": true, "effort": effort}, {"id": second, "name": "GPT-6.2 Astra", "imageInput": true, "effort": effort}}
		for i := range 16 {
			s.models = append(s.models, Object{"id": fmt.Sprintf("extra-%d", i)})
		}
		return s.windowFrame(cx, core.View{TestID: "model-fixture", Style: fill, Children: []core.Node{spacer(), s.composer(cx)}})
	}, nsgotest.Size(360, 740), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.Press("id:chat-input")
	app.WaitFor("id:model-selector", 3*time.Second)
	app.Press("id:model-selector")
	app.WaitFor("id:model-sheet", 3*time.Second)
	app.WaitFor("id:composer-setting-effort", time.Second)
	before := app.Find("id:composer-setting-effort")
	assertModelIconAlignment(t, app, "refresh-models")
	app.Find("id:effort-heading >> text:默认")
	if !before.Props.Disabled || app.Exists("id:effort-stop-low") || !app.Exists("id:effort-placeholder") {
		t.Fatal("unresolved effort should show an inactive track")
	}
	bounds := before.Bounds()
	list := app.Find("id:model-results").Bounds()
	app.Screenshot("mobile-model-default-" + choose(appearance == core.AppearanceDark, "dark", "light"))
	app.Post(func() { s.updateProjectEffort(s.projectDraft(s.selected)); s.changed() })
	app.WaitFor("id:effort-stop-low", time.Second)
	after := app.Find("id:composer-setting-effort")
	if after.Props.Disabled || app.Exists("id:effort-placeholder") || after.Bounds() != bounds || app.Find("id:model-results").Bounds() != list {
		t.Fatalf("effort arrival moved the phone layout: before %v after %v", bounds, after.Bounds())
	}
	app.Press("id:model-search")
	if nsgotest.Target() == "android" {
		app.WaitUntil(4*time.Second, func() bool { return s.cx.Env().KeyboardHeight() > 0 })
	}
	app.Advance(400 * time.Millisecond)
	app.Type("id:model-search", "studio")
	app.Press("role:dialog >> role:button GPT-6.2 Astra")
	app.WaitUntil(time.Second, func() bool {
		return s.projectDraft(s.selected).Model == second && app.Exists("id:composer-setting-effort")
	})
	slider := app.Find("id:composer-setting-effort").Bounds()
	panel := app.Find("id:model-sheet").Bounds()
	bottom := s.cx.Env().Window().Height - s.cx.Env().KeyboardHeight()
	if slider.Origin.Y+slider.Size.Height > bottom+1 || slider.Origin.Y < panel.Origin.Y || app.Find("id:model-results").Bounds().Size.Height < 40 {
		t.Fatalf("unreachable model choices or slider: panel %v slider %v keyboard top %v", panel, slider, bottom)
	}
	ordered := []string{"codex-app", "pi", "antigravity"}
	last := core.Points(-1)
	for _, id := range ordered {
		row := app.Find("id:project-agent-" + id)
		if y := row.Bounds().Origin.Y; y <= last {
			t.Fatal("available Agents should precede unavailable Agents", id)
		} else {
			last = y
		}
	}
	app.Clear("id:model-search")
	app.Drag("id:effort-thumb", core.Point{X: slider.Size.Width - app.Find("id:effort-thumb").Bounds().Size.Width})
	app.WaitUntil(2*time.Second, func() bool { return s.projectDraft(s.selected).Effort == "high" && app.Exists("id:model-sheet") })
	app.Screenshot("mobile-model-picker-" + choose(appearance == core.AppearanceDark, "dark", "light"))
	// The top 24 points include rounded corners. Tap inside the left padding.
	app.PressAt("id:model-sheet", core.Point{X: 3, Y: 32})
	app.Advance(300 * time.Millisecond)
	app.Find("id:effort-thumb")
	app.PressAt("id:model-fixture", core.Point{X: 12, Y: 12})
	app.WaitUntil(3*time.Second, func() bool { return !app.Exists("id:model-sheet") })
}

func TestProviderPermissionMenuUsesSessionChoices(t *testing.T) {
	for _, width := range []core.Points{360, 850} {
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			cx.SetTheme(core.DefaultTheme())
			s := newState(cx, &composerSettingsAPI{demoAPI: newDemoAPI()})
			s.target = "fixture"
			s.selected = Object{"id": "sample", "providerId": "custom"}
			s.devices = []Object{{"id": "fixture", "connected": true}}
			s.providers = []Object{{"id": "custom", "capabilities": Object{"composerSettings": true}}}
			s.applyCataloguePage("custom", []Object{s.selected}, true)
			s.composerControls = []Object{{"id": "acp:policy", "kind": "permission", "label": "权限", "selected": "vendor-edits", "choices": []Object{
				{"id": "vendor-edits", "label": "vendor label", "permissionMode": "accept-edits"}, {"id": "team", "label": "项目白名单"},
			}}}
			return s.composerSettingsRow(cx)
		}, nsgotest.Size(width, 500), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
		app.Press("id:composer-setting-acp:policy")
		app.WaitFor("role:dialog >> text:自动接受编辑", time.Second)
		app.WaitFor("role:dialog >> text:项目白名单", time.Second)
		if app.Exists("role:dialog >> text:完全访问") {
			t.Fatal("offered an unreported permission")
		}
	}
}
