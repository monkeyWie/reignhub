package hubui

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMessageWebURL(t *testing.T) {
	for _, href := range []string{"http://docs.example.test", "https://example.test:444/path?x=1#title", "HTTPS://example.test", "http://localhost:9000", "https://127.0.0.1", "http://[::1]/doc"} {
		if !messageWebURL(href) {
			t.Errorf("missing menu for %q", href)
		}
	}
	for _, href := range []string{"file:///tmp/info.md", "mailto:me@example.test", "#heading", "javascript:alert(1)", "https:///doc", "https://user:pass@example.test"} {
		if messageWebURL(href) {
			t.Errorf("unexpected external menu for %q", href)
		}
	}
}

func TestExternalMessageLinkMenuDesktop(t *testing.T) {
	if target := nsgotest.Target(); target == "android" || target == "ios_simulator" {
		t.Skip("desktop secondary click")
	}
	testExternalMessageLinkMenu(t, false)
}

func TestExternalMessageLinkMenuPhone(t *testing.T) {
	testExternalMessageLinkMenu(t, true)
}

func testExternalMessageLinkMenu(t *testing.T, phone bool) {
	t.Helper()
	const href = "https://example.test/docs/a%2Fb?q=red%20blue&tab=api#options"
	const raw = "http://example.test/releases/2026/notes?platform=android&channel=preview#install"

	name := choose(phone, "phone", "desktop")

	var s *State
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
	width := core.Points(780)
	if phone {
		width = 320
		env = core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: true}
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.width.Set(width)
		s.setAppearance(choose(phone, "dark", "light"))
		s.setTranscript(outgoingTranscript(
			Object{"id": "request", "role": "user", "text": "看看这个版本 " + raw},
			Object{"id": "answer", "role": "assistant", "text": "可以参考 [**使用说明**](" + href + ") 和 [更新记录](https://example.test/changes)。\n\n下方有一些可选择的 Markdown 文字，右键菜单应覆盖这段文字。"},
		))
		return s.conversation(cx, phone)
	}, nsgotest.Size(width, 680), nsgotest.Environment(env))
	app.Settle()
	bubble := globalBounds(app.Find("id:message-body-turn|request"))
	link := globalBounds(app.Find("text:" + raw))
	if link.Origin.X < bubble.Origin.X || link.Origin.X+link.Size.Width > bubble.Origin.X+bubble.Size.Width+1 || phone && link.Size.Height < 35 {
		t.Errorf("raw URL outside bubble or not wrapped: link %+v, bubble %+v", link, bubble)
	}
	desktop := previewValue(app, func() bool { return s.cx.Env().Desktop() })
	menu := func(selector string) {
		t.Helper()
		if !desktop && nsgotest.Target() != "" {
			app.LongPressAt(selector, core.Point{X: 72, Y: 12})
		} else if !desktop {
			app.LongPress(selector)
		} else {
			app.RightClick(selector)
		}
		app.WaitFor("id:message-copy-link", time.Second)
		app.Settle()
	}
	menu("text:使用说明")
	rows := []string{"id:message-copy-link"}
	if isWeb() {
		if app.Exists("id:message-open-browser") {
			t.Fatal("Web should only offer Copy link")
		}
	} else {
		rows = append(rows, "id:message-open-browser")
	}
	for _, id := range rows {
		item := app.Find(id)
		if len(item.Children) != 2 || item.Children[1].Text == "" || item.Bounds().Size.Height != choose(desktop, core.Points(32), 44) {
			t.Fatalf("expected sidebar menu icon, text and hit area for %s, got %+v", id, item.Bounds())
		}
		if id == "id:message-open-browser" && nsgotest.Target() == "" && item.Children[1].Text != "在内置浏览器打开" {
			t.Errorf("unexpected browser action %q", item.Children[1].Text)
		}
	}
	app.Screenshot("message-link-" + name)
	opened := previewValue(app, func() bool { return len(s.previewWindows) != 0 || s.mobilePreview.GetUntracked() != nil })
	if len(app.OpenedURLs) != 0 || opened {
		t.Fatal("opening the menu also followed the link")
	}
	app.Post(func() { s.cx.Post(s.changed) })
	app.Settle()
	// Hit the label, which fills the rest of the row after the icon. On
	// macOS, selectable menu text can take a click before its parent does.
	app.PressAt("id:message-copy-link", core.Point{X: 102, Y: 16})
	app.WaitForGone("id:message-copy-link", time.Second)
	if s.copiedValue != href || s.noticeGeneration != 0 || len(app.OpenedURLs) != 0 || nsgotest.Target() == "" && app.Clipboard != href {
		t.Fatalf("copy returned %q, notice %q, opened %v", s.copiedValue, s.notice, app.OpenedURLs)
	}
	if isWeb() || nsgotest.Target() != "" && phone {
		return
	}
	menu("text:" + raw)
	app.Press("id:message-open-browser")
	app.Settle()
	if len(app.OpenedURLs) != 0 {
		t.Fatal("menu opened the system browser")
	}
	if phone {
		if p := s.mobilePreview.GetUntracked(); p == nil || p.source.String() != raw {
			t.Fatal("menu did not open the requested mobile WebView")
		}
		app.Press("text:更新记录")
		if p := s.mobilePreview.GetUntracked(); p == nil || p.source.String() != "https://example.test/changes" || len(app.OpenedURLs) != 0 {
			t.Fatal("tap did not use the same mobile WebView path")
		}
	} else {
		app.WaitUntil(3*time.Second, func() bool { return len(s.previewWindows) == 1 })
		win := app.Surface("index:1")
		// The reserved .test host can fail before a native screenshot. Verify
		// the window's route independently of DNS or page loading.
		win.WaitFor("id:web-preview-browser", 2*time.Second)
		for _, p := range s.previewWindows {
			if p.source == nil || p.source.String() != raw || p.mapping != nil {
				t.Fatalf("wrong preview destination: %v", p.source)
			}
		}
		if nsgotest.Target() == "" {
			if view := win.Find("id:service-webview"); view.Web.Source.Src != raw {
				t.Fatal("wrong WebView source")
			}
			win.Press("id:web-preview-browser")
			if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != raw {
				t.Fatal("preview toolbar did not open the system browser")
			}
		}
		if !win.Close() {
			t.Fatal("could not close the preview window")
		}
	}
}

func TestExternalMessageLinkSelection(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless selection across Markdown blocks")
	}
	app := startSelectionFixture(t, Object{"id": "sample", "role": "assistant", "text": "Before\n\nSee [docs](https://example.test/doc) here.\n\nAfter"})
	app.Focus("id:copy-message-turn|sample")
	app.SelectTextRange("id:message-body-turn|sample", "text:Before", 0, "text:After", 5)
	app.Key("mod+c")
	if app.Clipboard != "Before\nSee docs here.\nAfter" {
		t.Fatalf("copy across a link should include its visible label once, got %q", app.Clipboard)
	}
}

func TestLoopbackMessageMenu(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless desktop menu")
	}
	const href = "http://localhost:5173/test?mode=mock#file"
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setTranscript(outgoingTranscript(Object{"id": "answer", "role": "assistant", "text": "重新打开 [本地测试页面](" + href + ")。\n\n服务：127.0.0.1:9091\n\n`localhost:9092`"}))
		return s.conversation(cx, false)
	}, nsgotest.Size(780, 680), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	for _, tc := range []struct{ label, url string }{{"本地测试页面", href}, {"127.0.0.1:9091", "http://127.0.0.1:9091"}, {"localhost:9092", "http://localhost:9092"}} {
		app.Settle()
		app.RightClick("text:" + tc.label)
		app.WaitFor("id:message-copy-link", time.Second)
		if app.Exists("id:message-open-browser") == isWeb() {
			t.Fatal("unexpected browser action")
		}
		app.Press("id:message-copy-link")
		app.WaitForGone("id:message-copy-link", time.Second)
		if s.copiedValue != tc.url || len(app.OpenedURLs) != 0 || len(s.previewWindows) != 0 {
			t.Fatalf("copy %s returned %q or opened a window", tc.label, s.copiedValue)
		}
	}
}
