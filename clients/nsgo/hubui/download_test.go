package hubui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type downloadFixture struct {
	*demoAPI
	data                []byte
	gate, chunks        chan struct{}
	started             chan int64
	active, peak, reads atomic.Int32
	corrupt             bool
}

func (f *downloadFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.call" || str(r, "method") != "attachment.read" {
		return f.demoAPI.Call(ctx, method, p, target, r)
	}
	offset := number(object(r["params"]), "offset")
	f.reads.Add(1)
	active := f.active.Add(1)
	defer f.active.Add(-1)
	for old := f.peak.Load(); active > old && !f.peak.CompareAndSwap(old, active); old = f.peak.Load() {
	}
	if f.started != nil {
		f.started <- offset
	}
	gate := f.gate
	if offset > 0 && f.chunks != nil {
		gate = f.chunks
	}
	if gate != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gate:
		}
	}
	end := min(offset+(48<<10), int64(len(f.data)))
	b := append([]byte(nil), f.data[offset:end]...)
	if f.corrupt && offset > 0 {
		b[0] ^= 1
	}
	return Object{"offset": offset, "size": len(f.data), "sha256": hashBytes(f.data), "data": base64.StdEncoding.EncodeToString(b), "eof": end == int64(len(f.data))}, nil
}

func (f *downloadFixture) attachment() Object {
	return Object{"id": "apk", "name": "ReignHub.apk", "mime": "application/zip", "size": len(f.data), "state": "ready", "sha256": hashBytes(f.data)}
}

func (s *State) collectDownload(ctx context.Context, target, provider, session string, a Object, progress func(int64, int64)) ([]byte, error) {
	var out bytes.Buffer
	err := s.writeDownload(ctx, target, provider, session, a, &out, progress)
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func TestAttachmentDownloadUsesBoundedReadsAndVerifiesBytes(t *testing.T) {
	f := &downloadFixture{demoAPI: newDemoAPI(), data: bytes.Repeat([]byte("APK data"), 70000), chunks: make(chan struct{}), started: make(chan int64, 32)}
	s := &State{api: f}
	result := make(chan error, 1)
	var received atomic.Int64
	go func() {
		b, err := s.collectDownload(context.Background(), "fixture", "codex-app", "session", f.attachment(), func(n, total int64) { received.Store(n) })
		if err == nil && !bytes.Equal(b, f.data) {
			err = errors.New("download changed bytes")
		}
		result <- err
	}()
	for range 1 + maxTransferChunksPerFile {
		select {
		case <-f.started:
		case <-time.After(time.Second):
			t.Fatal("parallel reads did not start")
		}
	}
	if received.Load() != 48<<10 || f.peak.Load() != maxTransferChunksPerFile {
		t.Fatal("wrong progress or read concurrency", received.Load(), f.peak.Load())
	}
	close(f.chunks)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if received.Load() != int64(len(f.data)) || f.peak.Load() > maxTransferChunksPerFile {
		t.Fatal("invalid completion progress/concurrency")
	}
	f.corrupt = true
	if _, err := s.attachmentBytes(context.Background(), "fixture", "codex-app", "session", f.attachment(), false); err == nil {
		t.Fatal("accepted corrupted download")
	}
}

func TestAttachmentDownloadRetryAfterDirectoryGrantExpires(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses an isolated directory picker")
	}
	var picks, runs int
	var state *State
	var task *attachmentDownload
	var picked func(string, error)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		state = newState(cx, newDemoAPI())
		state.downloads.pick = func(_ *core.Scope, done func(string, error)) { picks++; picked = done }
		task = &attachmentDownload{name: "sample.txt", directory: "old", status: core.NewSignal(cx, downloadStatus{phase: "queued"})}
		task.run = func(context.Context) {
			runs++
			if task.directory == "old" {
				state.finishDownload(task, savedDownload{}, errDownloadDirectoryExpired)
			} else {
				state.finishDownload(task, savedDownload{path: task.directory}, nil)
			}
		}
		state.downloads.tasks.Set([]*attachmentDownload{task})
		return core.View{Style: fill, Children: []core.Node{state.downloadButton(cx), core.Dynamic(func(cx *core.Scope) core.Node { return state.dialogView(cx, state.dialog.Get()) })}}
	}, nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.Post(func() { state.queueDownload(task) })
	app.Press("id:downloads")
	app.Press("id:choose-download-directory")
	app.WaitFor("text:选择下载目录…", time.Second)
	app.Post(func() { picked("", nil) })
	app.WaitFor("id:choose-download-directory", time.Second)
	app.Press("id:choose-download-directory")
	app.WaitFor("text:选择下载目录…", time.Second)
	app.Post(func() { picked("new", nil) })
	app.WaitUntil(time.Second, func() bool { return task.status.GetUntracked().phase == "complete" })
	if picks != 2 || runs != 2 || task.status.GetUntracked().saved.path != "new" || len(state.downloads.tasks.GetUntracked()) != 1 {
		t.Fatal("reselecting should resume the same task once in the new directory", picks, runs)
	}
}

func TestAttachmentDownloadChoosesDirectoryBeforeReading(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses isolated native directory service")
	}
	dir := t.TempDir()
	f := &linkRoutingAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: []byte("verified zip"), gate: make(chan struct{})}, routes: make(chan string, 8)}
	var s *State
	var pick func(string, error)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"providerId": "codex-app", "id": "original"}
		s.devices = []Object{{"id": "owner", "connected": true}}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { pick = done }
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx), s.fileTile(cx, f.attachment)}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	click := func() { app.RightClick("id:attachment-apk"); app.Press("id:attachment-download-action") }
	answer := func(dir string) { app.Post(func() { s.cx.Post(func() { pick(dir, nil) }) }); app.Settle() }
	click()
	answer("")
	if f.reads.Load() != 0 || len(s.downloads.tasks.GetUntracked()) != 0 {
		t.Fatal("cancelled picker started a transfer")
	}
	click()
	app.Post(func() {
		s.cx.Post(func() { s.target = "other"; s.selected = Object{"id": "next", "providerId": "pi"} })
	})
	answer(dir)
	app.WaitUntil(time.Second, func() bool { return f.reads.Load() == 1 })
	if route := <-f.routes; route != "owner/codex-app/original" {
		t.Fatal("download changed route", route)
	}
	app.Post(func() {
		s.cx.Post(func() { s.target = "owner"; s.selected = Object{"providerId": "codex-app", "id": "original"} })
	})
	app.Settle()
	click()
	answer(dir)
	app.WaitUntil(time.Second, func() bool { return f.active.Load() == 2 })
	click()
	answer(dir)
	if s.downloads.tasks.GetUntracked()[0].status.GetUntracked().phase != "queued" {
		t.Fatal("third download did not queue")
	}
	app.Find("id:downloads-count >> text:3")
	app.Press("id:downloads")
	app.WaitFor("text:等待下载", time.Second)
	// The oldest two downloads share a filename and destination. Cancel the queued one.
	app.Press("id:remove-download >> nth=0")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("text:等待下载") })
	app.Find("id:downloads-count >> text:2")
	if err := os.WriteFile(filepath.Join(dir, "ReignHub.apk"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	close(f.gate)
	app.WaitUntil(time.Second, func() bool { return s.downloads.count.GetUntracked() == 0 })
	if app.Exists("id:downloads-count") {
		t.Fatal("completed downloads kept their badge")
	}
	got, _ := os.ReadFile(filepath.Join(dir, "ReignHub.apk"))
	if string(got) != "existing" {
		t.Fatal("existing file overwritten")
	}
	for _, name := range []string{"ReignHub (1).apk", "ReignHub (2).apk"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(data, f.data) {
			t.Fatal("missing verified file", name, err)
		}
	}
	if len(s.downloads.tasks.GetUntracked()) != 2 {
		t.Fatal("expected only the two completed downloads")
	}
	// Both file actions must use the copy actually saved on the controller.
	// The same click must never activate both controls.
	for i, task := range s.downloads.tasks.GetUntracked() {
		saved := task.status.GetUntracked().saved
		if saved.path != filepath.Join(dir, saved.name) || saved.name == "ReignHub.apk" {
			t.Fatalf("wrong saved destination: %+v", saved)
		}
		selectors := "id:download-row >> nth=" + fmt.Sprint(i) + " >> "
		app.PressAt(selectors+"text:"+saved.name, core.Point{X: 4, Y: 4})
		if len(app.OpenedFiles) != i || len(app.RevealedFiles) != i {
			t.Fatal("clicking a filename activated a download action")
		}
		if !app.Exists("id:open-download") {
			app.Press("id:downloads")
		}
		app.Press(selectors + "id:open-download")
		if len(app.OpenedFiles) != i+1 || app.OpenedFiles[i].Path != saved.path || len(app.RevealedFiles) != i {
			t.Fatal("opening a download did not open only its saved copy")
		}
		app.Press(selectors + "id:reveal-download")
		if len(app.RevealedFiles) != i+1 || app.RevealedFiles[i] != saved.path || len(app.OpenedFiles) != i+1 {
			t.Fatal("reveal did not select only its saved copy")
		}
	}
	missing := s.downloads.tasks.GetUntracked()[0].status.GetUntracked().saved
	if err := os.Remove(missing.path); err != nil {
		t.Fatal(err)
	}
	app.Press("id:open-download >> nth=0")
	app.WaitUntil(time.Second, func() bool {
		return s.downloads.tasks.GetUntracked()[0].status.GetUntracked().actionError == "无法打开文件" && s.notice == ""
	})
	kept := s.downloads.tasks.GetUntracked()[1].status.GetUntracked().saved
	app.Press("id:remove-download >> nth=1")
	app.WaitUntil(time.Second, func() bool { return len(s.downloads.tasks.GetUntracked()) == 1 })
	data, err := os.ReadFile(kept.path)
	if err != nil || !bytes.Equal(data, f.data) {
		t.Fatal("removing a completed record changed the saved file", err)
	}

}

// A directory picker is a host operation. The reply arrives after the menu
// that started it has closed, possibly after a live reply recycled its row.
func TestAttachmentDownloadAfterMenuDismissalAndTransferFailure(t *testing.T) {
	if isWeb() || nsgotest.Target() != "" {
		t.Skip("uses an asynchronous host reply and isolated filesystem")
	}
	dir := t.TempDir()
	host := core.NewHost()
	pickers := make(chan *core.HostCall, 1)
	host.Handle("test.directory", func(call *core.HostCall) { pickers <- call })
	f := &downloadFixture{demoAPI: newDemoAPI(), data: bytes.Repeat([]byte("fixture"), 32000), chunks: make(chan struct{}), corrupt: true}
	var s *State
	var rowGeneration *core.Signal[int]
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"providerId": "codex-app", "id": "original"}
		s.devices = []Object{{"id": "owner", "connected": true}}
		s.transcript = Object{"turns": []Object{{"id": "live", "status": "inProgress"}}}
		s.downloads.pick = func(cx *core.Scope, done func(string, error)) {
			cx.CallHostTimeout("test.directory", nil, 0, func(v any, err error) { done(v.(string), err) })
		}
		rowGeneration = core.NewSignal(cx, 0)
		return core.View{Style: fill, Children: []core.Node{
			s.downloadButton(cx), core.Dynamic(func(cx *core.Scope) core.Node {
				rowGeneration.Get()
				return s.fileTile(cx, f.attachment)
			}), s.noticeOverlay(cx), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(360, 800), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Host(host))
	confirm := func(attempt int) {
		t.Helper()
		app.Press("id:attachment-apk")
		app.Press("id:attachment-download-action")
		app.WaitUntil(time.Second, func() bool { return len(pickers) == 1 && !app.Exists("id:attachment-download-action") })
		if attempt == 1 {
			app.Post(func() { rowGeneration.Set(attempt) })
			app.Settle()
		}
		(<-pickers).Resolve(dir)
		app.WaitUntil(time.Second, func() bool { return len(s.downloads.tasks.GetUntracked()) == attempt })
	}
	confirm(1)
	app.WaitUntil(time.Second, func() bool { return s.downloads.tasks.GetUntracked()[0].status.GetUntracked().received > 0 })
	if s.notice != "" {
		t.Fatalf("starting a visible download also showed a notice: %q", s.notice)
	}
	close(f.chunks)
	app.WaitUntil(time.Second, func() bool { return s.downloads.tasks.GetUntracked()[0].status.GetUntracked().phase == "error" })
	if s.notice != "" || s.downloads.tasks.GetUntracked()[0].status.GetUntracked().label(locales.For(s.cx)) != locales.For(s.cx).DownloadInterruptedRetry() || s.downloads.running != 0 {
		t.Fatal("failure did not release the transfer slot or report failure", s.notice)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("failed digest left a file", entries, err)
	}
	f.corrupt = false
	app.Press("id:downloads")
	if app.Exists("id:resume-download") || app.Exists("id:choose-download-directory") {
		t.Fatal("retryable download requires manual intervention")
	}
	app.Advance(2200 * time.Millisecond)
	app.WaitUntil(time.Second, func() bool { return s.downloads.tasks.GetUntracked()[0].status.GetUntracked().phase == "complete" })
	data, err := os.ReadFile(filepath.Join(dir, "ReignHub.apk"))
	if len(pickers) != 0 || len(s.downloads.tasks.GetUntracked()) != 1 || err != nil || !bytes.Equal(data, f.data) || s.downloads.count.GetUntracked() != 0 || activeTurn(s.transcript) == nil {
		t.Fatal("retry did not complete independently of the running turn", err)
	}
}

func TestPhoneDownloadManager(t *testing.T)     { testPhoneDownloadManager(t, false) }
func TestPhoneDownloadManagerDark(t *testing.T) { testPhoneDownloadManager(t, true) }

func testPhoneDownloadManager(t *testing.T, dark bool) {
	var s *State
	var runs int
	var picked func(string, error)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("zh-Hans")
		s = newState(cx, newDemoAPI())
		s.setAppearance(choose(dark, "dark", "light"))
		task := func(name string, status downloadStatus) *attachmentDownload {
			return &attachmentDownload{name: name, status: core.NewSignal(cx, status)}
		}
		failed := task("项目设计稿与交互说明（最终修订版）.zip", downloadStatus{phase: "error", received: 28, total: 100})
		failed.run = func(context.Context) { runs++ }
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { picked = done }
		s.downloads.tasks.Set([]*attachmentDownload{failed, task("交付清单.pdf", downloadStatus{phase: "downloading", received: 38, total: 100}), task("首页预览.png", downloadStatus{phase: "complete", saved: savedDownload{name: "首页预览.png", path: "saved"}})})
		s.downloads.count.Set(1)
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{row(spacer(), s.downloadButton(cx)), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(320, 660), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Dark: dark}))
	app.Press("id:downloads")
	app.WaitFor("text:100 B · 下载失败", time.Second)
	if app.Exists("id:dialog-downloads-close") {
		t.Fatal("phone sheet has a close button")
	}
	app.Screenshot(fmt.Sprintf("phone-download-manager-%t", dark))
	app.Press("id:choose-download-directory")
	app.WaitFor("text:100 B · 选择下载目录…", time.Second)
	app.Press("id:remove-download >> nth=0")
	app.Post(func() { picked("new", nil) })
	app.Settle()
	if previewValue(app, func() bool {
		return runs != 0 || len(s.downloads.tasks.GetUntracked()) != 2 || s.downloads.count.GetUntracked() != 1
	}) {
		t.Fatal("late directory reply restarted a removed download")
	}
	app.DragAt("id:dialog-downloads", core.Point{X: 140, Y: 8}, core.Point{Y: 16}, core.Point{Y: 60}, core.Point{Y: 100})
	app.WaitForGone("id:dialog-downloads", time.Second)
}

func TestAttachmentDownloadProgressView(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.downloads.tasks.Set([]*attachmentDownload{{name: "file.zip", status: core.NewSignal(cx, downloadStatus{phase: "downloading", received: 38, total: 100})}})
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.Press("id:downloads")
	app.WaitFor("text:100 B · 正在下载 38%", time.Second)
	app.Find("id:remove-download")
	app.Screenshot("attachment-download-progress")
}

func TestDownloadFromCardAnimatesOnlyAfterDirectoryChoice(t *testing.T) {
	if nsgotest.Target() == "web" {
		t.Skip("native motion")
	}
	f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte("file"), gate: make(chan struct{})}
	var s *State
	var chooseDir func(string, error)
	var flight *downloadFlight
	dir := t.TempDir()
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"id": "session", "providerId": "codex-app"}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { chooseDir = done }
		return core.View{Style: fill, Children: []core.Node{
			row(spacer(), s.downloadButton(cx)), spacer(), s.fileTile(cx, f.attachment), s.downloadFlights(cx),
		}}
	}, nsgotest.Size(740, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.RightClick("id:attachment-apk")
	app.Press("id:attachment-download-action")
	if chooseDir == nil || len(s.downloads.tasks.GetUntracked()) != 0 || app.Exists("id:download-flight") {
		t.Fatal("download started before directory choice")
	}
	app.Post(func() {
		s.cx.Post(func() {
			chooseDir(dir, nil)
			if flights := s.downloads.flights.GetUntracked(); len(flights) == 1 {
				flight = flights[0]
			}
		})
	})
	app.WaitUntil(time.Second, func() bool { return flight != nil })
	if flight.from.Y <= flight.to.Y || flight.from.X >= flight.to.X {
		t.Fatal("download did not fly from attachment to toolbar")
	}
	if nsgotest.Target() == "" {
		app.Find("id:download-flight")
		app.Advance(520 * time.Millisecond)
		app.Find("id:download-flight")
		app.Advance(180 * time.Millisecond)
		if app.Exists("id:download-flight") {
			t.Fatal("download flight did not settle")
		}
	} else {
		app.WaitUntil(2*time.Second, func() bool { return !app.Exists("id:download-flight") })
	}
	app.Press("id:downloads")
	app.WaitFor("text:4 B · 正在下载 0%", time.Second)
	app.Press("id:remove-download")
	app.WaitFor("text:暂无下载记录", time.Second)
}

func TestDownloadCompletedRowUsesPopoverWidth(t *testing.T) {
	if isWeb() {
		t.Skip("native saved destination")
	}
	for _, width := range []core.Points{320, 740} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s := newState(cx, newDemoAPI())
				s.setAppearance("dark")
				file := savedDownload{name: "x-downloader-1.2.0.zip", path: "/Users/fixture/Downloads/x-downloader-1.2.0.zip", folderLabel: "/Users/fixture/Downloads"}
				s.downloads.tasks.Set([]*attachmentDownload{{name: file.name, status: core.NewSignal(cx, downloadStatus{phase: "complete", total: 17_130_000, saved: file})}})
				return core.View{Style: fill, Children: []core.Node{row(spacer(), s.downloadButton(cx)), spacer()}}
			}, nsgotest.Size(width, 360), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true, Locale: "zh-CN"}))
			app.Press("id:downloads")
			app.WaitFor("id:reveal-download", time.Second)
			panel := globalBounds(app.Find("role:dialog"))
			open, reveal := globalBounds(app.Find("id:open-download")), globalBounds(app.Find("id:reveal-download"))
			remove := globalBounds(app.Find("id:remove-download"))
			gap := panel.Origin.X + panel.Size.Width - remove.Origin.X - remove.Size.Width
			name := globalBounds(app.Find("text:x-downloader-1.2.0.zip"))
			actionGap := reveal.Origin.X - (open.Origin.X + open.Size.Width)
			if gap < 5 || gap > 18 || remove.Origin.X < reveal.Origin.X+reveal.Size.Width-1 || open.Size != reveal.Size || actionGap < 0 || actionGap > 10 || name.Origin.X+name.Size.Width > open.Origin.X {
				t.Fatalf("download actions do not span the popover: panel=%v file=%v folder=%v", panel, open, reveal)
			}
			app.Find("text:17.1 MB · 已保存 · /Users/fixture/Downloads")
			app.Screenshot("completed-download-" + fmt.Sprint(width))
		})
	}
}

type interruptedReadFixture struct {
	*downloadFixture
	cache     API
	interrupt bool
	served    sync.Map
	later     chan struct{}
}

func (f *interruptedReadFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if strings.HasPrefix(method, "client.assetCache.") {
		return f.cache.Call(ctx, method, p, target, r)
	}
	if method != "client.call" || str(r, "method") != "attachment.read" {
		return f.downloadFixture.Call(ctx, method, p, target, r)
	}
	offset := number(object(r["params"]), "offset")
	if f.interrupt && (offset == 33*downloadChunkSize || offset >= 37*downloadChunkSize) {
		select {
		case <-f.later:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, errors.New("fixture interruption")
	}
	v, err := f.downloadFixture.Call(ctx, method, p, target, r)
	if err == nil {
		f.served.Store(offset, true)
		if f.interrupt && offset == 36*downloadChunkSize {
			close(f.later)
		}
	}
	return v, err
}

func TestAttachmentDownloadResumesMissingOffsetsAcrossReopen(t *testing.T) {
	newCache := downloadTestCache(t)
	target := "resume-" + fmt.Sprint(time.Now().UnixNano())
	ctx := context.Background()
	f := &interruptedReadFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: bytes.Repeat([]byte("resume payload"), 160000)}, cache: newCache(), later: make(chan struct{}), interrupt: true}
	cache := f.cache
	defer cache.Call(ctx, "client.assetCache.clear", Object{}, target, nil)
	transfer := func() ([]byte, error) {
		return (&State{api: f}).collectDownload(ctx, target, "codex-app", "session", f.attachment(), func(int64, int64) {})
	}
	if _, err := transfer(); err == nil {
		t.Fatal("first download unexpectedly completed")
	}
	saved := map[int64]bool{}
	f.served.Range(func(k, v any) bool { saved[k.(int64)] = true; return true })
	if !saved[0] || saved[33*downloadChunkSize] || !saved[36*downloadChunkSize] {
		t.Fatal("fixture did not produce an interrupted block with a hole")
	}
	f = &interruptedReadFixture{downloadFixture: f.downloadFixture, cache: newCache()}
	data, err := transfer()
	if err != nil || !bytes.Equal(data, f.data) {
		t.Fatal("resume did not deliver original bytes", err)
	}
	for offset := int64(0); offset < int64(len(data)); offset += downloadChunkSize {
		_, fetched := f.served.Load(offset)
		if fetched == saved[offset] {
			t.Fatalf("offset %d saved=%t fetched=%t", offset, saved[offset], fetched)
		}
	}
	parts := newDownloadParts(&State{api: f}, target, "codex-app", "session", f.attachment())
	// A verified read alone retains ranges for a possible destination failure.
	parts.discard(ctx)
	for _, suffix := range []string{"0", fmt.Sprint(32*downloadChunkSize) + "/partial", fmt.Sprint(32*downloadChunkSize) + "/4"} {
		result, err := f.cache.Call(ctx, "client.assetCache.get", Object{"key": parts.prefix + suffix}, target, nil)
		if err != nil || str(object(result), "data") != "" {
			t.Fatal("completed transfer retained a checkpoint", suffix, err)
		}
	}
}

func TestAttachmentReadCacheFollowsUserAction(t *testing.T) {
	ctx := t.Context()
	f := &interruptedReadFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: []byte("fixture content")}, cache: downloadTestCache(t)()}
	s := &State{api: f}
	target := fmt.Sprintf("preview-action-%d", time.Now().UnixNano())
	defer f.cache.Call(ctx, "client.assetCache.clear", Object{}, target, nil)
	defer f.cache.Call(ctx, "client.assetCache.clear", Object{}, "local", nil)
	a := f.attachment()
	read := func(device string, download bool) {
		t.Helper()
		var b []byte
		var err error
		if download {
			b, err = s.collectDownload(ctx, device, "agent", "session", a, func(int64, int64) {})
		} else {
			b, err = s.attachmentBytes(ctx, device, "agent", "session", a, false)
		}
		if err != nil || !bytes.Equal(b, f.data) {
			t.Fatal("read", err)
		}
	}
	cached := func(device string) bool {
		t.Helper()
		v, err := f.cache.Call(ctx, "client.assetCache.get", Object{"key": attachmentCacheKey("agent", "session", a, false)}, device, nil)
		if err != nil {
			t.Fatal(err)
		}
		return str(object(v), "data") != ""
	}
	read(target, true)
	if cached(target) {
		t.Fatal("APK download populated previews")
	}
	a["kind"], a["name"], a["mime"] = "image", "fixture.png", "image/png"
	read(target, true)
	if cached(target) {
		t.Fatal("image download populated previews")
	}
	read(target, false)
	if !cached(target) {
		t.Fatal("remote preview was not cached")
	}
	before := f.reads.Load()
	read(target, false)
	read(target, true)
	if f.reads.Load() != before {
		t.Fatal("cached preview was fetched again")
	}
	read(control.LocalTarget, false)
	read(control.LocalTarget, true)
	if cached(control.LocalTarget) || f.reads.Load() != before+2 {
		t.Fatal("local read used controller cache")
	}
}

func TestTextAttachmentReadsOnlyWhenOpened(t *testing.T) {
	textPreviewOnPhone(t, false)
}

func TestTextAttachmentDarkPhone(t *testing.T) { textPreviewOnPhone(t, true) }

func textPreviewOnPhone(t *testing.T, dark bool) {
	f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte("line one\nline two")}
	a := f.attachment()
	a["kind"], a["name"], a["mime"] = "file", "notes.txt", "text/plain"
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.target, s.selected = "fixture", Object{"providerId": "codex-app", "id": "session"}
		return core.View{Style: fill, Children: []core.Node{s.fileTile(cx, func() Object { return a }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Dark: dark}))
	app.Press("id:attachment-apk")
	app.Find("id:attachment-preview-text")
	if f.reads.Load() != 0 {
		t.Fatal("file listing or action sheet fetched the body")
	}
	app.Press("id:attachment-preview-text")
	app.WaitFor("id:attachment-text", 2*time.Second)
	app.Find("text:line one\nline two")
	app.Screenshot(fmt.Sprintf("attachment-text-%t", dark))
	if f.reads.Load() != 1 {
		t.Fatalf("opening text issued %d reads", f.reads.Load())
	}
}

type shortDownloadWriter struct{}

func (shortDownloadWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestAttachmentDownloadStopsAtShortWrite(t *testing.T) {
	var reads atomic.Int64
	fetch := func(ctx context.Context, offset int64, dst []byte) error {
		reads.Add(1)
		return nil
	}
	const block = downloadChunkSize * chunksPerDownloadBlock
	err := (downloadParts{}).writeTo(t.Context(), shortDownloadWriter{}, block*3, fetch, func(int64, int64) {})
	if !errors.Is(err, io.ErrShortWrite) || reads.Load() != chunksPerDownloadBlock {
		t.Fatal(err, reads.Load())
	}
}

func TestAttachmentDownloadCancelCleansStage(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses isolated native directory service")
	}
	dir := t.TempDir()
	f := &downloadFixture{demoAPI: newDemoAPI(), data: make([]byte, downloadChunkSize*2), chunks: make(chan struct{})}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { done(dir, nil) }
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx)}}
	})
	app.Post(func() { s.download(f.attachment(), nil) })
	app.WaitUntil(time.Second, func() bool { return f.reads.Load() >= 2 })
	if _, err := os.Stat(filepath.Join(dir, "ReignHub.apk")); !os.IsNotExist(err) {
		t.Fatal("published before verification", err)
	}
	app.Post(func() { s.removeDownload(s.downloads.tasks.GetUntracked()[0]) })
	app.WaitUntil(time.Second, func() bool { return s.downloads.running == 0 })
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal("cancel left staging files", entries, err)
	}
}
