package hubui

import (
	"github.com/nsgo-dev/nsgo/base/diagram"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
)

// Message diagrams draw locally. A diagram's image or link must not load a
// file or contact a service on the controller on behalf of the originating device.
type diagramAccess struct{}

func (diagramAccess) Allows(core.AccessRequest) bool { return false }
func (diagramAccess) WebHosts() []string             { return nil }

func messageDiagram(cx *core.Scope, block textview.CodeBlock, streaming func() bool) core.Node {
	sourceStyle := core.Style{FontFamily: core.FontMonospace, FontSize: 14}
	return core.Show{When: streaming, Then: func(cx *core.Scope) core.Node {
		return core.Text{Content: block.Code, Style: sourceStyle}
	}, Else: func(cx *core.Scope) core.Node {
		cx.ProvideAccess(diagramAccess{})
		return diagram.View{Source: block.Code, ErrorStyle: sourceStyle, ThemeFunc: func() *diagram.Theme {
			c := palette(cx)
			return &diagram.Theme{Text: c.readingText, Muted: c.mutedText, Surface: c.elevated, Accent: c.brand}
		}}
	}}
}
