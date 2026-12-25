package hubui

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestWebImageOrigins(t *testing.T) {
	for _, src := range []string{"file:///tmp/image.png", "data:image/png,xx", "/tmp/image.png", "http://localhost:3000/a", "https://127.0.0.1/", "https://[::1]/x", "https://computer.local/a", "https://raw.githubusercontent.com:8443/a", "https://user@example.com/a"} {
		if webImageURL(src) != nil {
			t.Errorf("accepted %q", src)
		}
	}
	for _, src := range []string{"https://raw.githubusercontent.com.example.org/image.png", "https://images.example.com/one.png?query=1"} {
		if u := webImageURL(src); u == nil || autoWebImage(u) {
			t.Errorf("expected explicit activation of %q", src)
		}
	}
}

func webPictureView(t *testing.T, source string, phone bool, fetch webImageFetcher) *nsgotest.App {
	t.Helper()
	width := core.Points(720)
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true, Locale: "zh-CN"}
	if phone {
		width = 320
		env = core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
	}
	return startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.target, s.selected = choose(phone, "fixture", "local"), Object{"id": "session", "providerId": "codex-app"}
		s.webImageFetch = fetch
		s.applyColors()
		m := Message{ID: "reply", Role: "assistant", Text: source}
		return core.View{Style: fill, Children: []core.Node{
			core.Scroll{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m })}},
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(width, 640), nsgotest.Environment(env))
}

func TestMessageWebImages(t *testing.T) {
	for _, phone := range []bool{false, true} {
		t.Run(choose(phone, "phone", "desktop"), func(t *testing.T) {
			const first = "https://raw.githubusercontent.com/example/project/main/view.png"
			const second = "https://images.example.com/screen.png"
			source := "实测效果\n\n![下载目录](" + first + ")\n\n![详情](" + second + ")\n\n后续说明"
			photo := gridPhotoPNG(t, 96, 80)
			var loads atomic.Int32
			app := webPictureView(t, source, phone, func(_ context.Context, u *url.URL) ([]byte, error) {
				if u.String() == second && loads.Add(1) == 1 {
					return nil, errors.New("temporarily unavailable")
				}
				return photo, nil
			})
			app.WaitFor("role:image view.png", 2*time.Second)
			app.WaitUntil(time.Second, func() bool {
				im := app.Find("role:image view.png")
				return im.Frame.Size.Width >= 86 && im.Frame.Size.Width <= 88 && im.Frame.Size.Width == im.Frame.Size.Height && bytes.Equal(im.Image.Source.Data, photo)
			})
			if loads.Load() != 0 || app.Exists("id:reveal-web-"+hashBytes([]byte(first))) {
				t.Fatal("unrequested fetch or local reveal action on web image")
			}
			id := "id:attachment-web-" + hashBytes([]byte(second))
			app.Press(id)
			app.WaitFor("role:button 重新加载图片 · images.example.com · 详情", time.Second)
			app.Press(id)
			app.WaitFor("role:image screen.png", time.Second)
			app.Screenshot(choose(phone, "web-images-phone", "web-images-desktop"))
			if !phone {
				id = "id:image-web-" + hashBytes([]byte(second))
			}
			app.Press(id)
			app.WaitFor("id:image-preview", time.Second)
			app.Find("text:2 / 2")
			app.WaitUntil(time.Second, func() bool {
				return bytes.Equal(app.Find("id:preview-image").Image.Source.Data, photo)
			})
			if loads.Load() != 2 {
				t.Fatal("opening the preview should reuse the loaded image")
			}
		})
	}
}
