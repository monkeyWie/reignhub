package hubui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestAttachmentDownloadUsesFourReadsAndVerifiesBytes(t *testing.T) {
	f := &downloadFixture{demoAPI: newDemoAPI(), data: bytes.Repeat([]byte("APK data"), 50000), chunks: make(chan struct{}), started: make(chan int64, 32)}
	s := &State{api: f}
	result := make(chan error, 1)
	var received atomic.Int64
	go func() {
		b, err := s.attachmentBytesProgress(context.Background(), "fixture", "codex-app", "session", f.attachment(), false, func(n, total int64) { received.Store(n) })
		if err == nil && !bytes.Equal(b, f.data) {
			err = errors.New("download changed bytes")
		}
		result <- err
	}()
	for range 5 {
		select {
		case <-f.started:
		case <-time.After(time.Second):
			t.Fatal("parallel reads did not start")
		}
	}
	if received.Load() != 48<<10 || f.peak.Load() != 4 {
		t.Fatal("wrong progress or read concurrency", received.Load(), f.peak.Load())
	}
	close(f.chunks)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if received.Load() != int64(len(f.data)) || f.peak.Load() > 4 {
		t.Fatal("invalid completion progress/concurrency")
	}
	f.corrupt = true
	if _, err := s.attachmentBytes(context.Background(), "fixture", "codex-app", "session", f.attachment(), false); err == nil {
		t.Fatal("accepted corrupted download")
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
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"providerId": "codex-app", "id": "original"}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { pick = done }
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx), s.fileTile(cx, f.attachment)}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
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
	click()
	answer(dir)
	app.WaitUntil(time.Second, func() bool { return f.active.Load() == 2 })
	click()
	answer(dir)
	if s.downloads.tasks.GetUntracked()[0].status.GetUntracked().phase != "queued" {
		t.Fatal("third download did not queue")
	}
	app.Press("id:downloads")
	app.WaitFor("text:等待下载", time.Second)
	// The oldest two downloads share a filename and destination. Cancel the queued one.
	app.Press("id:cancel-download >> nth=0")
	app.WaitFor("text:已取消", time.Second)
	if err := os.WriteFile(filepath.Join(dir, "ReignHub.apk"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	close(f.gate)
	app.WaitUntil(time.Second, func() bool { return s.downloads.count.GetUntracked() == 0 })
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
	if len(s.downloads.tasks.GetUntracked()) != 3 {
		t.Fatal("lost history")
	}
	// Both file actions must use the copy actually saved on the controller.
	// The same click must never activate both controls.
	for i, task := range s.downloads.tasks.GetUntracked()[1:] {
		saved := task.status.GetUntracked().saved
		if saved.path != filepath.Join(dir, saved.name) || saved.name == "ReignHub.apk" {
			t.Fatalf("wrong saved destination: %+v", saved)
		}
		selectors := "id:download-row >> nth=" + fmt.Sprint(i+1) + " >> "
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
	missing := s.downloads.tasks.GetUntracked()[1].status.GetUntracked().saved
	if err := os.Remove(missing.path); err != nil {
		t.Fatal(err)
	}
	app.Press("id:open-download >> nth=0")
	app.WaitUntil(time.Second, func() bool { return strings.Contains(s.notice, "无法打开文件") })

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
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"providerId": "codex-app", "id": "original"}
		s.transcript = Object{"turns": []Object{{"id": "live", "status": "inProgress"}}}
		s.downloads.pick = func(cx *core.Scope, done func(string, error)) {
			cx.CallHostTimeout("test.directory", nil, 0, func(v any, err error) { done(v.(string), err) })
		}
		rowGeneration = core.NewSignal(cx, 0)
		return core.View{Style: fill, Children: []core.Node{
			s.downloadButton(cx), core.Dynamic(func(cx *core.Scope) core.Node {
				rowGeneration.Get()
				return s.fileTile(cx, f.attachment)
			}), s.noticeOverlay(cx),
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
	if !strings.Contains(s.notice, "附件完整性校验失败") || s.downloads.running != 0 {
		t.Fatal("failure did not release the transfer slot or report the cause", s.notice)
	}
	f.corrupt = false
	app.Press("id:downloads")
	app.WaitFor("id:resume-download", time.Second)
	app.Press("id:resume-download")
	app.WaitUntil(time.Second, func() bool { return s.downloads.tasks.GetUntracked()[0].status.GetUntracked().phase == "complete" })
	data, err := os.ReadFile(filepath.Join(dir, "ReignHub.apk"))
	if len(pickers) != 0 || len(s.downloads.tasks.GetUntracked()) != 1 || err != nil || !bytes.Equal(data, f.data) || s.downloads.count.GetUntracked() != 0 || activeTurn(s.transcript) == nil {
		t.Fatal("retry did not complete independently of the running turn", err)
	}
}

func TestAttachmentDownloadProgressView(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.downloads.tasks.Set([]*attachmentDownload{{name: "file.zip", status: core.NewSignal(cx, downloadStatus{phase: "downloading", received: 38, total: 100})}})
		return s.downloadButton(cx)
	}, nsgotest.Size(390, 844))
	app.Press("id:downloads")
	app.WaitFor("text:正在下载 38%", time.Second)
	app.Find("id:cancel-download")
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
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "owner", Object{"id": "session", "providerId": "codex-app"}
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { chooseDir = done }
		return core.View{Style: fill, Children: []core.Node{
			row(spacer(), s.downloadButton(cx)), spacer(), s.fileTile(cx, f.attachment), s.downloadFlights(cx),
		}}
	}, nsgotest.Size(740, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.RightClick("id:attachment-apk")
	app.Press("id:attachment-download-action")
	if chooseDir == nil || len(s.downloads.tasks.GetUntracked()) != 0 || app.Exists("id:download-flight") {
		t.Fatal("download started before directory choice")
	}
	app.Post(func() {
		s.cx.Post(func() {
			chooseDir("fixture", nil)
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
		app.Advance(time.Second)
	} else {
		app.WaitUntil(2*time.Second, func() bool { return !app.Exists("id:download-flight") })
	}
	app.Press("id:downloads")
	app.WaitFor("text:正在下载 0%", time.Second)
	app.Press("id:cancel-download")
	app.WaitFor("text:已取消", time.Second)
}

func TestDownloadCompletedRowUsesPopoverWidth(t *testing.T) {
	if isWeb() {
		t.Skip("native saved destination")
	}
	for _, width := range []core.Points{320, 740} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				s := newState(cx, newDemoAPI())
				s.setAppearance("dark")
				file := savedDownload{name: "x-downloader-1.2.0.zip", path: "/Users/fixture/Downloads/x-downloader-1.2.0.zip", folderLabel: "/Users/fixture/Downloads"}
				s.downloads.tasks.Set([]*attachmentDownload{{name: file.name, status: core.NewSignal(cx, downloadStatus{phase: "complete", saved: file})}})
				return core.View{Style: fill, Children: []core.Node{row(spacer(), s.downloadButton(cx)), spacer()}}
			}, nsgotest.Size(width, 360), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true}))
			app.Press("id:downloads")
			app.WaitFor("id:reveal-download", time.Second)
			panel := globalBounds(app.Find("role:dialog"))
			open, reveal := globalBounds(app.Find("id:open-download")), globalBounds(app.Find("id:reveal-download"))
			gap := panel.Origin.X + panel.Size.Width - reveal.Origin.X - reveal.Size.Width
			name := globalBounds(app.Find("text:x-downloader-1.2.0.zip"))
			actionGap := reveal.Origin.X - (open.Origin.X + open.Size.Width)
			if gap < 5 || gap > 18 || open.Size != reveal.Size || actionGap < 0 || actionGap > 10 || name.Origin.X+name.Size.Width > open.Origin.X {
				t.Fatalf("download actions do not span the popover: panel=%v file=%v folder=%v", panel, open, reveal)
			}
			app.Find("text:已保存 · /Users/fixture/Downloads")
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
		return (&State{api: f}).attachmentBytesProgress(ctx, target, "codex-app", "session", f.attachment(), false, func(int64, int64) {})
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
	for _, suffix := range []string{"0", fmt.Sprint(32*downloadChunkSize) + "/partial", fmt.Sprint(32*downloadChunkSize) + "/4"} {
		result, err := f.cache.Call(ctx, "client.assetCache.get", Object{"key": parts.prefix + suffix}, target, nil)
		if err != nil || str(object(result), "data") != "" {
			t.Fatal("completed transfer retained a checkpoint", suffix, err)
		}
	}
}
