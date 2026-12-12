package hubui

import (
	"bytes"
	"context"
	"errors"
	"github.com/liyue201/goqr"
	"image/png"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type homeDashboardAPI struct {
	*localDemo
	enable      chan error
	enabled     atomic.Bool
	calls       atomic.Int32
	authorized  atomic.Bool
	authorizing atomic.Bool
}

func (a *homeDashboardAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "host.info":
		v, err := a.localDemo.Call(ctx, method, p, target, r)
		host := object(v)
		host["grants"] = []Object{{"client": "fixture-phone", "name": "Authorized phone", "platform": "android"}}
		return host, err
	case "providers":
		return []any{
			Object{"id": "codex-app", "name": "Codex", "state": "connected", "installed": true, "detail": "已通过本地 IPC 接入"},
			Object{"id": "fixture-acp", "name": "Fixture Agent", "state": choose(a.enabled.Load(), "ready", "disabled"), "enabled": a.enabled.Load(), "installed": true, "detail": "隔离测试 Agent"},
			Object{"id": "zcode", "name": "ZCode", "installed": true, "state": "ready", "enabled": true, "needsAuthorization": !a.authorized.Load(), "authorizationState": choose(a.authorizing.Load() && !a.authorized.Load(), "waiting", "")},
			Object{"id": "fixture-missing", "name": "Optional Agent", "state": "unavailable", "installed": false},
		}, nil
	case "host.agent.authorize":
		if str(p, "provider") != "zcode" {
			return nil, errors.New("unexpected provider")
		}
		a.authorizing.Store(true)
		return "https://example.invalid/login", nil
	case "host.agent.enabled":
		a.calls.Add(1)
		select {
		case err := <-a.enable:
			if err == nil {
				a.enabled.Store(flag(p, "enabled"))
			}
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return a.localDemo.Call(ctx, method, p, target, r)
}

func TestHomeOverviewKeepsSidebarAndAgentFeedback(t *testing.T) {
	api := &homeDashboardAPI{localDemo: &localDemo{newDemoAPI()}, enable: make(chan error, 1)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		// This fixture tests controls, independently of native window focus.
		// Background suspension has separate lifecycle regressions.
		s.keepAlive = true
		s.applyColors()
		s.installWorkspaceNavigation()
		s.initialize()
		return s.workspaceView(cx)
	}, nsgotest.Size(1180, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.WaitFor("id:home-input", 3*time.Second)
	app.WaitFor("id:session-list", 3*time.Second)
	sidebar := app.Find("id:session-list").ID
	home := app.Find("id:workspace-home").ID
	app.Screenshot("workspace-home-light")
	sidebarMenuAction(app, "theme-toggle")
	app.Screenshot("workspace-home-dark")
	openLocal := func() {
		app.Press("id:remote-devices")
		app.Press("id:device-local")
	}
	openLocal()
	app.WaitFor("id:agent-switch-fixture-acp", 3*time.Second)
	app.Find("text:266 556")
	app.Find("text:去安装")
	if !app.Find("id:agent-switch-codex-app").Props.Checked || !app.Find("id:agent-switch-fixture-missing").Props.Disabled {
		t.Fatal("default on / unavailable switch state")
	}
	if app.Exists("text:已通过本地 IPC 接入") || app.Exists("id:revoke-fixture-phone") {
		t.Fatal("device overview exposed implementation or controller details")
	}
	app.Find("role:link 授权")
	app.Press("id:authorize-agent-zcode")
	app.WaitFor("text:打开登录页", 3*time.Second)
	api.authorized.Store(true)
	s.cx.Post(s.pollLocal)
	app.WaitForGone("id:authorize-agent-zcode", 3*time.Second)
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != "https://example.invalid/login" {
		t.Fatal("authorization link did not open the provider's login")
	}
	app.Press("id:copy-device-id")
	if app.Clipboard != "266556" {
		t.Fatal("home did not copy connection ID")
	}
	app.Press("id:show-qr")
	app.Find("id:dialog-qr")
	app.Press("id:dialog-done")
	app.WaitFor("id:dialog-devices", time.Second)
	app.Press("id:sidebar-show-qr")
	app.Find("id:dialog-qr")
	app.Press("id:dialog-done")
	app.Press("id:device-local")
	app.Press("id:manage-access")
	app.Find("id:revoke-fixture-phone")
	app.Press("id:dialog-local-access-close")
	openLocal()
	app.Press("id:agent-switch-fixture-acp")
	app.WaitFor("id:agent-switch-fixture-acp-loading", time.Second)
	app.PressAt("id:agent-switch-fixture-acp", core.Point{X: 8, Y: 8})
	app.WaitUntil(time.Second, func() bool { return api.calls.Load() == 1 })
	api.enable <- errors.New("Fixture activation unavailable")
	app.WaitUntil(time.Second, func() bool { return s.error == "Fixture activation unavailable" })
	if app.Find("id:agent-switch-fixture-acp").Props.Checked {
		t.Fatal("failed preference stayed enabled")
	}
	app.Press("id:agent-switch-fixture-acp")
	app.WaitFor("id:agent-switch-fixture-acp-loading", time.Second)
	api.enable <- nil
	app.WaitUntil(3*time.Second, func() bool {
		return !app.Exists("id:agent-switch-fixture-acp-loading") && app.Find("id:agent-switch-fixture-acp").Props.Checked && !app.Find("id:agent-switch-fixture-acp").Props.Disabled
	})
	app.Press("id:dialog-local-close")
	app.Press("id:dialog-devices-close")
	if app.Find("id:session-list").ID != sidebar || app.Find("id:workspace-home").ID != home {
		t.Fatal("home update remounted the workspace")
	}
	openDemoChat(t, app)
	app.Type("id:chat-input", "Home keeps this draft")
	app.Press("id:brand-home")
	app.Find("id:workspace-home")
	if app.Find("id:session-list").ID != sidebar {
		t.Fatal("returning home remounted the sidebar")
	}
	openDemoChat(t, app)
	if app.Find("id:chat-input").Text != "Home keeps this draft" {
		t.Fatal("returning home lost the draft")
	}
}

func TestHomeOverviewAtNarrowDesktopWidth(t *testing.T) {
	app := startDemo(t, 650, 844)
	app.WaitFor("id:home-input", 3*time.Second)
	for _, id := range []string{"home-composer", "home-input", "home-send"} {
		b := globalBounds(app.Find("id:" + id))
		if b.Origin.X < 300 || b.Origin.X+b.Size.Width > 650 {
			t.Fatalf("%s overflows its content pane: %v", id, b)
		}
	}
	app.Screenshot("workspace-home-narrow")
}

func TestControllerHomeOffersRemoteConnection(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		return RootWithAPI(cx, &mobileDemo{newDemoAPI()}, false)
	}, nsgotest.Size(1000, 800))
	app.Find("id:session-sidebar")
	if app.Exists("id:home-device-code") {
		t.Fatal("controller-only app presented a local host")
	}
	app.Type("id:home-input", "草稿")
	app.Press("id:home-add-device")
	app.Press("id:devices-login")
	app.Find("id:dialog-account")
	pressWorkspaceBack(t, app)
	app.Press("id:connect-device")
	app.Find("id:dialog-connect")
}

func TestDevicePanelTracksLocalPairing(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		return s.workspaceView(cx)
	}, nsgotest.Size(980, 740), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Press("id:remote-devices")
	app.Find("id:device-control-list >> id:device-remote")
	if app.Exists("id:pairing-qr") || app.Exists("id:device-control-list >> id:device-local") {
		t.Fatal("invalid local pairing or duplicate device row")
	}
	remote := app.Find("id:device-remote").ID
	for _, code := range []string{"123456", "987654"} {
		payload := Object{"connectionId": code, "service": "https://fixture.invalid", "public": "fixture-public", "version": 2}
		app.Post(func() { s.host["connectionId"] = code; s.host["qr"] = payload; s.changed() })
		app.WaitFor("id:device-pairing-section >> id:pairing-qr", time.Second)
		img, err := png.Decode(bytes.NewReader(app.Find("id:pairing-qr").Image.Source.Data))
		if err != nil {
			t.Fatal(err)
		}
		codes, err := goqr.Recognize(img)
		if err != nil || len(codes) != 1 || string(codes[0].Payload) != pairingCode(payload) {
			t.Fatal("inline QR did not encode the current pairing")
		}
		app.Press("id:panel-copy-device-code")
		if app.Clipboard != code || app.Find("id:panel-device-code").Text != code[:3]+" "+code[3:] {
			t.Fatal("copied or displayed code differs from current pairing")
		}
		if code == "123456" {
			app.Screenshot("remote-devices-pairing-panel")
		}
	}
	if app.Find("id:device-remote").ID != remote {
		t.Fatal("registration refresh remounted the paired device")
	}
	app.Post(func() { s.host["connectionId"] = ""; s.changed() })
	app.WaitUntil(time.Second, func() bool {
		return !app.Exists("id:pairing-qr") && app.Find("id:panel-copy-device-code").Props.Disabled
	})
}

type homeWorkspaceFixture struct {
	*firstMessageFixture
	directory chan questionSubmission
}

func (f *homeWorkspaceFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "models" && str(r, "session") == "" {
		name := target + " " + str(r, "provider")
		return []Object{
			{"id": "alternative", "name": "Other model", "effort": Object{"id": "effort", "selected": "low", "choices": []Object{{"id": "low"}, {"id": "high"}}}},
			{"id": "default-model", "name": name, "default": true, "effort": Object{"id": "effort", "selected": "high", "choices": []Object{{"id": "low"}, {"id": "high"}}}},
		}, nil
	}
	if method == "client.call" && str(r, "method") == "directory.workspace" {
		request := questionSubmission{target: target, request: r, result: make(chan error, 1)}
		f.directory <- request
		select {
		case err := <-request.result:
			return Object{"path": "/host/home/.reignhub/workspace"}, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.firstMessageFixture.Call(ctx, method, p, target, r)
}

func TestHomePromptUsesHostWorkspace(t *testing.T) {
	f := &homeWorkspaceFixture{&firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 8)}, make(chan questionSubmission, 4)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		s.showHome()
		s.target = "remote"
		s.width.Set(390)
		s.devices[0], s.devices[1] = s.devices[1], s.devices[0]
		return s.workspaceView(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	workspace := func(target string) questionSubmission {
		t.Helper()
		app.WaitUntil(time.Second, func() bool { return len(f.directory) > 0 })
		req := <-f.directory
		if req.target != target || str(req.request, "session") != "" {
			t.Fatal("wrong workspace target", req)
		}
		return req
	}
	// The last conversation was remote. A ready local Agent wins even if the
	// remote is listed first, and catalogue order does not imply model default.
	workspace("local").result <- nil
	app.WaitUntil(time.Second, func() bool { return app.Find("id:model-selector").Props.Label == "local codex-app 高" })
	app.Type("id:home-input", "从手机发送")
	input := app.Find("id:home-input")
	frame := globalBounds(input)
	app.Press("id:home-project")
	app.Find("id:project-search")
	app.Back()
	app.Press("id:model-selector")
	app.Find("id:model-sheet")
	app.Find("id:effort-stop-high")
	app.Press("id:project-agent-pi")
	app.WaitFor("role:button local pi", time.Second)
	app.Press("role:button Other model")
	if app.Find("id:composer-setting-effort").Props.Disabled {
		t.Fatal("home effort slider is disabled")
	}
	app.Drag("id:effort-thumb", core.Point{X: app.Find("id:composer-setting-effort").Bounds().Size.Width})
	app.WaitUntil(time.Second, func() bool { return s.homeModels.GetUntracked().effort == "high" })
	app.Key("Escape")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:model-sheet") })
	if app.Find("id:model-selector").Props.Label != "Other model 高" || app.Find("id:home-input").ID != input.ID || globalBounds(app.Find("id:home-input")) != frame || app.Find("id:home-input").Text != "从手机发送" || s.selected != nil || len(s.projectDrafts) != 0 || len(f.writes) != 0 {
		t.Fatal("editing the home picker moved the composer, lost its selection or created a session")
	}
	app.Press("id:home-send")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
	creation := <-f.writes
	if creation.target != "local" || str(creation.request, "provider") != "pi" || str(object(creation.request["options"]), "cwd") != "/host/home/.reignhub/workspace" || str(object(creation.request["options"]), "model") != "alternative" {
		t.Fatal("wrong destination or selected model", creation)
	}
	creation.result <- nil
	app.WaitUntil(time.Second, func() bool { return len(f.requests) == 2 })
	configure, send := <-f.requests, <-f.requests
	if str(configure, "method") != "composer.configure" || str(object(configure["params"]), "value") != "high" || str(send, "method") != "send" || str(send, "text") != "从手机发送" {
		t.Fatal("first message lost the effort or draft", configure, send)
	}
	app.WaitFor("id:chat-message-list", time.Second)
	if app.Exists("id:start-composer") {
		t.Fatal("first message did not switch to the transcript")
	}
}

func TestHomeSelectsFirstAvailableRemote(t *testing.T) {
	f := &homeWorkspaceFixture{&firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 8)}, make(chan questionSubmission, 4)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		s.showHome()
		s.devices = []Object{{"id": "local", "connected": true}, {"id": "offline"}, {"id": "first", "connected": true}, {"id": "remote", "connected": true}}
		delete(s.workspaces, "local")
		s.providers = nil
		s.workspaces["first"] = workspaceCache{providers: []Object{{"id": "unavailable"}, demoProviders()[1], demoProviders()[0]}}
		s.target = "remote"
		return s.workspaceView(cx)
	}, nsgotest.Size(1000, 800))
	app.WaitUntil(time.Second, func() bool { return len(f.directory) == 1 })
	request := <-f.directory
	if request.target != "first" || str(request.request, "provider") != "pi" {
		t.Fatal("did not follow ready device and Agent order", request)
	}
	request.result <- errors.New("fixture workspace unavailable")
	app.WaitUntil(time.Second, func() bool { return !s.homeModels.GetUntracked().loading })
	app.Type("id:home-input", "retry after lookup")
	app.Press("id:home-send")
	app.WaitUntil(time.Second, func() bool { return len(f.directory) == 1 })
	(<-f.directory).result <- errors.New("fixture workspace unavailable")
	app.WaitUntil(time.Second, func() bool { return s.error == "fixture workspace unavailable" })
	if s.selected != nil || app.Find("id:home-input").Text != "retry after lookup" || len(f.writes) != 0 {
		t.Fatal("failed lookup lost the draft or created a session")
	}
}

func TestHomeSetupPreservesPrompt(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, &localDemo{newDemoAPI()})
		return s.workspaceView(cx)
	}, nsgotest.Size(960, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Type("id:home-input", "配置后继续")
	if !app.Find("id:home-send").Props.Disabled || app.Exists("id:model-selector") || app.Exists("id:composer-setting-permission") {
		t.Fatal("unavailable Agent exposed message actions")
	}
	app.Press("id:home-configure-agents")
	app.Find("id:dialog-settings")
	app.Key("escape")
	app.WaitForGone("id:dialog-settings", time.Second)
	if app.Find("id:home-input").Text != "配置后继续" {
		t.Fatal("Agent settings lost the home draft")
	}
}
