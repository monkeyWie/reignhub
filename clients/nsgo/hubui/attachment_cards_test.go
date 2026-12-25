package hubui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func attachmentCardsFixture(t *testing.T, dark bool) (*nsgotest.App, *State, *downloadFixture) {
	return attachmentCardsRoleFixture(t, dark, "assistant")
}

func attachmentCardsRoleFixture(t *testing.T, dark bool, role string, options ...nsgotest.Option) (*nsgotest.App, *State, *downloadFixture) {
	t.Helper()
	landscape := gridPhotoPNG(t, 80, 60)
	portrait := gridPhotoPNG(t, 60, 80)
	f := &downloadFixture{demoAPI: newDemoAPI(), data: landscape, gate: make(chan struct{})}
	var s *State
	opts := append([]nsgotest.Option{nsgotest.Size(820, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: dark, Locale: "zh-CN"})}, options...)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { done("fixture", nil) }
		s.applyColors()
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		attachments := []Object{}
		names := []string{"", "", strings.Repeat("long-filename-", 12) + ".apk", "SHA256SUMS", "reignhub-1.0.0-rc.5-web.zip", "reignhub-web-worker-1.0.0-rc.5.tar.gz", "0001_initial.sql"}
		for i, name := range names {
			a := f.attachment()
			a["id"], a["source"], a["kind"] = fmt.Sprint(i), fmt.Sprintf("attachment://fixture/%d", i), "file"
			a["name"] = name
			if i < 2 {
				a["kind"], a["name"] = "image", fmt.Sprintf("photo-%d.png", i)
				a["width"], a["height"] = 80, 60
				s.images[s.imageKey(a, false)] = landscape
			}
			if i == 1 {
				a["name"] = strings.Repeat("原图文件名", 14) + ".png"
				a["width"], a["height"], a["sha256"] = 60, 80, hashBytes(portrait)
				s.images[s.imageKey(a, false)] = portrait
			}
			if i == 4 {
				a["inline"] = true
			}
			attachments = append(attachments, a)
		}
		m := Message{ID: "cards", Role: role, Text: "Attachments", Attachments: attachments}
		// The fixture parent accepts clicks so browser tests can exercise a
		// real pointer activation on otherwise noninteractive file content.
		return core.View{Style: fill, OnPress: func(core.PressEvent) {}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			s.downloadButton(cx),
			core.Scroll{TestID: "fixture-transcript", Style: fill, Children: []core.Node{s.message(cx, func() Message { return m })}},
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, opts...)
	return app, s, f
}

func gridPhotoPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(30 + 150*x/w), uint8(100 + 100*y/h), 130, 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestAttachmentCardsSeparatePreviewDownloadAndUnsupportedFiles(t *testing.T) {
	app, s, f := attachmentCardsFixture(t, false)
	app.WaitFor("id:download-4", time.Second) // Inline files still have a download action.
	app.Press("id:attachment-name-2")
	app.Settle()
	if app.Exists("id:image-preview") || app.Exists("id:remove-download") || f.reads.Load() != 0 {
		t.Fatal("unsupported file activation started preview or download")
	}
	if app.Find("id:attachment-2").Props.Role == core.RoleButton {
		t.Fatal("unsupported preview advertised an interactive card")
	}
	app.Press("id:image-0")
	app.WaitFor("id:image-preview", time.Second)
	if app.Exists("id:remove-download") || f.reads.Load() != 0 {
		t.Fatal("image preview started a download")
	}
	app.Press("id:preview-close")
	for _, id := range []string{"0", "2", "4"} {
		if nsgotest.Target() == "macos" {
			// Native automation cannot reliably focus hidden contextual controls;
			// exercise the secondary-click route here and the icon in the browser.
			app.RightClick("id:attachment-" + id)
			app.Press("id:attachment-download-action")
		} else {
			app.Focus("id:download-" + id)
			app.Press("id:download-" + id)
		}
		app.Press("id:downloads")
		app.WaitFor("id:remove-download", time.Second)
		if app.Exists("id:image-preview") {
			t.Fatal("download activation also opened image preview")
		}
		app.Press("id:remove-download")
		app.Key("escape")
		app.Settle()
	}
	app.Post(func() {
		s.cx.Post(func() {
			s.openLink(s.cx, Message{Attachments: []Object{{"id": "2", "kind": "file", "source": "attachment://file", "state": "ready", "name": "file"}}}, "attachment://file")
		})
	})
	app.Settle()
	if len(s.downloads.tasks.GetUntracked()) != 1 {
		t.Fatal("explicit remote attachment link did not start download")
	}
}

func TestAttachmentContextualDownloadAgentLight(t *testing.T) {
	testAttachmentContextualDownload(t, "assistant", false)
}
func TestAttachmentContextualDownloadAgentDark(t *testing.T) {
	testAttachmentContextualDownload(t, "assistant", true)
}
func TestAttachmentContextualDownloadUserLight(t *testing.T) {
	testAttachmentContextualDownload(t, "user", false)
}
func TestAttachmentContextualDownloadUserDark(t *testing.T) {
	testAttachmentContextualDownload(t, "user", true)
}

func testAttachmentContextualDownload(t *testing.T, role string, dark bool) {
	if nsgotest.Target() == "macos" {
		t.Skip("native harness hover is unreliable; browser exercises pointer behavior")
	}
	app, _, _ := attachmentCardsRoleFixture(t, dark, role)
	for _, id := range []string{"0", "2"} {
		actions, icon := "id:attachment-actions-"+id, "id:download-"+id
		if app.Find(actions).Style.Opacity != 0 {
			t.Fatal("download action is visible before hover/focus")
		}
		before := globalBounds(app.Find("id:attachment-" + id))
		app.Hover("id:attachment-" + id)
		app.WaitUntil(time.Second, func() bool { return app.Find(actions).Style.Opacity > .5 })
		colors := func() []core.Color {
			var result []core.Color
			for _, op := range app.Find(icon).Children[0].Ops {
				if op.Color != 0 {
					result = append(result, op.Color)
				}
			}
			return result
		}
		muted := colors()
		app.Hover(icon)
		app.Advance(500 * time.Millisecond)
		app.WaitUntil(time.Second, func() bool { return !slices.Equal(colors(), muted) })
		if app.Find(icon).Style.Background != 0 || globalBounds(app.Find("id:attachment-"+id)) != before {
			t.Fatal("download hover added an icon background or shifted the card")
		}
		if id == "0" {
			app.WaitFor("text:下载 photo-0.png", time.Second)
			app.Screenshot(fmt.Sprintf("attachment-download-hover-%s-dark-%t", role, dark))
		}
		app.Press(icon)
		app.Press("id:downloads")
		app.WaitFor("id:remove-download", time.Second)
		if app.Exists("id:image-preview") {
			t.Fatal("download action also opened the preview")
		}
		app.Press("id:remove-download")
		app.Key("escape")
		app.Settle()
		app.HoverOut()
	}
	app.RightClick("id:attachment-0")
	app.WaitFor("id:attachment-download-action", time.Second)
	app.Press("id:attachment-download-action")
	app.Press("id:downloads")
	app.WaitFor("id:remove-download", time.Second)
	if app.Exists("id:image-preview") {
		t.Fatal("secondary click opened preview")
	}
	app.Press("id:remove-download")
	app.Key("escape")
	app.Settle()
}

func TestAttachmentDownloadTouchMenu(t *testing.T) {
	switch nsgotest.Target() {
	case "", "android", "ios_simulator":
	default:
		t.Skip("checks phone attachment actions")
	}
	for _, role := range []string{"assistant", "user"} {
		t.Run(role, func(t *testing.T) {
			app, s, _ := attachmentCardsRoleFixture(t, false, role, nsgotest.Size(320, 800), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
			app.Press("id:attachment-2")
			app.WaitFor("id:attachment-download-action", time.Second)
			full := app.Find("id:attachment-full-name")
			if full.Text != strings.Repeat("long-filename-", 12)+".apk" || full.Bounds().Size.Height < 2*18 || len(s.downloads.tasks.GetUntracked()) != 0 {
				t.Fatal("file menu did not wrap the full name above its download action", full.Bounds(), full.Text)
			}
			app.Screenshot("phone-attachment-menu-" + role)
			app.Press("id:attachment-download-action")
			app.WaitUntil(time.Second, func() bool {
				return len(s.downloads.tasks.GetUntracked()) == 1 && !app.Exists("id:attachment-download-action")
			})
			app.Press("id:attachment-1")
			app.WaitFor("id:image-preview", time.Second)
			fullImage := app.Find("id:preview-filename")
			if fullImage.Text != strings.Repeat("原图文件名", 14)+".png" || fullImage.Bounds().Size.Height < 36 || app.Exists("id:attachment-download-action") {
				t.Fatal("preview did not show the full selected image name", fullImage.Bounds(), fullImage.Text)
			}
			if s.previewIndex.GetUntracked() != 1 || len(s.downloads.tasks.GetUntracked()) != 1 {
				t.Fatal("preview selected the wrong image or started another transfer")
			}
			app.Press("id:preview-previous")
			app.WaitFor("text:photo-0.png", time.Second)
			title := globalBounds(app.Find("id:preview-filename"))
			toolbar := globalBounds(app.Find("id:preview-toolbar"))
			download := globalBounds(app.Find("id:preview-download"))
			dx := title.Origin.X + title.Size.Width/2 - (toolbar.Origin.X + toolbar.Size.Width/2)
			dy := title.Origin.Y + title.Size.Height/2 - (download.Origin.Y + download.Size.Height/2)
			if math.Abs(float64(dx)) > 1 || math.Abs(float64(dy)) > 1 || title.Origin.X+title.Size.Width > download.Origin.X {
				t.Fatal("preview filename should be centered above the image between the toolbar controls", title, toolbar, download)
			}
		})
	}
}

func TestPhoneArchiveActionSheetLight(t *testing.T) { testPhoneArchiveActionSheet(t, "light") }
func TestPhoneArchiveActionSheetDark(t *testing.T)  { testPhoneArchiveActionSheet(t, "dark") }

func testPhoneArchiveActionSheet(t *testing.T, mode string) {
	switch nsgotest.Target() {
	case "", "android", "ios_simulator":
	default:
		t.Skip("phone sheet")
	}
	const name = "cat-kingdom-1.0.1.zip"
	var bottomInset core.Points
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		bottomInset = core.Insets(cx).Bottom
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.setAppearance(mode)
		cx.SetLocale("zh-Hans")
		s.target, s.selected = "fixture", Object{"id": "archive", "providerId": "codex-app"}
		m := Message{ID: "export", Role: "assistant", Text: "《猫咪王国》1.0.1 已打包，可以下载到手机上试玩。", Attachments: []Object{{"id": "zip", "kind": "file", "state": "ready", "source": "attachment://archive", "name": name, "size": 2_460_120}}}
		return core.View{Style: fill.Merge(core.Style{Padding: core.Symmetric(40, 18)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.message(cx, func() Message { return m })}}
	}, nsgotest.Size(360, 780), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Press("id:attachment-zip")
	app.WaitFor("id:attachment-download-action", time.Second)
	app.Advance(350 * time.Millisecond)
	full := app.Find("id:attachment-full-name")
	action := app.Find("id:attachment-download-action")
	if full.Text != name || action.Props.Label != "下载文件" || action.Bounds().Size.Height < 44 {
		t.Fatal("file sheet did not expose its file and primary action", full.Text, action.Props.Label, action.Bounds())
	}
	panel, button := globalBounds(app.Find("id:attachment-sheet")), globalBounds(action)
	gap := panel.Origin.Y + panel.Size.Height - button.Origin.Y - button.Size.Height
	if math.Abs(float64(gap-max(8, bottomInset))) > 1 {
		t.Fatalf("bottom gap %g, system inset %g", gap, bottomInset)
	}
	app.Screenshot("archive-sheet-" + mode)
}

func TestDesktopAttachmentRevealsFullName(t *testing.T) {
	app, _, _ := attachmentCardsFixture(t, false)
	name := strings.Repeat("long-filename-", 12) + ".apk"
	// The macOS driver's synthetic hover can miss AppKit tracking areas.
	// Exercise its native context menu and check hover in the browser.
	if nsgotest.Target() != "macos" {
		app.Hover("id:attachment-2")
		app.Advance(500 * time.Millisecond)
		app.WaitFor("id:attachment-full-name", time.Second)
		full := app.Find("id:attachment-full-name")
		if full.Text != name || full.Bounds().Size.Height < 36 {
			t.Fatal("hover did not expose the wrapped filename", full.Text, full.Bounds())
		}
	}
	app.RightClick("id:attachment-2")
	app.WaitFor("role:menu >> id:attachment-full-name", time.Second)
	if got := app.Find("role:menu >> id:attachment-full-name"); got.Text != name || got.Bounds().Size.Height < 36 {
		t.Fatal("secondary click clipped the full name")
	}
}

func TestDesktopFileCaptionUsesAvailableWidth(t *testing.T) {
	switch nsgotest.Target() {
	case "", "macos", "windows", "linux", "web":
	default:
		t.Skip("desktop attachment actions")
	}
	const name = "月度数据反馈事件分析报告.csv"
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.target = "local"
		s.applyColors()
		m := Message{ID: "upload", Role: "user", Attachments: []Object{
			{"id": "csv", "kind": "file", "state": "ready", "name": name},
			{"id": "short", "kind": "file", "state": "ready", "name": "a"},
		}}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(16)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			button(cx, "outside", "Files", nil, "ghost", nil),
			s.message(cx, func() Message { return m }),
		}}
	}, nsgotest.Size(820, 300), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Focus("id:outside")
	app.Hover("id:outside")
	card := app.Find("id:attachment-csv").Bounds()
	if card.Size.Width >= 250 {
		t.Fatalf("filename card retained a fixed width: %v", card)
	}
	caption := func() core.Bounds { return app.Find("id:attachment-name-csv").Bounds() }
	right := func(b core.Bounds) core.Points { return b.Origin.X + b.Size.Width }
	checkResting := func() {
		t.Helper()
		gap := right(card) - right(caption())
		if gap < 8 || gap > 12 {
			t.Fatalf("resting filename leaves %g points at the trailing edge", gap)
		}
	}
	checkResting()
	app.Screenshot("attachment-filename-resting")
	checkActions := func() {
		t.Helper()
		actions := app.Find("id:attachment-actions-csv").Bounds()
		gap := actions.Origin.X - right(caption())
		if app.Find("id:attachment-csv").Bounds() != card || gap < 2 || gap > 10 {
			t.Fatalf("visible actions and filename do not fit the card: caption=%v actions=%v", caption(), actions)
		}
	}
	if nsgotest.Target() != "macos" {
		app.Hover("id:attachment-csv")
		checkActions()
		app.Hover("id:outside")
		checkResting()
	}
	app.Focus("id:download-csv")
	checkActions()
	app.Focus("id:outside")
	checkResting()
	short := app.Find("id:attachment-short").Bounds()
	if short.Size.Width >= 70 {
		t.Fatalf("one-letter filename reserves space for actions at rest: %v", short)
	}
	app.Focus("id:download-short")
	active := app.Find("id:attachment-short").Bounds()
	actions := app.Find("id:attachment-actions-short").Bounds()
	if actions.Origin.X < active.Origin.X || right(actions) > right(active) || app.Find("id:attachment-name-short").Bounds().Size.Width < 1 {
		t.Fatalf("tiny attachment clipped its controls or text: card=%v actions=%v", active, actions)
	}
	app.Focus("id:outside")
	if app.Find("id:attachment-short").Bounds() != short {
		t.Fatal("tiny attachment did not return to its content width")
	}
}

func TestTouchAttachmentCaptionUsesCardWidth(t *testing.T) {
	switch nsgotest.Target() {
	case "", "android", "ios_simulator":
	default:
		t.Skip("checks the touch layout")
	}
	app, _, _ := attachmentCardsRoleFixture(t, false, "assistant", nsgotest.Size(360, 800),
		nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	if app.Exists("id:attachment-name-0") {
		t.Fatal("thumbnail displayed a filename")
	}
	app.ScrollTo("id:fixture-transcript", core.Point{Y: 700})
	app.Settle()
	for _, id := range []string{"2", "4"} {
		card := app.Find("id:attachment-" + id).Bounds()
		caption := app.Find("id:attachment-name-" + id).Bounds()
		inset := card.Origin.X + card.Size.Width - caption.Origin.X - caption.Size.Width
		if inset < 8 || inset > 12 {
			t.Errorf("attachment %s leaves %g points after its caption", id, inset)
		}
	}
}

func TestAttachmentCardsWrapToFitLight(t *testing.T) { testAttachmentCardsWrap(t, false) }
func TestAttachmentCardsWrapToFitDark(t *testing.T)  { testAttachmentCardsWrap(t, true) }

func testAttachmentCardsWrap(t *testing.T, dark bool) {
	app, s, _ := attachmentCardsFixture(t, dark)
	imageID := app.Find("role:image photo-0.png").ID
	fileID := app.Find("id:attachment-2").ID
	for step, width := range []core.Points{820, 796, 795, 528, 527, 320, 170, 820} {
		if nsgotest.Target() == "" || nsgotest.Target() == "web" {
			app.Resize(width, 1500)
		}
		app.Settle()
		grid := globalBounds(app.Find("id:attachments-cards"))
		lastImage := globalBounds(app.Find("id:attachment-1"))
		firstFile := globalBounds(app.Find("id:attachment-2"))
		nextX, nextY := grid.Origin.X, firstFile.Origin.Y
		if nextY < lastImage.Origin.Y+lastImage.Size.Height {
			t.Fatal("files overlap the image strip")
		}
		for i := range 7 {
			card := globalBounds(app.Find("id:attachment-" + fmt.Sprint(i)))
			if card.Size.Width <= 0 || card.Origin.X < grid.Origin.X-.5 || card.Origin.X+card.Size.Width > grid.Origin.X+grid.Size.Width+.5 {
				t.Fatalf("card overflow at width %g: gallery=%v card=%v", width, grid, card)
			}
			if i < 2 && app.Exists("id:attachment-name-"+fmt.Sprint(i)) {
				t.Fatal("thumbnail displayed a filename")
			}
			if i < 2 {
				img := app.Find("id:attachment-" + fmt.Sprint(i) + " >> role:image").Bounds().Size
				side := min(core.Points(88), grid.Size.Width)
				if math.Abs(float64(card.Size.Width-side)) > 1 || math.Abs(float64(card.Size.Height-side)) > 1 ||
					math.Abs(float64(img.Width-img.Height)) > 1 {
					t.Fatalf("photo %d at width %g: card %v, image %v, expected square of side %g", i, width, card, img, side)
				}
				if i == 1 {
					first := globalBounds(app.Find("id:attachment-0"))
					wrap := grid.Size.Width < 2*side+8
					if wrap && card.Origin.Y < first.Origin.Y+first.Size.Height || !wrap && (card.Origin.Y != first.Origin.Y || math.Abs(float64(card.Origin.X-first.Origin.X-side-8)) > 1) {
						t.Fatalf("image grid order at width %g: %v, %v", width, first, card)
					}
				}
			}
			if i >= 2 {
				if nextX+card.Size.Width > grid.Origin.X+grid.Size.Width+1 {
					nextX, nextY = grid.Origin.X, nextY+firstFile.Size.Height+8
				}
				maxWidth := min(core.Points(260), grid.Size.Width)
				if math.Abs(float64(card.Origin.X-nextX)) > 1 || math.Abs(float64(card.Origin.Y-nextY)) > 1 || card.Size.Width > maxWidth+1 {
					t.Fatalf("file %d at %v, want (%g, %g) within %g", i, card, nextX, nextY, maxWidth)
				}
				if i == 2 && math.Abs(float64(card.Size.Width-maxWidth)) > 1 || i == 3 && card.Size.Width >= maxWidth-1 {
					t.Fatalf("file %d did not fit its name at width %g: %v", i, grid.Size.Width, card)
				}
				nextX += card.Size.Width + 8
			}
			if s.cx.Env().Desktop() {
				download := globalBounds(app.Find("id:download-" + fmt.Sprint(i)))
				if download.Origin.X < card.Origin.X || download.Origin.X+download.Size.Width > card.Origin.X+card.Size.Width+.5 {
					t.Fatalf("download control clipped at width %g", width)
				}
			}
		}
		if app.Find("id:attachment-2").ID != fileID || app.Find("role:image photo-0.png").ID != imageID {
			t.Fatal("resizing remounted the attachment or decoded image")
		}
		if width == 320 || step == 0 {
			app.Screenshot(fmt.Sprintf("attachment-cards-%g-dark-%t", width, dark))
		}
	}
}

func TestPhotoFillsSquareWithCenteredCrop(t *testing.T) {
	if nsgotest.Target() == "" {
		t.Skip("checks the pixels drawn by the platform renderer")
	}
	app, _, _ := attachmentCardsRoleFixture(t, false, "user")
	// The encoded gradient identifies which source pixel was sampled after cropping.
	app.WaitUntil(3*time.Second, func() bool {
		frame := app.Capture()
		if pixels, ok := frame.(*image.NRGBA); ok && nsgotest.Target() == "macos" && len(bytes.Trim(pixels.Pix, "\x00")) == 0 {
			t.Skip("macOS test window capture returned a fully transparent frame")
		}
		root := app.Find("id:attachments-cards")
		for root.Parent != nil {
			root = root.Parent
		}
		sx := float64(frame.Bounds().Dx()) / float64(root.Frame.Size.Width)
		sy := float64(frame.Bounds().Dy()) / float64(root.Frame.Size.Height)
		for i := range 2 {
			b := globalBounds(app.Find(fmt.Sprintf("id:attachment-%d >> role:image", i)))
			painted := func(fx, fy float64) bool {
				x := (float64(b.Origin.X) + fx*float64(b.Size.Width)) * sx
				y := (float64(b.Origin.Y) + fy*float64(b.Size.Height)) * sy
				r, g, blue, _ := frame.At(int(x), int(y)).RGBA()
				if i == 0 {
					fx = .125 + .75*fx
				} else {
					fy = .125 + .75*fy
				}
				return math.Abs(float64(r>>8)-(30+150*fx)) < 6 && math.Abs(float64(g>>8)-(100+100*fy)) < 6 && blue>>8 >= 126 && blue>>8 <= 134
			}
			for _, fraction := range []float64{.10, .15, .50, .85, .90} {
				if !painted(fraction, .5) || !painted(.5, fraction) {
					return false
				}
			}
		}
		return true
	})
}

func TestUserMessageAttachmentPlacement(t *testing.T) { testMessageAttachmentPlacement(t, "user") }
func TestAgentMessageAttachmentPlacement(t *testing.T) {
	testMessageAttachmentPlacement(t, "assistant")
}
func testMessageAttachmentPlacement(t *testing.T, role string) {
	app, _, _ := attachmentCardsRoleFixture(t, false, role)
	for _, width := range []core.Points{820, 320} {
		if nsgotest.Target() == "" || nsgotest.Target() == "web" {
			app.Resize(width, 900)
		}
		app.Settle()
		if app.Find("id:attachment-0 >> role:image").Image.ResizeMode != core.Cover {
			t.Fatal("message thumbnail does not fill the square")
		}
		body := globalBounds(app.Find("id:message-body-cards"))
		image := globalBounds(app.Find("id:attachment-0"))
		file := globalBounds(app.Find("id:attachment-2"))
		if role == "user" {
			if image.Origin.Y+image.Size.Height > body.Origin.Y+.5 || image.Size.Width > 89 || image.Size.Height != image.Size.Width {
				t.Fatalf("user image is not a compact preview above the bubble: %v %v", image, body)
			}
			lastFile := globalBounds(app.Find("id:attachment-6"))
			if file.Origin.Y < image.Origin.Y+image.Size.Height || lastFile.Origin.Y+lastFile.Size.Height > body.Origin.Y ||
				math.Abs(float64(lastFile.Origin.X+lastFile.Size.Width-body.Origin.X-body.Size.Width)) > 1 {
				t.Fatalf("sent files must sit between photos and text and end at the bubble edge: %v %v %v", image, lastFile, body)
			}
			images := globalBounds(app.Find("id:user-images-cards"))
			last := globalBounds(app.Find("id:attachment-1"))
			if last.Size != image.Size || math.Abs(float64(last.Origin.X+last.Size.Width-images.Origin.X-images.Size.Width)) > 1 {
				t.Fatal("user previews are not right aligned")
			}
		} else if image.Origin.Y < body.Origin.Y+body.Size.Height || file.Origin.Y < image.Origin.Y+image.Size.Height {
			t.Fatal("Agent text must precede its images and file attachments")
		}
		app.Screenshot(fmt.Sprintf("message-attachments-%s-%g", role, width))
	}
}

func TestMobilePhotoStripsScrollThroughLastImage(t *testing.T) {
	var state *State
	var photo bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := range img.Pix {
		img.Pix[i] = [...]byte{38, 135, 99, 255}[i%4]
	}
	if err := png.Encode(&photo, img); err != nil {
		t.Fatal(err)
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		state = newState(cx, newDemoAPI())
		m := Message{ID: "photos", Role: "user", Text: "Photos"}
		for i := range 8 {
			name := fmt.Sprintf("photo-%d.png", i)
			state.uploads = append(state.uploads, &Upload{Name: name, MIME: "image/png", Status: "ready", Data: photo.Bytes()})
			a := Object{"id": fmt.Sprint(i), "name": name, "kind": "image", "source": "attachment://" + name}
			state.images[state.imageKey(a, false)] = photo.Bytes()
			m.Attachments = append(m.Attachments, a)
		}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(16)}), Children: []core.Node{state.uploadPreviews(cx), state.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return state.dialogView(cx, state.dialog.Get()) })}}
	}, nsgotest.Size(320, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	for _, strip := range []struct {
		list, first, last string
		size              core.Points
	}{
		{"upload-previews", "upload-photo-0.png", "upload-photo-7.png", touchDraftImageSize + 2*uploadRingSpace},
		{"user-images-photos", "attachment-0", "attachment-7", 88},
	} {
		id := "id:" + strip.list
		v := app.Find(id)
		first, last := app.Find("id:"+strip.first).Bounds(), app.Find("id:"+strip.last).Bounds()
		if first.Size.Width != strip.size || last.Size.Width != strip.size || first.Origin.Y != last.Origin.Y || v.Content.Width <= v.Bounds().Size.Width || first.Origin.X < v.Bounds().Origin.X-1 {
			t.Fatalf("strip %s wrapped, shrank or clipped its first image: %v %v viewport=%v content=%v", id, first, last, v.Bounds(), v.Content)
		}
		for range 4 {
			w := v.Bounds().Size.Width
			app.DragAt(id, core.Point{X: w - 14, Y: 32}, core.Point{X: -w / 2}, core.Point{X: 24 - w})
			app.Advance(200 * time.Millisecond)
		}
		app.WaitUntil(time.Second, func() bool {
			v := app.Find(id)
			last := app.Find("id:" + strip.last).Bounds()
			return v.Offset.X > 0 && last.Origin.X+last.Size.Width <= v.Bounds().Origin.X+v.Bounds().Size.Width+1
		})
	}
	app.Screenshot("phone-photo-strips")
	app.Press("id:attachment-7")
	app.WaitFor("id:image-preview", time.Second)
	if state.previewIndex.GetUntracked() != 7 {
		t.Fatal("scrolled thumbnail opened wrong photo")
	}
}

func TestInlineImagesAppearWhenHistoryResolvesAttachments(t *testing.T) {
	photo := gridPhotoPNG(t, 60, 40)
	f := &downloadFixture{demoAPI: newDemoAPI(), data: photo}
	var publish func()
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		m := Message{ID: "reply", Role: "assistant"}
		var attachments []Object
		for i := 1; i <= 3; i++ {
			name := fmt.Sprintf("landscape-%d.png", i)
			path := "/artifacts/thread/illustrations/" + name
			m.Text += fmt.Sprintf("**Scene %d**  \n![Scene %d](%s)\n\n", i, i, path)
			a := f.attachment()
			a["id"], a["name"], a["kind"], a["mime"], a["source"], a["inline"] = name, name, "image", "image/png", path, true
			attachments = append(attachments, a)
		}
		reply := core.NewSignalFunc(cx, m, nil)
		publish = func() { cx.Post(func() { m.Attachments = attachments; reply.Set(m) }) }
		return core.View{Style: fill, Children: []core.Node{
			core.Scroll{Style: fill, Children: []core.Node{s.message(cx, reply.Get)}},
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(390, 820), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Find("text:Scene 1 >> nth=1")
	publish()
	for i := 1; i <= 3; i++ {
		selector := fmt.Sprintf("role:image landscape-%d.png", i)
		app.WaitFor(selector, 2*time.Second)
		app.WaitUntil(2*time.Second, func() bool {
			im := app.Find(selector)
			return im.Frame.Size.Width >= 86 && im.Frame.Size.Width <= 88 && im.Frame.Size.Width == im.Frame.Size.Height && bytes.Equal(im.Image.Source.Data, photo)
		})
	}
	app.Press("id:attachment-landscape-1.png")
	app.WaitFor("id:image-preview", time.Second)
	app.Find("text:1 / 3")
	// Native targets use the device's actual idiom; the in-process fixture
	// above uses a phone. Only touch fullscreen hides the gallery controls.
	if target := nsgotest.Target(); target == "" || target == "android" || target == "ios_simulator" {
		app.Press("id:preview-fullscreen")
		if app.Exists("id:preview-next") || app.Exists("text:1 / 3") {
			t.Fatal("immersive photo exposed gallery controls")
		}
		tapPhoto(app)
	}
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:preview-next").WindowFrame().Size.Width > 0
	})
	app.Press("id:preview-next")
	app.WaitFor("text:2 / 3", 2*time.Second)
	app.Press("id:preview-previous")
	app.WaitFor("text:1 / 3", 2*time.Second)
}

func TestUploadedFileWithoutTextAlignsWithSender(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		m := Message{ID: "upload", Role: "user", Attachments: []Object{{"id": "csv", "kind": "file", "name": "域名汇总.csv", "state": "ready"}}}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(12)}), Children: []core.Node{s.message(cx, func() Message { return m })}}
	}, nsgotest.Size(320, 640), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	owner := globalBounds(app.Find("id:message-upload"))
	file := globalBounds(app.Find("id:attachment-csv"))
	if app.Exists("id:message-body-upload") || file.Origin.X < owner.Origin.X || file.Size.Width <= 0 || math.Abs(float64(file.Origin.X+file.Size.Width-owner.Origin.X-owner.Size.Width)) > 1 {
		t.Fatalf("attachment-only message layout: message=%v file=%v", owner, file)
	}
}
