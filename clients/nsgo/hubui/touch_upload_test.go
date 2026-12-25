package hubui

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTouchImageComposer(t *testing.T)     { testTouchImageComposer(t, false) }
func TestTouchImageComposerDark(t *testing.T) { testTouchImageComposer(t, true) }

func testTouchImageComposer(t *testing.T, dark bool) {
	if target := nsgotest.Target(); target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("requires touch layout")
	}
	var s *State
	photo := gridPhotoPNG(t, 240, 180)
	draft := &Upload{Name: "photo.png", MIME: "image/png", Data: photo, Status: "uploading", Sent: int64(len(photo) / 4)}
	width := choose(dark, core.Points(320), 360)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.setAppearance(choose(dark, "dark", "light"))
		s.width.Set(width)
		s.target = "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.selected = Object{"id": "fixture", "providerId": "codex-app", "title": "图片预览"}
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"imageInput": true}}}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.model = "gpt-5.4"
		s.setTranscript(outgoingTranscript(Object{"id": "answer", "role": "assistant", "text": "把截图发过来，我帮你看一下。"}))
		return core.View{Style: fill.Merge(core.Style{PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}}), Children: []core.Node{s.conversation(cx, true)}}
	}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: dark}))
	const field, card, plus, action = "id:chat-input", "id:composer-card", "id:attach-files", "id:send-message"
	const preview, image, remove, progress = "id:preview-upload-photo.png", "id:upload-image-photo.png", "id:remove-upload-photo.png", "id:upload-progress-photo.png"
	bounds := func(id string) core.Bounds { return globalBounds(app.Find(id)) }
	const border = "id:upload-border-photo.png"
	app.Settle()
	entry := app.Find(field).ID
	app.Post(func() { s.uploads = []*Upload{draft}; s.changed() })
	app.WaitFor(progress, time.Second)
	app.Settle()
	height := bounds(card).Size.Height
	imageID := app.Find(image).ID
	borderID := app.Find(border).ID
	check := func() {
		t.Helper()
		input, tile := bounds(field), bounds(preview)
		if app.Find(field).ID != entry || app.Find(image).ID != imageID || bounds(card).Size.Height != height {
			t.Fatalf("composer or thumbnail changed during transfer: %v -> %v", height, bounds(card))
		}
		if tile.Origin.Y+tile.Size.Height > input.Origin.Y || input.Origin.Y+input.Size.Height > min(bounds(plus).Origin.Y, bounds(action).Origin.Y) || input.Size.Width < bounds(card).Size.Width-24 {
			t.Fatalf("expected attachment, editor and toolbar in separate rows, got %v %v %v", tile, input, bounds(plus))
		}
		if bounds(remove).Origin.X < tile.Origin.X+tile.Size.Width/2 || bounds(remove).Origin.Y > tile.Origin.Y+5 || app.Find(remove).Props.Label == "" {
			t.Fatal("missing corner remove action")
		}
	}
	check()
	app.Post(func() {
		draft.Sent = int64(len(photo) * 2 / 3)
		if dark {
			s.uploads = append(s.uploads,
				&Upload{Name: "second.png", MIME: "image/png", Data: photo, Status: "ready"},
				&Upload{Name: "third.png", MIME: "image/png", Data: photo, Status: "queued"})
		}
		s.changed()
	})
	app.Settle()
	check()
	ring, tile := bounds(progress), bounds(preview)
	if ring != bounds("id:upload-photo.png") || tile.Size.Width != touchDraftImageSize ||
		tile.Origin.X-ring.Origin.X < uploadRingSpace-1 || tile.Origin.Y-ring.Origin.Y < uploadRingSpace-1 ||
		ring.Origin.X+ring.Size.Width-tile.Origin.X-tile.Size.Width < uploadRingSpace-1 ||
		ring.Origin.Y+ring.Size.Height-tile.Origin.Y-tile.Size.Height < uploadRingSpace-1 {
		t.Fatalf("expected progress outside the original photo on all sides: %v %v", ring, tile)
	}
	if app.Find(border).ID != borderID {
		t.Fatal("acknowledging a chunk restarted the upload animation")
	}
	if nsgotest.Target() == "" {
		var outlines int
		var clipped, conic bool
		for _, op := range app.Find(border).Ops {
			switch op.Kind {
			case core.DrawRoundRect:
				outlines++
				if op.X != op.Y || op.X+op.R != float32(uploadRingSpace+touchDraftImageRadius) ||
					op.W != op.H || op.W+2*op.X != float32(ring.Size.Width) {
					t.Fatal("upload mask does not follow the thumbnail corners")
				}
				if outlines == 2 && op.X != float32(uploadRingSpace) {
					t.Fatal("inner edge of the mask must sit flush against the photo")
				}
			case core.DrawClip:
				clipped = op.EvenOdd
			case core.DrawFillGradient:
				conic = op.Gradient.Conic
			}
		}
		if outlines != 2 || !clipped || !conic {
			t.Fatal("expected a conic highlight masked to the outside of the photo")
		}
		angle := func() float32 {
			for _, op := range app.Find(border).Ops {
				if op.Kind == core.DrawRotate {
					return op.A
				}
			}
			t.Fatal("missing upload highlight rotation")
			return 0
		}
		remaining := func() float32 {
			for _, op := range app.Find(border).Ops {
				if op.Kind == core.DrawLineDashOffset {
					return op.W
				}
			}
			t.Fatal("missing acknowledged upload outline")
			return 0
		}
		start, before := angle(), remaining()
		app.Advance(uploadGlintDuration + 40*time.Millisecond)
		end := angle()
		if left := remaining(); left >= before || left < 110 || left > 113 {
			t.Fatalf("expected one third of the outline left, got %v -> %v", before, left)
		}
		if end <= start || end < 4.16 || end > 4.20 {
			t.Fatalf("expected two thirds of one turn, got %v -> %v radians", start, end)
		}
		app.Advance(time.Second)
		if angle() != end {
			t.Fatal("upload highlight moved without an acknowledgement")
		}
		app.Post(func() { draft.Status = "verifying"; draft.Sent = int64(len(photo)); s.changed() })
		app.Settle()
		if app.Find(border).ID != borderID || app.Find(progress).Props.Value.Now != 99 {
			t.Fatal("verification restarted the highlight or announced completion early")
		}
		app.Advance(uploadGlintDuration + 40*time.Millisecond)
		if left := remaining(); left <= 0 || left > 4 {
			t.Fatalf("verification must display an almost complete outline, got %v left", left)
		}
		app.Post(func() { draft.Status = "uploading"; draft.Sent = int64(len(photo) * 2 / 3); s.changed() })
		app.Settle()
		env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: dark, ReduceMotion: true}
		app.SetEnvironment(env)
		app.Settle()
		if len(app.Find(border).Drawing.Slots) != 0 || app.Find(progress).Props.Value.Now < 65 {
			t.Fatal("reduced motion must keep acknowledged progress without moving")
		}
		env.ReduceMotion = false
		app.SetEnvironment(env)
		app.Settle()
		angle()
		check()
	}
	name := choose(dark, "dark", "light")
	app.Screenshot("composer-photo-upload-" + name)
	if dark {
		app.Press("id:remove-upload-second.png")
		app.WaitForGone("id:preview-upload-second.png", time.Second)
		check()
		app.Press("id:remove-upload-third.png")
		app.WaitForGone("id:preview-upload-third.png", time.Second)
		check()
	}
	for _, status := range []string{"failed", "queued", "verifying", "ready"} {
		app.Post(func() {
			draft.Status = status
			if status == "verifying" || status == "ready" {
				draft.Sent = int64(len(photo))
			}
			s.changed()
		})
		app.Settle()
		if status == "ready" {
			if nsgotest.Target() == "" {
				app.Advance(170 * time.Millisecond)
				if app.Find(progress).Props.Value.Now != 100 {
					t.Fatal("completion did not reach 100%")
				}
			}
			app.Advance(uploadGlintDuration + 100*time.Millisecond)
		}
		check()
		if app.Exists(border) != (status != "ready") {
			t.Fatalf("unexpected upload border for %s", status)
		}
		if status == "failed" {
			if app.Exists(progress) || app.Exists("id:retry-upload-photo.png") || bounds("id:upload-failed-photo.png") != ring {
				t.Fatal("failure must keep the outline without a manual retry button")
			}
			app.Screenshot("composer-photo-failed-" + name)
		}
	}
	if app.Exists(progress) || app.Exists("id:upload-status-photo.png") {
		t.Fatal("finished transfer retains status overlay")
	}
	if nsgotest.Target() == "android" {
		keyboardOpen := func() bool {
			return previewValue(app, func() bool { return s.cx.Env().KeyboardHeight() > 0 })
		}
		app.Press(field)
		app.WaitUntil(3*time.Second, keyboardOpen)
		app.Advance(350 * time.Millisecond)
		app.Post(s.cx.DismissKeyboard)
		app.WaitUntil(3*time.Second, func() bool { return !keyboardOpen() })
		app.Advance(350 * time.Millisecond)
		check()
	}
	if nsgotest.Target() == "" {
		// Tap the gap between the attachment and model controls.
		left, right := bounds(plus), bounds("id:model-selector")
		app.Touch(card, core.Point{
			X: (left.Origin.X+left.Size.Width+right.Origin.X)/2 - bounds(card).Origin.X,
			Y: left.Origin.Y + left.Size.Height/2 - bounds(card).Origin.Y,
		}).Lift()
		app.Advance(400 * time.Millisecond)
		check()
	}
	app.Screenshot("composer-photo-ready-" + name)
	app.Press(remove)
	app.WaitForGone(preview, time.Second)
	if app.Find(field).ID != entry || app.Exists("id:image-preview") || app.Exists("id:model-selector") {
		t.Fatal("removing the last photo should restore the empty single-row editor without opening a preview")
	}
}

func TestTouchImageComposerContrast(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("requires touch layout")
	}
	var uploads []*Upload
	for i, c := range []uint32{0xffffff, 0x000000, lightColors.brand} {
		img := image.NewRGBA(image.Rect(0, 0, 96, 96))
		fill := color.RGBA{uint8(c >> 16), uint8(c >> 8), uint8(c), 255}
		draw.Draw(img, img.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		uploads = append(uploads, &Upload{Name: []string{"white", "black", "brand"}[i], MIME: "image/png", Data: data.Bytes(), Status: "uploading", Sent: int64(data.Len() * (i + 1) / 4)})
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.uploads = uploads
		return core.View{Style: fill.Merge(core.Style{JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter, Background: palette(cx).background}), Children: []core.Node{s.uploadPreviews(cx)}}
	}, nsgotest.Size(320, 440), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Settle()
	for _, u := range uploads {
		if app.Find("id:upload-progress-"+u.Name).Bounds() != app.Find("id:upload-"+u.Name).Bounds() {
			t.Fatal("mismatched border and image bounds", u.Name)
		}
	}
	app.Screenshot("composer-photo-contrast")
}

func TestUploadOutlineTracksTheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects headless canvas operations")
	}
	var cx *core.Scope
	app := startRenderedView(t, func(scope *core.Scope) core.Node {
		cx = scope
		cx.SetTheme(core.DefaultTheme())
		return core.View{Style: fill, Children: []core.Node{uploadBorder(cx, "photo", func() float32 { return 53 }, false)}}
	}, nsgotest.Size(96, 96))
	for _, brand := range []uint32{0x2574cc, 0xd17525} {
		app.Post(func() {
			scheme := lightColors
			scheme.brand = brand
			theme := core.DefaultTheme()
			theme.Light = schemePalette(scheme, theme.Light)
			theme.Dark = schemePalette(scheme, theme.Dark)
			cx.SetTheme(theme)
		})
		app.Settle()
		var line, tip bool
		for _, op := range app.Find("id:upload-border-photo").Ops {
			switch op.Kind {
			case core.DrawStrokeColor:
				line = op.Color == core.RGB(brand).Faded(.78)
			case core.DrawFillGradient:
				for _, stop := range op.Gradient.Stops {
					tip = tip || stop.Color == core.RGB(brand)
				}
			}
		}
		if !line || !tip {
			t.Fatalf("theme %x did not reach outline (%t) and tip (%t)", brand, line, tip)
		}
	}
}
