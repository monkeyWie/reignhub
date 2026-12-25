package hubui

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/attachmentmime"
	"github.com/nsgo-dev/nsgo/core"
)

type savedDownload struct {
	name, path, folderLabel string
}

var errDownloadDirectoryExpired = errors.New("download directory permission expired")

type downloadStatus struct {
	actionError     string
	saved           savedDownload
	readFailed      bool
	phase           string
	received, total int64
}

type attachmentDownload struct {
	target, sessionKey string
	retry              transferRetry
	name               string
	directory          string
	status             *core.Signal[downloadStatus]
	run                func(context.Context)
	parts              *downloadParts
	cancel             context.CancelFunc
}

type downloadManager struct {
	tasks           *core.Signal[[]*attachmentDownload]
	pending         []*attachmentDownload
	running         int
	runningByTarget map[string]int
	count           *core.Signal[int]
	target          *core.Ref
	flights         *core.Signal[[]*downloadFlight]
	pick            func(*core.Scope, func(string, error))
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
	sessionKey := s.key()
	name := downloadName(str(a, "name"))
	mime := attachmentmime.ForFile(name, str(a, "mime"))
	onDirectory := func(dir string, err error) {
		if err != nil {
			s.showNotice(s.messages().CannotPickDownloadDir(err.Error()))
			return
		}
		if dir == "" || s.ctx.Err() != nil {
			return
		}
		if dialog := s.dialog.GetUntracked(); dialog == "preview" || dialog == "text-preview" {
			s.dialog.Set("")
		}
		task := &attachmentDownload{target: target, sessionKey: sessionKey, name: name, directory: dir, status: core.NewSignal(s.cx, downloadStatus{phase: "queued", total: attachmentFileSize(a)})}
		if target != control.LocalTarget && target != "" && a["localData"] == nil {
			parts := newDownloadParts(s, target, providerID, session, a)
			task.parts = &parts
		}

		m := &s.downloads
		m.tasks.Set(append([]*attachmentDownload{task}, m.tasks.GetUntracked()...))
		task.run = func(ctx context.Context) {
			var received atomic.Int64
			received.Store(task.status.GetUntracked().received)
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
			dir := task.directory
			stageDir := downloadStageDirectory(s.cx, dir)
			go func() {
				var readFailed bool
				tmp, err := newDownloadTemp(stageDir)
				if err == nil {
					err = s.writeDownload(ctx, target, providerID, session, a, tmp, report)
					readFailed = err != nil && ctx.Err() == nil && attachmentUnavailable(a) == "" && a["localData"] == nil
					if err == nil {
						err = tmp.close()
					}
					if err != nil {
						tmp.remove()
					}
				}
				if err != nil {
					s.cx.Post(func() {
						task.status.Update(func(p downloadStatus) downloadStatus { p.readFailed = readFailed; return p })
						s.finishDownload(task, savedDownload{}, err)
					})
					return
				}
				// A disposed workspace may drop the post. Until it runs the
				// transfer context owns cleanup of the verified file.
				stop := context.AfterFunc(ctx, tmp.remove)
				s.cx.Post(func() {
					if ctx.Err() != nil || !stop() {
						s.finishDownload(task, savedDownload{}, context.Canceled)
						return
					}
					n := received.Load()
					task.status.Set(downloadStatus{phase: "saving", received: n, total: n})
					saveDownloadFile(s.cx, dir, name, mime, tmp, func(saved savedDownload, err error) { s.finishDownload(task, saved, err) })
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
	task.retry.cancel()
	task.status.Update(func(p downloadStatus) downloadStatus { p.phase, p.readFailed = "queued", false; return p })
	m := &s.downloads
	m.pending = append(m.pending, task)
	m.count.Update(func(n int) int { return n + 1 })
	s.pumpDownloads()
}

func (task *attachmentDownload) canResume() bool {
	status := task.status.GetUntracked()
	return status.phase == "error" && status.readFailed && task.directory != "" && task.run != nil
}

func (s *State) chooseDownloadDirectory(task *attachmentDownload) {
	previous := task.status.GetUntracked()
	if previous.phase != "error" || task.directory != "" || task.run == nil {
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
	if m.runningByTarget == nil {
		m.runningByTarget = make(map[string]int)
	}
	for i := 0; i < len(m.pending); {
		task := m.pending[i]
		if task.run == nil {
			copy(m.pending[i:], m.pending[i+1:])
			m.pending[len(m.pending)-1] = nil
			m.pending = m.pending[:len(m.pending)-1]
			continue
		}
		if m.runningByTarget[task.target] >= maxActiveDownloadsPerConn {
			i++
			continue
		}
		copy(m.pending[i:], m.pending[i+1:])
		m.pending[len(m.pending)-1] = nil
		m.pending = m.pending[:len(m.pending)-1]
		m.running++
		m.runningByTarget[task.target]++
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
	task.retry.cancel()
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
		}
		task.status.Set(status)
		s.downloads.count.Update(func(n int) int { return n - 1 })
	}
	task.cancel()
	task.cancel = nil
	s.downloads.running--
	if n := s.downloads.runningByTarget[task.target]; n <= 1 {
		delete(s.downloads.runningByTarget, task.target)
	} else {
		s.downloads.runningByTarget[task.target] = n - 1
	}
	if task.canResume() {
		task.retry.schedule(s, task.target, func() {
			if task.canResume() {
				s.queueDownload(task)
			}
		})
	}
	s.pumpDownloads()
}

func (p downloadStatus) label(l locales.Messages) string {
	if p.actionError != "" {
		return p.actionError
	}
	switch p.phase {
	case "choosing":
		return l.DownloadChoosingDir()
	case "queued":
		return l.DownloadWaiting()
	case "saving":
		return l.DownloadSaving()
	case "complete":
		if isWeb() {
			return l.DownloadHandedToBrowser()
		}
		if p.saved.folderLabel != "" {
			return l.DownloadSavedInFolder(p.saved.folderLabel)
		}
		return l.DownloadSaved()
	case "error":
		if p.readFailed {
			return l.DownloadInterruptedRetry()
		}
		return l.DownloadFailed()
	}
	if p.total <= 0 {
		return l.DownloadInProgress()
	}
	return l.DownloadPercent(int(p.received * 100 / max(1, p.total)))
}
