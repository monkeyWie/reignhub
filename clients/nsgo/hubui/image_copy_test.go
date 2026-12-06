package hubui

import (
	"bytes"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func copyTestPNG(t *testing.T, width int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, 17))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDesktopCopyImageMenus(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses an isolated clipboard")
	}
	first, second, thumb := copyTestPNG(t, 37), copyTestPNG(t, 73), copyTestPNG(t, 7)
	f := &downloadFixture{demoAPI: newDemoAPI(), data: first, gate: make(chan struct{})}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.target, s.selected = "remote", Object{"providerId": "fixture", "id": "session"}
		a := f.attachment()
		a["kind"], a["name"], a["thumbnail"] = "image", "first.png", true
		b := Object{"id": "second", "name": "second.png", "kind": "image", "state": "ready", "sha256": hashBytes(second)}
		s.images[s.imageKey(a, true)], s.images[s.imageKey(b, false)] = thumb, second
		m := Message{ID: "sample", Role: "assistant", Attachments: []Object{a, b}}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(800, 600), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.RightClick("id:attachment-apk")
	app.Press("id:attachment-copy-image")
	app.WaitUntil(time.Second, func() bool { return f.reads.Load() > 0 })
	if len(app.ClipboardImage) != 0 || app.Exists("id:image-preview") || app.Exists("id:attachment-copy-image") || app.Exists("role:status 正在复制图片") {
		t.Fatal("copying should dismiss the menu while waiting for the original")
	}
	close(f.gate)
	app.WaitUntil(time.Second, func() bool { return bytes.Equal(app.ClipboardImage, first) && s.imageCopyCancel == nil })
	if app.Exists("role:status 已复制") || app.Exists("id:image-copy-error") {
		t.Fatal("thumbnail showed feedback after a successful copy")
	}
	app.Press("id:image-apk")
	app.Press("id:preview-next")
	app.RightClick("id:preview-image")
	app.WaitFor("id:attachment-download-action", time.Second)
	if app.Exists("id:attachment-reveal-action") {
		t.Fatal("remote gallery offered local folder")
	}
	app.Press("id:attachment-copy-image")
	app.WaitUntil(time.Second, func() bool { return bytes.Equal(app.ClipboardImage, second) && s.imageCopyCancel == nil })
	if s.noticeGeneration != 0 || app.Exists("role:status 已复制") || app.Exists("id:image-copy-error") {
		t.Fatal("preview showed feedback after a successful copy")
	}
	if !app.Exists("id:image-preview") || len(s.downloads.tasks.GetUntracked()) != 0 {
		t.Fatal("copy dismissed the gallery or created a download")
	}
}
