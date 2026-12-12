package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

const startComposerWidth = 680

func (s *State) bottomStartComposer(cx *core.Scope) bool {
	return isMobile(cx) || s.narrowLayout()
}

func (s *State) startComposerLayout(cx *core.Scope, title string, composer core.Node) core.Node {
	heading := label(cx, title, choose(s.narrowLayout(), core.Points(24), 30), false)
	heading.TestID, heading.Role, heading.MaxLines = "start-heading", core.RoleHeader, 2
	heading.Style.FontWeight, heading.Style.TextAlign = core.FontWeightSemibold, core.TextAlignCenter
	heading.Style.Width, heading.Style.MaxWidth = core.Pct(100), core.Pt(startComposerWidth)
	if s.bottomStartComposer(cx) {
		// Only the title yields space to the keyboard and the growing editor.
		titleArea := core.View{Style: fill.Merge(core.Style{MinHeight: core.Pt(0), Overflow: core.Hidden, JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter, Padding: core.Symmetric(0, 16)}),
			Children: []core.Node{core.Show{When: func() bool { return cx.Env().KeyboardHeight() == 0 }, Then: func(*core.Scope) core.Node { return heading }}}}
		return core.View{TestID: "start-composer", Style: fill.Merge(core.Style{MinHeight: core.Pt(0)}), Children: []core.Node{titleArea, composer}}
	}
	return core.View{TestID: "start-composer", Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
		Padding: core.Symmetric(8, choose(s.narrowLayout(), core.Points(16), 24)), Gap: 20}), Children: []core.Node{heading, composer}}
}

func startComposerCard(cx *core.Scope, id string, children ...core.Node) core.View {
	return core.View{TestID: id, Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(startComposerWidth), MinWidth: core.Pt(0), CornerRadius: 22, Padding: core.All(12), Gap: 8, BorderWidth: 1},
		StyleFunc: func() core.Style { c := palette(cx); return core.Style{Background: c.elevated, BorderColor: c.border} }, Children: children}
}

func styleStartEditor(cx *core.Scope, field *editorInput, height *core.Signal[core.Points]) {
	field.Placeholder = locales.For(cx).HomePrompt()
	field.OnContentSizeChange = func(size core.Size) { height.Set(max(46, size.Height)) }
	field.Style = core.Style{FontSize: 16, LineHeight: 24}
	field.StyleFunc = func() core.Style {
		limit := min(120, max(46, cx.Env().Window().Height/5))
		if isMobile(cx) || cx.Env().Window().Width < compactBreakpoint {
			limit = compactEditorLimit(cx, 24, 5, false)
		}
		return textInputStyle(cx).Merge(core.Style{Height: core.Pt(min(limit, height.Get())), Padding: core.Symmetric(4, 6)})
	}
}
