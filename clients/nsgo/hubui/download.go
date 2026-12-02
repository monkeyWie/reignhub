package hubui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/monkeyWie/reignhub/pkg/attachmentmime"
	"github.com/nsgo-dev/nsgo/core"
)

type savedDownload struct {
	name, path, folderLabel string
}

type downloadStatus struct {
	saved           savedDownload
	phase, detail   string
	received, total int64
}

type attachmentDownload struct {
	name   string
	status *core.Signal[downloadStatus]
	run    func(context.Context)
	cancel context.CancelFunc
}

type downloadManager struct {
	tasks   *core.Signal[[]*attachmentDownload]
	pending []*attachmentDownload
	running int
	count   *core.Signal[int]
	target  *core.Ref
	flights *core.Signal[[]*downloadFlight]
	pick    func(*core.Scope, func(string, error))
}

func newDownloadManager(cx *core.Scope) downloadManager {
	return downloadManager{tasks: core.NewSignalFunc[[]*attachmentDownload](cx, nil, nil), count: core.NewSignal(cx, 0), flights: core.NewSignalFunc[[]*downloadFlight](cx, nil, nil), pick: pickDownloadDirectory}
}

func downloadName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name), " .")
	if name == "" || !filepath.IsLocal(name) {
		return "attachment"
	}
	return name
}

func (s *State) download(a Object, origin *core.Point) {
	target, providerID, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	name := downloadName(str(a, "name"))
	mime := attachmentmime.ForFile(name, str(a, "mime"))
	onDirectory := func(dir string, err error) {
		if err != nil {
			s.showNotice("无法选择下载目录：" + err.Error())
			return
		}
		if dir == "" || s.ctx.Err() != nil {
			return
		}
		if s.dialog.GetUntracked() == "preview" {
			s.dialog.Set("")
		}
		task := &attachmentDownload{name: name, status: core.NewSignal(s.cx, downloadStatus{phase: "queued", total: number(a, "size")})}
		m := &s.downloads
		m.tasks.Set(append([]*attachmentDownload{task}, m.tasks.GetUntracked()...))
		task.run = func(ctx context.Context) {
			var received atomic.Int64
			var posted atomic.Bool
			report := func(n, total int64) {
				for old := received.Load(); n > old && !received.CompareAndSwap(old, n); old = received.Load() {
				}
				if posted.Swap(true) {
					return
				}
				s.cx.Post(func() {
					posted.Store(false)
					if ctx.Err() == nil && task.status.GetUntracked().phase == "downloading" {
						task.status.Set(downloadStatus{phase: "downloading", received: received.Load(), total: total})
					}
				})
			}
			go func() {
				data, local := a["localData"].([]byte)
				var err error
				if !local {
					data, err = s.attachmentBytesProgress(ctx, target, providerID, session, a, false, report)
				}
				s.cx.Post(func() {
					if ctx.Err() != nil || err != nil {
						s.finishDownload(task, savedDownload{}, err)
						return
					}
					task.run = nil
					task.status.Set(downloadStatus{phase: "saving", received: int64(len(data)), total: int64(len(data))})
					saveDownloadFile(s.cx, dir, name, mime, data, func(saved savedDownload, err error) { s.finishDownload(task, saved, err) })
				})
			}()
		}
		s.queueDownload(task)
		s.animateDownload(name, origin)
	}
	// Host replies belong to the workspace even after the menu or row is gone.
	s.cx.Run(func() { s.downloads.pick(s.cx, onDirectory) })
}

func (s *State) queueDownload(task *attachmentDownload) {
	if s.ctx.Err() != nil || task.run == nil || task.cancel != nil {
		return
	}
	task.status.Update(func(p downloadStatus) downloadStatus { p.phase = "queued"; p.detail = ""; return p })
	m := &s.downloads
	m.pending = append(m.pending, task)
	m.count.Update(func(n int) int { return n + 1 })
	s.pumpDownloads()
}

func (s *State) pumpDownloads() {
	m := &s.downloads
	for m.running < 2 && len(m.pending) > 0 {
		task := m.pending[0]
		m.pending[0] = nil
		m.pending = m.pending[1:]
		if task.run == nil {
			continue
		}
		m.running++
		ctx, cancel := context.WithCancel(s.ctx)
		task.cancel = cancel
		task.status.Update(func(p downloadStatus) downloadStatus { p.phase = "downloading"; return p })
		task.run(ctx)
	}
}

func (s *State) cancelDownload(task *attachmentDownload) {
	status := task.status.GetUntracked()
	if status.phase != "queued" && status.phase != "downloading" {
		return
	}
	if task.cancel != nil {
		task.cancel()
	}
	task.run = nil
	status.phase = "cancelled"
	task.status.Set(status)
	s.downloads.count.Update(func(n int) int { return n - 1 })
}

func (s *State) finishDownload(task *attachmentDownload, saved savedDownload, err error) {
	status := task.status.GetUntracked()
	if status.phase != "cancelled" {
		status.phase, status.saved = "complete", saved
		if err != nil {
			status.phase, status.detail = "error", err.Error()
			s.showNotice(task.name + " 下载失败：" + status.detail)
		}
		task.status.Set(status)
		s.downloads.count.Update(func(n int) int { return n - 1 })
	}
	task.cancel()
	task.cancel = nil
	s.downloads.running--
	s.pumpDownloads()
}

func (p downloadStatus) label() string {
	switch p.phase {
	case "queued":
		return "等待下载"
	case "saving":
		return "正在保存…"
	case "complete":
		if isWeb() {
			return "已交给浏览器"
		}
		if p.saved.folderLabel != "" {
			return "已保存 · " + p.saved.folderLabel
		}
		return "已保存"
	case "error":
		if p.total > 0 && p.received > 0 && p.received < p.total {
			return fmt.Sprintf("已中断 %d%% · %s", p.received*100/p.total, p.detail)
		}
		return "下载失败 · " + p.detail
	case "cancelled":
		return "已取消"
	}
	if p.total <= 0 {
		return "正在下载…"
	}
	return fmt.Sprintf("正在下载 %d%%", p.received*100/max(1, p.total))
}
