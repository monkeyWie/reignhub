package hubui

import (
	"bytes"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Keep a single selectable text layout responsive on phones. Larger documents
// still have the ordinary download action.
const maxTextPreviewBytes = 256 << 10

func validPreviewText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

func previewableText(a Object) bool {
	if str(a, "kind") != "file" || a["size"] == nil || number(a, "size") < 0 || number(a, "size") > maxTextPreviewBytes {
		return false
	}
	mime, _, _ := strings.Cut(strings.ToLower(str(a, "mime")), ";")
	switch strings.ToLower(path.Ext(str(a, "name"))) {
	case ".txt", ".md", ".csv", ".log", ".json", ".xml", ".yaml", ".yml", ".toml", ".ini", ".html", ".css", ".js", ".go", ".py", ".sh", ".ts", ".rs", ".sql":
		return mime == "" || strings.HasPrefix(mime, "text/") || mime == "application/json" || mime == "application/xml" || mime == "application/javascript" || mime == "application/yaml"
	}
	return false
}

func (s *State) attachmentTextPreview(cx *core.Scope, a Object) core.Node {
	body := core.NewSignal(cx, "")
	failure := core.NewSignal(cx, "")
	pending := core.NewSignal(cx, true)
	ctx := cx.Context()
	target, provider, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	load := func() {
		pending.Set(true)
		failure.Set("")
		go func() {
			b, err := s.attachmentBytes(ctx, target, provider, session, a, false)
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				pending.Set(false)
				if err != nil {
					failure.Set(err.Error())
					return
				}
				body.Set(string(b))
			})
		}()
	}
	load()
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if pending.Get() {
			return label(cx, "正在读取…", 13, true)
		}
		if err := failure.Get(); err != "" {
			return row(label(cx, err, 13, true), button(cx, "text-preview-retry", "重试", lucide.RotateCcw, "outline", load))
		}
		v := dynamicText(cx, body.Get, 14, false)
		v.TestID = "attachment-text"
		v.Selectable = core.SelectableOn
		v.Style.WhiteSpace = core.WhiteSpaceNormal
		return core.Scroll{StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .5), MinHeight: core.Pt(40)}
		}, Children: []core.Node{v}}
	})
}
