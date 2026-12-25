//go:build !js

package hubui

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMobilePreviewPage(t *testing.T) {
	target := nsgotest.Target()
	if target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("phone preview")
	}
	var requests atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/project?tab=1" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"><title>Untrusted title</title></head><body>Project</body></html>`)
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()
	u, _ := url.Parse(srv.URL + "/project?tab=1")
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.applyColors()
		cx.SetAppearance(core.AppearanceLight)
		s.displayPreview(servicePreview{source: u})
		m := Message{Role: "assistant", ID: "message", Text: "[查看项目](" + u.String() + ")"}
		return s.withMobilePreview(cx, core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.message(cx, func() Message { return m }), s.restorePreviewButton(cx)}})
	}, nsgotest.Size(320, 680), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.WaitFor("id:web-preview-loading", 3*time.Second)
	if target != "" {
		app.WaitUntil(6*time.Second, func() bool { return requests.Load() > 0 })
	}
	view := app.FindMounted("id:service-webview").ID
	viewport := globalBounds(app.Find("id:web-preview-viewport"))
	bar := globalBounds(app.Find("id:web-preview-toolbar"))
	ring := globalBounds(app.Find("id:web-preview-loading"))
	if math.Abs(float64(ring.Origin.Y+ring.Size.Height/2-viewport.Origin.Y-viewport.Size.Height/2)) > 1 || math.Abs(float64(bar.Origin.Y-viewport.Origin.Y-viewport.Size.Height)) > 1 || !app.Exists("id:web-preview-progress") {
		t.Fatal("loading state or bottom bar misplaced", viewport, bar, ring)
	}
	app.Screenshot("mobile-preview-light")
	app.Post(func() { s.cx.SetAppearance(core.AppearanceDark) })
	app.Settle()
	app.Screenshot("mobile-preview-dark")
	close(release)
	if target == "" {
		app.Navigate("id:service-webview", core.WebNavigation{URL: u.String(), Title: "Untrusted title"})
	}
	app.WaitUntil(6*time.Second, func() bool { return !app.Exists("id:web-preview-loading") })
	app.WaitFor("text:"+u.Host, time.Second)
	if app.Exists("text:Untrusted title") || app.Exists("id:web-preview-progress") {
		t.Fatal("title replaced host or stale progress")
	}
	app.Press("id:web-preview-menu")
	app.WaitFor("id:web-preview-snapshot", time.Second)
	app.Screenshot("mobile-preview-actions")
	app.Press("id:hide-web-preview")
	app.Press("id:restore-web-preview")
	app.Press("id:reload-web-preview")
	if target == "" {
		app.WaitFor("id:web-preview-loading", time.Second)
		app.Navigate("id:service-webview", core.WebNavigation{URL: "https://a-very-long-hostname-for-mobile-previews.example.org/path", Title: "Untrusted title"})
	} else {
		app.WaitUntil(6*time.Second, func() bool { return requests.Load() == 2 && !app.Exists("id:web-preview-loading") })
	}
	if app.FindMounted("id:service-webview").ID != view {
		t.Fatal("reload lost webview")
	}
	left := globalBounds(app.Find("id:close-web-preview"))
	menu := globalBounds(app.Find("id:web-preview-menu"))
	right := globalBounds(app.Find("id:reload-web-preview"))
	if left.Size.Width < 44 || right.Size.Width < 44 || menu.Size.Height < 44 || left.Origin.X+left.Size.Width >= menu.Origin.X || menu.Origin.X+menu.Size.Width >= right.Origin.X || math.Abs(float64(menu.Origin.X+menu.Size.Width/2-bar.Origin.X-bar.Size.Width/2)) > 1 {
		t.Fatal("toolbar placement", left, menu, right)
	}
	app.Press("id:close-web-preview")
}

func TestMobilePreviewConnecting(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("controlled connection timing")
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	u, _ := url.Parse(srv.URL + "/first")
	api := &pendingPreviewAPI{&previewAPI{newDemoAPI(), webpreview.NewHost(t.Context())}, make(chan struct{})}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		s.target = "preview-device"
		s.devices = []Object{{"id": s.target, "webPreview": true, "connected": true}}
		return s.withMobilePreview(cx, core.View{Style: fill, Children: []core.Node{s.restorePreviewButton(cx)}})
	}, nsgotest.Size(320, 680), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	open := func() {
		app.Post(func() { s.openService(s.target, u, "", "fixture") })
		app.WaitFor("id:web-preview-loading", time.Second)
		if app.Exists("id:service-webview") || !app.Find("id:reload-web-preview").Props.Disabled || !app.Exists("text:"+u.Host) {
			t.Fatal("waiting for mapping should not start a page")
		}
	}
	open()
	app.Press("id:close-web-preview")
	app.WaitUntil(time.Second, func() bool { return len(s.pendingPorts) == 0 })
	open()
	next, _ := url.Parse("https://preview.example.org")
	app.Post(func() { s.displayPreview(servicePreview{source: next}) })
	app.WaitUntil(time.Second, func() bool { return len(s.pendingPorts) == 0 })
	if !app.Exists("text:"+next.Host) || len(s.portMappings) != 0 {
		t.Fatal("canceled request replaced the new preview")
	}
	open()
	app.Press("id:web-preview-menu")
	app.Press("id:hide-web-preview")
	close(api.release)
	app.WaitUntil(3*time.Second, func() bool { return len(s.portMappings) == 1 })
	if app.Exists("id:web-preview") {
		t.Fatal("finishing setup revealed a hidden page")
	}
	app.Press("id:restore-web-preview")
	app.WaitFor("id:service-webview", 3*time.Second)
	if app.FindMounted("id:service-webview").Web.Source.Src != s.portMappings[0].mapping.Origin+"/first" {
		t.Fatal("restored the wrong route")
	}
}
