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

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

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
			a.mu.Lock()
			defer a.mu.Unlock()
			controls := []Object{{"id": "permission", "kind": "permission", "duringTurn": true, "label": "权限", "selected": a.permission, "selectedLabel": a.permissionLabel, "choices": []Object{{"id": "ask", "label": "请求批准"}, {"id": "full", "label": "完全访问", "permissionMode": "full"}}}}
			if str(r, "model") == "test-model" {
				controls = append(controls, Object{"id": "effort", "label": "推理级别", "selected": a.effort, "choices": []Object{{"id": "low", "label": "低"}, {"id": "medium", "label": "中"}, {"id": "high", "label": "高"}, {"id": "max", "label": "最高"}}})
			}
			return controls, nil
		case "composer.configure":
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
		return s.windowFrame(cx, core.View{Style: fill, Children: []core.Node{spacer(), s.composerModelPicker(cx, func() bool { return false }, core.NewSignal(cx, false))}})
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
	app.Screenshot("bound-session-model-picker")
	app.Type("id:model-search", "Second")
	app.MouseDown(other, core.MouseButtonLeft)
	app.MouseUp(other, core.MouseButtonLeft)
	if !app.Find(bound).Props.Selected || app.Find("id:model-search").Text != "Second" || app.Exists("role:dialog >> role:button First model") {
		t.Fatal("pressing another Agent disturbed the bound session or model search")
	}
}

func testComposerControls(t *testing.T, keyboard bool) {
	for _, width := range []core.Points{390, 1100} {
		t.Run(choose(width < 500, "phone", "desktop"), func(t *testing.T) {
			a := &composerSettingsAPI{demoAPI: newDemoAPI(), permission: "ask", effort: choose(keyboard, "high", "low"), writes: make(chan Object, 1), result: make(chan error, 1)}
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s := newState(cx, a)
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
				if app.Exists("text:⌃ T") {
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
				return app.Exists("id:composer-setting-permission") && !app.Exists("id:composer-setting-effort")
			})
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
	if !before.Props.Disabled || app.Exists("id:effort-stop-low") {
		t.Fatal("unresolved effort should show an inactive track")
	}
	bounds := before.Bounds()
	list := app.Find("id:model-results").Bounds()
	app.Post(func() { s.updateProjectEffort(s.projectDraft(s.selected)); s.changed() })
	app.WaitFor("id:effort-stop-low", time.Second)
	after := app.Find("id:composer-setting-effort")
	if after.Props.Disabled || after.Bounds() != bounds || app.Find("id:model-results").Bounds() != list {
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
	app.PressAt("id:model-sheet", core.Point{X: 3, Y: 3})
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
