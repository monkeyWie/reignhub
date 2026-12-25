package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (s *State) agentSettings(cx *core.Scope) core.Node {
	return core.View{TestID: "agent-settings-list", Children: []core.Node{
		core.Show{When: func() bool { s.read(); return len(s.localProviders) == 0 }, Then: func(cx *core.Scope) core.Node {
			l := locales.For(cx)
			return core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.Symmetric(40, 0)}, Children: []core.Node{
				core.Show{When: func() bool { s.read(); return !s.ready || s.localPolling }, Then: func(cx *core.Scope) core.Node {
					return s.loadingRing("settings-detecting-agents", l.DetectingAgents(), 18)
				}, Else: func(cx *core.Scope) core.Node { return label(cx, l.SettingsEmptyAgents(), 14, true) }},
			}}
		}},
		core.Each(func() []Object { s.read(); return s.localProviders }, func(p Object) string { return str(p, "id") }, func(cx *core.Scope, p func() Object, _ func() int) core.Node {
			return s.agentSettingsRow(cx, p)
		}),
	}}
}

func (s *State) agentSettingsRow(cx *core.Scope, p func() Object) core.Node {
	id := str(core.Untracked(cx, p), "id")
	l := locales.For(cx)
	mounted := true
	cx.Cleanup(func() { mounted = false })
	restartable := core.NewMemo(cx, func() bool { return p()["enabled"] != false && flag(object(p()["capabilities"]), "runtimeRestart") })
	restart := func() { s.openSettingsDialog("restart-agent:" + id) }
	restarting := func() bool { return s.actionPending("restart-backend-" + id) }
	configKey := "configure-agent-" + id
	loading := func() bool { return s.actionPending(configKey) }
	configure := func() {
		s.call(configKey, "host.agents", nil, func(v any) {
			if mounted {
				s.agentDefinitions = object(v)
				s.openSettingsDialog("agent-config:" + id)
			}
		})
	}
	actions := []core.Node{core.Show{When: restartable.Get, Then: func(cx *core.Scope) core.Node {
		b := contextualIconButton(cx, "restart-agent-"+id, l.RestartBackend(), lucide.RotateCw, restart)
		b.Disabled = restarting
		return b
	}}}
	menu := []core.Node{core.Show{When: restartable.Get, Then: func(cx *core.Scope) core.Node {
		return contextMenuItem{TestID: "agent-menu-restart-" + id, Text: l.RestartBackend(), Icon: lucide.RotateCw, Disabled: restarting, OnSelect: restart}
	}}}
	if id != "codex-app" {
		title := func() string { return l.SettingsEditAgent(str(p(), "name")) }
		b := contextualIconButtonWithLabel(cx, configKey, dynamicText(cx, title, 12, false), lucide.SlidersHorizontal, configure)
		b.Disabled, b.Busy = loading, loading
		icon := b.Children[0]
		b.Children = []core.Node{core.Show{When: loading, Then: func(cx *core.Scope) core.Node { return s.loadingRing(configKey+"-loading", title(), 16) }, Else: func(*core.Scope) core.Node { return icon }}}
		actions = append(actions, b)
		menu = append(menu, contextMenuItem{TestID: "agent-menu-config-" + id, Text: title(), Icon: lucide.SlidersHorizontal, Disabled: loading, OnSelect: configure})
	}
	secondary := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
		if loading() {
			return core.Style{Opacity: core.Alpha(1)}
		}
		return contextualAffordance(cx, "settings-agent", true)
	}, Children: actions}
	// A switch remains mounted while the Agent moves between enabled, disabled and connecting.
	setup := core.NewMemo(cx, func() string {
		if stage := agentSetup(p()); stage == "install" || stage == "configure" {
			return stage
		}
		return ""
	})
	primary := core.Dynamic(func(cx *core.Scope) core.Node {
		switch setup.Get() {
		case "install":
			b := button(cx, "settings-install-"+id, l.SettingsAgentInstall(), nil, "ghost", func() { cx.OpenURL(agentGuideURL(cx, id), nil) }).(core.View)
			b.Style.Gap, b.Style.Padding = 4, core.Symmetric(7, 8)
			b.Children = append(b.Children, settingsIndicator(cx, lucide.ArrowUpRight))
			return b
		case "configure":
			return button(cx, "settings-configure-"+id, l.AgentSetupGuide(), nil, "ghost", func() { s.openSettingsDialog("agent-help:" + id) })
		default:
			return s.agentSwitch(cx, "settings-", p)
		}
	})
	line := core.View{TestID: "settings-agent-" + id, Style: core.Style{Group: "settings-agent", Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, MinHeight: core.Pt(56), Padding: core.Edges{Top: 4, Bottom: 4, Left: 10}, Margin: core.Symmetric(0, -10), CornerRadius: 9},
		StyleFunc: func() core.Style {
			highlight := &core.Style{Background: palette(cx).muted}
			return core.Style{Hover: highlight, FocusWithin: highlight}
		},
		Children: []core.Node{agentGlyph(cx, id, 21), s.agentLabel(cx, p), secondary, primary}}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if id == "codex-app" && !restartable.Get() {
			return line
		}
		return contextMenu{TestID: "settings-agent-menu-" + id, Open: core.NewSignal(cx, false), Trigger: line, Children: menu}
	})
}
