package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMessageWrappedLinkPhone(t *testing.T)     { testMessageWrappedLinkPhone(t, false) }
func TestMessageWrappedLinkPhoneDark(t *testing.T) { testMessageWrappedLinkPhone(t, true) }

func testMessageWrappedLinkPhone(t *testing.T, dark bool) {
	if nsgotest.Target() != "" && nsgotest.Target() != "android" && nsgotest.Target() != "ios_simulator" {
		t.Skip("requires phone layout")
	}
	const url = "https://github.com/example/project/issues/1234#issuecomment-1234567890"
	const follow = "请看一下这个问题，最新版本里修复了吗？"
	width := choose(dark, core.Points(320), 360)
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.width.Set(width)
		s.setAppearance(choose(dark, "dark", "light"))
		if dark {
			cx.SetFontScale(1.25)
		}
		s.setTranscript(outgoingTranscript(
			Object{"id": "request", "role": "user", "text": url + "\n" + follow + "\n确认一下 Android 和 iOS 的情况。"},
			Object{"id": "reply", "role": "assistant", "text": "跟进记录 " + url + " 后面的文字也应该正常换行。"},
		))
		return s.conversation(cx, true)
	}, nsgotest.Size(width, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: dark}))
	app.Settle()
	app.Screenshot(choose(dark, "message-wrap-dark", "message-wrap-light"))
	const body = "id:message-body-turn|request"
	paragraph := app.Find(body + " >> text:" + follow)
	if !strings.Contains(paragraph.Text, url+"\n"+follow) || paragraph.Bounds().Size.Height < 4*25-1 {
		t.Fatalf("expected two URL lines and two lines below, got %q at %+v", paragraph.Text, paragraph.Bounds())
	}
	if !strings.Contains(app.Find("id:message-body-turn|reply >> text:跟进记录").Text, url+" 后面的文字") {
		t.Fatal("reply URL did not wrap with its surrounding text")
	}
	if nsgotest.Target() == "" {
		app.Press(body + " >> text:" + url)
	} else {
		// Both gestures must work on the second line of the URL.
		at := core.Point{X: 45, Y: 47}
		app.LongPressAt(body, at)
		app.WaitFor("id:message-copy-link", time.Second)
		app.Press("id:message-copy-link")
		app.WaitForGone("id:message-copy-link", time.Second)
		if got := previewValue(app, func() string { return s.copiedValue }); got != url {
			t.Fatal("wrapped URL copied incompletely", got)
		}
		app.PressAt(body, at)
	}
	if preview := previewValue(app, s.mobilePreview.GetUntracked); preview == nil || preview.source.String() != url {
		t.Fatal("tap missed the wrapped URL")
	}
}
