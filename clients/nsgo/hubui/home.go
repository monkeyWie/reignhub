package hubui

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Keep unaddressed home text separate from the drafts of individual sessions.
func (s *State) home(cx *core.Scope) core.Node {
	l := locales.For(cx)
	ctx, cancel := context.WithCancel(s.ctx)
	cx.Cleanup(cancel)
	target := core.NewMemo(cx, func() string {
		s.read()
		if s.firstProjectAgent(control.LocalTarget) != "" {
			return control.LocalTarget
		}
		for _, device := range s.devices {
			id := str(device, "id")
			if s.firstProjectAgent(id) != "" {
				return id
			}
		}
		return ""
	})
	ready := func() bool { return target.Get() != "" }
	busy := func() bool { return s.actionPending("home-workspace") }
	type agentRoute struct{ host, agent string }
	requested := core.NewSignal(cx, agentRoute{})
	route := core.NewMemo(cx, func() agentRoute {
		host := target.Get()
		if r := requested.Get(); r.host == host && r.agent != "" && s.canCreateAt(host, r.agent) {
			return r
		}
		return agentRoute{host, s.firstProjectAgent(host)}
	})
	var stopDiscovery context.CancelFunc
	cx.Cleanup(func() {
		if stopDiscovery != nil {
			stopDiscovery()
		}
	})
	discover := func(r agentRoute) {
		if stopDiscovery != nil {
			stopDiscovery()
		}
		if r.agent == "" {
			s.homeModels.Set(nil)
			return
		}
		path := ""
		prev := s.homeModels.GetUntracked()
		if prev != nil && prev.source == r.host {
			path = prev.workspace
		}
		pending := &modelBrowse{source: r.host, agent: r.agent, workspace: path, loading: true}
		s.homeModels.Set(pending)
		read, stop := context.WithTimeout(ctx, 12*time.Second)
		stopDiscovery = stop
		go func() {
			defer stop()
			next := *pending
			var err error
			if next.workspace == "" {
				next.workspace, err = s.homeWorkspacePath(read, r.host, r.agent)
			}
			var models any
			if err == nil {
				models, err = rpc(read, s.api, r.host, r.agent, "", "models", Object{"fresh": true, "options": Object{"cwd": next.workspace}})
			}
			next.setCatalogue(models, err)
			if prev != nil && prev.source == r.host && prev.agent == r.agent && prev.model != "" &&
				slices.ContainsFunc(next.models, func(m Object) bool { return str(m, "id") == prev.model }) {
				next.model = prev.model
				if choices := objects(next.effortControl()["choices"]); slices.ContainsFunc(choices, func(c Object) bool { return str(c, "id") == prev.effort }) {
					next.effort = prev.effort
				}
			}
			cx.Post(func() {
				if ctx.Err() == nil && s.homeModels.GetUntracked() == pending {
					s.homeModels.Set(&next)
				}
			})
		}()
	}
	// A confirmed local backend restart invalidates its catalogue even when
	// the selected host and Agent remain the same.
	revision := core.NewMemo(cx, func() uint64 {
		if route.Get().host == control.LocalTarget {
			s.read()
			return s.localRuntimeRevision
		}
		return 0
	})
	cx.Effect(func() { _ = revision.Get(); discover(route.Get()) })
	start := func() {
		r := route.GetUntracked()
		pick := s.homeModels.GetUntracked()
		if pick == nil || pick.source != r.host || pick.agent != r.agent || pick.loading ||
			s.selected != nil || s.dialog.GetUntracked() != "" || busy() {
			return
		}
		s.restoreSession = nil
		open := func(path string) {
			if !s.canCreateAt(r.host, r.agent) {
				s.error = l.NoCreateAgent()
				return
			}
			loc := projectLocation{Target: r.host, Provider: r.agent, Path: path, Model: pick.model, Effort: pick.effort}
			if draft := s.newProjectDraft(loc); draft != nil {
				s.selectSession(draft)
				s.takeHomePrompt()
				s.send("send")
			}
		}
		if pick.workspace != "" {
			open(pick.workspace)
			return
		}
		// A failed workspace lookup can be retried by sending the preserved prompt.
		generation := s.sessionGeneration
		s.runScopedAction(ctx, "home-workspace", true, func(ctx context.Context) (any, error) {
			return s.homeWorkspacePath(ctx, r.host, r.agent)
		}, func(v any) { open(v.(string)) }, func() bool {
			return s.selected == nil && s.sessionGeneration == generation && s.dialog.GetUntracked() == "" && !s.mobileSidebarOpen.GetUntracked() && route.GetUntracked() == r
		})
	}
	disabled := func() bool {
		pick := s.homeModels.Get()
		return !ready() || pick == nil || pick.loading || busy() || strings.TrimSpace(s.homeDraft.Get()) == ""
	}
	submit := func(text string) {
		if busy() {
			return
		}
		s.homeDraft.Set(text)
		if !disabled() {
			start()
		}
	}
	inputHeight := core.NewSignal(cx, core.Points(46))
	field := editorInput{TestID: "home-input", Label: l.HomePrompt(), Placeholder: l.HomePrompt(), Value: s.homeDraft.Get, Disabled: busy, OnChange: func(text string) {
		s.restoreSession = nil
		s.homeDraft.Set(text)
	}, Multiline: true, NoAutoCorrect: true, SubmitBehavior: messageSubmitBehavior(cx), OnSubmit: submit,
	}
	styleStartEditor(cx, &field, inputHeight)
	project := core.Show{When: ready, Then: func(cx *core.Scope) core.Node {
		name := func() string { s.read(); return s.environmentName(target.Get()) }
		v := button(cx, "home-project", "", lucide.Folder, "ghost", func() {
			s.createProject = nil
			s.dialog.Set("create:home")
		}).(core.View)
		v.LabelFunc = func() string { return name() + " · ~/.reignhub/workspace · " + l.HomeChooseProject() }
		v.Tooltip = tooltipCard(cx, dynamicText(cx, v.LabelFunc, 12, false))
		v.Disabled = busy
		v.Style.FlexShrink, v.Style.MinWidth = core.Shrink(1), core.Pt(0)
		v.Children = append(v.Children, singleLine(cx, func() string {
			if cx.Env().Window().Width < 620 {
				return name()
			}
			dir := "~/.reignhub/workspace"
			if pick := s.homeModels.Get(); pick != nil && pick.workspace != "" {
				dir = pick.workspace
			}
			return name() + " · " + dir
		}, 12, true))
		return v
	}}
	action := core.Show{When: ready, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			host := target.Get()
			return core.Untracked(cx, func() core.Node {
				open := core.NewSignal(cx, false)
				cx.Effect(func() {
					if open.Get() {
						if pick := s.homeModels.GetUntracked(); pick != nil && pick.err != "" {
							discover(route.GetUntracked())
						}
					}
				})
				return s.modelPicker(cx, host, busy, open, s.homeModels, func(id string) {
					requested.Set(agentRoute{host, id})
				}, func() {}, func() { discover(route.GetUntracked()) })
			})
		})
	}, Else: func(cx *core.Scope) core.Node {
		if s.api.CanHost() {
			return button(cx, "home-configure-agents", l.HomeConfigureAgents(), lucide.Settings2, "ghost", func() { s.openSettings("agents") })
		}
		return button(cx, "home-add-device", l.AddDevice(), lucide.MonitorSmartphone, "ghost", func() { s.dialog.Set("devices") })
	}}
	send := core.View{TestID: "home-send", Role: core.RoleButton, Label: l.HomeSend(), Disabled: disabled, Busy: busy,
		OnPress: func(core.PressEvent) { submit(s.homeDraft.GetUntracked()) },
		Style:   core.Style{Width: core.Pt(40), Height: core.Pt(40), CornerRadius: 20, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			st := filledButtonStyle(cx)
			st.Disabled = &core.Style{Opacity: core.Alpha(.35)}
			return st
		}, Children: []core.Node{core.Show{When: busy, Then: func(cx *core.Scope) core.Node { return actionSpinner(cx, "home-preparing", l.HomeSend(), true, 18) }, Else: func(cx *core.Scope) core.Node {
			return core.Icon{SVG: lucide.ArrowUp(), Style: core.Style{Width: core.Pt(18), Height: core.Pt(18)}}
		}}}}
	editor := core.View{TestID: "home-editor-viewport", Style: core.Style{Overflow: core.Hidden, MinWidth: core.Pt(0)}, Children: []core.Node{field}}
	card := startComposerCard(cx, "home-composer", editor, row(project, spacer(), action, send))
	if s.bottomStartComposer(cx) {
		card.Style.Width = core.Length{}
		card.Style.AlignSelf = core.AlignStretch
		card.Style.Margin = core.Edges{Left: 10, Right: 10, Bottom: 10}
	}
	return core.View{TestID: "workspace-home", Style: fill, StyleFunc: func() core.Style { return s.conversationSurface(cx) },
		Children: []core.Node{s.startComposerLayout(cx, l.HomeHeading(), card)}}
}

func (s *State) homeWorkspacePath(ctx context.Context, host, agent string) (string, error) {
	v, err := rpc(ctx, s.api, host, agent, "", "directory.workspace", nil)
	if err != nil {
		return "", err
	}
	if path := str(object(v), "path"); path != "" {
		return path, nil
	}
	return "", errors.New("设备未返回工作目录")
}

func (s *State) takeHomePrompt() {
	s.changeDraft(s.homeDraft.GetUntracked())
	s.homeDraft.Set("")
	s.homeModels.Set(nil)
}

func (s *State) local(cx *core.Scope) core.Node {
	return core.Scroll{TestID: "local-dashboard", Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 4, Right: 4, Bottom: 12}}, Children: []core.Node{s.localOverview(cx, ""), s.deviceCacheButton(cx, control.LocalTarget)}},
	}}
}

func actionRow(nodes ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8}, Children: nodes}
}

func (s *State) deviceQRUnavailable() bool {
	s.read()
	qr := object(s.host["qr"])
	return str(qr, "connectionId") == "" || str(qr, "connectionId") != str(s.host, "connectionId") || str(qr, "service") == "" || str(qr, "public") == ""
}

func (s *State) localDeviceName(cx *core.Scope) string {
	s.read()
	if name := str(s.host, "name"); name != "" {
		return name
	}
	return locales.For(cx).LocalDevice()
}

func (s *State) localDeviceCode(cx *core.Scope, id string, size core.Points) core.Text {
	return core.Text{TestID: id, ContentFunc: func() string {
		s.read()
		v := str(s.host, "connectionId")
		if len(v) == 6 {
			return v[:3] + " " + v[3:]
		}
		if v != "" {
			return v
		}
		return locales.For(cx).DeviceNotRegistered()
	}, Selectable: core.SelectableOn, Style: core.Style{FontSize: size, FontWeight: core.FontWeightSemibold, LetterSpacing: 2, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}
}

func (s *State) localOverview(cx *core.Scope, prefix string) core.Node {
	msgs := locales.For(cx)
	hasID := func() bool { s.read(); return str(s.host, "connectionId") != "" }
	copyID := s.copyButton(cx, prefix+"copy-device-id", msgs.CopyDeviceID(), "outline", func() string { return str(s.host, "connectionId") }, func() bool { return !hasID() })
	qr := button(cx, prefix+"show-qr", msgs.DeviceQRCode(), lucide.QrCode, "outline", func() { s.dialog.Set("qr") }).(core.View)
	qr.Disabled = s.deviceQRUnavailable
	return core.View{Style: core.Style{Gap: 28, MinWidth: core.Pt(0)}, Children: []core.Node{
		contentSection(cx, "", "",
			row(identityGlyph(cx, platformIconKey(platformClientInfo().Platform), 22), singleLine(cx, func() string { return s.localDeviceName(cx) }, 16, false), spacer(), dynamicText(cx, func() string { s.read(); return str(s.host, "status") }, 12, true), core.Show{When: hasID, Then: func(cx *core.Scope) core.Node { return s.connectionIndicator(cx, func() string { return "" }, prefix) }}),
			label(cx, msgs.YourDeviceID(), 12, true),
			s.localDeviceCode(cx, prefix+"device-code", 36),
			singleLine(cx, func() string { s.read(); return str(s.host, "serviceUrl") }, 12, true),
			actionRow(copyID, qr, row(
				labelledIconButton(cx, prefix+"configure-service", msgs.ConfigureService(), lucide.Settings2, func() { s.openSettings("connection") }),
				labelledIconButton(cx, prefix+"manage-access", msgs.AccessManagement(), lucide.ShieldCheck, func() { s.dialogReturn = ""; s.dialog.Set("local-access") }))),
		),
		sectionDivider(cx),
		contentSection(cx, "", "",
			row(label(cx, msgs.LocalAgents(), 16, false), spacer(), labelledIconButton(cx, prefix+"manage-agents", msgs.ManageAgents(), lucide.Settings2, func() { s.openSettings("agents") })),
			core.Show{When: func() bool { s.read(); return len(s.localProviders) == 0 }, Then: func(cx *core.Scope) core.Node {
				return dynamicText(cx, func() string {
					s.read()
					if !s.ready || s.localPolling {
						return msgs.DetectingAgents()
					}
					return msgs.NoLocalAgents()
				}, 13, true)
			}},
			core.Each(func() []Object { s.read(); return s.localProviders }, func(p Object) string { return str(p, "id") }, func(cx *core.Scope, p func() Object, _ func() int) core.Node {
				return core.View{TestID: prefix + "agent-" + str(p(), "id"), Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(10, 0), MinWidth: core.Pt(0)}, Children: []core.Node{
					agentGlyph(cx, str(p(), "id"), 20),
					s.agentLabel(cx, p),
					s.agentControls(cx, prefix, p, func(kind string) { s.dialogReturn = ""; s.dialog.Set(kind) }),
				}}
			}),
		),
	}}
}

// Controller identities and revocation are intentionally one level deeper.
func (s *State) localAccess(cx *core.Scope) core.Node {
	grants := core.NewMemoFunc(cx, func() []Object {
		s.read()
		rows := slices.Clone(objects(s.host["grants"]))
		slices.SortFunc(rows, func(a, b Object) int {
			if order := cmp.Compare(number(b, "authorizedAt"), number(a, "authorizedAt")); order != 0 {
				return order
			}
			return cmp.Compare(str(a, "client"), str(b, "client"))
		})
		return rows
	}, func(a, b []Object) bool { return reflect.DeepEqual(a, b) })
	return core.View{Style: core.Style{Gap: 20}, Children: []core.Node{
		label(cx, "首次连接需本机确认；配置密码后，输入正确密码可自动授权。", 13, true),
		actionRow(button(cx, "set-password", "设置访问密码", nil, "outline", func() { s.dialogReturn = "local-access"; s.dialog.Set("password") }), core.Show{When: func() bool { s.read(); return flag(s.host, "passwordEnabled") }, Then: func(cx *core.Scope) core.Node {
			return s.actionButton(cx, "clear-password", "关闭密码访问", nil, "ghost", func() { s.call("clear-password", "host.password", Object{"clearPassword": true}, nil) })
		}}),
		sectionDivider(cx),
		label(cx, locales.For(cx).AuthorizedControllers(), 15, false),
		core.Show{When: func() bool { return len(grants.Get()) == 0 }, Then: func(cx *core.Scope) core.Node { return label(cx, locales.For(cx).NoAuthorizedControllers(), 13, true) }},
		core.Scroll{TestID: "authorized-controllers", StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(min(360, max(120, cx.Env().Window().Height-340))), MinHeight: core.Pt(0)}
		}, Children: []core.Node{core.Each(grants.Get, func(g Object) string { return str(g, "client") }, func(cx *core.Scope, g func() Object, _ func() int) core.Node {
			client := str(core.Untracked(cx, g), "client")
			action := "revoke-" + client
			authorizedAt := core.Show{When: func() bool { return number(g(), "authorizedAt") > 0 }, Then: func(cx *core.Scope) core.Node {
				return singleLine(cx, func() string {
					at := s.localTime(time.UnixMilli(number(g(), "authorizedAt")))
					return locales.For(cx).ControllerAuthorizedAt(at.Format("2006-01-02 15:04"))
				}, 11, true)
			}}
			return row(controllerIdentity(cx, g, authorizedAt), spacer(), s.actionButton(cx, action, "撤销授权", nil, "ghost", func() {
				s.call(action, "host.revoke", Object{"client": client}, nil)
			}))
		})}},
	}}
}
