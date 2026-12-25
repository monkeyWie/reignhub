package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const visualFixture = `<button style="position:fixed;inset:0;width:100%;height:100%" onclick="window.openai.setWidgetState({n:(window.openai.widgetState?.n || 0)+1,w:innerWidth,h:innerHeight})">采一株薄荷</button>`

func TestMessageVisualizationInNativeWebView(t *testing.T) {
	f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte(visualFixture)}
	a := f.attachment()
	a["source"], a["kind"], a["inline"] = "/fixture/prototype.html", "visualization", true
	msg := Message{ID: "prototype", Role: "assistant", Text: "设计稿\n\nvisualize{\"path\":\"/fixture/prototype.html\"}", Attachments: []Object{a}}
	var s *State
	var mobile bool
	opts := []nsgotest.Option{nsgotest.Size(820, 850)}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	}
	view := func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target = "fixture"
		s.selected = Object{"id": "thread", "providerId": "codex-app"}
		mobile = isMobile(cx)
		workspace := core.View{Style: fill.Merge(core.Style{Padding: core.Edges{Top: 54}}), Children: []core.Node{s.restorePreviewButton(cx), s.message(cx, func() Message { return msg })}}
		return core.View{Style: fill, Children: []core.Node{s.withMobilePreview(cx, workspace), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}
	var app *nsgotest.App
	if nsgotest.Target() == "ios_simulator" || nsgotest.Target() == "android" {
		app = startRenderedView(t, view, opts...)
	} else {
		app = startRenderedApp(t, func(app *core.Scope) { app.SetMainView(view) }, opts...)
	}
	app.WaitFor("id:visualization-webview", 4*time.Second)
	w := app.FindMounted("id:visualization-webview")
	if !strings.Contains(w.Web.Source.HTML, `sandbox="allow-scripts"`) || f.reads.Load() != 1 || app.Exists("id:attachment-apk") {
		t.Fatal("visual did not render from its scoped attachment")
	}
	phone := w.Bounds().Size
	if phone.Width > 361 || phone.Height < phone.Width*1.75 || phone.Height > phone.Width*1.81 {
		t.Fatalf("unexpected phone viewport %+v", phone)
	}
	if mobile {
		if app.Exists("id:switch-visualization-layout") {
			t.Fatal("phone offered desktop viewport")
		}

	} else {
		app.Focus("id:switch-visualization-layout")
		app.Key("space")
		app.WaitUntil(3*time.Second, func() bool { b := app.FindMounted("id:visualization-webview").Bounds().Size; return b.Width > b.Height })
		wide := app.FindMounted("id:visualization-webview")
		if wide.ID != w.ID || wide.Bounds().Size.Width < wide.Bounds().Size.Height*1.55 {
			t.Fatalf("desktop layout replaced the page or kept phone bounds: %+v", wide.Bounds())
		}
	}
	if mobile {
		app.Press("id:expand-visualization")
	} else {
		app.Focus("id:expand-visualization")
		app.Key("space")
	}
	if mobile {
		app.WaitFor("id:expanded-visualization-webview", 3*time.Second)
		if app.Exists("id:switch-expanded-visualization-layout") || previewValue(app, s.previewFraction.GetUntracked) != 1 {
			t.Fatal("fullscreen phone layout unavailable")
		}
		original := app.FindMounted("id:expanded-visualization-webview").ID
		v := previewValue(app, s.mobilePreview.GetUntracked).visual
		app.Press("id:web-preview-menu")
		app.Press("id:hide-web-preview")
		if nsgotest.Target() != "" {
			until := time.Now().Add(6 * time.Second)
			for time.Now().Before(until) && !strings.Contains(v.widgetState, `"n":1`) {
				app.PressAt("id:visualization-webview", core.Point{X: 45, Y: 60})
				app.Settle()
				time.Sleep(150 * time.Millisecond)
			}
			if !strings.Contains(v.widgetState, `"w":360,"h":640`) {
				t.Fatalf("expected phone viewport interaction, state %q", v.widgetState)
			}
		}
		app.Press("id:restore-web-preview")
		if app.FindMounted("id:expanded-visualization-webview").ID != original {
			t.Fatal("restoring fullscreen preview reloaded its document")
		}
		app.Press("id:close-web-preview")
	} else {
		win := app.Surface("index:1")
		win.WaitFor("id:expanded-visualization-webview", 3*time.Second)
		win.Focus("id:switch-expanded-visualization-layout")
		win.Key("space")
		if len(s.previewWindows) != 1 {
			t.Fatal("prototype has no independent window")
		}
		for _, p := range s.previewWindows {
			if p.visual.desktop.GetUntracked() {
				t.Fatal("expanded window kept desktop layout")
			}
		}
		win.Close()
	}
	if app.FindMounted("id:visualization-webview").ID != w.ID || f.reads.Load() != 1 {
		t.Fatal("closing the viewer replaced the inline visual")
	}
}

func TestDesktopVisualizationClick(t *testing.T) {
	if nsgotest.Target() != "macos" && nsgotest.Target() != "linux" {
		t.Skip("desktop WebKit native input")
	}
	var ref core.Ref
	var state string
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		return core.WebView{Ref: &ref, TestID: "native-visual", Source: core.WebHTML(visualizationPage(visualFixture, false), ""), Style: fill, OnMessage: func(v string) { state = v }}
	}, nsgotest.Size(650, 640))
	for _, mode := range []struct{ command, width string }{{"viewport:phone", "360"}, {"viewport:desktop", "1024"}} {
		app.Post(func() { ref.PostMessage(mode.command) })
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) && !strings.Contains(state, `"w":`+mode.width) {
			app.Post(func() { ref.PostMessage(mode.command); ref.SendInput(core.WebClick(325, 140)) })
			app.Settle()
			time.Sleep(45 * time.Millisecond)
		}
		if !strings.Contains(state, `"w":`+mode.width+`,"h":640`) {
			t.Fatalf("authored viewport %s did not receive the native click, state %q", mode.command, state)
		}
	}
}
