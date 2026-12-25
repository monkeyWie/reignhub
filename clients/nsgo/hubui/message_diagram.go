package hubui

import (
	"github.com/nsgo-dev/nsgo-rich/diagram"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
)

// Markdown diagrams draw locally. A diagram's image or link must not load a
// file or contact a service on the controller on behalf of the originating device.
type diagramAccess struct{}

func (diagramAccess) Allows(core.AccessRequest) bool { return false }
func (diagramAccess) WebHosts() []string             { return nil }

func diagramSourceStyle(cx *core.Scope) core.Style {
	return core.Style{FontFamily: codeFont(cx), FontSize: 14}
}

func diagramPlugins(render func(*core.Scope, textview.CodeBlock) core.Node) []textview.Plugin {
	p := diagram.Plugin()
	p.RenderCode = render
	return []textview.Plugin{p}
}

func markdownDiagram(cx *core.Scope, block textview.CodeBlock) core.Node {
	cx.ProvideAccess(diagramAccess{})
	return diagram.View{Source: block.Code, ErrorStyle: diagramSourceStyle(cx), ThemeFunc: func() *diagram.Theme {
		c := palette(cx)
		return &diagram.Theme{Text: c.readingText, Muted: c.mutedText, Surface: c.elevated, Accent: c.brand}
	}}
}

func messageDiagram(cx *core.Scope, block textview.CodeBlock, streaming func() bool) core.Node {
	return core.Show{When: streaming, Then: func(cx *core.Scope) core.Node {
		return core.Text{Content: block.Code, Style: diagramSourceStyle(cx)}
	}, Else: func(cx *core.Scope) core.Node {
		return markdownDiagram(cx, block)
	}}
}
