package hubui

import (
	"bytes"
	"image"
	"image/jpeg"
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Exercise the browser's promised ClipboardItem without touching the system clipboard.
func TestBrowserCopyImage(t *testing.T) {
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewRGBA(image.Rect(0, 0, 23, 17)), nil); err != nil {
		t.Fatal(err)
	}
	w := js.Global()
	nav := w.Get("navigator")
	object := w.Get("Object")
	old := object.Call("getOwnPropertyDescriptor", nav, "clipboard")
	written := js.Undefined()
	rejected := false
	write := js.FuncOf(func(_ js.Value, args []js.Value) any {
		written = args[0].Index(0)
		blob := written.Call("getType", "image/png")
		if rejected {
			return w.Get("Promise").Call("reject", w.Get("Error").New("clipboard denied"))
		}
		return blob
	})
	object.Call("defineProperty", nav, "clipboard", map[string]any{"configurable": true, "value": map[string]any{"write": write}})
	t.Cleanup(func() {
		if old.IsUndefined() {
			w.Get("Reflect").Call("deleteProperty", nav, "clipboard")
		} else {
			object.Call("defineProperty", nav, "clipboard", old)
		}
		write.Release()
	})
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.preview = []Object{{"name": "photo.jpg", "kind": "image", "localData": jpegBytes.Bytes()}}
		return s.imagePreview(cx, func() {})
	}, nsgotest.Size(800, 600))
	for _, denied := range []bool{false, true, false} {
		rejected = denied
		app.RightClick("id:preview-image")
		app.Press("id:attachment-copy-image")
		if denied {
			app.WaitUntil(time.Second, func() bool {
				return app.Exists("role:status 复制图片失败：浏览器未能写入剪贴板：clipboard denied")
			})
		} else {
			app.WaitUntil(time.Second, func() bool { return !written.IsUndefined() && s.imageCopyCancel == nil })
			if app.Exists("role:status 已复制") || app.Exists("id:image-copy-error") {
				t.Fatal("successful image copy should be silent")
			}
			if written.IsUndefined() || written.Get("types").Index(0).String() != "image/png" {
				t.Fatal("browser did not receive an image ClipboardItem")
			}
		}
		if s.notice != "" {
			t.Fatal("copy feedback escaped the preview", s.notice)
		}
	}
}
