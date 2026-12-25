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

type messageLinks struct {
	targets map[string]composerReference
	cwd     string
	local   bool
}

func (links messageLinks) decorate(doc textview.Document, source string) textview.Document {
	if len(links.targets) == 0 && !strings.ContainsAny(source, ":#") && !(links.local && strings.Contains(source, "[")) {
		return doc
	}
	links.blocks(doc.Blocks)
	for _, note := range doc.Footnotes {
		links.blocks(note.Children)
	}
	return doc
}

// Visit parsed links so fenced code, literal examples and images keep their
// native Markdown semantics. Child slices belong to this newly parsed document.
func (links messageLinks) blocks(blocks []textview.Block) {
	for i, block := range blocks {
		switch b := block.(type) {
		case textview.Paragraph:
			b.Content = links.inlines(b.Content, messageLink{})
			blocks[i] = b
		case textview.Heading:
			b.Content = links.inlines(b.Content, messageLink{})
			blocks[i] = b
		case textview.Blockquote:
			links.blocks(b.Children)
		case textview.List:
			for _, item := range b.Items {
				links.blocks(item.Children)
			}
		case textview.Details:
			b.Summary = links.inlines(b.Summary, messageLink{})
			blocks[i] = b
			links.blocks(b.Children)
		case textview.Table:
			for j, cell := range b.Head {
				b.Head[j].Content = links.inlines(cell.Content, messageLink{})
			}
			for _, row := range b.Rows {
				for j, cell := range row {
					row[j].Content = links.inlines(cell.Content, messageLink{})
				}
			}
		}
	}
}

func (links messageLinks) inlines(items []textview.Inline, link messageLink) []textview.Inline {
	var out []textview.Inline
	for i, item := range items {
		switch n := item.(type) {
		case textview.Custom:
			if ref, ok := links.targets[n.Text]; ok && n.Name == targetSlot.Name {
				delete(links.targets, n.Text)
				n.Text, n.Data = ref.Label, ref
				items[i] = n
			}
		case textview.Text:
			if link.href != "" {
				items[i] = textview.Custom{Name: "message-link", Text: n.Text, Data: link}
			} else if parts := serviceInlines(n.Text); parts != nil {
				if out == nil {
					out = append(make([]textview.Inline, 0, len(items)+len(parts)), items[:i]...)
				}
				out = append(out, parts...)
				continue
			}
		case textview.Code:
			if link.href != "" {
				code := link
				code.code = true
				items[i] = textview.Custom{Name: "message-link", Text: n.Code, Data: code}
			} else if u, err := webpreview.Parse(n.Code); err == nil {
				items[i] = serviceTextLink(u.String(), n.Code, true)
			}
		case textview.Link:
			// Keep the Link and formatting for rich selection. Only text inside
			// it owns a menu, so linked images retain their normal controls.
			destination := messageLink{href: n.URL}
			if !messageWebURL(n.URL) {
				if u, err := webpreview.Parse(n.URL); err == nil {
					destination.href = u.String()
				} else if links.local {
					destination.path = localMessagePath(n.URL, links.cwd)
				}
			}
			if destination.path != "" || messageWebURL(destination.href) {
				n.Content = links.inlines(n.Content, destination)
				items[i] = n
				break
			}
			if path, _ := filelink.Path(n.URL); filelink.IsMarkdown(path) || filelink.IsHTML(path) {
				break
			}
			if label, hint := filelink.SourceLocation(n.URL, links.cwd); label != "" {
				items[i] = textview.Custom{Name: "source-reference", Text: label, Data: sourceReference{label, hint}}
			}
		case textview.Strong:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Emphasis:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Strikethrough:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Underline:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Mark:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Superscript:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Subscript:
			n.Content = links.inlines(n.Content, link)
			items[i] = n
		case textview.Small:
			n.Content = links.inlines(n.Content, link)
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
