package hubui

import (
	"context"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func agentSetup(p Object) string {
	if str(p, "state") == "unsupported" {
		return "unsupported"
	}
	if !flag(p, "installed") {
		if str(p, "lastError") != "" {
			return "configure"
		}
		return "install"
	}
	if str(p, "state") == "disabled" || p["enabled"] == false {
		return "disabled"
	}
	if providerReady(p) {
		return ""
	}
	if str(p, "lastError") != "" {
		return "configure"
	}
	return "connecting"
}

func agentGuideURL(cx *core.Scope, id string) string {
	base := "https://reignhub.app"
	if i18n.Language(cx) == "zh-Hans" {
		base += "/zh-CN"
	}
	switch id {
	case "codex-app":
		id = "codex"
	case "antigravity", "claude-code", "cursor", "deepseek-harness", "gemini", "grok-build", "kiro", "muse-code", "opencode", "pi", "zcode":
		// Built-in Agents use their provider ID as the page slug.
	default:
		id = "acp"
	}
	return base + "/docs/agents/" + id
}

func (s *State) agentLabel(cx *core.Scope, p func() Object) core.Node {
	setup := core.NewMemo(cx, func() string { return agentSetup(p()) })
	return core.View{Style: fill.Merge(core.Style{Gap: 3}), Children: []core.Node{
		singleLine(cx, func() string { return str(p(), "name") }, 14, false),
		core.Dynamic(func(cx *core.Scope) core.Node {
			l := locales.For(cx)
			var text string
			stage := str(p(), "authorizationState")
			if flag(p(), "installed") && (flag(p(), "needsAuthorization") || stage != "") && p()["enabled"] != false {
				return s.agentAuthorizationLink(cx, str(p(), "id"), stage)
			}
			switch setup.Get() {
			case "unsupported":
				text = l.AgentUnsupported()
			case "connecting":
				text = l.AgentConnecting()
			}
			if text == "" {
				return nil
			}
			return label(cx, text, 12, true)
		}),
	}}
}

func (s *State) agentAuthorizationLink(cx *core.Scope, id, stage string) core.Node {
	l := locales.For(cx)
	title := l.AuthorizeAgent()
	before, after, _ := strings.Cut(l.AgentAuthorizeHint(), title)
	key := "authorize-agent-" + id
	switch stage {
	case "saving":
		text := l.AgentAuthorizationSaving()
		return row(s.loadingRing(key+"-progress", text, 12), label(cx, text, 12, true))
	case "waiting":
		before, title, after = l.AgentAuthorizationWaiting()+" ", l.AgentOpenLoginPage(), ""
	case "expired":
		before = l.AgentAuthorizationExpired()
	case "storageFailed":
		before = l.AgentAuthorizationStorageFailed()
	case "planFailed":
		before = l.AgentAuthorizationPlanFailed()
	case "networkFailed":
		before = l.AgentAuthorizationNetworkFailed()
	case "loginFailed":
		before = l.AgentAuthorizationIncomplete()
	}
	if stage != "" && stage != "waiting" {
		title = l.RetryAuthorization()
		before += " "
		after = ""
	}
	pending := func() bool { return s.actionPending(key) }
	link := base.Link{
		TestID: key, Label: title, Disabled: pending,
		Style: core.Style{
			JustifyContent: core.JustifyCenter,
			MinHeight:      core.Pt(choose(cx.Env().Desktop(), 26, core.Points(44))), CornerRadius: 4, Cursor: core.CursorPointer,
		},
		StyleFunc: func() core.Style {
			c := palette(cx)
			color := c.brand
			if !cx.Dark() {
				color = ui.Mix(color, c.foreground, .4)
			}
			return pressStyle(cx).Merge(core.Style{Color: color})
		},
		Children: []core.Node{core.Text{Content: title, Style: core.Style{FontSize: 12, LineHeight: 18, TextDecoration: core.TextDecorationUnderline}}},
		OnPress: func(core.PressEvent) {
			s.call(key, "host.agent.authorize", Object{"provider": id}, func(v any) {
				url, _ := v.(string)
				if url == "" {
					s.showNotice(l.AgentAuthorizationFailed())
					return
				}
				s.cx.OpenURL(url, func(ok bool) {
					if !ok {
						s.showNotice(l.AgentAuthorizationFailed())
					}
				})
			})
		},
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap}, Children: []core.Node{
		label(cx, before, 12, true), link, label(cx, after, 12, true),
		core.Show{When: pending, Then: func(cx *core.Scope) core.Node {
			return s.loadingRing(key+"-loading", title, 12)
		}},
	}}
}

// Home and settings share the same switch, readiness guidance and action state.
// Technical diagnostics stay behind an explicit details action.
func (s *State) agentControls(cx *core.Scope, prefix string, p func() Object, open func(string)) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.Shrink(0)}, Children: []core.Node{
		s.agentSetupAction(cx, prefix, p, open), s.agentSwitch(cx, prefix, p),
	}}
}

func (s *State) agentSetupAction(cx *core.Scope, prefix string, p func() Object, open func(string)) core.Node {
	id := str(core.Untracked(cx, p), "id")
	setup := core.NewMemo(cx, func() string { return agentSetup(p()) })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		switch setup.Get() {
		case "install":
			return button(cx, prefix+"install-"+id, l.InstallAgent(), lucide.ArrowUpRight, "ghost", func() { cx.OpenURL(agentGuideURL(cx, id), nil) })
		case "configure":
			return button(cx, prefix+"configure-"+id, l.ConfigureAgent(), nil, "ghost", func() { open("agent-help:" + id) })
		default:
			return nil
		}
	})
}

func (s *State) agentSwitch(cx *core.Scope, prefix string, p func() Object) core.Node {
	id := str(core.Untracked(cx, p), "id")
	key := "agent-switch-" + id
	busy := core.NewMemo(cx, func() bool { return s.actionPending(key) })
	desired := core.NewSignal(cx, true)
	checked := func() bool {
		if busy.Get() {
			return desired.Get()
		}
		return p()["enabled"] != false
	}
	setup := core.NewMemo(cx, func() string { return agentSetup(p()) })
	look := ui.NewSwitchLook(cx, checked, ui.SizeSmall)
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.Shrink(0)}, Children: []core.Node{
		core.Show{When: busy.Get, Then: func(cx *core.Scope) core.Node {
			return s.loadingRing(prefix+key+"-loading", locales.For(cx).SavingAgent(), 12)
		}},
		base.Switch{TestID: prefix + key, Label: str(p(), "name"), Checked: checked,
			Disabled: func() bool { v := setup.Get(); return busy.Get() || v != "" && v != "disabled" },
			Style:    core.Style{Padding: core.All(8), CornerRadius: 8},
			StyleFunc: func() core.Style {
				return pressStyle(cx).Merge(core.Style{Disabled: &core.Style{Opacity: core.Alpha(.4)}})
			},
			TrackStyleFunc: look.Track, ThumbStyleFunc: look.Thumb,
			Tooltip: tooltipCard(cx, label(cx, locales.For(cx).AgentSwitchHint(), 12, false)),
			OnChange: func(enabled bool) {
				desired.Set(enabled)
				s.localProviderGeneration++
				s.call(key, "host.agent.enabled", Object{"provider": id, "enabled": enabled}, func(any) {
					s.localProviderGeneration++
					s.draftModels.forget(control.LocalTarget)
					s.forgetUsage(control.LocalTarget, id)
					for i, v := range s.localProviders {
						if str(v, "id") == id {
							next := copyObject(v)
							next["enabled"] = enabled
							if !enabled {
								next["state"] = "disabled"
							} else {
								next["state"] = "detected"
							}
							s.localProviders[i] = next
						}
					}
					s.localProviders = availableAgentsFirst(s.localProviders, agentAvailable)
					s.cancelTargetCatalogue(control.LocalTarget)
				})
			}},
	}}
}

func (s *State) agentHelp(cx *core.Scope, id string) core.Node {
	return modalDialog(cx, ui.Dialog{TestID: "dialog-agent-help", Title: locales.For(cx).ConfigureAgent(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			s.closeDialog()
		}
	}, Children: []core.Node{
		core.View{TestID: "agent-help", Style: core.Style{Gap: 12}, Children: []core.Node{
			label(cx, locales.For(cx).AgentSetupHint(), 13, true),
			button(cx, "agent-setup-guide", locales.For(cx).AgentSetupGuide(), lucide.ArrowUpRight, "outline", func() { cx.OpenURL(agentGuideURL(cx, id), nil) }),
			core.Dynamic(func(cx *core.Scope) core.Node {
				s.read()
				for _, p := range s.localProviders {
					if str(p, "id") == id && str(p, "lastError") != "" {
						return label(cx, str(p, "lastError"), 12, true)
					}
				}
				return nil
			}),
			button(cx, "agent-help-settings", locales.For(cx).ManageAgents(), lucide.Settings2, "ghost", func() {
				if s.settingsChild != nil {
					s.closeDialog()
					return
				}
				s.openSettings("agents")
			}),
		}},
	}, Footer: []core.Node{button(cx, "agent-help-close", locales.For(cx).DialogDone(), nil, "ghost", s.closeDialog)}}, s.closeDialog)
}

func (s *State) restartAgentDialog(cx *core.Scope, id string, dismiss func()) core.Node {
	mounted := true
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if mounted {
			dismiss()
		}
	}
	l := locales.For(cx)
	title := l.RestartAgentBackend(s.providerName(control.LocalTarget, id))
	key := "restart-backend-" + id
	pending := func() bool { return s.actionPending(key) }
	feedback := core.NewSignal(cx, "")
	confirm := busyButton(cx, "confirm-agent-restart", l.RestartBackend(), nil, "primary", pending, func() {
		feedback.Set("")
		s.runActionResult(s.ctx, key, false, func(ctx context.Context) (any, error) {
			return s.api.Call(ctx, "host.agent.restart", Object{"provider": id}, "", nil)
		}, func(_ any, err error) {
			if err != nil {
				if mounted {
					feedback.Set(err.Error())
				} else {
					s.showNotice(err.Error())
				}
				return
			}
			close()
			s.localProviderGeneration++
			s.draftModels.forget(control.LocalTarget)
			s.localRuntimeRevision++
			if s.target == control.LocalTarget && s.sessionAgent(s.selected) == id {
				s.composerControlsRevision++
				s.startSessionWatch()
			}

			s.pollLocal()
		})
	})
	return modalDialog(cx, ui.Dialog{TestID: "dialog-agent-restart", Title: title, Description: l.RestartBackendImpact(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	}, Style: core.Style{Width: core.Pt(400), MaxWidth: core.Pct(96)},
		Children: []core.Node{core.Show{When: func() bool { return feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, feedback.Get, 13, true) }}},
		Footer:   []core.Node{button(cx, "cancel-agent-restart", l.CancelRemoval(), nil, "outline", close), confirm}}, close)
}
