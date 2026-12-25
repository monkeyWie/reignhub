package hubui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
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
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	mdtext "github.com/yuin/goldmark/text"
)

type messageLink struct {
	href string
	path string
	code bool
}

func (s *State) localFileActions(cx *core.Scope) bool {
	return s.target == control.LocalTarget && !isWeb() && !s.mobileClient && cx.Env().Desktop()
}

func localMessagePath(href, cwd string) string {
	base, _, query := strings.Cut(href, "?")
	path, location := filelink.Path(base)
	if path == "" || (!filelink.IsHTML(path) && (query || location && !filelink.IsMarkdown(path))) {
		return ""
	}
	return filelink.Resolve(base, cwd)
}

func messageAttachment(m Message, href string) Object {
	for _, a := range m.Attachments {
		if str(a, "source") == href {
			return a
		}
	}
	return nil
}

// Native inputs and old Markdown exports can both have a source. Match only
// destinations in the visible body, after removing the Provider's input list.
// Keep m.Attachments intact for link clicks and embedded images.
func userInputAttachments(m Message) []Object {
	if m.Role != "user" || len(m.Attachments) == 0 {
		return m.Attachments
	}
	linked := make(map[string]bool)
	for _, a := range m.Attachments {
		if src := str(a, "source"); src != "" && !flag(a, "inline") {
			linked[src] = false
		}
	}
	if len(linked) > 0 && strings.Contains(m.Text, "[") {
		body := userMessageBody(m, linked)
		tree := goldmark.DefaultParser().Parse(mdtext.NewReader([]byte(body)))
		_ = ast.Walk(tree, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if link, ok := node.(*ast.Link); ok && entering {
				src := string(link.Destination)
				if _, exists := linked[src]; exists {
					linked[src] = true
				}
			}
			return ast.WalkContinue, nil
		})
	}
	derived := func(a Object) bool { return flag(a, "inline") || linked[str(a, "source")] }
	if !slices.ContainsFunc(m.Attachments, derived) {
		return m.Attachments
	}
	return slices.DeleteFunc(slices.Clone(m.Attachments), derived)
}

func messageWebURL(href string) bool {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(href, " \t\r\n\\") {
		return false
	}
	return true
}

func (s *State) messageLinkSpan(label string, link messageLink, width func() core.Points, open func(string), get func() Message) core.Span {
	return core.Span{Content: label, Attachment: core.Func(func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		menu := core.NewSignal(cx, false)
		trigger := core.Text{Content: label, Role: core.RoleLink, Selectable: core.SelectableOff,
			OnPress: func(core.PressEvent) {
				if !menu.GetUntracked() {
					open(link.href)
				}
			},
			// Claim the hold on the link itself. Otherwise the surrounding
			// selection area can also show the system word-selection menu.
			OnLongPress: func(core.PressEvent) { menu.Set(true) },
			StyleFunc: func() core.Style {
				style := core.Style{MaxWidth: core.Pt(width()), Cursor: core.CursorPointer, TextDecoration: core.TextDecorationUnderline}
				if link.code {
					style = ui.TypeCode.Merge(style)
					style.FontFamily = codeFont(cx)
					style.Background, style.CornerRadius = palette(cx).code, 4
				}
				return style
			}}
		if link.path != "" {
			owner := s.key()
			return contextMenu{Trigger: trigger, Open: menu, Children: []core.Node{
				contextMenuItem{TestID: "message-reveal-file", Text: openInFileManagerLabel(cx), Icon: lucide.FolderOpen, OnSelect: func() {
					if owner == s.key() && s.localFileActions(cx) {
						s.revealLocalLink(link.path, messageAttachment(get(), link.href))
					}
				}},
				contextMenuItem{TestID: "message-copy-path", Text: l.CopyWorkingPath(), Icon: lucide.Copy, OnSelect: func() {
					s.copy(link.path)
				}},
			}}
		}
		return contextMenu{Trigger: trigger, Open: menu, Children: s.webLinkItems(cx, link.href, open, func() { menu.Set(false) })}
	})}
}

func (s *State) webLinkItems(cx *core.Scope, href string, open func(string), closeMenu func()) []core.Node {
	l := locales.For(cx)
	items := []core.Node{
		contextMenuItem{TestID: "message-copy-link", Text: l.CopyLink(), Icon: lucide.Copy, OnSelect: func() {
			closeMenu()
			s.copy(href)
		}},
	}
	if !isWeb() {
		items = append(items, contextMenuItem{TestID: "message-open-browser", Text: l.OpenInAppBrowser(), Icon: lucide.Globe, OnSelect: func() {
			closeMenu()
			open(href)
		}})
	}
	return items
}

// A multi-line view embedded in text can occupy only one line of a
// fixed-height paragraph on Android. Keep the actual characters in the
// paragraph so wrapping, hit testing and selection use the same layout.
func touchLinkSpan(cx *core.Scope, label string, link messageLink, open func(string), hold func(string, core.Point)) core.Span {
	span := core.Span{Content: label,
		OnPress:     func(core.PressEvent) { open(link.href) },
		OnLongPress: func(e core.PressEvent) { hold(link.href, e.PagePosition) },
	}
	if link.code {
		span.StyleFunc = func() core.Style {
			st := ui.TypeCode
			st.FontFamily = codeFont(cx)
			st.Background, st.CornerRadius = palette(cx).code, 4
			return st
		}
	}
	return span
}

func (s *State) touchLinkMenu(cx *core.Scope, open func(string)) (core.Node, func(string, core.Point)) {
	type heldLink struct {
		href string
		at   core.Point
	}
	held := core.NewSignal(cx, heldLink{})
	dismiss := func() { held.Set(heldLink{}) }
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		link := held.Get()
		if link.href == "" {
			return nil
		}
		return core.Overlay{
			Role: core.RoleMenu, Label: link.href,
			AnchorBounds: func() core.Bounds { return core.Bounds{Origin: link.at} },
			Placement:    core.PlaceBottom, Align: core.AlignStart, Margin: 8, Offset: 2,
			StyleFunc:      func() core.Style { return contextMenuSurface(cx) },
			OnPressOutside: func(core.Point) { dismiss() }, OnCancel: dismiss,
			Children: s.webLinkItems(cx, link.href, open, dismiss)}
	})
	return menu, func(href string, at core.Point) { held.Set(heldLink{href, at}) }
}

func (s *State) openLink(cx *core.Scope, m Message, href string) {
	s.openLinkFrom(cx, m, href, nil)
}

func (s *State) openLinkFrom(cx *core.Scope, m Message, href string, origin *core.Point) {
	s.clearLinkLookup()
	if u, err := webpreview.Parse(href); err == nil {
		s.openService(s.target, u, "", portSourceMessage)
		return
	}
	if u, err := url.Parse(href); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		if !isWeb() && u.Hostname() != "" && u.User == nil {
			s.displayPreview(servicePreview{device: s.target, source: u})
		} else {
			cx.OpenURL(href, nil)
		}
		return
	}
	path, location := filelink.Path(href)
	markdown := filelink.IsMarkdown(path)
	attachment := messageAttachment(m, href)
	if s.target == control.LocalTarget && !isWeb() {
		base, _, _ := strings.Cut(href, "?")
		if file, _ := filelink.Path(base); filelink.IsHTML(file) || htmlAttachment(attachment) {
			s.openLocalHTML(attachment, href)
			return
		}
		if path := localMessagePath(href, s.messageCWD()); path != "" {
			if m.Role == "assistant" && s.localFileActions(cx) && (attachment == nil || str(attachment, "state") == "missing") {
				owner := s.sessionGeneration
				s.runAction("message-path:"+path, func(context.Context) (any, error) {
					info, err := os.Stat(path)
					return err == nil && info.IsDir(), nil
				}, func(directory any) {
					if owner != s.sessionGeneration {
						return
					}
					if directory == true {
						s.openSessionFolder(path)
						return
					}
					s.openMessagePath(m, attachment, path, markdown)
				})
				return
			}
			s.openMessagePath(m, attachment, path, markdown)
			return
		}
	}
	if location && !markdown {
		return
	}
	// New user links have no attachment until clicked. An older transcript can
	// still carry a scoped export, which remains usable without another lookup.
	if (attachment == nil || str(attachment, "state") == "tooLarge") && s.target != control.LocalTarget && path != "" && (m.Role == "assistant" || m.Role == "user" || filelink.IsRasterImage(path)) {
		if s.resolveMessageLink(m, href, origin) {
			return
		}
	}
	s.openLinkedAttachment(m, href, attachment, origin)
}

func (s *State) openMessagePath(m Message, attachment Object, path string, markdown bool) {
	switch {
	case filelink.IsRasterImage(path) || str(attachment, "kind") == "image":
		s.previewLocalImage(m, attachment, path)
	case markdown || markdownAttachment(attachment) || previewableTextName(filepath.Base(path), ""):
		s.openTextPreview(attachment, path)
	default:
		s.revealFile(path)
	}
}

func (s *State) openLinkedAttachment(m Message, href string, attachment Object, origin *core.Point) {
	path, _ := filelink.Path(href)
	markdown := filelink.IsMarkdown(path)
	if attachment != nil {
		if (markdown || markdownAttachment(attachment)) && attachmentFileSize(attachment) <= maxTextPreviewBytes {
			s.openTextPreview(attachment, "")
			return
		}
		if detail := attachmentUnavailable(attachment); detail != "" {
			s.showNotice(detail)
			return
		}
		if str(attachment, "kind") == "image" && attachmentFileSize(attachment) <= maxPreviewBytes {
			s.previewAttachment(m, attachment)
			return
		}
		s.download(attachment, origin)
		return
	}
	// File references without a Provider-exported attachment cannot authorize
	// arbitrary remote filesystem reads. Explain the missing action explicitly.
	if markdown {
		s.showNotice(s.messages().LinkedPreviewUnavailable())
	} else if path != "" {
		s.showNotice(s.messages().LinkedFileUnavailable())
	}
}

type messageLinkLookup struct {
	pending    *core.Signal[string]
	cancel     context.CancelFunc
	generation uint64
	files      map[historyRowID]Object // scoped to the currently open session
}

// Only a click in a local session can create a gallery item from a path.
// Keep the bytes in the gallery, never in the transcript or asset cache.
func (s *State) previewLocalImage(m Message, a Object, path string) {
	owner, generation := s.key(), s.linkLookup.generation
	ctx, cancel := context.WithCancel(s.ctx)
	s.linkLookup.cancel = cancel
	s.trackLinkLookup(ctx, m.ID)
	s.runActionResult(ctx, fmt.Sprintf("local-image:%d", generation), true, func(ctx context.Context) (any, error) {
		data, err := readAttachmentFile(core.File{Path: path})
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
			return nil, errors.New(locales.Current().UnrecognizedImageFormat())
		}
		return data, nil
	}, func(v any, err error) {
		defer cancel()
		if owner != s.key() || generation != s.linkLookup.generation || ctx.Err() != nil {
			return
		}
		s.linkLookup.cancel = nil
		s.linkLookup.pending.Set("")
		if s.dialog.GetUntracked() != "" {
			return
		}
		if err != nil {
			if os.IsNotExist(err) && str(a, "kind") == "image" && attachmentUnavailable(a) == "" {
				s.previewAttachment(m, a)
				return
			}
			s.showNotice(s.messages().PreviewImageFailed(err.Error()))
			return
		}
		data := v.([]byte)
		photo := copyObject(a)
		photo["name"], photo["source"], photo["kind"] = filepath.Base(path), path, "image"
		photo["mime"], photo["size"], photo["localData"] = http.DetectContentType(data), len(data), data
		m.Attachments = slices.Clone(m.Attachments)
		if id := str(a, "id"); id != "" {
			for i, item := range m.Attachments {
				if str(item, "id") == id {
					m.Attachments[i] = photo
				}
			}
		} else {
			photo["id"] = "local-" + hashBytes([]byte(path))
			m.Attachments = append(m.Attachments, photo)
		}
		s.previewAttachment(m, photo)
	})
}

func (s *State) trackLinkLookup(ctx context.Context, id string) {
	generation := s.linkLookup.generation
	s.cx.AfterFunc(300*time.Millisecond, func() {
		if ctx.Err() == nil && generation == s.linkLookup.generation {
			s.linkLookup.pending.Set(id)
		}
	})
}

func (s *State) clearLinkLookup() {
	if s.linkLookup.cancel != nil {
		s.linkLookup.cancel()
		s.linkLookup.cancel = nil
		s.linkLookup.pending.Set("")
	}
	s.linkLookup.generation++
}

func (l *messageLinkLookup) remember(key historyRowID, a Object) {
	if l.files == nil || len(l.files) >= 64 {
		l.files = make(map[historyRowID]Object)
	}
	l.files[key] = a
}

func (s *State) resolveMessageLink(m Message, href string, origin *core.Point) bool {
	item, ok := strings.CutPrefix(m.ID, m.Turn+"|")
	target, p, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	if !ok || m.Turn == "" || item == "" || session == "" {
		return false
	}
	cacheKey := historyRowID{turn: m.ID, item: href}
	open := func(a Object) {
		m.Attachments = append(slices.Clone(m.Attachments), a)
		s.openLinkedAttachment(m, href, a, origin)
	}
	if a := s.linkLookup.files[cacheKey]; a != nil {
		open(a)
		return true
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.linkLookup.cancel = cancel
	gen, owner := s.linkLookup.generation, s.sessionGeneration
	path, _ := filelink.Path(href)
	imageLink := filelink.IsRasterImage(path)
	l := s.messages()
	s.trackLinkLookup(ctx, m.ID)
	go func() {
		a, err := resolveAttachment(ctx, s.api, target, p, session, m.Turn, item, href)
		cancel()
		s.cx.Post(func() {
			if gen != s.linkLookup.generation || owner != s.sessionGeneration || s.ctx.Err() != nil {
				return
			}
			s.linkLookup.cancel = nil
			s.linkLookup.pending.Set("")
			switch {
			case err != nil:
				s.showNotice(l.LinkLookupFailed())
			case str(a, "id") == "" || str(a, "source") != href || imageLink && str(a, "kind") != "image":
				if imageLink {
					s.showNotice(l.LinkedImageUnavailable())
				} else {
					s.openLinkedAttachment(m, href, nil, origin)
				}
			case attachmentUnavailable(a) != "":
				s.showNotice(attachmentUnavailable(a))
			default:
				s.linkLookup.remember(cacheKey, a)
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
			s.error = s.messages().CannotRevealFile(err.Error())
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
	if !s.localFileActions(cx) || a == nil {
		return false
	}
	if str(a, "state") == "ready" && str(a, "id") != "" {
		return true
	}
	native, linked := attachmentSourcePaths(a, s.messageCWD())
	return native != "" || linked != ""
}

func (s *State) revealLocalLink(path string, a Object) {
	if str(a, "state") != "ready" || str(a, "id") == "" {
		s.revealFile(path)
		return
	}
	s.revealLocalAttachment(a, path)
}

func (s *State) revealAttachment(a Object) {
	if !s.canRevealAttachment(s.cx, a) {
		return
	}
	native, linked := attachmentSourcePaths(a, s.messageCWD())
	s.revealLocalAttachment(a, native, linked)
}

func (s *State) revealLocalAttachment(a Object, paths ...string) {
	s.withLocalFile(a, "reveal", paths, func(path string, err error) {
		if err != nil {
			s.error = s.messages().CannotRevealAttachment(err.Error())
			return
		}
		s.revealFile(path)
	})
}

func htmlAttachment(a Object) bool {
	return str(a, "kind") == "file" && filelink.IsHTML(str(a, "name"))
}

func localHTMLFile(path string) bool {
	return filepath.IsAbs(path) && filelink.IsHTML(path) && !strings.HasPrefix(filepath.ToSlash(path), "//")
}

// A native attachment name can contain literal #, ? and %. Only split URL
// components for a link, and resolve it against the owning session's directory.
func (s *State) openLocalHTML(a Object, href string) {
	if s.target != control.LocalTarget || isWeb() {
		return
	}
	file, _ := attachmentSourcePaths(a, s.messageCWD())
	u := &url.URL{Scheme: "file"}
	if !localHTMLFile(file) {
		card := href == ""
		if card {
			href = str(a, "source")
		}
		base, fragment, _ := strings.Cut(href, "#")
		base, u.RawQuery, _ = strings.Cut(base, "?")
		u.Fragment, _ = url.PathUnescape(fragment)
		file = filelink.Resolve(base, s.messageCWD())
		if !localHTMLFile(file) || card && filepath.Base(file) != str(a, "name") {
			file = ""
		}
	}
	s.withLocalFile(a, "html", []string{file}, func(path string, err error) {
		l := s.messages()
		if err != nil {
			s.error = l.WebLoadFailed() + err.Error()
			return
		}
		if !localHTMLFile(path) {
			s.error = l.VisualizationUnavailable()
			return
		}
		u.Path = "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")
		s.displayPreview(servicePreview{device: control.LocalTarget, source: u})
	})
}

// Prefer the live file. A named attachment copy can only be requested from
// the local host within the session that exported it.
func (s *State) withLocalFile(a Object, action string, paths []string, done func(string, error)) {
	if s.target != control.LocalTarget || isWeb() {
		return
	}
	id, provider, session := str(a, "id"), str(s.selected, "providerId"), str(s.selected, "id")
	archived := str(a, "state") == "ready" && id != ""
	owner := s.key()
	key := action + ":" + owner + "|" + id + "|" + strings.Join(paths, "|")
	s.runActionResult(s.ctx, key, true, func(ctx context.Context) (any, error) {
		for _, path := range paths {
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
			return nil, errors.New(locales.Current().AttachmentSourceGone())
		}
		return rpc(ctx, s.api, control.LocalTarget, provider, session, "host.attachment.path", Object{"params": Object{"id": id}})
	}, func(v any, err error) {
		if owner != s.key() {
			return
		}
		path, _ := v.(string)
		if err == nil && !filepath.IsAbs(path) {
			err = errors.New(locales.Current().AttachmentSourceGone())
		}
		done(path, err)
	})
}

func resolveAttachment(ctx context.Context, api API, target, provider, session, turn, item, href string) (Object, error) {
	v, err := rpc(ctx, api, target, provider, session, "attachment.resolve", Object{"turn": turn, "params": Object{"item": item, "source": href}, "fresh": true})
	return object(v), err
}
