package hubui

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type portPanelAPI struct{ API }

func (a portPanelAPI) Call(ctx context.Context, method string, p Object, target string, req Object) (any, error) {
	if method == "client.call" && str(req, "method") == "preview.list" {
		return []any{"http://127.0.0.1:4321", "http://localhost:5173"}, nil
	}
	return a.API.Call(ctx, method, p, target, req)
}

func TestPortsPanelPhone(t *testing.T)   { testPortsPanel(t, true) }
func TestPortsPanelDesktop(t *testing.T) { testPortsPanel(t, false) }
func testPortsPanel(t *testing.T, phone bool) {
	if target := nsgotest.Target(); target != "" && (target == "web" || phone != (target == "android" || target == "ios_simulator")) {
		t.Skip("requires matching native platform")
	}
	var s *State
	const mapped = "http://9980f8c069c6c067f4361e44b4439f07.localhost:4321"
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, portPanelAPI{newDemoAPI()})
		s.applyColors()
		s.setAppearance("light")
		s.target = "fixture"
		s.devices = []Object{{"id": s.target, "name": "Studio MacBook Air.local", "platform": "darwin", "connected": true, "webPreview": true}}
		s.portMappings = []portMapping{{device: s.target, origin: "http://127.0.0.1:4321", source: portSourceMessage, mapping: &webpreview.Mapping{Origin: mapped}}}
		s.messageRows = []Message{{Text: "http://127.0.0.1:4321\nhttp://localhost:3000"}}
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.portsDialog(cx)}}
	}, nsgotest.Size(choose(phone, core.Points(320), 900), 710), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	app.WaitFor("id:open-shared-port", time.Second)
	app.Find("id:open-detected-port")
	openBtn := app.Find("id:open-port")
	if app.Exists("id:port-details") {
		t.Fatal("unexpected expandable port row")
	}
	name := choose(phone, "ports-phone", "ports-desktop")
	app.Advance(400 * time.Millisecond)
	app.Screenshot(name + "-light")
	if phone {
		for _, id := range []string{"service-port", "local-port", "add-port", "toggle-add-port", "copy-port", "stop-port"} {
			if app.Exists("id:" + id) {
				t.Fatalf("unexpected inline mobile control: %s", id)
			}
		}
		moreBtn := app.Find("id:port-more")
		if openBtn.Bounds().Size.Width < 44 || moreBtn.Bounds().Size.Width < 44 {
			t.Fatal("small phone action")
		}
		if openBtn.Bounds().Origin.X >= moreBtn.Bounds().Origin.X {
			t.Fatal("open action should precede overflow menu")
		}
		app.Press("id:port-more")
		app.WaitFor("id:copy-port", time.Second)
		app.Find("id:stop-port")
		app.Screenshot(name + "-menu")
		app.Press("id:copy-port")
		app.WaitFor("id:port-copied", time.Second)
		if app.Clipboard != mapped {
			t.Fatalf("copied %q, want %q", app.Clipboard, mapped)
		}
		app.FastForward(2*time.Second + 100*time.Millisecond)
		app.WaitForGone("id:port-copied", time.Second)
	} else {
		if app.Exists("id:port-more") {
			t.Fatal("desktop wide layout should inline port actions")
		}
		copyBtn := app.Find("id:copy-port")
		stopBtn := app.Find("id:stop-port")
		if !(openBtn.Bounds().Origin.X < copyBtn.Bounds().Origin.X && copyBtn.Bounds().Origin.X < stopBtn.Bounds().Origin.X) {
			t.Fatal("expected inline order: open, copy, stop")
		}
		app.Press("id:copy-port")
		if app.Clipboard != mapped {
			t.Fatalf("copied %q, want %q", app.Clipboard, mapped)
		}
		app.FastForward(2*time.Second + 100*time.Millisecond)
	}
	app.Post(func() { s.changed() })
	app.Settle()
	app.Post(func() { s.setAppearance("dark"); s.changed() })
	app.Settle()
	app.Screenshot(name + "-dark")
	if !phone {
		app.Press("id:toggle-add-port")
		app.Find("id:service-port")
		app.Find("id:local-port")
		app.Find("id:add-port")
		app.Screenshot(name + "-add")
		app.Press("id:dismiss-add-port")
		app.WaitForGone("id:service-port", time.Second)
	}
}

func TestPortsPanelNarrowDesktopOverflow(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "macos" {
		t.Skip("desktop layout test")
	}
	u, err := url.Parse("http://127.0.0.1:4321")
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := webpreview.Listen(t.Context(), u, "", "", func(context.Context, string, webpreview.Request) (webpreview.Response, error) {
		return webpreview.Response{Status: 200}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mapping.Close()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, portPanelAPI{newDemoAPI()})
		s.applyColors()
		s.setAppearance("dark")
		s.target = "fixture"
		s.devices = []Object{{"id": s.target, "name": "Studio MacBook Air.local", "platform": "darwin", "connected": true, "webPreview": true}}
		s.portMappings = []portMapping{{device: s.target, origin: "http://127.0.0.1:4321", source: portSourceMessage, mapping: mapping}}
		s.messageRows = []Message{{Text: "http://127.0.0.1:4321\nhttp://localhost:3000"}}
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.portsDialog(cx)}}
	}, nsgotest.Size(380, 640), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.WaitFor("id:port-more", time.Second)
	if app.Exists("id:copy-port") || app.Exists("id:stop-port") {
		t.Fatal("narrow desktop should collapse secondary actions into overflow menu")
	}
	app.Screenshot("ports-desktop-narrow-dark")
	app.Press("id:port-more")
	app.WaitFor("id:copy-port", time.Second)
	app.Find("id:stop-port")
	app.Screenshot("ports-desktop-narrow-menu")
	app.Press("id:copy-port")
	app.WaitFor("id:port-copied", time.Second)
	if app.Clipboard != mapping.Origin {
		t.Fatalf("copied %q, want %q", app.Clipboard, mapping.Origin)
	}
	app.Press("id:port-more")
	app.WaitFor("id:stop-port", time.Second)
	app.Press("id:stop-port")
	app.WaitForGone("id:open-port", time.Second)
	if len(s.portMappings) != 0 {
		t.Fatal("active port mapping was not stopped")
	}
}

func TestPortsPanelLocalUnshare(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless controller test")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, portPanelAPI{newDemoAPI()})
		s.applyColors()
		s.target = control.LocalTarget
		s.messageRows = []Message{{Text: "http://localhost:3000"}}
		return core.View{Style: fill, Children: []core.Node{s.portsDialog(cx)}}
	}, nsgotest.Size(900, 710), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}))
	app.WaitFor("id:unshare-port >> nth=0", time.Second)
	openBtn := app.Find("id:open-shared-port >> nth=0")
	unshareBtn := app.Find("id:unshare-port >> nth=0")
	if openBtn.Bounds().Origin.X >= unshareBtn.Bounds().Origin.X {
		t.Fatal("open action should precede unshare action")
	}
	app.Press("id:port-row-localhost:5173")
	opened := s.webPreview.source != nil && s.webPreview.source.String() == "http://localhost:5173"
	for _, p := range s.previewWindows {
		if p.source != nil && p.source.String() == "http://localhost:5173" {
			opened = true
		}
	}
	if !opened {
		t.Fatal("pressing port row did not open service")
	}
}

func TestPortsPanelManualForwardDoesNotOpenPreview(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless controller test")
	}
	api := &previewAPI{newDemoAPI(), webpreview.NewHost(t.Context())}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		s.applyColors()
		s.target = "preview-device"
		s.devices = []Object{{"id": s.target, "name": "Studio MacBook Air.local", "platform": "darwin", "connected": true, "webPreview": true}}
		return core.View{Style: fill, Children: []core.Node{s.portsDialog(cx)}}
	}, nsgotest.Size(900, 710), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Press("id:toggle-add-port")
	app.WaitFor("id:service-port", time.Second)
	app.Type("id:service-port", "4321")
	app.Type("id:local-port", "99999")
	app.Press("id:add-port")
	app.WaitFor("id:port-form-error", time.Second)
	if !app.Exists("id:service-port") || len(s.portMappings) != 0 {
		t.Fatal("invalid local port should keep form open without creating mapping")
	}
	app.Clear("id:local-port")
	app.Press("id:add-port")
	app.WaitFor("id:open-port", 3*time.Second)
	app.WaitForGone("id:service-port", time.Second)
	if len(s.portMappings) != 1 {
		t.Fatalf("expected 1 active port mapping, got %d", len(s.portMappings))
	}
	defer s.portMappings[0].mapping.Close()
	if len(s.previewWindows) != 0 || s.webPreview.source != nil || previewValue(app, s.mobilePreview.GetUntracked) != nil {
		t.Fatal("manual port forward should not open a preview window")
	}
}
