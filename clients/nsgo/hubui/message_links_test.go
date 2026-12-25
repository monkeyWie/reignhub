package hubui

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type archivePathFixture struct {
	*downloadFixture
	path string
}

func (f *archivePathFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "host.attachment.path" {
		if target != "local" || str(r, "provider") != "codex" || str(r, "session") != "fixture" || str(object(r["params"]), "id") != "report" {
			return nil, fmt.Errorf("wrong attachment scope")
		}
		return f.path, nil
	}
	return f.downloadFixture.Call(ctx, method, p, target, r)
}

func TestLocalMessageAttachmentFolder(t *testing.T) {
	if nsgotest.Target() != "" || isWeb() {
		t.Skip("isolated file-manager inspection")
	}
	name := "report #20%.md"
	source, saved := filepath.Join(t.TempDir(), name), filepath.Join(t.TempDir(), name)
	for _, path := range []string{source, saved} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := &archivePathFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI()}, path: saved}
	for _, target := range []string{"remote", "local"} {
		var s *State
		app := startRenderedView(t, func(cx *core.Scope) core.Node {
			cx.SetTheme(core.DefaultTheme())
			s = newState(cx, f)
			s.target, s.selected = target, Object{"providerId": "codex", "id": "fixture", "cwd": filepath.Dir(source)}
			a := Object{"id": "report", "name": name, "source": source, "state": "ready", "kind": "file"}
			return s.message(cx, func() Message { return Message{ID: "fixture", Role: "assistant", Attachments: []Object{a}} })
		}, nsgotest.Size(550, 400), nsgotest.Measure(), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
		app.Hover("id:attachment-report")
		if target == "remote" {
			if app.Exists("id:reveal-report") || !app.Exists("id:download-report") {
				t.Fatal("remote attachment advertised the wrong actions")
			}
			continue
		}
		left, right := globalBounds(app.Find("id:reveal-report")), globalBounds(app.Find("id:download-report"))
		if left.Size.Width <= 0 || left.Origin.X+left.Size.Width > right.Origin.X {
			t.Fatalf("folder and download actions overlap: %+v %+v", left, right)
		}
		app.Press("id:reveal-report")
		app.WaitUntil(time.Second, func() bool { return len(app.RevealedFiles) == 1 })
		if app.RevealedFiles[0] != source {
			t.Fatalf("expected original file, got %q", app.RevealedFiles)
		}
		if err := os.Remove(source); err != nil {
			t.Fatal(err)
		}
		app.RightClick("id:attachment-report")
		app.Press("id:attachment-reveal-action")
		app.WaitUntil(time.Second, func() bool { return len(app.RevealedFiles) == 2 })
		if app.RevealedFiles[1] != saved || len(s.downloads.tasks.GetUntracked()) != 0 || f.reads.Load() != 0 {
			t.Fatal("reveal did not select the archived copy independently of download", app.RevealedFiles)
		}
		if s.noticeGeneration != 0 {
			t.Fatal("opening the file manager also displayed a workspace notice")
		}
	}
}

type linkRoutingAPI struct {
	*downloadFixture
	routes chan string
}

func (f *linkRoutingAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "attachment.read" {
		f.routes <- target + "/" + str(r, "provider") + "/" + str(r, "session")
	}
	return f.downloadFixture.Call(ctx, method, p, target, r)
}

func TestMessageFileLinksFollowExecutionDevice(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("isolated file-manager and save service inspection")
	}
	cwd := t.TempDir()
	file := filepath.Join(cwd, "build file.zip")
	if err := os.WriteFile(file, []byte("local fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target, href                          string
		attachment, ready, download, reveal, notice bool
	}{
		{"local relative", "local", "build%20file.zip", true, true, false, true, false},
		{"local absolute", "local", filepath.ToSlash(file), true, true, false, true, false},
		{"remote matching local path", "remote", filepath.ToSlash(file), true, true, true, false, false},
		{"remote Windows forward slashes", "remote", "D:/project/build.zip", true, true, true, false, false},
		{"remote Windows path", "remote", `C:\project\build.zip`, true, true, true, false, false},
		{"remote unavailable", "remote", "build%20file.zip", true, false, false, false, true},
		{"remote unexported", "remote", "build%20file.zip", false, false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &linkRoutingAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: []byte("remote fixture")}, routes: make(chan string, 4)}
			a := f.attachment()
			a["source"] = tc.href
			if !tc.ready {
				a["state"] = "missing"
			}
			m := Message{ID: "link", Role: "assistant", Text: "[Download file](<" + tc.href + ">)"}
			if tc.attachment {
				m.Attachments = []Object{a}
			}
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s = newState(cx, f)
				s.target, s.selected = tc.target, Object{"providerId": "codex-app", "id": "fixture", "cwd": cwd}
				return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
			}, nsgotest.Size(800, 600))
			link := app.Find("text:Download file")
			pointer := false
			for _, span := range link.Spans {
				pointer = pointer || span.Cursor == core.CursorPointer
			}
			if !pointer {
				t.Fatal("message link has no pointer cursor")
			}
			dir := t.TempDir()
			app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: dir}} }
			app.Press("text:Download file")
			if tc.download {
				app.WaitUntil(time.Second, func() bool {
					return len(s.downloads.tasks.GetUntracked()) == 1 && s.downloads.count.GetUntracked() == 0
				})
				data, err := os.ReadFile(filepath.Join(dir, "ReignHub.apk"))
				if err != nil || !bytes.Equal(data, f.data) {
					t.Fatal("remote link did not save verified bytes")
				}
				select {
				case route := <-f.routes:
					if route != "remote/codex-app/fixture" {
						t.Fatal("wrong route", route)
					}
				default:
					t.Fatal("remote attachment was not read")
				}
			} else if f.reads.Load() != 0 || len(s.downloads.tasks.GetUntracked()) != 0 {
				t.Fatal("local/unavailable link downloaded")
			}
			if tc.reveal {
				if len(app.RevealedFiles) != 1 || app.RevealedFiles[0] != file {
					t.Fatal("wrong revealed path", app.RevealedFiles)
				}
			} else if len(app.RevealedFiles) != 0 {
				t.Fatal("remote path reached local file manager")
			}
			if tc.notice && s.notice == "" {
				t.Fatal("unavailable file has no feedback")
			}
		})
	}
}

func TestLocalLinkFailureAndWebLinkFeedback(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("isolated platform service callbacks")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.target, s.selected = "local", Object{"cwd": t.TempDir()}
		return core.View{Children: []core.Node{
			button(cx, "missing", "Missing", nil, "ghost", func() { s.openLink(cx, Message{}, "missing.zip") }),
			button(cx, "web", "Web", nil, "ghost", func() { s.openLink(cx, Message{}, "https://example.invalid/docs") }),
		}}
	})
	app.Press("id:missing")
	if s.error == "" {
		t.Fatal("missing local file failed silently")
	}
	app.Press("id:web")
	if len(app.OpenedURLs) != 0 || s.webPreview.source == nil || s.webPreview.source.String() != "https://example.invalid/docs" {
		t.Fatal("web link did not open in ReignHub")
	}
	for _, bad := range []string{"javascript:alert(1)", "file://foreign-host/private", "#anchor", "https://example.invalid/a", "data:text/plain,x"} {
		if p := filelink.Resolve(bad, t.TempDir()); p != "" {
			t.Fatalf("nonlocal reference resolved: %s", bad)
		}
	}
}

func TestMessageSourceReferenceShowsHoverPath(t *testing.T) {
	api := &linkRoutingAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI()}, routes: make(chan string, 1)}
	a := api.attachment()
	a["source"], a["inline"] = "src/shared_connection.go:156", true
	m := Message{ID: "source", Role: "assistant", Text: "相关代码在 **[实现](src/shared_connection.go:156)**。", Attachments: []Object{a}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, api)
		s.target, s.selected = "remote", Object{"cwd": `C:\project`}
		return s.message(cx, func() Message { return m })
	}, nsgotest.Size(680, 300), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	const caption = "text:shared_connection.go (line 156)"
	const path = `text:C:\project\src\shared_connection.go (line 156)`
	app.WaitFor(caption, time.Second)
	app.Hover(caption)
	app.Advance(500 * time.Millisecond)
	app.WaitFor(path, time.Second)
	app.Press(caption)
	if len(app.RevealedFiles) != 0 || api.reads.Load() != 0 || app.Exists("id:attachments-source") {
		t.Fatal("source reference exposed a file operation")
	}
}

func TestLongSourceReferenceTooltipWraps(t *testing.T) {
	const name = "useMiniAppInstall.ts (line 268)"
	const path = `D:\code\workspace_2025\app\src\main-process\features\installation\services\hooks\useMiniAppInstall.ts (line 268)`
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		m := Message{ID: "fixture", Role: "assistant", Text: "代码在 [实现](<D:/code/workspace_2025/app/src/main-process/features/installation/services/hooks/useMiniAppInstall.ts:268>)。"}
		return core.View{Style: core.Style{Padding: core.Edges{Top: 150, Left: 25}}, Children: []core.Node{s.message(cx, func() Message { return m })}}
	}, nsgotest.Size(1000, 300), nsgotest.Measure(), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Hover("text:" + name)
	app.Advance(500 * time.Millisecond)
	app.WaitFor("text:"+path, time.Second)
	hint := globalBounds(app.Find("text:" + path))
	app.Screenshot("source-reference-wrapped-path")
	if hint.Size.Height < 36 || hint.Origin.X < 0 || hint.Origin.X+hint.Size.Width > 1000 {
		t.Fatalf("long path must wrap inside the viewport: %+v", hint)
	}
}

func TestRenderedReplyCopiesReadableFileCitation(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "web" {
		t.Skip("uses desktop hover and the test clipboard")
	}
	const filename = "域名 汇总.csv"
	const citation = `:codex-file-citation{path="/example/uploads/域名 汇总.csv" artifact_kind="workbook" purpose="source"}`
	app := startSelectionFixture(t, Object{"id": "cited", "role": "assistant", "text": "汇总完成。\n\n" + citation})
	body := "id:message-body-turn|cited"
	app.WaitFor(body+" >> text:"+filename, time.Second)
	if strings.Contains(app.Dump(), "codex-file-citation") {
		t.Fatal("the raw directive appeared in the transcript")
	}
	app.Hover(body)
	app.Press("id:copy-message-turn|cited")
	if want := "汇总完成。\n\n`" + filename + "`"; app.Clipboard != want {
		t.Fatalf("copied reply = %q, want %q", app.Clipboard, want)
	}
}

func TestMarkdownFilePreview(t *testing.T) {
	testMarkdownFilePreview(t, "local-path")
}

func TestEditedLocalMarkdownCardRetriesAndSavesDisplayedFile(t *testing.T) {
	if isWeb() {
		t.Skip("native working file")
	}
	dir, destination := t.TempDir(), t.TempDir()
	name := "Session notes.md"
	file := filepath.Join(dir, name)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("\x00invalid text")
	f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte("# Previous revision")}
	a := f.attachment()
	a["source"], a["kind"], a["name"] = "Session%20notes.md#L2", "file", name
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = "local", Object{"id": "fixture", "providerId": "codex-app", "cwd": dir}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { done(destination, nil) }
		return core.View{Style: fill, Children: []core.Node{s.fileTile(cx, func() Object { return a }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(760, 640), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	card := "id:text-apk"
	if !app.Exists(card) {
		card = "id:attachment-apk"
	}
	app.Press(card)
	app.WaitFor("id:text-preview-retry", 2*time.Second)
	body := globalBounds(app.Find("id:text-preview-status"))
	message := globalBounds(app.Find("text:此文件无法显示为文本"))
	retry := globalBounds(app.Find("id:text-preview-retry"))
	centerX := body.Origin.X + body.Size.Width/2
	for _, b := range []core.Bounds{message, retry} {
		if math.Abs(float64(b.Origin.X+b.Size.Width/2-centerX)) > 2 {
			t.Fatalf("status content off-center: %v in %v", b, body)
		}
	}
	if body.Size.Height < 100 || math.Abs(float64(message.Origin.Y+retry.Origin.Y+retry.Size.Height-2*body.Origin.Y-body.Size.Height)) > 3 {
		t.Fatalf("status group not vertically centered: %v %v in %v", message, retry, body)
	}
	app.Screenshot("markdown-preview-centered-error")
	const displayed = "# Current revision\n"
	write(displayed)
	app.Press("id:text-preview-retry")
	app.WaitFor("text:Current revision", 2*time.Second)
	if f.reads.Load() != 0 {
		t.Fatal("local card read the earlier attachment")
	}
	if nsgotest.Target() == "" {
		write("# Edited again\n")
		pressTextPreviewAction(app, "download")
		app.WaitUntil(2*time.Second, func() bool {
			saved, _ := os.ReadFile(filepath.Join(destination, name))
			return string(saved) == displayed
		})
	}
}
func TestRemoteMarkdownLinkPreview(t *testing.T)      { testMarkdownFilePreview(t, "remote-link") }
func TestPhoneMarkdownAttachmentPreview(t *testing.T) { testMarkdownFilePreview(t, "phone-attachment") }

func testMarkdownFilePreview(t *testing.T, mode string) {
	t.Helper()
	target, trigger := "remote", "text:Read document"
	name := "Session notes.MARKDOWN"
	href := "Session%20notes.MARKDOWN#L2"
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
	width, height := core.Points(960), core.Points(740)
	if mode == "phone-attachment" {
		env.OS, env.Idiom, env.Dark = core.OSAndroid, core.IdiomPhone, true
		width, height, trigger = 360, 720, "id:attachment-apk"
	}
	body := "# Reading notes\n\n```mermaid\nflowchart LR\n  accTitle: Review flow\n  A[Review] --> B[Publish]\n```\n\n- First entry\n- Second entry\n\n```go\nfunc review() {}\n```\n"
	body += strings.Repeat("\nRead on for the next section.\n", 36)
	f := &linkRoutingAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: []byte(body)}, routes: make(chan string, 4)}
	a := f.attachment()
	a["source"], a["name"], a["kind"], a["mime"] = href, name, "file", "application/octet-stream"
	m := Message{ID: "report", Role: "assistant", Text: "[Read document](" + href + ")", Attachments: []Object{a}}
	cwd := ""
	if mode == "local-path" {
		if isWeb() {
			t.Skip("native local filesystem")
		}
		target, cwd, m.Attachments = "local", t.TempDir(), nil
		if err := os.WriteFile(filepath.Join(cwd, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = target, Object{"id": "fixture", "providerId": "codex-app", "cwd": cwd}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(width, height), nsgotest.Environment(env), nsgotest.Measure())
	if f.reads.Load() != 0 {
		t.Fatal("read before opening preview")
	}
	if mode == "phone-attachment" {
		app.Press(trigger)
	} else {
		app.PressAt(trigger, core.Point{X: 18, Y: 10})
	}
	app.WaitFor("text:Reading notes", 3*time.Second)
	checkDiagram := func() {
		canvas := app.Find("label:Review flow")
		if canvas.Kind != nsgotest.KindCanvas || len(canvas.Ops) == 0 {
			t.Fatal("file preview did not paint the flowchart")
		}
	}
	checkDiagram()
	pressTextPreviewMode(app, "source")
	if app.Find("id:text-preview-source").Text != body {
		t.Fatal("source mode lost the original Mermaid fence")
	}
	pressTextPreviewMode(app, "split")
	checkDiagram()
	pressTextPreviewMode(app, "rendered")
	app.Find("text:First entry")
	app.Find("text:func review() {}")
	if app.Exists("id:attachment-text") || app.Exists("id:attachment-sheet") {
		t.Fatal("did not open the rendered document directly")
	}
	scroll := app.Find("id:text-preview-scroll")
	before := scroll.Bounds()
	toolbar := globalBounds(app.Find("id:text-preview-toolbar"))
	closeButton := globalBounds(app.Find("id:text-preview-close"))
	if closeButton.Origin.X < toolbar.Origin.X+toolbar.Size.Width/2 || closeButton.Origin.Y+closeButton.Size.Height > toolbar.Origin.Y+toolbar.Size.Height+1 {
		t.Fatal("close is outside the trailing toolbar", toolbar, closeButton)
	}
	if mode == "local-path" {
		if len(app.RevealedFiles) != 0 || f.reads.Load() != 0 {
			t.Fatal("local preview opened file manager or used a remote read")
		}
	} else {
		if app.Exists("id:text-preview-more") {
			app.Press("id:text-preview-more")
			app.Find("id:text-preview-download")
			app.Key("escape")
		} else {
			app.Find("id:text-preview-download")
		}
		select {
		case route := <-f.routes:
			if route != "remote/codex-app/fixture" {
				t.Fatal("wrong preview route", route)
			}
		default:
			t.Fatal("no remote read")
		}
	}
	app.Screenshot("markdown-" + mode)
	app.Scroll("id:text-preview-scroll", 120)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:text-preview-scroll").Offset.Y > 0 })
	offset := app.Find("id:text-preview-scroll").Offset.Y
	pressTextPreviewAction(app, "fullscreen")
	app.Settle()
	expanded := app.Find("id:text-preview-scroll")
	if expanded.Offset.Y != offset || expanded.ID != scroll.ID || expanded.Bounds().Size.Height <= before.Size.Height || expanded.Bounds().Size.Width <= before.Size.Width {
		t.Fatalf("fullscreen did not expand mounted reader: %+v -> %+v", before, expanded.Bounds())
	}
	pressTextPreviewAction(app, "fullscreen")
	app.Settle()
	if app.Find("id:text-preview-scroll").Bounds() != before {
		t.Fatal("restore changed original reader layout")
	}
	app.Press("id:text-preview-close")
	if app.Exists("id:text-preview-scroll") || f.reads.Load() > 1 {
		t.Fatal("preview was not dismissed or reread the file")
	}
}

func TestPhoneRemoteScreenshotLinkOpensSelectedOriginal(t *testing.T) {
	f := &downloadFixture{demoAPI: newDemoAPI(), data: gridPhotoPNG(t, 240, 160)}
	var files []Object
	for _, name := range []string{"task-list.png", "task-detail.png"} {
		a := f.attachment()
		a["id"], a["name"], a["kind"], a["mime"], a["source"] = name, name, "image", "image/png", "/host/.codex/artifacts/pr/"+name
		files = append(files, a)
	}
	m := Message{ID: "answer", Role: "assistant", Text: "[View list](" + str(files[0], "source") + ")\n\n[View details](" + str(files[1], "source") + ")", Attachments: files}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.target, s.selected = "remote", Object{"id": "fixture", "providerId": "codex-app", "cwd": "/host/repo"}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Measure())
	app.PressAt("text:View details", core.Point{X: 16, Y: 9})
	app.WaitFor("id:preview-image", 2*time.Second)
	app.WaitUntil(3*time.Second, func() bool { return len(app.Find("id:preview-image").Image.Source.Data) > 0 })
	img := app.Find("id:preview-image")
	if img.Props.Label != "task-detail.png" || !bytes.Equal(img.Image.Source.Data, f.data) || len(s.downloads.tasks.GetUntracked()) != 0 {
		t.Fatal("link did not open the selected original")
	}
}

func TestLocalAssistantDirectoryLink(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("native filesystem fixture")
	}
	cwd := t.TempDir()
	folder := filepath.Join(cwd, "screenshots")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.target, s.selected = "local", Object{"id": "fixture", "providerId": "codex-app", "cwd": cwd}
		return button(cx, "folder", "Folder", nil, "ghost", func() { s.openLink(cx, Message{Role: "assistant"}, "screenshots") })
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("id:folder")
	app.WaitUntil(time.Second, func() bool { return len(app.OpenedFiles) == 1 })
	if app.OpenedFiles[0].Path != folder {
		t.Fatal("incorrect directory")
	}
}
