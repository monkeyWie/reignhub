package hubui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func (s *State) openLink(cx *core.Scope, m Message, href string) {
	s.openLinkFrom(cx, m, href, nil)
}

func (s *State) openLinkFrom(cx *core.Scope, m Message, href string, origin *core.Point) {
	s.clearLinkLookup()
	if u, err := webpreview.Parse(href); err == nil {
		s.openService(s.target, u, "", locales.For(s.cx).PortFromMessage())
		return
	}
	if u, err := url.Parse(href); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		if customWindow(cx) && u.Host != "" && u.User == nil {
			s.displayPreview(servicePreview{device: s.target, source: u})
		} else {
			cx.OpenURL(href, nil)
		}
		return
	}
	path, location := filelink.Path(href)
	markdown := filelink.IsMarkdown(path)
	if location && !markdown {
		return
	}
	var attachment Object
	for _, a := range m.Attachments {
		if str(a, "source") == href {
			attachment = a
			break
		}
	}
	if s.target == control.LocalTarget && (!markdown || !isWeb()) {
		if path := filelink.Resolve(href, s.messageCWD()); path != "" {
			if markdown {
				s.openTextPreview(attachment, path)
				return
			}
			s.revealFile(path)
			return
		}
	}
	if attachment == nil && s.target != control.LocalTarget && filelink.IsRasterImage(path) {
		if s.resolveImageLink(m, href) {
			return
		}
	}
	if attachment != nil {
		if markdown || markdownAttachment(attachment) {
			s.openTextPreview(attachment, "")
			return
		}
		if detail := attachmentUnavailable(attachment); detail != "" {
			s.showNotice(detail)
			return
		}
		if str(attachment, "kind") == "image" {
			s.previewAttachment(m, attachment)
			return
		}
		s.download(attachment, origin)
		return
	}
	// File references without a Provider-exported attachment cannot authorize
	// arbitrary remote filesystem reads. Explain the missing action explicitly.
	if markdown {
		s.showNotice("所在设备没有提供此文件的预览附件")
	} else if path != "" {
		s.showNotice("所在设备没有提供此文件的下载附件")
	}
}

type imageLinkLookup struct {
	cancel     context.CancelFunc
	generation uint64
	files      map[historyRowID]Object // scoped to the currently open session
}

func (s *State) clearLinkLookup() {
	if s.linkLookup.cancel != nil {
		s.linkLookup.cancel()
		s.linkLookup.cancel = nil
	}
	s.linkLookup.generation++
}

func (s *State) resolveImageLink(m Message, href string) bool {
	item, ok := strings.CutPrefix(m.ID, m.Turn+"|")
	target, p, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	if !ok || m.Turn == "" || item == "" || session == "" {
		return false
	}
	cacheKey := historyRowID{turn: m.ID, item: href}
	open := func(a Object) {
		m.Attachments = append(slices.Clone(m.Attachments), a)
		s.previewAttachment(m, a)
	}
	if a := s.linkLookup.files[cacheKey]; a != nil {
		open(a)
		return true
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	s.linkLookup.cancel = cancel
	gen, owner := s.linkLookup.generation, s.sessionGeneration
	// A fast archive hit opens directly. Show progress for slower host reads.
	stopNotice := s.cx.AfterFunc(350*time.Millisecond, func() {
		if gen == s.linkLookup.generation && owner == s.sessionGeneration {
			s.showNotice("正在获取图片…")
		}
	})
	go func() {
		v, err := rpc(ctx, s.api, target, p, session, "attachment.resolve", Object{"turn": m.Turn, "params": Object{"item": item, "source": href}, "fresh": true})
		cancel()
		s.cx.Post(func() {
			stopNotice()
			if gen != s.linkLookup.generation || owner != s.sessionGeneration || s.ctx.Err() != nil {
				return
			}
			s.linkLookup.cancel = nil
			a := object(v)
			switch {
			case err != nil:
				s.showNotice("无法获取图片：" + err.Error())
			case str(a, "id") == "" || str(a, "source") != href || str(a, "kind") != "image":
				s.showNotice("所在设备没有提供这张图片")
			case attachmentUnavailable(a) != "":
				s.showNotice(attachmentUnavailable(a))
			default:
				if s.notice == "正在获取图片…" {
					s.showNotice("")
				}
				if s.linkLookup.files == nil || len(s.linkLookup.files) >= 64 {
					s.linkLookup.files = make(map[historyRowID]Object)
				}
				s.linkLookup.files[cacheKey] = a
				open(a)
			}
		})
	}()
	return true
}

func (s *State) messageCWD() string {
	if cwd := str(s.selected, "cwd"); cwd != "" {
		return cwd
	}
	return str(object(s.transcript["session"]), "cwd")
}

func (s *State) revealFile(path string) {
	// The system request belongs to the workspace even if the row is recycled.
	desktop.RevealFile(s.cx, path, func(err error) {
		if err != nil {
			s.error = "无法显示文件位置：" + err.Error()
			s.changed()
		}
	})
}

// Providers can record either a native path (including literal # and %) or a Markdown destination.
func attachmentSourcePaths(a Object, cwd string) (native, linked string) {
	source := str(a, "source")
	if filepath.IsAbs(source) && !strings.HasPrefix(source, "//") && filepath.Base(source) == str(a, "name") {
		native = filepath.Clean(source)
	}
	if path, location := filelink.Path(source); !location || filelink.IsMarkdown(path) {
		linked = filelink.Resolve(source, cwd)
	}
	if native != "" && (linked == native || filepath.Base(linked) != str(a, "name")) {
		linked = ""
	}
	return native, linked
}

func (s *State) canRevealAttachment(cx *core.Scope, a Object) bool {
	if s.target != control.LocalTarget || isWeb() || s.mobileClient || !cx.Env().Desktop() || a == nil {
		return false
	}
	if str(a, "state") == "ready" && str(a, "id") != "" {
		return true
	}
	native, linked := attachmentSourcePaths(a, s.messageCWD())
	return native != "" || linked != ""
}

func (s *State) revealAttachment(a Object) {
	if !s.canRevealAttachment(s.cx, a) {
		return
	}
	native, linked := attachmentSourcePaths(a, s.messageCWD())
	id, provider, session := str(a, "id"), str(s.selected, "providerId"), str(s.selected, "id")
	archived := str(a, "state") == "ready" && id != ""
	owner := s.key()
	s.runActionResult(s.ctx, "reveal:"+owner+"|"+id, true, func(ctx context.Context) (any, error) {
		for _, path := range []string{native, linked} {
			if path == "" {
				continue
			}
			info, err := os.Stat(path)
			if err == nil && info.Mode().IsRegular() {
				return path, nil
			}
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
		}
		if !archived {
			return nil, fmt.Errorf("附件源文件已不存在")
		}
		return rpc(ctx, s.api, control.LocalTarget, provider, session, "host.attachment.path", Object{"params": Object{"id": id}})
	}, func(v any, err error) {
		if owner != s.key() {
			return
		}
		path, _ := v.(string)
		if err != nil || !filepath.IsAbs(path) {
			s.error = "无法显示附件所在位置"
			if err != nil {
				s.error += "：" + err.Error()
			}
			return
		}
		s.revealFile(path)
	})
}
