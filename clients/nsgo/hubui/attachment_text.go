package hubui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const maxTextPreviewBytes = 8 << 20

func validPreviewText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

func markdownAttachment(a Object) bool {
	mime, _, _ := strings.Cut(strings.ToLower(str(a, "mime")), ";")
	return str(a, "kind") == "file" && (filelink.IsMarkdown(str(a, "name")) || mime == "text/markdown" || mime == "text/x-markdown")
}

func previewableText(a Object) bool {
	if str(a, "kind") != "file" || a["size"] == nil || number(a, "size") < 0 || number(a, "size") > maxTextPreviewBytes {
		return false
	}
	if markdownAttachment(a) {
		return true
	}
	return previewableTextName(str(a, "name"), str(a, "mime"))
}

func previewableTextName(name, mediaType string) bool {
	mime, _, _ := strings.Cut(strings.ToLower(mediaType), ";")
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".csv", ".log", ".json", ".xml", ".yaml", ".yml", ".toml", ".ini", ".html", ".css", ".js", ".go", ".py", ".sh", ".ts", ".rs", ".sql":
		return mime == "" || strings.HasPrefix(mime, "text/") || mime == "application/json" || mime == "application/xml" || mime == "application/javascript" || mime == "application/yaml"
	}
	return false
}

// localPath is resolved only for a file explicitly opened on the local device.
// Remote attachment metadata never supplies a controller filesystem path.
type textFilePreview struct {
	attachment Object
	localPath  string
}

func (s *State) openTextPreview(a Object, localPath string) {
	if s.target == control.LocalTarget && !isWeb() && localPath == "" && markdownAttachment(a) {
		// A card and the equivalent Markdown link open the same working file.
		// Prefer native filenames containing literal # or % before decoding links.
		native, linked := attachmentSourcePaths(a, s.messageCWD())
		localPath = native
		if localPath == "" && linked != "" && filepath.Base(linked) == str(a, "name") {
			localPath = linked
		}
	}
	s.textPreview = textFilePreview{attachment: a, localPath: localPath}
	s.dialog.Set("text-preview")
}

func (f textFilePreview) name() string {
	if f.localPath != "" {
		return filepath.Base(f.localPath)
	}
	return str(f.attachment, "name")
}

var (
	errTextPreviewSize       = errors.New("text preview exceeds size limit")
	errTextPreviewNotRegular = errors.New("only regular files can be previewed")
	errTextPreviewInvalid    = errors.New("file cannot be displayed as text")
)

func readLocalPreview(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errTextPreviewNotRegular
	}
	if info.Size() > maxTextPreviewBytes {
		return nil, errTextPreviewSize
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxTextPreviewBytes+1))
	if err == nil && len(b) > maxTextPreviewBytes {
		return nil, errTextPreviewSize
	}
	if err == nil && !validPreviewText(b) {
		return nil, errTextPreviewInvalid
	}
	return b, err
}

func textPreviewErrorText(l locales.Messages, err error) string {
	switch {
	case errors.Is(err, errTextPreviewSize):
		return l.TextPreviewSizeLimit()
	case errors.Is(err, errTextPreviewNotRegular):
		return l.PreviewRegularFileOnly()
	case errors.Is(err, errTextPreviewInvalid):
		return l.CannotDisplayAsText()
	default:
		return err.Error()
	}
}

func (s *State) readTextPreview(ctx context.Context, target, provider, session string, f textFilePreview) ([]byte, error) {
	if f.localPath != "" {
		b, err := readLocalPreview(f.localPath)
		if !errors.Is(err, os.ErrNotExist) || f.attachment == nil {
			return b, err
		}
	}
	if !previewableText(f.attachment) {
		return nil, errTextPreviewSize
	}
	return s.attachmentBytes(ctx, target, provider, session, f.attachment, false)
}

func (s *State) textFileDialog(cx *core.Scope, f textFilePreview, close func()) core.Node {
	l := locales.For(cx)
	full := core.NewSignal(cx, false)
	mode := core.NewSignal(cx, markdownPreviewRendered)
	markdown := filelink.IsMarkdown(f.name()) || markdownAttachment(f.attachment)
	filename := singleLine(cx, f.name, 14, false)
	filenameView := core.View{Tooltip: tooltipCard(cx, label(cx, f.name(), 13, false)), Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{filename}}
	var actions []textPreviewAction
	if f.localPath != "" && cx.Env().Desktop() && !s.mobileClient || s.canRevealAttachment(cx, f.attachment) {
		actions = append(actions, textPreviewAction{id: "text-preview-reveal", title: openInFileManagerLabel(cx), icon: lucide.FolderOpen, run: func() {
			if f.localPath != "" {
				s.revealFile(f.localPath)
			} else {
				s.revealAttachment(f.attachment)
			}
		}})
	}
	downloadFile := f.attachment
	if downloadFile != nil {
		ref := new(core.Ref)
		actions = append(actions, textPreviewAction{id: "text-preview-download", title: l.DownloadFile(), icon: lucide.Download, ref: ref,
			run: func() { s.download(downloadFile, downloadOrigin(ref)) }})
	}
	expand := func() textPreviewAction {
		if full.Get() {
			return textPreviewAction{id: "text-preview-fullscreen", title: l.RestorePreviewSize(), icon: lucide.Minimize, run: func() { full.Set(false) }}
		}
		return textPreviewAction{id: "text-preview-fullscreen", title: l.ExpandVisualization(), icon: lucide.Maximize, run: func() { full.Set(true) }}
	}
	dismiss := textPreviewAction{id: "text-preview-close", title: l.CloseWebPreview(), icon: lucide.X, run: close}.button(cx)
	dismiss.Ref = new(core.Ref)
	toolbar := core.View{TestID: "text-preview-toolbar", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.Shrink(0)}, Children: []core.Node{
		filenameView,
		core.Dynamic(func(cx *core.Scope) core.Node {
			compact := cx.Env().Window().Width < compactBreakpoint
			var controls []core.Node
			if markdown {
				controls = append(controls, markdownPreviewControls(cx, mode, compact))
			}
			if compact {
				var items []core.Node
				for _, action := range actions {
					items = append(items, action.item(cx))
				}
				items = append(items, core.Dynamic(func(cx *core.Scope) core.Node { return expand().item(cx) }))
				return core.Group(append(controls, textPreviewMenu(cx, "text-preview-more", l.TextPreviewMoreActions(), glyph(cx, lucide.Ellipsis, 18), items)))
			}
			for _, action := range actions {
				controls = append(controls, action.button(cx))
			}
			return core.Group(append(controls, core.Dynamic(func(cx *core.Scope) core.Node { return expand().button(cx) })))
		}),
		dismiss,
	}}
	children := []core.Node{toolbar}
	children = append(children, s.attachmentTextPreview(cx, f, markdown, mode.Get, func(data []byte) {
		if f.localPath != "" && f.attachment != nil {
			// Save the exact version on screen even if the editor writes again.
			downloadFile = copyObject(f.attachment)
			downloadFile["localData"], downloadFile["size"] = data, len(data)
		}
	}))
	// Keep the opaque reading background on an unbordered inner surface: on
	// Apple platforms, toggling a dialog's BorderWidth from 1 to 0 while
	// Background stays equal drops the rim-cover sublayer without repainting
	// the outer CALayer's backgroundColor.
	surface := core.View{TestID: "text-preview-surface", Style: fill.Merge(core.Style{Overflow: core.Hidden, Gap: 8}), StyleFunc: func() core.Style {
		p := palette(cx)
		st := core.Style{Background: p.background, Padding: core.All(12)}
		if full.Get() {
			inset := cx.Env().SafeArea()
			st.Padding = core.Edges{Top: max(inset.Top, 12), Right: max(inset.Right, 12), Bottom: max(inset.Bottom, 12), Left: max(inset.Left, 12)}
		}
		return st
	}, Children: children}
	return base.Dialog{TestID: "dialog-text-preview", Label: f.name(), Open: func() bool { return true }, OnOpen: func() {
		if !ui.Touch(cx) {
			dismiss.Ref.Focus()
		}
	}, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	},
		BackdropStyleFunc: func() core.Style {
			if full.Get() {
				return core.Style{Background: palette(cx).background}
			}
			return core.Style{Background: core.RGB(0x000000).Faded(.65)}
		}, PopupStyleFunc: func() core.Style {
			p := palette(cx)
			style := core.Style{Background: p.background, Overflow: core.Hidden}
			if full.Get() {
				style.Width, style.Height = core.Pct(100), core.Pct(100)
			} else {
				window := cx.Env().Window()
				style.Width, style.Height = core.Pt(min(760, max(1, window.Width-24))), core.Pt(min(720, window.Height*.78))
				style.BorderColor, style.BorderWidth, style.CornerRadius = p.border, 1, 14
			}
			return style
		}, Children: []core.Node{surface}}
}

type markdownPreviewMode uint8

const (
	markdownPreviewRendered markdownPreviewMode = iota
	markdownPreviewSource
	markdownPreviewSplit
)

type textPreviewAction struct {
	id, title string
	icon      func() *core.SVG
	run       func()
	ref       *core.Ref
}

func textPreviewIconSize(cx *core.Scope) core.Points {
	if ui.Touch(cx) {
		return 44
	}
	return 30
}

func (a textPreviewAction) button(cx *core.Scope) core.View {
	b := contextualIconButton(cx, a.id, a.title, a.icon, a.run)
	size := textPreviewIconSize(cx)
	b.Style.Width, b.Style.Height, b.Style.Padding = core.Pt(size), core.Pt(size), core.All((size-16)/2)
	b.Ref = a.ref
	return b
}

func (a textPreviewAction) item(cx *core.Scope) base.MenuItem {
	return base.MenuItem{TestID: a.id, Label: a.title, OnSelect: a.run,
		Style:     core.Style{MinHeight: core.Pt(44), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, Padding: core.Symmetric(6, 10), CornerRadius: 6},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		Children:  []core.Node{core.View{Ref: a.ref, Children: []core.Node{glyph(cx, a.icon, 16)}}, label(cx, a.title, 14, false)},
	}
}

func textPreviewMenu(cx *core.Scope, id, title string, trigger core.Node, items []core.Node) core.Node {
	size := textPreviewIconSize(cx)
	return base.Menu{TestID: id, Label: title, Trigger: trigger,
		Tooltip:   tooltipCard(cx, label(cx, title, 12, false)),
		Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
		Style:      core.Style{Width: core.Pt(size), Height: core.Pt(size), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 6, FlexShrink: core.Shrink(0)},
		StyleFunc:  func() core.Style { return contextualIconStyle(cx) },
		PopupStyle: core.Style{MinWidth: core.Pt(160), Padding: core.All(4), BorderWidth: 1, CornerRadius: 8},
		PopupStyleFunc: func() core.Style {
			p := palette(cx)
			return core.Style{Background: p.elevated, Color: p.foreground, BorderColor: p.border}
		}, Children: items}
}

func markdownPreviewControls(cx *core.Scope, mode *core.Signal[markdownPreviewMode], compact bool) core.Node {
	l := locales.For(cx)
	options := [...]textPreviewAction{
		{id: "text-preview-mode-rendered", title: l.MarkdownRenderedView(), icon: lucide.Eye},
		{id: "text-preview-mode-source", title: l.MarkdownSourceView(), icon: lucide.CodeXml},
		{id: "text-preview-mode-split", title: l.MarkdownSplitView(), icon: lucide.Columns2},
	}
	var choices []core.Node
	size := textPreviewIconSize(cx)
	for i, action := range options {
		value := markdownPreviewMode(i)
		action.run = func() { mode.Set(value) }
		if compact {
			item := action.item(cx)
			item.Role, item.Checked = core.RoleMenuItemRadio, func() bool { return mode.Get() == value }
			item.Children = append(item.Children, spacer(), core.Show{When: item.Checked, Then: func(cx *core.Scope) core.Node { return glyph(cx, lucide.Check, 14) }})
			choices = append(choices, item)
			continue
		}
		choices = append(choices, base.Tab{TestID: action.id, Label: action.title,
			Tooltip:  tooltipCard(cx, label(cx, action.title, 12, false)),
			Selected: func() bool { return mode.Get() == value },
			OnPress:  func(core.PressEvent) { action.run() },
			Style: core.Style{Width: core.Pt(size), Height: core.Pt(size),
				AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 6},
			StyleFunc: func() core.Style {
				p := palette(cx)
				style := contextualIconStyle(cx)
				if mode.Get() == value {
					style.Background, style.Color = p.selected, p.foreground
				}
				return style
			},
			Children: []core.Node{glyph(cx, action.icon, 16)},
		})
	}
	if compact {
		trigger := core.Dynamic(func(cx *core.Scope) core.Node { return glyph(cx, options[mode.Get()].icon, 18) })
		return textPreviewMenu(cx, "text-preview-mode-menu", l.MarkdownViewMode(), trigger, choices)
	}
	return base.Tabs{TestID: "text-preview-modes", Label: l.MarkdownViewMode(),
		Style: core.Style{Direction: core.Row, FlexShrink: core.Shrink(0), Gap: 2}, Children: choices}
}

func (s *State) attachmentTextPreview(cx *core.Scope, f textFilePreview, markdown bool, mode func() markdownPreviewMode, loaded func([]byte)) core.Node {
	body := core.NewSignal[*previewDocument](cx, nil)
	failure := core.NewSignal(cx, "")
	pending := core.NewSignal(cx, true)
	ctx := cx.Context()
	target, provider, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	load := func() {
		pending.Set(true)
		failure.Set("")
		go func() {
			b, err := s.readTextPreview(ctx, target, provider, session, f)
			var doc *previewDocument
			if err == nil && ctx.Err() == nil {
				doc = preparePreviewDocument(string(b), markdown)
			}
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				pending.Set(false)
				if err != nil {
					failure.Set(textPreviewErrorText(locales.For(cx), err))
					return
				}
				loaded(b)
				body.Set(doc)
			})
		}()
	}
	load()
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if err := failure.Get(); pending.Get() || err != "" {
			l := locales.For(cx)
			text := label(cx, choose(err != "", err, l.ReadingEllipsis()), 13, true)
			text.Style.MaxWidth, text.Style.TextAlign = core.Pct(100), core.TextAlignCenter
			children := []core.Node{text}
			if err != "" {
				children = append(children, button(cx, "text-preview-retry", l.NetworkRetry(), lucide.RotateCcw, "outline", load))
			}
			return core.View{TestID: "text-preview-status", Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12, Padding: core.All(12)}), Children: children}
		}
		doc := body.Get()
		if doc == nil {
			return nil
		}
		view := ui.TextView{Selectable: true, Plugins: diagramPlugins(markdownDiagram),
			StyleOf: func(p textview.Part) core.Style {
				if p == textview.PartCodeBlockCode || p == textview.PartCode {
					return core.Style{FontFamily: codeFont(cx)}
				}
				return core.Style{}
			},
			OnLinkPress: func(e textview.LinkPressEvent) {
				if u, err := url.Parse(e.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
					s.openLink(cx, Message{}, e.URL)
				}
			},
			RenderImage: func(cx *core.Scope, im textview.Image) core.Node {
				if u, err := url.Parse(im.Src); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
					return core.Image{Source: core.Src(u.String()), Label: im.Alt, ResizeMode: core.Contain, Style: core.Style{MaxWidth: core.Pct(100)}}
				}
				return label(cx, choose(im.Alt != "", im.Alt, locales.For(cx).ImageUnavailable()), 13, true)
			},
		}
		if !markdown {
			return doc.view(cx, view, false, nil, nil)
		}
		return doc.markdownReader(cx, view, mode)
	})
}
