package hubui

import (
	"cmp"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func (s *State) modelAgentRail(cx *core.Scope, resetSearch func()) core.Node {
	d := s.projectDraft(s.selected)
	target := s.target
	bound := str(s.selected, "providerId")
	return core.Scroll{TestID: "project-agents", Style: core.Style{Width: core.Pt(48), MaxHeight: core.Pt(260), FlexShrink: 0, Padding: core.All(5), Gap: 3}, Children: []core.Node{
		core.Each(func() []Object {
			s.read()
			var available, unavailable []Object
			foundBound := false
			for _, agent := range s.workspace(target).providers {
				isBound := d == nil && str(agent, "id") == bound
				foundBound = foundBound || isBound
				if isBound || agent["enabled"] != false {
					if isBound || d != nil && s.canCreateAt(target, str(agent, "id")) {
						available = append(available, agent)
					} else {
						unavailable = append(unavailable, agent)
					}
				}
			}
			// A saved session still identifies its Agent before discovery completes.
			if d == nil && bound != "" && !foundBound {
				available = append(available, Object{"id": bound})
			}
			return append(available, unavailable...)
		}, func(agent Object) string { return str(agent, "id") }, func(cx *core.Scope, get func() Object, _ func() int) core.Node {
			id := str(get(), "id")
			name := func() string { s.read(); return s.providerName(target, id) }
			reason := func() string {
				if d == nil {
					if id == bound {
						return ""
					}
					return locales.For(cx).SessionBoundAgent(s.providerName(target, bound))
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
			selected := func() bool { s.read(); return s.sessionAgent(s.selected) == id }
			return core.View{Tooltip: tooltipCard(cx, dynamicText(cx, hint, 12, false)), Children: []core.Node{
				core.View{TestID: "project-agent-" + id, Role: core.RoleButton, LabelFunc: hint, Selected: selected,
					Disabled: func() bool { s.read(); return d == nil || d.Creating || reason() != "" }, OnPress: func(core.PressEvent) {
						if d != nil {
							s.selectProjectAgent(d, id)
							resetSearch()
						}
					},
					Style: core.Style{MinHeight: core.Pt(36), CornerRadius: 7, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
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
	}}
}
