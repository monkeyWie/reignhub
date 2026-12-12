package hubui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Small documents keep a continuous selection surface. Larger documents share
// the same parser, but the list lays out only rows near the current viewport.
const inlinePreviewBytes = 256 << 10

type previewDocument struct {
	markdown bool
	virtual  bool
	text     []string
	doc      textview.Document
}

func preparePreviewDocument(source string, markdown bool) *previewDocument {
	d := &previewDocument{markdown: markdown, virtual: len(source) > inlinePreviewBytes}
	d.text = []string{source}
	if d.virtual {
		d.text = previewTextChunks(source)
	}
	if !markdown {
		return d
	}
	// Parse the whole document once so reference links and fenced blocks
	// retain their meaning even when their definitions are off screen.
	d.doc = textview.Parse(strings.TrimPrefix(source, "\uFEFF"))
	if d.virtual {
		d.doc.Blocks = previewBlocks(d.doc.Blocks)
	}
	return d
}

// Split at a line ending where possible. For an unbroken line keep every
// UTF-8 character intact; the rows together still contain the original text.
func previewTextChunks(text string) []string {
	const size = 8 << 10
	var chunks []string
	for len(text) > size {
		end := size
		if lf := strings.LastIndexByte(text[:end], '\n'); lf >= 0 {
			end = lf + 1
		} else {
			for !utf8.RuneStart(text[end]) {
				end--
			}
		}
		chunks = append(chunks, text[:end])
		text = text[end:]
	}
	return append(chunks, text)
}

func previewBlocks(blocks []textview.Block) []textview.Block {
	rows := make([]textview.Block, 0, len(blocks))
	for _, block := range blocks {
		switch b := block.(type) {
		case textview.CodeBlock:
			if strings.EqualFold(b.Language, "mermaid") {
				// The layout needs the complete graph, including off-screen definitions.
				rows = append(rows, b)
				continue
			}
			for _, code := range previewTextChunks(b.Code) {
				b.Code = code
				rows = append(rows, b)
			}
		case textview.List:
			for items := range slices.Chunk(b.Items, 32) {
				b.Items = items
				rows = append(rows, b)
				b.Start += len(items)
			}
		case textview.Table:
			if len(b.Rows) > 32 {
				for chunk := range slices.Chunk(b.Rows, 32) {
					b.Rows = chunk
					rows = append(rows, b)
				}
				continue
			}
			rows = append(rows, b)
		case textview.Paragraph:
			if len(b.Content) == 1 {
				if run, ok := b.Content[0].(textview.Text); ok && len(run.Text) > 8<<10 {
					for _, part := range previewTextChunks(run.Text) {
						rows = append(rows, textview.Paragraph{Content: []textview.Inline{textview.Text{Text: part}}})
					}
					continue
				}
			}
			rows = append(rows, b)
		default:
			rows = append(rows, b)
		}
	}
	return rows
}

type markdownPaneScroll struct {
	ref       core.Ref
	offset    core.Points
	commanded *core.Points
}

func (p *markdownPaneScroll) follow(e core.ScrollEvent, other *markdownPaneScroll, split bool) {
	if e.Stale || e.Size.Height <= 0 {
		return
	}
	previous := p.offset
	p.offset = e.Offset.Y
	if target := p.commanded; target != nil {
		p.commanded = nil
		// The follower's arrival is feedback from our own scroll command.
		if delta := p.offset - *target; delta >= -1 && delta <= 1 {
			return
		}
	}
	travel := e.ContentSize.Height - e.Size.Height
	if !split || travel <= 0 || p.offset == previous {
		return
	}
	viewport, _ := other.ref.Frame()
	content, _ := other.ref.ContentBounds()
	if viewport.Size.Height <= 0 {
		return
	}
	progress := min(1, max(0, p.offset/travel))
	target := progress * max(0, content.Size.Height-viewport.Size.Height)
	otherOffset := other.offset
	if other.commanded != nil {
		otherOffset = *other.commanded
	}
	if delta := target - otherOffset; delta < -1 || delta > 1 {
		other.commanded = &target
		other.ref.ScrollTo(core.Point{Y: target}, false)
	}
}

func (d *previewDocument) markdownReader(cx *core.Scope, markdown ui.TextView, mode func() markdownPreviewMode) core.Node {
	var source, preview markdownPaneScroll
	pane := func(id string, singleMode markdownPreviewMode, rendered bool, scroll, other *markdownPaneScroll) core.Node {
		return core.View{TestID: id, Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				current := mode()
				if current != singleMode && current != markdownPreviewSplit {
					return core.Style{Display: core.DisplayNone}
				}
				if current == markdownPreviewSplit && rendered {
					return core.Style{Padding: core.Edges{Left: 10}}
				}
				return core.Style{}
			}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				return d.view(cx, markdown, rendered, &scroll.ref, func(e core.ScrollEvent) {
					scroll.follow(e, other, mode() == markdownPreviewSplit)
				})
			})}}
	}
	return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
		pane("text-preview-source-pane", markdownPreviewSource, false, &source, &preview),
		core.View{Style: core.Style{Width: core.Pt(1), FlexShrink: core.Shrink(0), Background: palette(cx).border},
			StyleFunc: func() core.Style {
				if mode() != markdownPreviewSplit {
					return core.Style{Display: core.DisplayNone}
				}
				return core.Style{}
			}},
		pane("text-preview-rendered-pane", markdownPreviewRendered, true, &preview, &source),
	}}
}

func (d *previewDocument) view(cx *core.Scope, markdown ui.TextView, rendered bool, ref *core.Ref, onScroll func(core.ScrollEvent)) core.Node {
	scrollID := "text-preview-scroll"
	textID := "attachment-text"
	if d.markdown && !rendered {
		scrollID, textID = "text-preview-source-scroll", "text-preview-source"
	}
	plain := func(cx *core.Scope, text string) core.Text {
		v := label(cx, text, 14, false)
		v.TestID = textID
		v.Selectable = core.SelectableOn
		v.Style.WhiteSpace = core.WhiteSpaceNormal
		if d.markdown {
			v.Style.FontFamily = core.FontMonospace
			v.Style.Padding = core.Symmetric(0, 10)
		}
		return v
	}
	if !d.virtual {
		var content core.Node
		if rendered {
			markdown.Document = d.doc
			content = markdown
		} else {
			content = plain(cx, d.text[0])
		}
		return core.Scroll{TestID: scrollID, Ref: ref, OnScroll: onScroll, Style: fill, Children: []core.Node{content}}
	}
	count := len(d.text)
	if rendered {
		count = len(d.doc.Blocks) + len(d.doc.Footnotes)
	}
	if ref == nil {
		ref = new(core.Ref)
	}
	if count > 0 {
		cx.OnKey("home", func() { ref.ScrollToIndex(0, false) })
		cx.OnKey("end", func() { ref.ScrollToIndexAt(count-1, 1, 0, false) })
	}
	return core.List{TestID: scrollID, Ref: ref, OnScroll: onScroll, Style: fill, EstimatedSize: 80, Count: func() int { return count },
		Row: func(cx *core.Scope, row core.ListRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				i := row.Index()
				if !rendered {
					return plain(cx, d.text[i])
				}
				view := markdown
				if i < len(d.doc.Blocks) {
					view.Document.Blocks = d.doc.Blocks[i : i+1]
				} else {
					n := i - len(d.doc.Blocks)
					view.Document.Footnotes = d.doc.Footnotes[n : n+1]
				}
				return view
			})
		}}
}
