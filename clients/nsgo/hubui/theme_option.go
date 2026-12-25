package hubui

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) themeOption(cx *core.Scope, value, title string) core.Node {
	selected := core.NewMemo(cx, func() bool { s.read(); return s.appearance == value })
	preview := core.View{
		Style: core.Style{Padding: core.All(3), BorderWidth: 2, CornerRadius: 14},
		StyleFunc: func() core.Style {
			c := palette(cx)
			if selected.Get() {
				return core.Style{BorderColor: c.brand}
			}
			return core.Style{BorderColor: c.border.Faded(0), GroupStyle: &core.GroupStyle{Name: "theme-option", Hover: &core.Style{BorderColor: c.border}}}
		},
		Children: []core.Node{core.View{Style: core.Style{CornerRadius: 9, Overflow: core.Hidden, BorderWidth: 1},
			StyleFunc: func() core.Style { return core.Style{BorderColor: palette(cx).border} },
			Children: []core.Node{core.Canvas{Style: core.Style{Width: core.Pct(100), AspectRatio: 5.0 / 3}, Draw: func(d *core.Drawing, size core.Size) {
				if size.Width <= 0 || size.Height <= 0 {
					return
				}
				d.Scale(float32(size.Width)/200, float32(size.Height)/120)
				s.read()
				light := accentScheme(lightColors, false, s.accent)
				dark := accentScheme(darkColors, true, s.accent)
				if value == "dark" {
					drawThemePreview(d, dark)
					return
				}
				drawThemePreview(d, light)
				if value == "system" {
					d.Save().BeginPath().MoveTo(132, 0).LineTo(200, 0).LineTo(200, 120).LineTo(68, 120).ClosePath().Clip()
					drawThemePreview(d, dark)
					d.Restore()
				}
			}}}},
		},
	}
	caption := label(cx, title, 13, false)
	caption.Style.FontWeight = core.FontWeightMedium
	caption.Style.FlexShrink = core.Shrink(1)
	marker := core.View{Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), CornerRadius: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			c := palette(cx)
			if selected.Get() {
				return core.Style{Background: c.brand, Color: cx.Palette().AccentText}
			}
			return core.Style{BorderWidth: 1, BorderColor: c.mutedText.Faded(.65)}
		}, Children: []core.Node{core.Show{When: selected.Get, Then: func(*core.Scope) core.Node {
			return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11)}}
		}}}}
	return base.Radio{TestID: "appearance-" + value, Label: title, Checked: selected.Get, OnChange: func(bool) { s.setAppearance(value) },
		Style: fill.Merge(core.Style{Group: "theme-option", FlexBasis: core.Pt(0), Gap: 7, CornerRadius: 14, Padding: core.Edges{Bottom: 5}, Cursor: core.CursorPointer}),
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 2, OutlineColor: palette(cx).focus}, Active: &core.Style{Opacity: core.Alpha(.78)}}
		},
		Children: []core.Node{preview, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyStart, Gap: 5}, Children: []core.Node{marker, caption}}},
	}
}

// Each choice shows the same illustrative workspace, independent of the
// active theme and the contents of the user's conversations.
func drawThemePreview(d *core.Drawing, scheme colorScheme) {
	paper, ink := core.RGB(scheme.page), core.RGB(scheme.text)
	line := core.RGB(scheme.border)
	block := func(color core.Color, x, y, w, h, r float32) {
		d.BeginPath().RoundRect(x, y, w, h, r).SetFillColor(color).Fill()
	}
	d.SetFillColor(paper).FillRect(0, 0, 200, 120)
	d.SetFillColor(ui.Mix(core.RGB(scheme.sidebar), ink, .035)).FillRect(0, 0, 58, 120)
	d.SetFillColor(line).FillRect(58, 0, 1, 120)
	d.SetFillColor(ink).DrawSVGIn(brandLogos["reignhub"], 8, 7, 14, 14)
	d.SetFillColor(ink.Faded(.65)).DrawSVGIn(lucide.SquarePen(), 40, 10, 9, 9)
	block(ink.Faded(.09), 5, 30, 48, 15, 4)
	for i, w := range []float32{30, 24, 34, 21} {
		block(ink.Faded(.34), 11, 36+float32(i)*16, w, 3.5, 2)
	}
	// Accent unread dot reflects the chosen accent color live.
	block(core.RGB(scheme.brand), 45, 51, 4.5, 4.5, 2.25)
	block(ink.Faded(.18), 10, 101, 10, 10, 5)
	block(ink.Faded(.25), 25, 104, 18, 3.5, 2)
	// Prompt, Agent reply and composer.
	block(core.RGB(scheme.muted), 116, 12, 71, 19, 9)
	block(ink.Faded(.42), 126, 20, 50, 3, 2)
	d.SetFillColor(ink).DrawSVGIn(agentIcon("codex-app"), 71, 42, 13, 13)
	for i, w := range []float32{86, 94, 54} {
		block(ink.Faded(.45), 90, 46+float32(i)*10, w, 4, 2)
	}
	block(line, 71, 86, 116, 23, 11)
	block(core.RGB(scheme.elevated), 72, 87, 114, 21, 10)
	d.SetFillColor(ink.Faded(.65)).DrawSVGIn(lucide.Plus(), 78, 92, 11, 11)
	block(ink, 167, 90, 15, 15, 8)
	d.SetFillColor(paper).DrawSVGIn(lucide.ArrowUp(), 169, 92, 11, 11)
}
