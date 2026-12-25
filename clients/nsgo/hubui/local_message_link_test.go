//go:build !js

package hubui

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestLocalMessageImageLink(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "macos" {
		t.Skip("desktop gallery and file menu")
	}
	dir := t.TempDir()
	const name = "附件 #50%.png"
	path := filepath.Join(dir, name)
	photo := gridPhotoPNG(t, 480, 260)
	if err := os.WriteFile(path, photo, 0600); err != nil {
		t.Fatal(err)
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.target, s.selected = "local", Object{"providerId": "codex", "id": "fixture", "cwd": dir}
		m := Message{ID: "test", Role: "assistant", Text: "请查看 [设计稿](./附件%20%2350%25.png) 和 [说明](notes.txt)。"}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(50)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(780, 540), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	const trigger = "text:设计稿"
	app.Press(trigger)
	app.WaitFor("id:preview-image", 2*time.Second)
	if !bytes.Equal(app.Find("id:preview-image").Image.Source.Data, photo) || len(app.RevealedFiles) != 0 || len(app.OpenedURLs) != 0 {
		t.Fatal("local file click did not open the original in the gallery")
	}
	app.Settle()
	app.Screenshot("local-file-photo")
	app.Press("id:preview-close")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:image-preview") })
	app.Settle()
	app.Hover(trigger)
	app.RightClick(trigger)
	app.WaitFor("id:message-reveal-file", time.Second)
	app.WaitFor("id:message-copy-path", time.Second)
	if app.Exists("id:message-open-browser") || app.Exists("id:image-preview") {
		t.Fatal("incorrect file menu")
	}
	app.Settle()
	app.Screenshot("local-file-menu")
	if nsgotest.Target() != "" {
		app.Key("Escape")
		app.Settle()
		return
	}
	app.Press("id:message-copy-path")
	if app.Clipboard != path || s.noticeGeneration != 0 {
		t.Fatalf("copied %q, want %q without a notice, got %q", app.Clipboard, path, s.notice)
	}
	app.Settle()
	app.RightClick(trigger)
	app.Press("id:message-reveal-file")
	app.WaitUntil(time.Second, func() bool { return len(app.RevealedFiles) == 1 })
	if app.RevealedFiles[0] != path {
		t.Fatal("wrong revealed file", app.RevealedFiles)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("Live text"), 0600); err != nil {
		t.Fatal(err)
	}
	app.Settle()
	app.Press("text:说明")
	app.WaitFor("text:Live text", time.Second)
}

func TestLocalFileActionLabels(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulated desktop environments")
	}
	for platform, want := range map[core.OS]string{core.OSMacOS: "在 Finder 中打开", core.OSWindows: "在文件资源管理器中打开", core.OSLinux: "在文件管理器中打开"} {
		t.Run(string(platform), func(t *testing.T) {
			dir := t.TempDir()
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s := newState(cx, newDemoAPI())
				s.target, s.selected = "local", Object{"cwd": dir, "id": "fixture"}
				m := Message{ID: "doc", Role: "assistant", Text: "[查看资料](docs.zip)", Attachments: []Object{{"id": "doc", "kind": "file", "source": "docs.zip", "name": "docs.zip", "state": "ready"}}}
				return s.message(cx, func() Message { return m })
			}, nsgotest.Size(760, 500), nsgotest.Environment(core.Environment{OS: platform, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
			app.Hover("id:attachment-doc")
			if got := app.Find("id:reveal-doc").Props.Label; got != want {
				t.Errorf("card label %q, want %q", got, want)
			}
			app.RightClick("id:attachment-doc")
			app.WaitFor("text:"+want, time.Second)
			app.Key("Escape")
			app.Settle()
			app.RightClick("text:查看资料")
			if got := app.Find("id:message-reveal-file").Props.Label; got != want {
				t.Errorf("file menu label %q, want %q", got, want)
			}
		})
	}
}

func TestLocalImageLinkUsesLiveThenArchivedPhoto(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("isolated controller gallery")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "live.png")
	live := gridPhotoPNG(t, 120, 80)
	if err := os.WriteFile(file, live, 0600); err != nil {
		t.Fatal(err)
	}
	f := &downloadFixture{demoAPI: newDemoAPI(), data: gridPhotoPNG(t, 80, 120)}
	a := f.attachment()
	a["kind"], a["name"], a["source"], a["mime"], a["inline"] = "image", "live.png", "live.png", "image/png", true
	m := Message{ID: "photo", Role: "assistant", Text: "[查看原图](live.png)", Attachments: []Object{{"id": "other", "kind": "image", "inline": true}, a}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.target, s.selected = "local", Object{"id": "fixture", "providerId": "codex", "cwd": dir}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(720, 560), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	for i, want := range [][]byte{live, f.data} {
		if i == 1 {
			app.Press("id:preview-close")
			app.Settle()
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		app.Press("text:查看原图")
		app.WaitFor("id:preview-image", time.Second)
		app.WaitUntil(time.Second, func() bool { return bytes.Equal(app.Find("id:preview-image").Image.Source.Data, want) })
		if s.previewIndex.GetUntracked() != 1 || len(s.preview) != 2 || a["localData"] != nil || f.reads.Load() != int32(i) {
			t.Fatal("image gallery duplicated the selected link, modified the message or read the wrong source")
		}
	}
}
