package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func swarmHelp(cx *core.Scope) core.Node {
	l := locales.For(cx)
	open := core.NewSignal(cx, false)
	return base.Popover{TestID: "swarm-help", Label: l.SwarmHelp(), Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 6, Margin: 8,
		Trigger:    settingsIndicator(cx, lucide.Info),
		Style:      core.Style{Width: core.Pt(32), Height: core.Pt(32), CornerRadius: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink},
		StyleFunc:  func() core.Style { return pressStyle(cx) },
		PopupStyle: core.Style{Padding: core.All(14), Gap: 6, CornerRadius: 12, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Width: core.Pt(min(308, cx.Env().Window().Width-32)), Background: c.elevated, BorderColor: c.border, Shadows: []core.BoxShadow{ui.Shadow(0, 6, 20, 0, ui.Black(.14))}}
		},
		Children: []core.Node{label(cx, l.SwarmHelp(), 14, false), label(cx, l.AgentDelegationHint(), 13, true)},
	}
}

// The connectors are decorative. Keep all labels as native text so the same
// example works with both languages and follows the active theme.
func swarmConnector(w, h, path string) *core.SVG {
	return core.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + w + " " + h + `" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="` + path + `"/></svg>`))
}

var (
	swarmFork     = swarmConnector("58", "86", "M0 43H26 M26 5V81 M26 5H55 M51 1L55 5L51 9 M26 81H55 M51 77L55 81L51 85")
	swarmJoin     = swarmConnector("58", "86", "M0 5H30V81H0 M30 43H55 M51 39L55 43L51 47")
	swarmForkDown = swarmConnector("144", "38", "M72 0V16 M4 16H140 M4 16V35 M1 32L4 35L7 32 M140 16V35 M137 32L140 35L143 32")
	swarmJoinDown = swarmConnector("144", "38", "M4 0V19H140V0 M72 19V35 M69 32L72 35L75 32")
)

func swarmDiagram(cx *core.Scope, vertical bool) core.Node {
	l := locales.For(cx)
	link := func(wide, tall *core.SVG) core.Node {
		w, h := core.Points(58), core.Points(86)
		if vertical {
			w, h = 144, 38
		}
		return core.Icon{SVG: choose(vertical, tall, wide), Style: core.Style{Width: core.Pt(w), Height: core.Pt(h), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText.Faded(.65)} }}
	}
	endpoint := func(id, title string, icon func() *core.SVG, accent bool) core.Node {
		return core.View{TestID: id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 7, Width: core.Pt(110), Height: core.Pt(40), CornerRadius: 20, BorderWidth: 1},
			StyleFunc: func() core.Style {
				c := palette(cx)
				if accent {
					return core.Style{Background: ui.Mix(c.background, c.brand, .12), BorderColor: ui.Mix(c.background, c.brand, .48)}
				}
				return core.Style{Background: c.muted, BorderColor: c.border}
			}, Children: []core.Node{glyph(cx, icon, 16), label(cx, title, 13, false)}}
	}
	task := func(id, title, agent, detail string) core.Node {
		style := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Width: core.Pt(156), Height: core.Pt(58), CornerRadius: 12, BorderWidth: 1}
		body := core.Style{Gap: 2}
		if vertical {
			style.Direction, style.Width, style.Height, style.Gap = core.Column, core.Pt(124), core.Pt(82), 5
			body.AlignItems = core.AlignCenter
		}
		name := label(cx, title, 13, false)
		name.Style.FontWeight = core.FontWeightMedium
		return core.View{TestID: id, Style: style, StyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.elevated, BorderColor: c.border, Shadows: []core.BoxShadow{ui.Shadow(0, 2, 6, 0, ui.Black(.055))}}
		}, Children: []core.Node{agentGlyph(cx, agent, 22), core.View{Style: body, Children: []core.Node{name, label(cx, detail, 11, true)}}}}
	}
	branches := core.View{Style: core.Style{Direction: choose(vertical, core.Row, core.Column), Gap: choose[core.Points](vertical, 12, 18)}, Children: []core.Node{
		task("swarm-review", l.SwarmReview(), "claude-code", "Claude Code · Mac"),
		task("swarm-test", l.SwarmTest(), "codex-app", "Codex · Windows"),
	}}
	return core.View{TestID: "swarm-diagram", Style: core.Style{Direction: choose(vertical, core.Column, core.Row), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
		endpoint("swarm-start", l.SwarmParent(), lucide.MessageSquare, false), link(swarmFork, swarmForkDown), branches, link(swarmJoin, swarmJoinDown), endpoint("swarm-end", l.SwarmResults(), lucide.ListChecks, true),
	}}
}

func (s *State) swarmEmpty(cx *core.Scope, add func()) core.Node {
	l := locales.For(cx)
	narrow := core.NewSignal(cx, false)
	title := label(cx, l.SwarmIntro(), 18, false)
	title.Style.FontWeight = core.FontWeightSemibold
	title.Style.TextAlign = core.TextAlignCenter
	subtitle := dynamicText(cx, func() string {
		s.read()
		if !flag(s.host, "delegationEnabled") {
			return l.SwarmDisabled()
		}
		return l.SwarmEmpty()
	}, 13, true)
	subtitle.Style.TextAlign = core.TextAlignCenter
	return core.View{TestID: "swarm-empty", OnLayout: func(b core.Bounds) { narrow.Set(b.Size.Width < 500) },
		Style: core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, Gap: 22}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node { return swarmDiagram(cx, narrow.Get()) }),
			core.View{Style: core.Style{Gap: 6, AlignItems: core.AlignCenter, Margin: core.Edges{Top: 8}}, Children: []core.Node{title, subtitle}},
			core.Show{When: func() bool { s.read(); return flag(s.host, "delegationEnabled") }, Then: func(cx *core.Scope) core.Node {
				return button(cx, "add-profile", l.SwarmCreate(), lucide.Plus, "primary", add)
			}},
		}}
}
