package hubui

import (
	"strings"

	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type sourceReference struct{ label, hint string }

func (ref sourceReference) Render(cx *core.Scope) core.Node {
	hint := label(cx, ref.hint, 12, false)
	// The overlay can be measured at the window width before its own cap
	// applies. Give the text the same content bound when measuring its height.
	hint.StyleFunc = func() core.Style {
		return core.Style{Color: palette(cx).foreground, MaxWidth: core.Pt(tooltipMaxWidth(cx) - 2*tooltipInset), WhiteSpace: core.WhiteSpaceNormal}
	}
	return core.View{Label: ref.hint, Tooltip: tooltipCard(cx, hint),
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 3},
		Children: []core.Node{
			core.Icon{SVG: lucide.CodeXml(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).brand} }},
			core.Text{Content: ref.label, StyleFunc: func() core.Style {
				color := palette(cx).brand
				return core.Style{FontSize: 15, Color: color, TextDecoration: core.TextDecorationUnderline, TextDecorationColor: color.Faded(.5)}
			}},
		}}
}

func sourceReferenceSpan(node textview.Custom) core.Span {
	if ref, ok := node.Data.(sourceReference); ok {
		return core.Span{Content: ref.label, Attachment: ref}
	}
	return core.Span{Content: node.Text}
}

func messageDocument(source, cwd string, streaming bool) textview.Document {
	return decorateMessageDocument(textview.ParseWith(source, textview.Options{Streaming: streaming}), source, cwd)
}

func decorateMessageDocument(doc textview.Document, source, cwd string) textview.Document {
	if !strings.ContainsAny(source, ":#") {
		return doc
	}
	sourceReferenceBlocks(doc.Blocks, cwd)
	for _, note := range doc.Footnotes {
		sourceReferenceBlocks(note.Children, cwd)
	}
	return doc
}

// Visit parsed links so fenced code, literal examples and images keep their
// native Markdown semantics. Child slices belong to this newly parsed document.
func sourceReferenceBlocks(blocks []textview.Block, cwd string) {
	for i, block := range blocks {
		switch b := block.(type) {
		case textview.Paragraph:
			b.Content = sourceReferenceInlines(b.Content, cwd)
			blocks[i] = b
		case textview.Heading:
			b.Content = sourceReferenceInlines(b.Content, cwd)
			blocks[i] = b
		case textview.Blockquote:
			sourceReferenceBlocks(b.Children, cwd)
		case textview.List:
			for _, item := range b.Items {
				sourceReferenceBlocks(item.Children, cwd)
			}
		case textview.Details:
			b.Summary = sourceReferenceInlines(b.Summary, cwd)
			blocks[i] = b
			sourceReferenceBlocks(b.Children, cwd)
		case textview.Table:
			for j, cell := range b.Head {
				b.Head[j].Content = sourceReferenceInlines(cell.Content, cwd)
			}
			for _, row := range b.Rows {
				for j, cell := range row {
					row[j].Content = sourceReferenceInlines(cell.Content, cwd)
				}
			}
		}
	}
}

func sourceReferenceInlines(items []textview.Inline, cwd string) []textview.Inline {
	var out []textview.Inline
	for i, item := range items {
		switch n := item.(type) {
		case textview.Text:
			if parts := serviceInlines(n.Text); parts != nil {
				if out == nil {
					out = append(make([]textview.Inline, 0, len(items)+len(parts)), items[:i]...)
				}
				out = append(out, parts...)
				continue
			}
		case textview.Code:
			if u, err := webpreview.Parse(n.Code); err == nil {
				items[i] = textview.Link{URL: u.String(), Content: []textview.Inline{n}}
			}
		case textview.Link:
			if path, _ := filelink.Path(n.URL); filelink.IsMarkdown(path) {
				break
			}
			if label, hint := filelink.SourceLocation(n.URL, cwd); label != "" {
				items[i] = textview.Custom{Name: "source-reference", Text: label, Data: sourceReference{label, hint}}
			}
		case textview.Strong:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Emphasis:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Strikethrough:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Underline:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Mark:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Superscript:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Subscript:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		case textview.Small:
			n.Content = sourceReferenceInlines(n.Content, cwd)
			items[i] = n
		}
		if out != nil {
			out = append(out, items[i])
		}
	}
	if out != nil {
		return out
	}
	return items
}
