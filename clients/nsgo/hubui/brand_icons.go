package hubui

import (
	"github.com/monkeyWie/reignhub/internal/brandicons"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Use the same recognizable brand silhouettes as the website.
var brandLogos = func() map[string]*core.SVG {
	logos := map[string]*core.SVG{}
	for key, path := range brandicons.Paths() {
		logos[key] = core.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="` + path + `"/></svg>`))
	}
	logos["chromium"] = logos["chrome"]
	return logos
}()

func compactBrandMark(cx *core.Scope, size core.Points) core.Node {
	return core.Icon{SVG: brandLogos["reignhub"],
		Style:     core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)},
		StyleFunc: func() core.Style { return core.Style{Color: palette(cx).readingText} }}
}

var agentLogos = func() map[string]*core.SVG {
	logos := map[string]*core.SVG{}
	for id, svg := range brandicons.AgentSVGs() {
		logos[id] = core.MustParseSVG(svg)
	}
	return logos
}()

func agentIcon(providerID string) *core.SVG {
	if svg := agentLogos[providerID]; svg != nil {
		return svg
	}
	return lucide.Bot()
}

func agentGlyph(cx *core.Scope, providerID string, size core.Points) core.Node {
	return glyph(cx, func() *core.SVG { return agentIcon(providerID) }, size)
}
