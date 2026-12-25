package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCompactComposerEditingLayout(t *testing.T) {
	var dismissKeyboard func()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		dismissKeyboard = cx.DismissKeyboard
		s = newState(cx, &composerSettingsAPI{demoAPI: newDemoAPI(), permission: "ask"})
		s.width.Set(320)
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.selected = Object{"id": "fixture", "providerId": "codex-app"}
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"fileInput": true, "composerSettings": true}}}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.model = "test-model"
		return core.View{Style: fill, Children: []core.Node{core.Input{TestID: "outside", Style: core.Style{Height: core.Pt(44)}}, spacer(), s.composer(cx)}}
	}, nsgotest.Size(320, 750), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	const field, send, model, permission = "id:chat-input", "id:send-message", "id:model-selector", "id:composer-setting-permission"
	// The standalone Android test activity does not install RasActivity's
	// hardware-keyboard focus handler. Tapping the editor still uses the IME.
	if nsgotest.Target() != "android" {
		app.WaitUntil(3*time.Second, func() bool { return app.Find(field).Focused })
	}
	entry := app.Find(field).ID
	bounds := func(id string) core.Bounds { return globalBounds(app.Find(id)) }
	input, plus, action := bounds(field), bounds("id:attach-files"), bounds(send)
	rest := bounds("id:composer-card").Size.Height
	dy := action.Origin.Y + action.Size.Height/2 - input.Origin.Y - input.Size.Height/2
	if rest > 58 || app.Exists(model) || input.Size.Width < 120 || plus.Origin.X+plus.Size.Width > input.Origin.X || input.Origin.X+input.Size.Width > action.Origin.X || dy < -5 || dy > 5 {
		t.Fatalf("resting composer card %g: attach %v, input %v, action %v", rest, plus, input, action)
	}
	app.Screenshot("compact-composer-rest")
	app.Touch(field, core.Point{X: 12, Y: 10}).Lift()
	app.WaitFor(permission, 3*time.Second)
	input, action = bounds(field), bounds(send)
	if input.Origin.Y+input.Size.Height > action.Origin.Y || input.Size.Width < plus.Size.Width+150 || bounds("id:composer-card").Size.Height <= rest || bounds(permission).Origin.X+bounds(permission).Size.Width > bounds(model).Origin.X {
		t.Fatalf("expanded composer: input %v, action %v, permission %v, model %v", input, action, bounds(permission), bounds(model))
	}
	if app.Find(permission).Props.Label != "请求批准" || app.Exists(permission+" >> text:请求批准") {
		t.Fatal("permission should have an accessible name and an icon-only trigger")
	}
	size := bounds(permission).Size
	icon := bounds("id:permission-glyph").Size
	// Native frames are rounded to physical pixels.
	pixel := core.Points(1 / s.cx.Env().PixelRatio())
	if size.Width < 44-pixel || size.Width-size.Height > pixel || size.Height-size.Width > pixel || app.Find(permission).Style.Background != 0 || icon.Width < 20-pixel || icon.Width > 20+pixel || icon.Height < 20-pixel || icon.Height > 20+pixel {
		t.Fatalf("compact permission button has size %v, background %v and glyph %v", size, app.Find(permission).Style.Background, icon)
	}
	app.Screenshot("compact-composer-editing")
	app.Press(permission)
	app.WaitFor("role:dialog >> role:button 请求批准", time.Second)
	app.Press("role:dialog >> role:button 请求批准")
	app.Press(field)
	app.Type(field, "first line")
	if app.Find(field).Input.SubmitBehavior == core.SubmitBehaviorSubmit {
		app.Key("shift+enter")
	} else {
		app.Submit(field)
	}
	app.Type(field, "second line")
	app.Press(model)
	app.WaitFor("id:model-search", time.Second)
	app.Type("id:model-search", "fixture")
	if app.Find(field).ID != entry || app.Find(field).Text != "first line\nsecond line" {
		t.Fatalf("picker changed editor %v to %v or draft to %q", entry, app.Find(field).ID, app.Find(field).Text)
	}
	app.Key("escape")
	app.Focus("id:outside")
	app.Advance(50 * time.Millisecond)
	app.Post(dismissKeyboard)
	app.Settle()
	if !app.Exists(model) || bounds("id:composer-card").Size.Height <= rest || bounds(field).Size.Height <= 23 {
		t.Fatal("unfocused draft collapsed")
	}
	if app.Find(field).ID != entry || app.Find(field).Text != "first line\nsecond line" {
		t.Fatal("leaving the editor replaced the multiline draft")
	}
	app.Post(func() { s.draft.Set("") })
	app.WaitUntil(time.Second, func() bool { return bounds("id:composer-card").Size.Height == rest && !app.Exists(model) })
	app.Post(func() { s.draft.Set("恢复的草稿") })
	app.WaitFor(model, time.Second)
	if app.Find(field).ID != entry || bounds(field).Size.Height <= 23 {
		t.Fatal("restored draft did not expand in place")
	}
}

func TestAndroidLongDraftStaysInsideComposer(t *testing.T) {
	if nsgotest.Target() != "android" {
		t.Skip("exercises native Android multiline drawing and keyboard resize")
	}
	var cx *core.Scope
	app := startRenderedView(t, func(scope *core.Scope) core.Node {
		cx = scope
		theme := *core.DefaultTheme()
		theme.Light.Text = core.RGB(0x9900dd)
		cx.SetTheme(&theme)
		s := newState(cx, newDemoAPI())
		s.width.Set(360)
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.selected = Object{"id": "demo-chat", "providerId": "codex-app"}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.setTranscript(Object{"turns": []Object{}})
		return core.View{Style: fill.Merge(core.Style{PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}}), Children: []core.Node{s.conversation(cx, true)}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	const field = "id:chat-input"
	draft := strings.Repeat("长草稿自动换行，保留输入位置。", 15)
	app.Press(field)
	app.Type(field, draft)
	app.WaitUntil(3*time.Second, func() bool { return cx.Env().KeyboardHeight() > 0 })
	check := func(stage string) {
		t.Helper()
		app.Advance(400 * time.Millisecond)
		app.Settle()
		b := app.Find(field).Bounds()
		img := app.Capture()
		scale := float64(img.Bounds().Dx()) / float64(cx.Env().Window().Width)
		// Inspect only the left half of the text. The model label and Send
		// icon in the action row share the fixture's foreground color.
		left, right := int(float64(b.Origin.X+b.Size.Width/4)*scale), int(float64(b.Origin.X+b.Size.Width/2)*scale)
		upper, lower := img.Bounds().Max.Y, -1
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			for x := left; x < right; x++ {
				r, g, blue, _ := img.At(x, y).RGBA()
				if r>>8 == 0x99 && g == 0 && blue>>8 == 0xdd {
					upper, lower = min(upper, y), max(lower, y)
					break
				}
			}
		}
		app.Screenshot("android-long-draft-" + stage)
		if lower < upper || float64(lower-upper+1) > float64(b.Size.Height+1)*scale {
			t.Fatalf("%s: draft ink spans pixels %d..%d for a %g-point field at scale %g", stage, upper, lower, b.Size.Height, scale)
		}
	}
	check("expanded")
	app.Post(cx.DismissKeyboard)
	app.WaitUntil(3*time.Second, func() bool { return cx.Env().KeyboardHeight() == 0 && app.Exists("id:model-selector") })
	if app.Find(field).Bounds().Size.Height < 4*23 {
		t.Fatal("hiding the keyboard collapsed the long draft")
	}
	check("keyboard-hidden")
	app.Press(field)
	app.WaitUntil(3*time.Second, func() bool { return cx.Env().KeyboardHeight() > 0 })
	if app.Find(field).Text != draft {
		t.Fatal("reopening lost the draft")
	}
	app.Post(cx.DismissKeyboard)
}

func TestPhoneStartComposerHome(t *testing.T)    { checkPhoneStartComposer(t, false) }
func TestPhoneStartComposerProject(t *testing.T) { checkPhoneStartComposer(t, true) }

func checkPhoneStartComposer(t *testing.T, project bool) {
	name := choose(project, "project", "home")
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
	var state *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		state = newState(cx, &mobileDemo{newDemoAPI()})
		state.width.Set(360)
		if project {
			state.target = "demo-device"
			state.devices = []Object{{"id": state.target, "connected": true}}
			state.providers = []Object{{"id": "codex-app", "capabilities": Object{"fileInput": true}}}
			state.selected = state.newProjectDraft(projectLocation{Target: state.target, Provider: "codex-app", Title: "gopeed", Path: "/projects/gopeed"})
			state.setTranscript(Object{"turns": []Object{}})
		}
		return core.View{Style: fill.Merge(core.Style{PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea}}), Children: []core.Node{state.conversation(cx, true)}}
	}, nsgotest.Size(360, 720), nsgotest.Environment(env))
	field := choose(project, "id:chat-input", "id:home-input")
	card := choose(project, "id:composer-card", "id:home-composer")
	bounds := func(id string) core.Bounds { return globalBounds(app.Find(id)) }
	check := func() {
		t.Helper()
		app.Settle()
		box, input := bounds(card), bounds(field)
		cardBottom := box.Origin.Y + box.Size.Height
		bottom := cardBottom
		if project {
			row := bounds("id:draft-destination")
			if row.Origin.Y <= cardBottom || row.Origin.X != box.Origin.X || row.Size.Width != box.Size.Width {
				t.Fatalf("destination row %v must sit below and align with card %v", row, box)
			}
			bottom = row.Origin.Y + row.Size.Height
		}
		window := state.cx.Env().Window()
		inset := max(core.Insets(state.cx).Bottom, state.cx.Env().KeyboardHeight())
		if gap := window.Height - inset - bottom; gap < 0 || gap > 22 || box.Size.Width < min(window.Width-30, startComposerWidth) {
			t.Fatalf("bottom gap %v card %v", gap, box)
		}
		if input.Origin.Y < box.Origin.Y || input.Origin.Y+input.Size.Height > cardBottom || input.Origin.X < box.Origin.X || input.Origin.X+input.Size.Width > box.Origin.X+box.Size.Width {
			t.Fatalf("editor outside card %v %v", input, box)
		}
		if app.Exists("id:start-heading") {
			title := bounds("id:start-heading")
			if title.Origin.Y+title.Size.Height > box.Origin.Y {
				t.Fatal("heading overlaps composer")
			}
		}
		if project {
			header := bounds("id:conversation-title-pill")
			if header.Origin.Y+header.Size.Height+6 > box.Origin.Y {
				t.Fatalf("header %v overlaps composer %v", header, box)
			}
		}
	}
	check()
	app.Screenshot("phone-start-" + name)
	draft := strings.Repeat("多行中文夹着 issue 和文件路径，检查光标和文本滚动。", 12)
	app.Press(field)
	app.Type(field, draft)
	app.Post(func() { state.setAppearance("dark") })
	if nsgotest.Target() == "" || nsgotest.Target() == "headless" {
		env.KeyboardHeight = 310
		app.SetEnvironment(env)
	}
	if env.KeyboardHeight > 0 || nsgotest.Target() == "android" {
		app.WaitUntil(3*time.Second, func() bool { return state.cx.Env().KeyboardHeight() > 0 && !app.Exists("id:start-heading") })
	}
	check()
	app.Screenshot("phone-long-" + name)
	app.Post(state.cx.DismissKeyboard)
	if env.KeyboardHeight > 0 {
		env.KeyboardHeight = 0
		app.SetEnvironment(env)
	}
	app.WaitFor("id:start-heading", 3*time.Second)
	check()
	if app.Find(field).Text != draft {
		t.Fatal("lost draft")
	}
	app.Screenshot("phone-long-closed-" + name)
}
