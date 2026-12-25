package hubui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMarkdownPreviewModes(t *testing.T) {
	for _, layout := range []struct {
		name          string
		width, height core.Points
		env           core.Environment
	}{
		{"desktop-light", 1100, 800, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}},
		{"phone-dark", 320, 700, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: true}},
	} {
		t.Run(layout.name, func(t *testing.T) {
			source := "# Release notes\n\n**Important**\n\n    indented code\n\n" + strings.Repeat("A longer paragraph for reading and scrolling.\n\n", 50)
			f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte(source)}
			a := f.attachment()
			a["name"], a["mime"], a["kind"] = "Notes.md", "text/markdown", "file"
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s := newState(cx, f)
				s.target, s.selected = "remote", Object{"id": "fixture", "providerId": "codex-app"}
				return core.View{Style: fill, Children: []core.Node{
					button(cx, "open-notes", "Notes.md", nil, "outline", func() { s.openTextPreview(a, "") }),
					core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
				}}
			}, nsgotest.Size(layout.width, layout.height), nsgotest.Environment(layout.env), nsgotest.Measure())
			app.Press("id:open-notes")
			app.WaitFor("text:Release notes", 3*time.Second)
			toolbar := globalBounds(app.Find("id:text-preview-toolbar"))
			control := "id:text-preview-modes"
			if layout.width < compactBreakpoint {
				control = "id:text-preview-mode-menu"
				app.Find("id:text-preview-more")
				if app.Exists("id:text-preview-download") || app.Exists("id:text-preview-fullscreen") {
					t.Fatal("secondary actions are exposed on the narrow toolbar")
				}
			}
			modes := globalBounds(app.Find(control))
			if modes.Origin.X+modes.Size.Width/2 <= toolbar.Origin.X+toolbar.Size.Width/2 || modes.Origin.Y < toolbar.Origin.Y || modes.Origin.Y+modes.Size.Height > toolbar.Origin.Y+toolbar.Size.Height+1 {
				t.Fatalf("view controls not in the top right toolbar: %+v in %+v", modes, toolbar)
			}
			if app.Exists("id:text-preview-source") {
				t.Fatal("raw Markdown was visible before switching modes")
			}
			rendered := app.Find("id:text-preview-scroll").ID
			pressTextPreviewMode(app, "source")
			if got := app.Find("id:text-preview-source").Text; got != source || app.Exists("id:text-preview-scroll") {
				t.Fatal("source view did not show the original text alone")
			}
			pressTextPreviewMode(app, "split")
			left := globalBounds(app.Find("id:text-preview-source-scroll"))
			right := globalBounds(app.Find("id:text-preview-scroll"))
			if left.Size.Width <= 0 || right.Size.Width <= 0 || left.Origin.X+left.Size.Width > right.Origin.X || left.Origin.Y != right.Origin.Y {
				t.Fatalf("source and rendered Markdown are not side by side: %+v and %+v", left, right)
			}
			app.Screenshot("markdown-split-" + layout.name)
			app.Scroll("id:text-preview-source-scroll", 80)
			app.WaitUntil(time.Second, func() bool { return app.Find("id:text-preview-scroll").Offset.Y > 0 })
			leftOffset := app.Find("id:text-preview-source-scroll").Offset.Y
			app.Scroll("id:text-preview-scroll", 120)
			app.WaitUntil(time.Second, func() bool { return app.Find("id:text-preview-source-scroll").Offset.Y > leftOffset })
			app.Scroll("id:text-preview-scroll", -100000)
			app.WaitUntil(time.Second, func() bool {
				sourcePane := app.Find("id:text-preview-source-scroll")
				previewPane := app.Find("id:text-preview-scroll")
				sourceProgress := sourcePane.Offset.Y / (sourcePane.Content.Height - sourcePane.Bounds().Size.Height)
				previewProgress := previewPane.Offset.Y / (previewPane.Content.Height - previewPane.Bounds().Size.Height)
				delta := sourceProgress - previewProgress
				return sourcePane.Offset.Y < leftOffset && delta > -.01 && delta < .01
			})
			pressTextPreviewMode(app, "rendered")
			if app.Exists("id:text-preview-source") || app.Find("id:text-preview-scroll").ID != rendered || f.reads.Load() != 1 {
				t.Fatal("switching views replaced the reader or fetched the file again")
			}
			// Expanding to fullscreen must keep an opaque, unbordered reading surface.
			pressTextPreviewAction(app, "fullscreen")
			app.Settle()
			surface := app.Find("id:text-preview-surface")
			if surface.Style.Background == 0 || surface.Style.Background&0xff != 0xff || surface.Style.BorderWidth != 0 {
				t.Fatalf("fullscreen surface lost opaque background or carried a rim border: %+v", surface.Style)
			}
			bounds := globalBounds(surface)
			if bounds.Size.Width < layout.width-1 || bounds.Size.Height < layout.height-1 {
				t.Fatalf("fullscreen surface did not fill viewport (%gx%g): %+v", layout.width, layout.height, bounds)
			}
			app.Screenshot("markdown-fullscreen-" + layout.name)
			pressTextPreviewAction(app, "fullscreen")
			app.Settle()
			restored := app.Find("id:text-preview-surface")
			if restored.Style.Background == 0 || restored.Style.Background&0xff != 0xff {
				t.Fatalf("restored surface lost opaque background: %+v", restored.Style)
			}
		})
	}
}

func pressTextPreviewMode(app *nsgotest.App, mode string) {
	if app.Exists("id:text-preview-mode-menu") {
		app.Press("id:text-preview-mode-menu")
	}
	app.Press("id:text-preview-mode-" + mode)
}

func pressTextPreviewAction(app *nsgotest.App, action string) {
	if app.Exists("id:text-preview-more") {
		app.Press("id:text-preview-more")
	}
	app.Press("id:text-preview-" + action)
}

func TestEightMiBMarkdownLocalPreview(t *testing.T)  { testEightMiBPreview(t, true) }
func TestEightMiBMarkdownRemotePreview(t *testing.T) { testEightMiBPreview(t, false) }

func testEightMiBPreview(t *testing.T, local bool) {
	t.Helper()
	// Keep the title and edge beyond the ordinary code-row boundary.
	first := "# First heading\n\n```mermaid\nflowchart LR\n" + strings.Repeat("%% layout notes\n", 600) + "  accTitle: Full diagram\n  A --> B\n```\n\n"
	const last = "\n\n# Last heading"
	const size = 8 << 20
	paragraph := "## 工程笔记\n\n" + strings.Repeat("预览支持中文、English 和 **强调**。", 12) + "\n\n"
	room := size - len(first) - len(last)
	data := []byte(first + strings.Repeat(paragraph, room/len(paragraph)) + strings.Repeat("x", room%len(paragraph)) + last)
	f := &downloadFixture{demoAPI: newDemoAPI(), data: data}
	a := f.attachment()
	a["name"], a["mime"], a["kind"] = "Notes.md", "text/markdown", "file"
	target, file := "remote", ""
	if local {
		if isWeb() {
			t.Skip("native local filesystem")
		}
		target, file = "local", filepath.Join(t.TempDir(), "Notes.md")
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = target, Object{"id": "fixture", "providerId": "codex-app"}
		return core.View{Style: fill, Children: []core.Node{
			button(cx, "read-document", "Notes.md", nil, "outline", func() {
				if local {
					s.openLink(cx, Message{}, file)
				} else {
					s.openTextPreview(a, "")
				}
			}),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(390, 844), nsgotest.Measure())
	start := time.Now()
	app.Press("id:read-document")
	app.WaitFor("text:First heading", 15*time.Second)
	if canvas := app.Find("label:Full diagram"); canvas.Kind != nsgotest.KindCanvas || len(canvas.Ops) == 0 {
		t.Fatal("large file preview did not paint the complete diagram")
	}
	t.Logf("8 MiB click to first visible heading: %s", time.Since(start))
	if app.Exists("text:Last heading") {
		t.Fatal("rendered the last heading before scrolling")
	}
	app.Key("end")
	app.WaitFor("text:Last heading", 3*time.Second)
	pressTextPreviewMode(app, "source")
	app.Find("id:text-preview-source-scroll")
	app.Key("end")
	app.WaitFor("text:# Last heading", 3*time.Second)
	app.Key("home")
	app.WaitFor("text:# First heading", 3*time.Second)
	pressTextPreviewMode(app, "split")
	if offset := app.Find("id:text-preview-scroll").Offset.Y; offset > 1 {
		app.Scroll("id:text-preview-scroll", -offset)
	}
	app.Scroll("id:text-preview-source-scroll", 900)
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:text-preview-scroll").Offset.Y > 0 })
	if local && f.reads.Load() != 0 || !local && f.reads.Load() < 2 {
		t.Fatal("unexpected attachment read count", f.reads.Load())
	}
	app.Press("id:text-preview-close")
	if app.Exists("id:text-preview-source-scroll") || app.Exists("id:text-preview-scroll") {
		t.Fatal("large document did not close")
	}
}

func TestPreviewSizeAndTextBoundaries(t *testing.T) {
	const limit = 8 << 20
	s := &State{}
	a := Object{"kind": "file", "name": "notes.txt", "size": limit + 1}
	if _, err := s.readTextPreview(context.Background(), "remote", "agent", "session", textFilePreview{attachment: a}); !errors.Is(err, errTextPreviewSize) {
		t.Fatal(err)
	}
	a["size"] = limit
	if !previewableText(a) {
		t.Fatal("rejected 8 MiB text attachment")
	}
	p := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(p, []byte("text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, limit+1); err != nil {
		t.Fatal(err)
	}
	if _, err := readLocalPreview(p); !errors.Is(err, errTextPreviewSize) {
		t.Fatal(err)
	}
	text := strings.Repeat("中", 100000) + "\nend"
	d := preparePreviewDocument(text, false)
	if len(d.text) < 2 || strings.Join(d.text, "") != text {
		t.Fatal("long text lost content")
	}
	for _, part := range d.text {
		if !utf8.ValidString(part) {
			t.Fatal("split a UTF-8 character")
		}
	}
}
