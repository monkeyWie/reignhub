package hubui

import (
	"cmp"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func (s *State) modelAgentRail(cx *core.Scope, target string, selectedAgent func() string, chooseAgent func(string)) (core.Node, func() core.Points) {
	d := s.projectDraft(s.selected)
	bound := str(s.selected, "providerId")
	const inset, gap, rowHeight = 5, 3, 36
	agents := core.NewMemoFunc(cx, func() []Object {
		s.read()
		var rows []Object
		foundBound := false
		for _, agent := range s.workspace(target).providers {
			current := str(agent, "id") == bound && d == nil
			foundBound = foundBound || current
			if agent["enabled"] != false || current {
				rows = append(rows, agent)
			}
		}
		if d == nil && bound != "" && !foundBound {
			rows = append(rows, Object{"id": bound})
		}
		return availableAgentsFirst(rows, func(agent Object) bool { return agentAvailable(agent) && flag(object(agent["capabilities"]), "create") })
	}, nil)
	desktopHeight := func() core.Points {
		// Reserve room for three model rows and cap the rail at eight full icons.
		const minRows, maxRows = 6, 8
		rows := min(maxRows, max(minRows, len(agents.Get())))
		return core.Points(2*inset + rows*rowHeight + (rows-1)*gap)
	}
	return core.Scroll{TestID: "project-agents", Style: core.Style{Width: core.Pt(48), MinHeight: core.Pt(0), FlexShrink: core.Shrink(0), Padding: core.All(inset), Gap: gap}, Children: []core.Node{
		core.Each(agents.Get, func(agent Object) string { return str(agent, "id") }, func(cx *core.Scope, get func() Object, _ func() int) core.Node {
			id := str(get(), "id")
			name := func() string { s.read(); return s.providerName(target, id) }
			reason := func() string {
				if d == nil && id == bound {
					return ""
				}
				if s.canCreateAt(target, id) {
					return ""
				}
				if !s.connectionReady(target) {
					return locales.For(cx).DeviceOffline()
				}
				if providerReady(get()) {
					return locales.For(cx).AgentCannotCreate()
				}
				return cmp.Or(str(get(), "lastError"), str(get(), "detail"), locales.For(cx).AgentCannotCreate())
			}
			hint := func() string {
				if why := reason(); why != "" {
					return name() + " · " + why
				}
				return name()
			}
			selected := core.NewMemo(cx, func() bool { return selectedAgent() == id }).Get
			ref := &core.Ref{}
			cx.Effect(func() {
				if selected() {
					cx.Post(func() {
						if selected() {
							ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest, Margin: core.Symmetric(inset, 0)})
						}
					})
				}
			})
			return core.View{Ref: ref, Tooltip: tooltipCard(cx, dynamicText(cx, hint, 12, false)), Children: []core.Node{
				core.View{TestID: "project-agent-" + id, Role: core.RoleButton, LabelFunc: hint, Selected: selected,
					Disabled: func() bool {
						s.read()
						return d == nil && id == bound && selected() || d != nil && d.Creating || s.pendingSend() != "" || reason() != ""
					}, OnPress: func(core.PressEvent) {
						if !selected() {
							chooseAgent(id)
						}
					},
					Style: core.Style{MinHeight: core.Pt(rowHeight), CornerRadius: 7, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
					StyleFunc: func() core.Style {
						st := pressStyle(cx)
						if selected() {
							st.Background = palette(cx).selected
						}
						st.Disabled = &core.Style{Opacity: core.Alpha(choose(d == nil && id == bound, float32(1), float32(.4)))}
						return st
					},
					Children: []core.Node{agentGlyph(cx, id, 18)}},
			}}
		}),
	}}, desktopHeight
}
