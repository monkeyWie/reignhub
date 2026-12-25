package hubui

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func galleryFixture(t *testing.T) *nsgotest.App { return sizedGalleryFixture(t, 240, 160) }

func sizedGalleryFixture(t *testing.T, width, height int, opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	photo := gridPhotoPNG(t, width, height)
	if len(opts) == 0 && nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	}
	opts = append([]nsgotest.Option{nsgotest.Size(820, 620)}, opts...)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.preview = []Object{{"name": choose(width >= height, "landscape.png", "portrait.png"), "localData": photo}}
		return core.View{Style: fill, Children: []core.Node{
			button(cx, "open-gallery", "Preview", nil, "ghost", func() { s.dialog.Set("preview") }),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, opts...)
	app.Press("id:open-gallery")
	return app
}

func TestGalleryFitAndFullscreen(t *testing.T)   { testGalleryFullscreen(t, 240, 160, "landscape") }
func TestGalleryPortraitFullscreen(t *testing.T) { testGalleryFullscreen(t, 120, 240, "portrait") }

func TestGalleryLargeFullscreen(t *testing.T) { testGalleryFullscreen(t, 1800, 1200, "large") }

func TestGalleryExpansionStaysInWindow(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects headless window command records")
	}
	for _, os := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux, core.OSWeb} {
		t.Run(string(os), func(t *testing.T) {
			app := sizedGalleryFixture(t, 240, 160, nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomDesktop}))
			initial := app.Find("id:image-preview").Bounds()
			app.Press("id:preview-fullscreen")
			app.Settle()
			if size := app.Find("id:image-preview").Bounds().Size; size.Width != 820 || size.Height != 620 {
				t.Fatalf("expanded preview missed the window bounds: %v", size)
			}
			app.Press("id:preview-fullscreen")
			app.Settle()
			if b := app.Find("id:image-preview").Bounds(); b != initial {
				t.Fatalf("preview failed to restore: %v -> %v", initial, b)
			}
			app.Press("id:preview-fullscreen")
			app.Key("escape")
			app.WaitUntil(time.Second, func() bool { return app.Find("id:image-preview").Bounds() == initial })
			app.Key("escape")
			app.WaitForGone("id:image-preview", time.Second)
			for _, cmd := range app.Window {
				if cmd.Action == nsgotest.WindowSetFullScreen || cmd.Action == nsgotest.WindowToggleFullScreen {
					t.Fatalf("preview changed system fullscreen: %+v", cmd)
				}
			}
		})
	}
}

func TestGalleryEscapeFromFocusedComposer(t *testing.T) {
	photo := gridPhotoPNG(t, 240, 160)
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.target = "demo-device"
		s.selected = Object{"id": "session", "providerId": "codex-app"}
		s.applyColors()
		image := Object{"kind": "image", "id": "photo", "name": "photo.png", "localData": photo, "width": 240, "height": 160}
		s.images[s.imageKey(image, false)] = photo
		msg := Message{ID: "reply", Role: "assistant", Attachments: []Object{image}}
		return core.View{Style: fill, Children: []core.Node{
			s.message(cx, func() Message { return msg }), spacer(), s.composer(cx),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(900, 680), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Focus("id:chat-input")
	app.Type("id:chat-input", "unfinished draft")
	app.Press("id:image-photo")
	app.WaitFor("id:image-preview", time.Second)
	app.Key("escape")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:image-preview") })
	if s.draft.GetUntracked() != "unfinished draft" {
		t.Fatal("dismissing the preview changed the draft")
	}
}

func testGalleryFullscreen(t *testing.T, width, height int, shape string) {
	app := sizedGalleryFixture(t, width, height)
	app.WaitFor("id:preview-zoom", time.Second)
	initial := app.Find("id:preview-zoom").Bounds()
	img := app.Find("id:preview-image").Frame.Size
	if img.Width*core.Points(height) != img.Height*core.Points(width) {
		t.Fatalf("distorted original: %v", img)
	}
	activate := func(id string) {
		if nsgotest.Target() == "macos" {
			app.Focus(id)
			app.Key("enter")
		} else {
			app.Press(id)
		}
	}
	app.Screenshot("gallery-fit-" + shape)
	activate("id:preview-fullscreen")
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:preview-zoom").Bounds().Size.Height > initial.Size.Height })
	// Compare the displayed image itself with the available viewing area.
	// A larger modal around an unchanged image used to pass this test.
	app.WaitUntil(3*time.Second, func() bool {
		plane := app.Find("id:preview-zoom")
		area := plane.Bounds().Size
		fit := min((area.Width-2)/core.Points(width), (area.Height-2)/core.Points(height))
		if nsgotest.Target() == "android" || nsgotest.Target() == "ios_simulator" {
			fit = min(area.Width/core.Points(width), area.Height/core.Points(height))
			if plane.Bounds() != app.Find("id:image-preview").Bounds() {
				return false
			}
		}
		_, percent, _ := strings.Cut(plane.Props.Label, " · ")
		value, err := strconv.Atoi(strings.TrimSuffix(percent, "%"))
		return err == nil && math.Abs(float64(value)-float64(fit)*100) <= 1
	})
	app.Screenshot("gallery-full-" + shape)
	if nsgotest.Target() == "android" || nsgotest.Target() == "ios_simulator" {
		testImmersivePhotoTools(t, app)
		app.Screenshot("gallery-tools-" + shape)
	}
	activate("id:preview-fullscreen")
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:preview-fullscreen").Props.Label == "全屏预览" })
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:preview-image").Frame.Size == img })
	activate("id:preview-close")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:preview-zoom") })
}

func tapPhoto(app *nsgotest.App) {
	app.Press("id:preview-zoom-pointer")
	app.Advance(400 * time.Millisecond)
}

// Each transition operates on the mounted photo, including a zoomed photo.
func testImmersivePhotoTools(t *testing.T, app *nsgotest.App) {
	t.Helper()
	before := app.Find("id:preview-image").WindowFrame()
	for i, visible := range []bool{false, true, false, true} {
		if i > 0 {
			tapPhoto(app)
		}
		if app.Exists("id:preview-toolbar") != visible || app.Exists("id:preview-fullscreen") != visible {
			t.Fatalf("expected toolbar visibility %v at tap %d", visible, i)
		}
		if app.Find("id:preview-image").WindowFrame() != before {
			t.Fatal("toggling tools moved the image")
		}
	}
}

func TestGalleryWheelZoom(t *testing.T) {
	app := galleryFixture(t)
	app.WaitFor("id:preview-zoom", time.Second)
	zoom := func() int {
		label := app.Find("id:preview-zoom").Props.Label
		_, percent, _ := strings.Cut(label, " · ")
		value, err := strconv.Atoi(strings.TrimSuffix(percent, "%"))
		if err != nil {
			t.Fatal("missing zoom percentage", label)
		}
		return value
	}
	app.Settle()
	start := zoom()
	app.Wheel("id:preview-zoom-pointer", core.Point{Y: 120}, core.Modifiers{})
	app.WaitUntil(time.Second, func() bool { return zoom() > start })
	larger := zoom()
	app.Wheel("id:preview-zoom-pointer", core.Point{Y: -120}, core.Modifiers{})
	app.WaitUntil(time.Second, func() bool { return zoom() < larger })
}

func TestGalleryPinchZoom(t *testing.T) {
	app := galleryFixture(t)
	app.WaitFor("id:preview-zoom", time.Second)
	start := app.Find("id:preview-zoom").Props.Label
	app.Pinch("id:preview-zoom-pointer", 1, 1.12, 1.28, 1.5, 1.8, 2.1)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:preview-zoom").Props.Label != start })
}

func TestPhoneDoubleTapZoomsWithoutRevealingTools(t *testing.T) {
	app := sizedGalleryFixture(t, 360, 240, nsgotest.Size(360, 640), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Press("id:preview-fullscreen")
	zoom := func() string { return app.Find("id:preview-zoom").Props.Label }
	before := zoom()
	app.DoublePress("id:preview-zoom-pointer")
	app.Advance(400 * time.Millisecond)
	after := zoom()
	if after == before || app.Exists("id:preview-toolbar") {
		t.Fatalf("double tap should zoom the photo with tools hidden: %v to %v", before, after)
	}
}

func TestPhonePinchKeepsInitialFocalPoint(t *testing.T) {
	app := sizedGalleryFixture(t, 360, 240, nsgotest.Size(360, 640), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Press("id:preview-fullscreen")
	app.Settle()
	pointer := app.Find("id:preview-zoom-pointer")
	if !app.StatusBar.Immersive {
		t.Fatal("fullscreen did not take over the system bars")
	}
	before := app.Find("id:preview-image").WindowFrame()
	anchor := core.Point{X: 100, Y: 220}
	sourceX := (anchor.X - before.Origin.X) / before.Size.Width
	sourceY := (anchor.Y - before.Origin.Y) / before.Size.Height
	report := func(kind nsgotest.EventKind, phase core.GesturePhase, value float32, at core.Point) {
		app.Report(nsgotest.Event{ID: pointer.ID, Kind: kind, Phase: phase, Value: value, Point: at})
	}
	report(nsgotest.EventPinch, core.GestureBegan, 1, anchor)
	end := core.Point{X: 147, Y: 258}
	report(nsgotest.EventPan, core.GestureBegan, 0, core.Point{})
	report(nsgotest.EventPinch, core.GestureChanged, 1.5, end)
	report(nsgotest.EventPan, core.GestureChanged, 0, core.Point{X: 22, Y: 12})
	report(nsgotest.EventPinch, core.GestureChanged, 2, end)
	report(nsgotest.EventPinch, core.GestureEnded, 2, end)
	report(nsgotest.EventPan, core.GestureEnded, 0, core.Point{X: 38, Y: 20})
	after := app.Find("id:preview-image").WindowFrame()
	if math.Abs(float64(after.Size.Width/before.Size.Width-2)) > .01 ||
		math.Abs(float64(after.Origin.X+sourceX*after.Size.Width-anchor.X)) > 1 ||
		math.Abs(float64(after.Origin.Y+sourceY*after.Size.Height-anchor.Y)) > 1 {
		t.Fatalf("pinch moved the landmark: before %v, after %v, anchor %v", before, after, anchor)
	}
	testImmersivePhotoTools(t, app)
	report(nsgotest.EventPinch, core.GestureBegan, 1, anchor)
	report(nsgotest.EventPinch, core.GestureChanged, .05, anchor)
	report(nsgotest.EventPinch, core.GestureEnded, .05, anchor)
	frame := app.Find("id:preview-image").WindowFrame()
	if frame.Size.Width != 360 || frame.Size.Height != 240 || frame.Origin.Y != 200 {
		t.Fatalf("could not return to the whole photo: %v", frame)
	}
	app.Press("id:preview-close")
	if app.StatusBar.Immersive {
		t.Fatal("closing fullscreen kept the system bars hidden")
	}
}

func TestGalleryShortcutHints(t *testing.T)   { testGalleryHintOrder(t, false) }
func TestGalleryEscapeHintFirst(t *testing.T) { testGalleryHintOrder(t, true) }
func testGalleryHintOrder(t *testing.T, escapeFirst bool) {
	if nsgotest.Target() == "android" || nsgotest.Target() == "ios_simulator" {
		t.Skip("desktop shortcuts")
	}
	photo := gridPhotoPNG(t, 480, 320)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.applyColors()
		cx.SetAppearance(core.AppearanceDark)
		s.preview = []Object{{"name": "Landscape.png", "localData": photo}, {"name": "Sky.png", "localData": photo}}
		s.dialog.Set("preview")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(820, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	toggle := func() { app.Press("id:preview-fullscreen"); app.Settle() }
	hints := func(esc, arrows bool) {
		t.Helper()
		app.Settle()
		if app.Exists("id:preview-hint-escape") != esc || app.Exists("id:preview-hint-arrows") != arrows {
			t.Fatalf("wanted Esc %v and arrows %v, got %v and %v", esc, arrows, app.Exists("id:preview-hint-escape"), app.Exists("id:preview-hint-arrows"))
		}
	}
	app.Press("id:preview-next")
	app.WaitFor("text:Sky.png", time.Second)
	toggle()
	hints(true, true)
	if escapeFirst {
		app.Key("escape")
		app.WaitUntil(time.Second, func() bool { return app.Find("id:preview-fullscreen").Props.Label == "全屏预览" })
		toggle()
		hints(false, true)
		app.Screenshot("gallery-hints-arrows")
		app.Key("left")
		hints(false, false)
		return
	}
	app.Screenshot("gallery-hints-both")
	if nsgotest.Target() == "" {
		app.Advance(4 * time.Second)
		hints(false, false)
		toggle()
		toggle()
		hints(true, true)
	}
	app.Key("right")
	app.WaitFor("text:Landscape.png", time.Second)
	hints(true, false)
	app.Screenshot("gallery-hints-escape")
	app.Key("escape")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:preview-fullscreen").Props.Label == "全屏预览" })
	app.Key("left")
	app.WaitFor("text:Sky.png", time.Second)
	toggle()
	hints(false, false)
	app.Screenshot("gallery-hints-none")
	app.Key("escape")
	app.Key("escape")
	app.WaitForGone("id:image-preview", time.Second)
}

func TestGalleryLoadingOverlay(t *testing.T) {
	photo := gridPhotoPNG(t, 480, 320)
	f := &downloadFixture{demoAPI: newDemoAPI(), data: photo, gate: make(chan struct{})}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		a := f.attachment()
		a["name"], a["kind"], a["mime"], a["width"], a["height"] = "photo.png", "image", "image/png", 480, 320
		s.images[s.imageKey(a, true)] = gridPhotoPNG(t, 120, 80)
		s.preview = []Object{a}
		return core.View{Style: fill, Children: []core.Node{button(cx, "open-gallery", "Preview", nil, "ghost", func() { s.dialog.Set("preview") }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(820, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("id:open-gallery")
	app.Advance(350 * time.Millisecond)
	app.WaitFor("id:preview-loading", time.Second)
	before := globalBounds(app.Find("id:preview-zoom"))
	ring := globalBounds(app.Find("id:preview-loading"))
	if math.Abs(float64(ring.Origin.X+ring.Size.Width/2-before.Origin.X-before.Size.Width/2)) > 1 || math.Abs(float64(ring.Origin.Y+ring.Size.Height/2-before.Origin.Y-before.Size.Height/2)) > 1 {
		t.Fatal("off-center loading indicator", ring, before)
	}
	close(f.gate)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:preview-loading") && !app.Exists("id:preview-retry") })
	if globalBounds(app.Find("id:preview-zoom")) != before {
		t.Fatal("loading indicator shifted image viewport")
	}
}
