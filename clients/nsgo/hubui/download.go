package hubui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/attachmentmime"
	"github.com/nsgo-dev/nsgo/core"
)

type savedDownload struct {
	name, path, folderLabel string
}

var errDownloadDirectoryExpired = errors.New("下载目录授权已失效，请重新选择目录")

type downloadStatus struct {
	saved           savedDownload
	phase           string
	received, total int64
}

type attachmentDownload struct {
	name      string
	directory string
	status    *core.Signal[downloadStatus]
	run       func(context.Context)
	parts     *downloadParts
	cancel    context.CancelFunc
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
		if dialog := s.dialog.GetUntracked(); dialog == "preview" || dialog == "text-preview" {
			s.dialog.Set("")
		}
		task := &attachmentDownload{name: name, directory: dir, status: core.NewSignal(s.cx, downloadStatus{phase: "queued", total: attachmentFileSize(a)})}
		if target != control.LocalTarget && target != "" && a["localData"] == nil {
			parts := newDownloadParts(s, target, providerID, session, a)
			task.parts = &parts
		}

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
					task.status.Set(downloadStatus{phase: "saving", received: int64(len(data)), total: int64(len(data))})
					saveDownloadFile(s.cx, task.directory, name, mime, data, func(saved savedDownload, err error) { s.finishDownload(task, saved, err) })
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
	task.status.Update(func(p downloadStatus) downloadStatus { p.phase = "queued"; return p })
	m := &s.downloads
	m.pending = append(m.pending, task)
	m.count.Update(func(n int) int { return n + 1 })
	s.pumpDownloads()
}

func (s *State) retryDownload(task *attachmentDownload) {
	previous := task.status.GetUntracked()
	if previous.phase != "error" {
		return
	}
	if task.directory != "" {
		s.queueDownload(task)
		return
	}
	task.status.Update(func(p downloadStatus) downloadStatus { p.phase = "choosing"; return p })
	s.cx.Run(func() {
		s.downloads.pick(s.cx, func(dir string, err error) {
			if s.ctx.Err() != nil || task.status.GetUntracked().phase != "choosing" {
				return
			}
			if err != nil || dir == "" {
				task.status.Set(previous)
				return
			}
			task.directory = dir
			s.queueDownload(task)
		})
	})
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

func (s *State) removeDownload(task *attachmentDownload) {
	status := task.status.GetUntracked()
	if status.phase == "removed" || status.phase == "saving" {
		return
	}
	m := &s.downloads
	if status.phase == "queued" || status.phase == "downloading" {
		m.count.Update(func(n int) int { return n - 1 })
	}
	task.run = nil
	status.phase = "removed"
	task.status.Set(status)
	m.pending = slices.DeleteFunc(m.pending, func(t *attachmentDownload) bool { return t == task })
	m.tasks.Update(func(list []*attachmentDownload) []*attachmentDownload {
		return slices.DeleteFunc(slices.Clone(list), func(t *attachmentDownload) bool { return t == task })
	})
	if task.cancel != nil {
		task.cancel()
	} else {
		s.discardDownloadParts(task)
	}
}

func (s *State) discardDownloadParts(task *attachmentDownload) {
	parts := task.parts
	if parts == nil {
		return
	}
	task.parts = nil
	for _, other := range s.downloads.tasks.GetUntracked() {
		if other.parts != nil && other.parts.target == parts.target && other.parts.prefix == parts.prefix {
			return // Another download of the same source can still resume from these ranges.
		}
	}
	go func() {
		ctx, stop := context.WithTimeout(s.ctx, 5*time.Second)
		defer stop()
		parts.discard(ctx)
	}()
}

func (s *State) finishDownload(task *attachmentDownload, saved savedDownload, err error) {
	status := task.status.GetUntracked()
	if status.phase == "removed" || err == nil {
		s.discardDownloadParts(task)
		task.run = nil
	}
	if status.phase != "removed" {
		status.phase, status.saved = "complete", saved
		if err != nil {
			if errors.Is(err, errDownloadDirectoryExpired) {
				task.directory = ""
			}
			status.phase = "error"
			if s.dialog.GetUntracked() != "downloads" {
				s.showNotice(task.name + " 下载失败")
			}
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
	case "choosing":
		return "选择下载目录…"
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
		return "下载失败"
	}
	if p.total <= 0 {
		return "正在下载…"
	}
	return fmt.Sprintf("正在下载 %d%%", p.received*100/max(1, p.total))
}
