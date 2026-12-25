package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func mobilePreviewViewport(cx *core.Scope, view core.Node, loading func() bool, failure core.Node) core.Node {
	overlay := core.Dynamic(func(cx *core.Scope) core.Node {
		if !loading() {
			return nil
		}
		return core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Width: core.Pct(100), Height: core.Pct(100)}, Children: []core.Node{mobilePreviewLoading(cx)}}
	})
	return core.View{TestID: "web-preview-viewport", Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{view, failure, overlay}}
}

// The page stays at its final size while loading. A separate surface covers it
// until the platform finishes, without moving the toolbar or divider.
func mobilePreviewLoading(cx *core.Scope) core.Node {
	label := locales.For(cx).LoadingWebPreview()
	return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}),
		StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} },
		Children: []core.Node{
			core.View{TestID: "web-preview-progress", Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Width: core.Pct(100), Height: core.Pt(2), Overflow: core.Hidden, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Progress{Indeterminate: func() bool { return true }, Label: label, Style: core.Style{FlexShrink: core.NoShrink}}}},
			ui.Spinner{TestID: "web-preview-loading", Label: label, Size: 32, LineWidth: 3.5, Tint: func() core.Color { return palette(cx).brand }},
		}}
}

func mobilePreviewToolbar(cx *core.Scope, title func() string, closePreview, hide, reload func(), loading func() bool, actions ...core.Node) core.Node {
	msg := locales.For(cx)
	surface := func() core.Style {
		c := palette(cx)
		return pressStyle(cx).Merge(core.Style{Background: c.elevated, Color: c.foreground, BorderWidth: .5, BorderColor: c.border.Faded(.72),
			ShadowColor: core.RGB(0).Faded(.09), ShadowRadius: 6, ShadowOffset: core.Point{Y: 2}})
	}
	round := func(id, label string, icon func() *core.SVG, run func()) core.View {
		return core.View{TestID: id, Role: core.RoleButton, Label: label, OnPress: func(core.PressEvent) { run() },
			Style:     core.Style{Width: core.Pt(44), Height: core.Pt(44), CornerRadius: 22, FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			StyleFunc: surface, Children: []core.Node{glyph(cx, icon, 21)}}
	}
	refresh := round("reload-web-preview", msg.ReloadWebPreview(), lucide.RotateCw, reload)
	refresh.Disabled = loading
	refresh.StyleFunc = func() core.Style {
		st := surface()
		if loading() {
			st.Opacity = core.Alpha(.55)
		}
		return st
	}
	actions = append(actions, visualAction(cx, "hide-web-preview", msg.HideWebPreview(), lucide.ChevronDown, hide))
	var items []core.Node
	for _, action := range actions {
		if action == nil {
			continue
		}
		b := action.(core.View)
		items = append(items, base.MenuItem{TestID: b.TestID, Label: b.Label, Disabled: b.Disabled, OnSelect: func() { b.OnPress(core.PressEvent{}) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(46), Padding: core.Symmetric(6, 12), Gap: 12, CornerRadius: 10},
			StyleFunc: func() core.Style {
				st := pressStyle(cx)
				st.Color = palette(cx).foreground
				if b.Disabled != nil && b.Disabled() {
					st.Opacity = core.Alpha(.5)
				}
				return st
			}, Children: append(b.Children, label(cx, b.Label, 15, false))})
	}
	menu := base.Menu{TestID: "web-preview-menu", LabelFunc: func() string { return title() + " · " + msg.WebPreviewActions() },
		Placement: core.PlaceBottom, Align: core.AlignCenter, Offset: 6, Margin: 8,
		Style:     core.Style{Height: core.Pt(44), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, CornerRadius: 22, Padding: core.Edges{Left: 16, Right: 10}},
		StyleFunc: surface, Trigger: core.Group{singleLine(cx, title, 15, false), glyph(cx, lucide.EllipsisVertical, 18)},
		PopupStyle: core.Style{MinWidth: core.Pt(210), Padding: core.All(5), CornerRadius: 16, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.elevated, BorderColor: c.border, Color: c.foreground}
		}, Children: items}
	return core.View{TestID: "web-preview-toolbar", Style: core.Style{Height: core.Pt(60), FlexShrink: core.NoShrink, Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(0, 12), Gap: 10},
		Children: []core.Node{round("close-web-preview", msg.CloseWebPreview(), lucide.X, closePreview),
			core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), AlignItems: core.AlignCenter}), Children: []core.Node{menu}}, refresh}}
}
