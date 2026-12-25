package hubui

import "github.com/nsgo-dev/nsgo/core"

const startComposerWidth = 680

func (s *State) bottomStartComposer(cx *core.Scope) bool {
	return isMobile(cx) || s.narrowLayout()
}

func (s *State) startComposerLayout(cx *core.Scope, title func() string, composer core.Node) core.Node {
	heading := dynamicText(cx, title, choose(s.narrowLayout(), core.Points(24), 30), false)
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
