package hubui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func animationFixture(t *testing.T, frames int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	g := gif.GIF{Config: image.Config{Width: 576, Height: 384, ColorModel: palette}}
	for i := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
		frame.Pix[0] = uint8(i % 2)
		g.Image = append(g.Image, frame)
		g.Delay = append(g.Delay, 4)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &g); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGIFDecodeBudget(t *testing.T) {
	b := animationFixture(t, 139)
	if n := gifFrameCount(b); n != 139 {
		t.Fatalf("got %d frames", n)
	}
	if side := gifDecodeLimit(b); side < 360 || side*((side*2+2)/3)*4*139 > 48<<20 {
		t.Fatalf("wrong decode limit for 139 frames: %d", side)
	}
	for _, data := range [][]byte{nil, b[:10], b[:14], animationFixture(t, 1), animationFixture(t, 2)} {
		if gifDecodeLimit(data) != 0 {
			t.Fatal("unexpected downsampling")
		}
	}
	if !useImageThumbnail(Object{"name": "still.jpg", "thumbnail": true}) ||
		useImageThumbnail(Object{"name": "demo.GIF", "thumbnail": true}) ||
		useImageThumbnail(Object{"mime": "image/gif", "thumbnail": true}) {
		t.Fatal("only GIFs should bypass available still thumbnails")
	}
}

type gifPreviewAPI struct {
	*downloadFixture
	still atomic.Bool
}

func (f *gifPreviewAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if str(r, "method") == "attachment.read" && flag(object(r["params"]), "thumbnail") {
		f.still.Store(true)
	}
	return f.downloadFixture.Call(ctx, method, p, target, r)
}

func TestGIFRemoteImageOpensOriginal(t *testing.T) {
	f := &gifPreviewAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: animationFixture(t, 3)}}
	a := f.attachment()
	a["id"], a["name"], a["kind"], a["mime"], a["thumbnail"] = "animation", "demo.gif", "image", "image/gif", true
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, f)
		s.target, s.selected = "remote", Object{"providerId": "codex-app", "id": "session"}
		m := Message{ID: "reply", Role: "assistant", Attachments: []Object{a}}
		return core.View{Style: fill, Children: []core.Node{
			s.message(cx, func() Message { return m }),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(420, 620))
	app.WaitFor("role:image demo.gif", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool { return bytes.Equal(app.Find("role:image demo.gif").Image.Source.Data, f.data) })
	app.Press("id:attachment-animation")
	app.WaitFor("id:preview-image", time.Second)
	if !bytes.Equal(app.Find("id:preview-image").Image.Source.Data, f.data) || f.still.Load() || f.reads.Load() != 1 {
		t.Fatal("gallery must reuse the animated original loaded by the message")
	}
}
