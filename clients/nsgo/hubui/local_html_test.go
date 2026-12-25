//go:build !js

package hubui

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestLocalHTMLPreviewWindow(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "macos" && target != "linux" && target != "windows" {
		t.Skip("desktop window")
	}
	dir := t.TempDir()
	name := "预览 #50%.html"
	for file, content := range map[string]string{
		name: `<!doctype html><meta charset=utf-8><link rel="stylesheet" href="./demo.css">
			<img src="mark.svg"><h1>Local preview</h1>
			<script>onload=()=>{document.title=(document.images[0].naturalWidth===64 &&
			getComputedStyle(document.body).paddingTop==='44px' && location.search==='?view=2' &&
			location.hash==='#demo')?'Assets ready':'Missing assets'}</script>`,
		"demo.css": "body {padding:44px; background:#f4f6fa; color:#222; font:16px system-ui}",
		"mark.svg": `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><circle cx="32" cy="32" r="28" fill="#0e936b"/></svg>`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := []nsgotest.Option{nsgotest.Size(820, 640)}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	}
	var s *State
	href := "./" + url.PathEscape(name) + "?view=2#demo"
	app := startRenderedApp(t, func(app *core.Scope) {
		app.SetMainView(func(cx *core.Scope) core.Node {
			s = newState(cx, newDemoAPI())
			s.target, s.selected = control.LocalTarget, Object{"id": "fixture", "providerId": "codex", "cwd": dir}
			m := Message{ID: "fixture", Role: "assistant", Text: "[Preview](" + href + ")"}
			return core.View{Style: fill.Merge(core.Style{Padding: core.Edges{Top: 70}}), Children: []core.Node{s.message(cx, func() Message { return m })}}
		})
	}, opts...)
	app.PressAt("text:Preview", core.Point{X: 12, Y: 10})
	app.WaitUntil(4*time.Second, func() bool { return len(s.previewWindows) == 1 })
	win := app.Surface("index:1")
	v := win.WaitFor("id:service-webview", 2*time.Second)
	file := filepath.Join(dir, name)
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(file), "/"), RawQuery: "view=2", Fragment: "demo"}
	if v.Web.Source.Src != u.String() || !v.Web.Incognito || v.Web.DataStore != "" || len(s.portMappings) != 0 {
		t.Fatalf("expected an isolated file URL, got %+v", v.Web)
	}
	if nsgotest.Target() != "" {
		win.WaitFor("text:Assets ready", 6*time.Second)
		win.Screenshot("local-html-preview")
	} else {
		win.WaitFor("text:"+name, time.Second)
		win.Press("id:web-preview-browser")
		if len(app.OpenedFiles) != 1 || app.OpenedFiles[0].Path != file {
			t.Fatal("wrong external file", app.OpenedFiles)
		}
	}
	if !win.Close() {
		t.Fatal("preview did not close")
	}
	app.WaitUntil(3*time.Second, func() bool { return len(s.previewWindows) == 0 })
}

func TestLocalHTMLAttachmentAndRemoteBoundary(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("file routing fixture")
	}
	name := "report #20%.HTM"
	source, saved := filepath.Join(t.TempDir(), name), filepath.Join(t.TempDir(), name)
	for _, p := range []string{source, saved} {
		if err := os.WriteFile(p, []byte("<h1>file</h1>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := &archivePathFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI()}, path: saved}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = control.LocalTarget, Object{"providerId": "codex", "id": "fixture", "cwd": filepath.Dir(source)}
		a := Object{"id": "report", "name": name, "kind": "file", "state": "ready", "source": source}
		return s.message(cx, func() Message { return Message{ID: "fixture", Role: "assistant", Attachments: []Object{a}} })
	}, nsgotest.Size(550, 400), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	check := func(file string) {
		t.Helper()
		app.WaitUntil(2*time.Second, func() bool { return len(s.previewWindows) > 0 || s.error != "" })
		want := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(file), "/")}
		if s.error != "" {
			t.Fatal(s.error)
		}
		win := app.Surface("index:1")
		src := win.WaitFor("id:service-webview", time.Second).Web.Source.Src
		if src != want.String() || len(app.RevealedFiles) > 0 || len(s.downloads.tasks.GetUntracked()) != 0 {
			t.Fatal(src, want.String())
		}
		win.Close()
		app.WaitUntil(time.Second, func() bool { return len(s.previewWindows) == 0 })
	}
	app.PressAt("id:text-report", core.Point{X: 20, Y: 20})
	check(source)
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	app.PressAt("id:text-report", core.Point{X: 20, Y: 20})
	check(saved)
	fileURL := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(saved), "/")}
	app.Post(func() { s.openLink(s.cx, Message{}, fileURL.String()) })
	check(saved)
	app.Post(func() { s.openLink(s.cx, Message{}, "missing.html") })
	app.WaitUntil(time.Second, func() bool { return s.error != "" })
	if len(s.previewWindows) > 0 {
		t.Fatal("missing page opened")
	}
	app.Post(func() {
		s.target = "remote"
		s.openLink(s.cx, Message{}, fileURL.String())
	})
	app.WaitUntil(time.Second, func() bool { return s.notice != "" })
	if len(s.previewWindows) > 0 || len(s.actions) != 0 {
		t.Fatal("remote reference reached the controller filesystem")
	}
}
