//go:build !js

package hubui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestNativePreviewSnapshotPixels(t *testing.T) {
	if nsgotest.Target() == "" {
		t.Skip("needs native WebView")
	}
	var scope *core.Scope
	var service, prototype core.Ref
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		scope = cx
		page := "<body style='background:#169258'></body>"
		visual := &visualizationPreview{page: visualizationPage(page, false), desktop: core.NewSignal(cx, false), views: make(map[*core.Ref]bool)}
		return core.View{Style: fill, Children: []core.Node{
			core.WebView{TestID: "service", Ref: &service, Style: fill, Source: core.WebHTML(page, ""), DataStore: previewProfile("fixture")},
			visual.webView(cx, &prototype, true, func(err error) { t.Error(err) }),
		}}
	}, nsgotest.Size(390, 720))
	for _, isVisual := range []bool{false, true} {
		ref := choose(isVisual, &prototype, &service)
		deadline := time.Now().Add(6 * time.Second)
		for {
			var data []byte
			var err error
			ready := false
			app.Post(func() {
				capturePreview(scope, ref, isVisual, func(b []byte, e error) { data, err, ready = b, e, true })
			})
			app.WaitUntil(3*time.Second, func() bool { return ready })
			if err != nil {
				t.Fatalf("prototype=%t: %v", isVisual, err)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
			if g > r*2 && g > b {
				break
			}
			if time.Now().After(deadline) {
				app.Screenshot("preview-pixels")
				t.Fatalf("prototype=%t got %x %x %x", isVisual, r, g, b)
			}
			app.Advance(150 * time.Millisecond)
		}
	}
}

func TestPreviewDeviceProfileAndSnapshot(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless web host callbacks")
	}
	url, err := webpreview.Parse("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	first := servicePreview{source: url, device: "first"}
	other := servicePreview{source: url, device: "second"}
	if first.samePage(other) || !first.samePage(first) {
		t.Fatal("window identity lost device ownership")
	}
	var ref core.Ref
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		return core.View{Style: fill, Children: []core.Node{
			s.previewContent(cx, first, func() {}, nil)[2],
			s.previewContent(cx, other, func() {}, nil)[2],
			core.WebView{Ref: &ref, TestID: "capture-test", Source: core.WebHTML("<p>fixture</p>", ""), Style: fill},
			s.previewSnapshotButton(cx, "take-snapshot", &ref, false, nil),
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop}))
	views := app.Query("id:service-webview")
	if len(views) != 2 || views[0].Web.Incognito || views[0].Web.DataStore == "" || views[0].Web.DataStore == views[1].Web.DataStore {
		t.Fatal("missing device-specific profiles")
	}
	calls := 0
	app.SnapshotWeb = func(_ *nsgotest.View, opts core.WebSnapshot) ([]byte, error) { return []byte("snapshot"), nil }
	app.SaveFile = func(f nsgotest.FileSave) string {
		if f.MIME != "image/png" || !strings.HasSuffix(f.Name, ".png") {
			t.Error("wrong image type")
		}
		calls++
		if calls == 1 {
			return ""
		}
		return "/fixture.png"
	}
	for i := 1; i <= 2; i++ {
		app.Press("id:take-snapshot")
		app.WaitUntil(time.Second, func() bool { return calls == i && !app.Find("id:take-snapshot").Props.Disabled })
	}
}

func TestServiceLinksAndLocalWebView(t *testing.T) {
	for _, s := range []string{"localhost:5174/app?a=1#top", "127.0.0.1:4173", "http://[::1]:8080/path"} {
		spans := serviceInlines("服务：" + s + "。")
		if len(spans) != 3 {
			t.Fatalf("failed to detect %q: %v", s, spans)
		}
		if _, ok := spans[1].(textview.Link); !ok {
			t.Fatal(spans)
		}
	}
	for _, s := range []string{"https://example.org/localhost:3333", "mylocalhost:4040", "example.localhost:4567", "localhost:123456"} {
		if spans := serviceInlines(s); len(spans) > 0 {
			t.Fatalf("unexpected service link %q", s)
		}
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "local page") }))
	defer service.Close()
	link := strings.TrimPrefix(service.URL, "http://") + "/app?q=1#here"
	var state *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		state = newState(cx, newDemoAPI())
		state.target = control.LocalTarget
		m := Message{ID: "preview", Role: "assistant", Text: "预览地址：" + link + " 。"}
		return core.View{Style: fill, Children: []core.Node{state.withMobilePreview(cx, state.message(cx, func() Message { return m })), core.Dynamic(func(cx *core.Scope) core.Node { return state.dialogView(cx, state.dialog.Get()) })}}
	})
	app.Press("text:" + link)
	app.WaitFor("id:service-webview", time.Second)
	p := state.webPreview
	if mobile := state.mobilePreview.GetUntracked(); mobile != nil {
		p = *mobile
	}
	if len(state.portMappings) != 0 || p.source.String() != "http://"+link {
		t.Fatal("local web preview wrongly forwarded")
	}
}

type previewAPI struct {
	API
	host *webpreview.Host
}

type pendingPreviewAPI struct {
	*previewAPI
	release chan struct{}
}

func (a *pendingPreviewAPI) Call(ctx context.Context, method string, p Object, target string, req Object) (any, error) {
	if str(req, "method") == "preview.check" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-a.release:
		}
	}
	return a.previewAPI.Call(ctx, method, p, target, req)
}

func TestPortMappingSurvivesChatSwitchAndStopsFromPanel(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("controller lifecycle fixture")
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "forwarded")
	}))
	defer service.Close()
	u, _ := webpreview.Parse(service.URL)
	api := &pendingPreviewAPI{&previewAPI{newDemoAPI(), webpreview.NewHost(t.Context())}, make(chan struct{})}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		s.target = "preview-device"
		s.devices = []Object{{"id": s.target, "connected": true, "webPreview": true}}
		return s.portsDialog(cx)
	})
	app.Post(func() {
		s.openService(s.target, u, "", "fixture")
		s.sessionGeneration++ // Leave the initiating chat before setup finishes.
		close(api.release)
	})
	app.WaitFor("id:copy-port", 3*time.Second)
	if len(s.portMappings) != 1 || s.mobilePreview.GetUntracked() != nil || len(s.previewWindows) != 0 {
		t.Fatal("background mapping lost or opened over the new chat")
	}
	app.Press("id:copy-port")
	address := app.Clipboard
	if address != s.portMappings[0].mapping.Origin {
		t.Fatal("panel did not copy the local address")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(data) != "forwarded" {
		t.Fatal("copied address did not reach the service")
	}
	app.Press("id:stop-port")
	if resp, err := client.Get(address); err == nil {
		resp.Body.Close()
		t.Fatal("stopped port is still listening")
	}
}

func (a *previewAPI) Call(ctx context.Context, method string, p Object, target string, req Object) (any, error) {
	name := str(req, "method")
	if !strings.HasPrefix(name, "preview.") {
		return a.API.Call(ctx, method, p, target, req)
	}
	if target != "preview-device" || str(req, "session") != "" || str(req, "provider") != "" {
		return nil, errors.New("unexpected preview route")
	}
	if name == "preview.check" {
		return true, nil
	}
	b, err := json.Marshal(req["params"])
	var params webpreview.Request
	if err == nil {
		err = json.Unmarshal(b, &params)
	}
	if err != nil {
		return nil, err
	}
	return a.host.Call(ctx, "test-controller", name, params, true)
}

func TestRemoteMessageOpensDevicePreview(t *testing.T) {
	target := nsgotest.Target()
	if target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("mobile WebView")
	}
	loaded := make(chan string, 1)
	var pageRequests atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ui":
			pageRequests.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body>Paired device<script>localStorage.setItem('route',location.pathname+location.search+location.hash);fetch('/loaded?route='+encodeURIComponent(localStorage.getItem('route')))</script></body></html>`)
		case "/loaded":
			select {
			case loaded <- r.URL.Query().Get("route"):
			default:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	api := &previewAPI{newDemoAPI(), webpreview.NewHost(t.Context())}
	const path = "/ui?tab=logs#details"
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		s.target = "preview-device"
		s.devices = []Object{{"id": s.target, "webPreview": true, "connected": true}}
		m := Message{ID: "service", Role: "assistant", Text: "[打开服务](" + fixture.URL + path + ")"}
		return core.View{Style: fill, Children: []core.Node{s.withMobilePreview(cx, core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), s.restorePreviewButton(cx)}}), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.PressAt("text:打开服务", core.Point{X: 10, Y: 12})
	app.WaitFor("id:service-webview", 3*time.Second)
	launch := app.FindMounted("id:service-webview").Web.Source.Src
	if len(s.portMappings) != 1 || launch != s.portMappings[0].mapping.Origin+path || strings.HasPrefix(launch, fixture.URL+"/") {
		t.Fatal("WebView did not receive the device mapping")
	}
	if target != "" {
		var route string
		until := time.Now().Add(8 * time.Second)
		for route == "" && time.Now().Before(until) {
			app.Settle()
			select {
			case route = <-loaded:
			case <-time.After(30 * time.Millisecond):
			}
		}
		if route != path {
			t.Fatalf("native WebView loaded route %q, document requests %d, UI notice %q", route, pageRequests.Load(), s.notice)
		}
	} else {
		// Chromium resolves *.localhost internally. Route the test browser's
		// requests to the same loopback listener without depending on host DNS.
		mapping := s.portMappings[0].mapping
		transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			var dial net.Dialer
			return dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", mapping.Port()))
		}}
		defer transport.CloseIdleConnections()
		newBrowser := func() *http.Client {
			return &http.Client{Transport: transport, Timeout: 4 * time.Second}
		}
		open := func(browser *http.Client, address string, status int) {
			t.Helper()
			resp, err := browser.Get(address)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status {
				t.Fatalf("preview returned HTTP %d, want %d, err %v", resp.StatusCode, status, err)
			}
			if status == http.StatusOK && (!strings.Contains(string(b), "Paired device") || resp.Request.URL.RequestURI()+"#"+resp.Request.URL.Fragment != path) {
				t.Fatal("browser lost the mapped document or deep link")
			}
		}
		open(newBrowser(), launch, http.StatusOK)
		browser := newBrowser()
		open(browser, mapping.Origin+path, http.StatusOK)
		var external string
		app.OpenURL = func(address string) bool { external = address; return true }
		app.Press("id:web-preview-browser")
		if external != launch {
			t.Fatal("external browser changed the mapped address")
		}
		open(browser, external, http.StatusOK)
		open(browser, mapping.Origin+path, http.StatusOK)
		open(newBrowser(), external, http.StatusOK)
	}
	original := app.FindMounted("id:service-webview")
	initial := original.Bounds().Size.Height
	if initial <= 0 || app.FindMounted("text:打开服务").Bounds().Origin.Y < initial {
		t.Fatal("message list did not move below preview", initial)
	}
	app.Pan("id:web-preview-divider", core.Point{Y: 1}, core.Point{Y: 800})
	if s.previewFraction.GetUntracked() != 1 {
		t.Fatal("drag did not expand preview", s.previewFraction.GetUntracked())
	}
	app.Press("id:hide-web-preview")
	app.Press("id:restore-web-preview")
	if app.FindMounted("id:service-webview").ID != original.ID || s.previewFraction.GetUntracked() != initialPreviewFraction || pageRequests.Load() != 1 && target != "" {
		t.Fatal("restoring reloaded the page")
	}
	app.Press("id:close-web-preview")
	app.PressAt("text:打开服务", core.Point{X: 10, Y: 12})
	app.WaitFor("id:service-webview", time.Second)
	if len(s.portMappings) != 1 || launch != app.FindMounted("id:service-webview").Web.Source.Src {
		t.Error("second visit must reuse the same mapped address")
	}
}

func TestDesktopServicePreviewWindow(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "macos" && target != "linux" && target != "windows" {
		t.Skip("desktop window")
	}
	served := make(chan string, 10)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loaded" {
			select {
			case served <- r.URL.Query().Get("route"):
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<body>Service<script>fetch('/loaded?route='+encodeURIComponent(location.pathname+location.search+location.hash))</script>`)
	}))
	defer fixture.Close()
	api := &previewAPI{newDemoAPI(), webpreview.NewHost(t.Context())}
	opts := []nsgotest.Option{nsgotest.Size(820, 640)}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	}
	var s *State
	app := startRenderedApp(t, func(app *core.Scope) {
		app.SetMainView(func(cx *core.Scope) core.Node {
			s = newState(cx, api)
			s.target = "preview-device"
			s.devices = []Object{{"id": s.target, "connected": true, "webPreview": true}}
			m := Message{ID: "remote", Role: "assistant", Text: "[Service](" + fixture.URL + "/game?level=2#mint)"}
			return core.View{Style: fill.Merge(core.Style{Padding: core.Edges{Top: 70}}), Children: []core.Node{s.message(cx, func() Message { return m })}}
		})
	}, opts...)
	open := func() {
		if nsgotest.Target() == "" {
			app.PressAt("text:Service", core.Point{X: 10, Y: 10})
			return
		}
		app.Post(func() { s.openLinkFrom(s.cx, Message{}, fixture.URL+"/game?level=2#mint", nil) })
	}
	open()
	app.WaitUntil(4*time.Second, func() bool { return len(s.previewWindows) == 1 })
	win := app.Surface("index:1")
	win.WaitFor("id:service-webview", 2*time.Second)
	if app.Exists("id:service-webview") || len(s.portMappings) != 1 {
		t.Fatal("service did not open in an independent mapped window")
	}
	if nsgotest.Target() != "" {
		app.WaitUntil(6*time.Second, func() bool {
			select {
			case path := <-served:
				return path == "/game?level=2#mint"
			default:
				return false
			}
		})
	}
	open()
	if len(s.previewWindows) != 1 || len(s.portMappings) != 1 {
		t.Fatal("duplicate preview window or mapping")
	}
	if nsgotest.Target() == "" {
		var external string
		app.OpenURL = func(url string) bool { external = url; return true }
		win.Press("id:web-preview-browser")
		if external != s.portMappings[0].mapping.Origin+"/game?level=2#mint" {
			t.Fatal("browser did not receive the current mapped route")
		}
	}
	frame := globalBounds(win.Find("id:web-preview-window"))
	bar := win.Find("id:web-preview-toolbar")
	toolbar := globalBounds(bar)
	page := globalBounds(win.Find("id:service-webview"))
	if bar.Props.WindowDrag != core.WindowDragOn || toolbar.Origin.Y != frame.Origin.Y ||
		page.Origin.Y != toolbar.Origin.Y+toolbar.Size.Height || page.Origin.X != frame.Origin.X ||
		page.Size.Width != frame.Size.Width || page.Origin.Y+page.Size.Height != frame.Origin.Y+frame.Size.Height {
		t.Fatalf("expected a single draggable toolbar above an edge-to-edge page: frame=%v toolbar=%v page=%v", frame, toolbar, page)
	}
	if win.Exists("id:close-web-preview") {
		t.Fatal("preview duplicated the platform close control")
	}
	if nsgotest.Target() == "macos" {
		win.Screenshot("borderless-service-preview")
	}
	if !win.Close() {
		t.Fatal("native window did not close")
	}
	app.WaitUntil(3*time.Second, func() bool { return len(s.previewWindows) == 0 })
}
