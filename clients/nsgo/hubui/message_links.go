package hubui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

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
	if u, err := webpreview.Parse(href); err == nil {
		s.openService(s.target, u, "", locales.For(s.cx).PortFromMessage())
		return
	}
	if u, err := url.Parse(href); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		if customWindow(cx) && u.Host != "" && u.User == nil {
			s.displayPreview(servicePreview{source: u})
		} else {
			cx.OpenURL(href, nil)
		}
		return
	}
	if _, location := filelink.Path(href); location {
		return
	}
	if s.target == control.LocalTarget {
		if path := filelink.Resolve(href, s.messageCWD()); path != "" {
			s.revealFile(path)
			return
		}
	}
	for _, a := range m.Attachments {
		if str(a, "source") == href {
			if detail := attachmentUnavailable(a); detail != "" {
				s.showNotice(detail)
				return
			}
			s.download(a, origin)
			return
		}
	}
	// File references without a Provider-exported attachment cannot authorize
	// arbitrary remote filesystem reads. Explain the missing action explicitly.
	if path, _ := filelink.Path(href); path != "" {
		s.showNotice("所在设备没有提供此文件的下载附件")
	}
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
	if _, location := filelink.Path(source); !location {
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
