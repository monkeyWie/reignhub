package hubui

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type controllerLoginFixture struct{ *feedbackAPI }

func (*controllerLoginFixture) CanHost() bool { return false }
func (f *controllerLoginFixture) Call(ctx context.Context, method string, p Object, target string, request Object) (any, error) {
	switch method {
	case "client.account.status":
		return Object{"providers": []any{"email", "password", "github", "google"}}, nil
	case "client.account.send":
		return f.feedbackAPI.Call(ctx, "host.account.send", p, target, request)
	}
	return f.demoAPI.Call(ctx, method, p, target, request)
}

func TestControllerServiceSettings(t *testing.T) {
	if isWeb() {
		t.Skip("browser approval uses the web account page")
	}
	f := &controllerLoginFixture{&feedbackAPI{demoAPI: newDemoAPI(), requests: make(chan feedbackRequest, 2)}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		cx.SetAppearance(core.AppearanceLight)
		s.width.Set(360)
		s.dialog.Set("settings:connection")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.Press("id:settings-service")
	app.WaitFor("id:server-url", time.Second)
	app.Screenshot("step-service")
	app.Clear("id:server-url")
	app.Type("id:server-url", "ftp://example.com")
	if !app.Find("id:dialog-save").Props.Disabled {
		t.Fatal("invalid service enabled save")
	}
	app.Clear("id:server-url")
	const origin = "https://test.example.com"
	app.Type("id:server-url", origin+"/")
	app.Press("id:dialog-save")
	app.WaitFor("text:"+origin, time.Second)
	app.Post(func() { s.dialog.Set("account") })
	app.WaitFor("id:account-email", time.Second)
	if app.Exists("id:account-toggle-service") || app.Exists("id:account-service") || app.Exists("text:"+origin) {
		t.Fatal("login exposed a service setting")
	}
	app.Type("id:account-email", "alex@example.com")
	app.Press("id:account-start")
	send := awaitFeedback(t, f.feedbackAPI)
	if str(send.params, "service") != origin {
		t.Fatal("login did not use the configured service")
	}
	send.result <- nil
	app.WaitFor("id:account-otp", time.Second)
}

func TestEmailDomainSuggestions(t *testing.T) {
	if isWeb() {
		t.Skip("the account page owns browser sign-in")
	}
	f := &loginMethodsFixture{newDemoAPI(), make(chan Object, 1), make(chan Object, 1), make(chan Object, 1)}
	var scope *core.Scope
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		scope = cx
		s := newState(cx, f)
		s.applyColors()
		cx.SetAppearance(core.AppearanceLight)
		s.dialog.Set("account")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(520, 620), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	const field = "id:account-email"
	const menu = "id:account-email-options"
	app.WaitFor("id:account-social-google", 3*time.Second)
	app.Screenshot("login-light")
	app.Press(field)
	app.Type(field, "Alex+test")
	app.WaitFor(menu, time.Second)
	app.Screenshot("login-email-options")
	if app.Find(menu).Bounds().Size.Width < app.Find(field).Bounds().Size.Width-2 {
		t.Fatal("email menu does not span the field")
	}
	if nsgotest.Target() == "" {
		app.Key("down")
		app.Key("enter")
		app.WaitForGone(menu, time.Second)
		if app.Find(field).Text != "Alex+test@qq.com" || app.Exists("id:account-otp") {
			t.Fatal("enter must only complete the address", app.Find(field).Text)
		}
		app.Clear(field)
		app.Type(field, "Alex+test")
	}
	app.Type(field, "@G")
	app.WaitFor("text:Alex+test@gmail.com", time.Second)
	if app.Exists("text:Alex+test@qq.com") {
		t.Fatal("domain prefix did not narrow the list")
	}
	app.Press("text:Alex+test@gmail.com")
	app.WaitForGone(menu, time.Second)
	if app.Find(field).Text != "Alex+test@gmail.com" || app.Find("id:account-start").Props.Disabled {
		t.Fatal("suggestion did not fill a valid address", app.Find(field).Text)
	}
	app.Post(func() { scope.SetAppearance(core.AppearanceDark) })
	app.WaitUntil(time.Second, scope.Dark)
	app.Screenshot("login-dark")
	app.Clear(field)
	app.Type(field, "alex@custom.example")
	if app.Exists(menu) || app.Find("id:account-start").Props.Disabled {
		t.Fatal("custom domain must stay usable")
	}
	if nsgotest.Target() == "" {
		app.Clear(field)
		app.Type(field, "alex@q")
		app.Key("escape")
		app.WaitForGone(menu, time.Second)
		if app.Find(field).Text != "alex@q" || !app.Exists("id:dialog-account") {
			t.Fatal("dismissing completions should preserve the dialog and address")
		}
		app.Type(field, "q")
		app.WaitFor(menu, time.Second)
		app.Key("tab")
		app.WaitForGone(menu, time.Second)
		if app.Find(field).Text != "alex@qq.com" {
			t.Fatal("tab did not accept the suggested domain")
		}
	}
}

func TestEmailSignInCodeAndRetry(t *testing.T) {
	if isWeb() {
		t.Skip("browser delegates account sign-in to the account page")
	}
	f := &feedbackAPI{demoAPI: newDemoAPI(), requests: make(chan feedbackRequest, 8)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, f)
		s.applyColors()
		s.dialog.Set("account")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(390, 700), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	const email = "alex@example.com"
	const otp = "id:account-otp >> label:/.+/"
	app.Type("id:account-email", email)
	field := app.Find("id:account-email").Input
	if field.CaretColor != field.Style.Color || field.AccentColor != field.Style.Color || field.AutoCapitalize != core.AutoCapitalizeNone {
		t.Fatal("email editor must use foreground for caret and composition and preserve typed case")
	}
	app.Screenshot("email-sign-in")
	app.Press("id:account-have-code")
	app.Type(otp, "01")
	cell := app.Find("id:account-otp").Children[0].Children[2]
	if app.Find(otp).Input.AccentColor != field.Style.Color || len(cell.Children) != 1 || cell.Children[0].Style.Background != field.Style.Color {
		t.Fatal("the code field must use the same neutral color for its drawn caret and input method")
	}
	app.Press("id:account-edit-email")
	if app.Find("id:account-email").Text != email {
		t.Fatal("changing email discarded the address")
	}
	app.Press("id:account-start")
	send := awaitFeedback(t, f)
	if send.method != "host.account.send" || str(send.params, "email") != email {
		t.Fatal("incorrect send request")
	}
	send.result <- errors.New("Send failed")
	app.WaitFor("text:Send failed", time.Second)
	app.Press("id:account-have-code")
	app.WaitForGone("text:Send failed", time.Second)
	app.Press("id:account-edit-email")
	app.Press("id:account-start")
	send = awaitFeedback(t, f)
	send.result <- nil
	app.WaitFor(otp, time.Second)
	app.Type(otp, "12")
	if app.Exists("id:account-verify") || len(f.requests) != 0 {
		t.Fatal("incomplete codes enable sign-in")
	}
	if nsgotest.Target() == "" {
		app.Paste(otp, core.PasteEvent{Text: "０１２ ３４５"})
	} else {
		// Paste injects a synthetic platform event in the headless harness.
		app.Clear(otp)
		app.Type(otp, "012345")
	}
	if app.Find(otp).Text != "012345" {
		t.Fatal("pasting a six-digit code must replace the draft and keep the leading zero")
	}
	assertCodeFillsRow(t, app, "account-otp", "account-otp")
	app.Screenshot("email-verification")
	verify := awaitFeedback(t, f)
	if verify.method != "host.account.verify" || str(verify.params, "otp") != "012345" || str(verify.params, "email") != email {
		t.Fatal("sixth digit did not submit the complete code")
	}
	if !app.Exists("id:account-verifying") || app.Exists("id:account-verify") || app.Exists("id:account-start") {
		t.Fatal("progress must replace actions while verifying")
	}
	verify.result <- errors.New("Test code rejected")
	app.WaitFor("text:Test code rejected", time.Second)
	app.Clear(otp)
	app.WaitForGone("text:Test code rejected", time.Second)
	app.WaitForGone("id:account-verify", time.Second)
	app.Type(otp, "012345")
	awaitFeedback(t, f).result <- errors.New("Test code rejected")
	app.WaitFor("text:Test code rejected", time.Second)
	app.Press("id:account-verify")
	retry := awaitFeedback(t, f)
	if str(retry.params, "otp") != "012345" {
		t.Fatal("retry lost the code")
	}
	retry.result <- errors.New("Try a new code")
	app.WaitFor("text:Try a new code", time.Second)
	app.Press("id:account-start")
	resend := awaitFeedback(t, f)
	if resend.method != "host.account.send" {
		t.Fatal("resend did not call send")
	}
	resend.result <- nil
	app.WaitUntil(time.Second, func() bool { return app.Find(otp).Text == "" })
	app.Type(otp, "001122")
	awaitFeedback(t, f).result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-account") })
}

func assertCodeFillsRow(t *testing.T, app *nsgotest.App, codeID, controlID string) {
	t.Helper()
	cells := app.Find("id:" + codeID).Children[0].Children
	if len(cells) != codeLength {
		t.Fatalf("expected six cells, got %d", len(cells))
	}
	control := globalBounds(app.Find("id:" + controlID))
	first, last := globalBounds(cells[0]), globalBounds(cells[len(cells)-1])
	near := func(a, b core.Points) bool { return math.Abs(float64(a-b)) <= 1 }
	if !near(first.Origin.X, control.Origin.X) || !near(last.Origin.X+last.Size.Width, control.Origin.X+control.Size.Width) {
		t.Fatalf("code row does not align with control: first=%v last=%v control=%v", first, last, control)
	}
	for _, cell := range cells {
		if first.Size.Width <= 0 || !near(first.Size.Width, cell.Frame.Size.Width) {
			t.Fatalf("unequal code cells: %v and %v", first.Size.Width, cell.Frame.Size.Width)
		}
	}
}

type loginMethodsFixture struct {
	*demoAPI
	start, poll, password chan Object
}

func (f *loginMethodsFixture) Call(ctx context.Context, method string, p Object, target string, request Object) (any, error) {
	switch method {
	case "host.account.status":
		return Object{"providers": []any{"email", "password", "google", "github"}}, nil
	case "host.account.start":
		f.start <- p
		return Object{"id": "fixture-id", "code": "AABBCCDDEEFF", "url": DefaultService + "/account?code=AABBCCDDEEFF&provider=" + str(p, "provider")}, nil
	case "host.account.poll":
		f.poll <- p
		return Object{"state": "approved"}, nil
	case "host.account.password":
		f.password <- p
		return Object{"ok": true}, nil
	}
	return f.demoAPI.Call(ctx, method, p, target, request)
}

func TestNativePasswordAndSocialLogin(t *testing.T) {
	if nsgotest.Target() != "" || isWeb() {
		t.Skip("uses the isolated headless URL handler")
	}
	for _, provider := range []string{"password", "github", "google"} {
		t.Run(provider, func(t *testing.T) {
			f := &loginMethodsFixture{newDemoAPI(), make(chan Object, 1), make(chan Object, 1), make(chan Object, 1)}
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s := newState(cx, f)
				s.dialog.Set("account")
				return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
			}, nsgotest.Size(390, 700))
			if provider == "password" {
				app.WaitFor("id:account-password-toggle", 2*time.Second)
				app.Press("id:account-password-toggle")
				app.Type("id:account-email", "fixture@example.invalid")
				app.Type("id:account-password", "fixture secret")
				app.Press("id:account-verify")
			} else {
				btn := "id:account-social-" + provider
				app.WaitFor(btn, 2*time.Second)
				app.Press(btn)
				app.WaitFor("text:AABBCCDDEEFF", time.Second)
			}
			app.WaitUntil(5*time.Second, func() bool { return !app.Exists("id:dialog-account") })
			if provider == "password" {
				if len(f.password) != 1 || str(<-f.password, "password") != "fixture secret" {
					t.Fatal("missing password submission")
				}
			} else if len(f.start) != 1 || str(<-f.start, "provider") != provider || len(f.poll) != 1 || str(<-f.poll, "id") != "fixture-id" {
				t.Fatal("device approval did not complete for the selected provider")
			}
		})
	}
}

func TestPhoneLoginCodeStaysVisibleWithKeyboard(t *testing.T) {
	target := nsgotest.Target()
	if isWeb() || (target != "" && target != "android" && target != "ios_simulator") {
		t.Skip("phone login")
	}
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
	var cx *core.Scope
	f := &feedbackAPI{demoAPI: newDemoAPI(), requests: make(chan feedbackRequest, 8)}
	app := startRenderedView(t, func(scope *core.Scope) core.Node {
		cx = scope
		s := newState(cx, f)
		s.applyColors()
		s.dialog.Set("account")
		return core.Dynamic(func(scope *core.Scope) core.Node { return s.dialogView(scope, s.dialog.Get()) })
	}, nsgotest.Size(360, 800), nsgotest.Environment(env))
	app.Press("id:account-email")
	app.Type("id:account-email", "fixture@example.test")
	app.Advance(400 * time.Millisecond)
	app.Press("id:account-start")
	awaitFeedback(t, f).result <- nil
	app.WaitFor("id:account-otp", 3*time.Second)
	if target == "" {
		env.KeyboardHeight = 306
		app.SetEnvironment(env)
	}
	app.WaitUntil(5*time.Second, func() bool { return cx.Env().KeyboardHeight() > 0 })
	check := func(stage string) {
		t.Helper()
		// Let the native keyboard's animation and the field reveal finish.
		app.Advance(400 * time.Millisecond)
		app.Settle()
		app.Screenshot("phone-login-" + stage)
		body := app.Find("id:dialog-account-body").Bounds()
		header := app.Find("id:dialog-account-close-header").Bounds()
		top := max(body.Origin.Y, header.Origin.Y+header.Size.Height)
		bottom := min(body.Origin.Y+body.Size.Height, cx.Env().Window().Height-cx.Env().KeyboardHeight())
		for _, id := range []string{"account-otp", choose(stage == "complete", "account-verifying", "account-start")} {
			b := app.Find("id:" + id).Bounds()
			if b.Size.Height < 44 || b.Origin.Y < top-1 || b.Origin.Y+b.Size.Height > bottom+1 {
				t.Fatalf("%s: %s bounds %v outside visible form %g..%g", stage, id, b, top, bottom)
			}
		}
	}
	check("empty")
	const otp = "id:account-otp >> label:/.+/"
	app.Type(otp, "012345")
	check("complete")
	awaitFeedback(t, f).result <- errors.New("Test code expired")
	app.WaitFor("text:Test code expired", time.Second)
	app.Press("id:account-start")
	awaitFeedback(t, f).result <- nil
	app.WaitUntil(time.Second, func() bool { return app.Find(otp).Text == "" })
	check("resend")
	app.Type(otp, "123456")
	awaitFeedback(t, f).result <- nil
	app.WaitForGone("id:dialog-account", 2*time.Second)
}

type signOutFixture struct {
	*demoAPI
	read    chan struct{}
	release chan struct{}
	result  chan error
}

func (f *signOutFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "host.account.status":
		close(f.read)
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return Object{"linked": true, "user": Object{"name": "旧账号"}, "devices": []Object{{"id": "account-device"}}, "service": DefaultService}, nil
	case "client.list":
		return []Object{{"id": "manually-paired"}}, nil
	case "host.account.logout":
		select {
		case err := <-f.result:
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.demoAPI.Call(ctx, method, p, target, r)
}
func TestAccountMenuSignOut(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("isolated fixture")
	}
	f := &signOutFixture{newDemoAPI(), make(chan struct{}), make(chan struct{}), make(chan error, 1)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.accountStatus = Object{"linked": true, "user": Object{"name": "林溪"}}
		s.savedDevices = []Object{{"id": "manually-paired"}}
		s.accountOrigin = DefaultService
		s.accountDevices = []Object{{"id": "account-device"}}
		s.mergeDevices()
		return s.sidebarMenu(cx)
	}, nsgotest.Size(360, 700))
	app.Find("id:account-avatar >> text:林")
	app.Press("id:sidebar-menu")
	app.WaitUntil(time.Second, func() bool {
		select {
		case <-f.read:
			return true
		default:
			return false
		}
	})
	app.Press("id:account-logout")
	f.result <- errors.New("offline")
	app.WaitUntil(time.Second, func() bool { return s.error == "offline" })
	app.Find("id:account-avatar >> text:林")
	app.Press("id:account-logout")
	f.result <- nil
	app.WaitForGone("id:account-avatar", time.Second)
	close(f.release)
	app.WaitUntil(time.Second, func() bool { return !s.accountStatusLoading })
	if app.Exists("id:account-avatar") || len(s.devices) != 1 || str(s.devices[0], "id") != "manually-paired" {
		t.Fatal("stale account response restored the signed-out device or discarded manual pairing")
	}
	// A fresh directory starts empty, including when the app reopens offline.
	var restored []Object
	app.Post(func() {
		restarted := newState(s.cx, newDemoAPI())
		restarted.savedDevices = []Object{{"id": "manually-paired"}, {"id": "account-device", "accountLinked": true, "service": DefaultService}}
		restarted.mergeDevices()
		restored = restarted.devices
	})
	app.WaitUntil(time.Second, func() bool { return len(restored) > 0 })
	if len(restored) != 1 || str(restored[0], "id") != "manually-paired" {
		t.Fatal("offline startup exposed an account-only device after sign-out")
	}

}

func TestAccountProfileLayout(t *testing.T) {
	var scope *core.Scope
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		scope = cx
		s = newState(cx, newDemoAPI())
		s.applyColors()
		cx.SetAppearance(core.AppearanceLight)
		s.accountStatus = Object{"linked": true, "user": Object{"name": "Alex", "email": "alex@example.com"}, "plan": "Free"}
		s.dialog.Set("account")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(520, 590), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.Find("id:account-refresh")
	app.Find("id:account-logout")
	app.Find("text:alex@example.com")
	app.Screenshot("step-linked")
	app.Post(func() { scope.SetAppearance(core.AppearanceDark) })
	app.WaitUntil(time.Second, scope.Dark)
	app.Screenshot("step-linked-dark")
	app.Post(func() {
		s.accountStatus = Object{"linked": true, "user": Object{"email": "alex@example.com"}}
		s.changed()
	})
	app.WaitForGone("text:Free", time.Second)
	app.Find("text:alex@example.com")
}
