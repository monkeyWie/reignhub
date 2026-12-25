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
	route := core.NewMemo(cx, s.homeDestination)
	target := core.NewMemo(cx, func() string { return route.Get().host }).Get
	ready := func() bool { return target() != "" }
	busy := func() bool { return s.actionPending("home-workspace") }
	capabilities := func() Object {
		r := route.Get()
		s.read()
		for _, p := range s.workspace(r.host).providers {
			if str(p, "id") == r.agent {
				return object(p["capabilities"])
			}
		}
		return nil
	}
	available := core.NewMemo(cx, func() bool { r := route.Get(); return r.agent != "" && s.canCreateAt(r.host, r.agent) })
	var stopDiscovery context.CancelFunc
	cx.Cleanup(func() {
		if stopDiscovery != nil {
			stopDiscovery()
		}
	})
	// A cached list is usable at once; a stale one refreshes on its own and
	// arrives through the catalogue revision below. Only a manual refresh waits.
	discover := func(r composerDestination, refresh bool) {
		if stopDiscovery != nil {
			stopDiscovery()
		}
		if r.agent == "" {
			s.homeModels.Set(nil)
			return
		}
		if !available.GetUntracked() {
			return
		}
		path := r.path
		prev := s.homeModels.GetUntracked()
		if path == "" && prev != nil && prev.source == r.host {
			path = prev.workspace
		}
		base := &modelBrowse{source: r.host, agent: r.agent, workspace: path}
		if prev != nil && prev.source == r.host && prev.agent == r.agent {
			base.model, base.effort = prev.model, prev.effort
			if prev.workspace == path {
				base.permissionOptions, base.permission, base.models = prev.permissionOptions, prev.permission, prev.models
			}
		}
		permissions := flag(core.Untracked(cx, capabilities), "composerSettings")
		show := func(next *modelBrowse, current *modelBrowse) {
			if ctx.Err() != nil || s.homeModels.GetUntracked() != current {
				return
			}
			s.homeModels.Set(next)
			if permissions && next.workspace != "" {
				permissionCtx, cancelPermission := context.WithCancel(ctx)
				stopDiscovery = cancelPermission
				s.discoverHomePermission(permissionCtx, cx, r.host, r.agent, next.workspace)
			}
		}
		if !refresh {
			if models, ok := s.draftModels.lookup(s.api, composerDestination{r.host, r.agent, path}); ok {
				show(catalogueView(base, models, nil), prev)
				return
			}
		}
		pending := *base
		pending.loading = true
		s.homeModels.Set(&pending)
		// Discovery is bounded by the API. This context only ends with the view.
		read, stop := context.WithCancel(ctx)
		stopDiscovery = stop
		go func() {
			defer stop()
			workspace := base.workspace
			var models []Object
			var err error
			if workspace == "" {
				workspace, err = s.homeWorkspacePath(read, r.host, r.agent)
			}
			if err == nil {
				models, err = s.draftModels.read(read, s.api, composerDestination{r.host, r.agent, workspace}, refresh)
			}
			next := catalogueView(base, models, err)
			next.workspace = workspace
			cx.Post(func() { show(next, &pending) })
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
	catalogue := core.NewMemo(cx, func() uint64 { s.read(); return s.modelCatalogueRevision })

	cx.Effect(func() {
		_ = revision.Get()
		_ = available.Get()
		_ = catalogue.Get()
		discover(route.Get(), false)
	})
	start := func(onDraft func()) {
		r := route.GetUntracked()
		pick := s.homeModels.GetUntracked()
		if !available.GetUntracked() || pick == nil || pick.source != r.host || pick.agent != r.agent || pick.loading ||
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
				onDraft()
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
		return !available.Get() || pick == nil || pick.loading || busy() || strings.TrimSpace(s.homeDraft.Get()) == ""
	}
	submit := func(text string) {
		if busy() {
			return
		}
		s.homeDraft.Set(text)
		if !disabled() {
			start(func() { s.send("send") })
		}
	}
	model := core.Show{When: ready, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			host := target()
			return core.Untracked(cx, func() core.Node {
				open := core.NewSignal(cx, false)
				cx.Effect(func() {
					if open.Get() {
						if pick := s.homeModels.GetUntracked(); pick != nil && pick.err != "" {
							discover(route.GetUntracked(), true)
						}
					}
				})
				return s.modelPicker(cx, host, busy, open, s.homeModels, func(id string) {
					s.homeChoice = composerDestination{host: host, agent: id, path: route.GetUntracked().path}
					s.changed()
				}, func() {}, func() { discover(route.GetUntracked(), true) })
			})
		})
	}, Else: func(cx *core.Scope) core.Node {
		if s.api.CanHost() {
			return button(cx, "home-configure-agents", l.HomeConfigureAgents(), lucide.Settings2, "ghost", func() { s.openSettings("agents") })
		}
		return button(cx, "home-add-device", l.AddDevice(), lucide.MonitorSmartphone, "ghost", func() { s.dialog.Set("devices") })
	}}
	composer := s.composerCard(cx, composerContent{
		home: true, centered: !s.bottomStartComposer(cx),
		disabled: busy, submit: submit, openDraft: start,
		model: model, settings: s.homePermissionPicker,
		canAttach: func() bool {
			caps := capabilities()
			return flag(caps, "imageInput") || flag(caps, "fileInput")
		},
		attachDisabled: func() bool {
			pick := s.homeModels.Get()
			return !available.Get() || pick == nil || pick.loading || busy()
		},
		action: composerAction{
			id: "home-send", loadingID: "home-preparing", label: l.HomeSend,
			disabled: disabled, busy: busy, press: func() { submit(s.homeDraft.GetUntracked()) },
		},
	})
	if s.bottomStartComposer(cx) {
		composer.Style.Width = core.Length{}
		composer.Style.AlignSelf = core.AlignStretch
		composer.Style.Margin = core.Edges{Left: 10, Right: 10, Bottom: 10}
	}
	return core.View{TestID: "workspace-home", Style: fill, StyleFunc: func() core.Style { return s.conversationSurface(cx) },
		Children: []core.Node{s.startComposerLayout(cx, l.HomeHeading, composer)}}
}

func (s *State) homeWorkspacePath(ctx context.Context, host, agent string) (string, error) {
	v, err := rpc(ctx, s.api, host, agent, "", "directory.workspace", nil)
	if err != nil {
		return "", err
	}
	if path := str(object(v), "path"); path != "" {
		return path, nil
	}
	return "", errors.New(locales.Current().DeviceNoWorkspace())
}

func (s *State) takeHomePrompt() {
	if pick, d := s.homeModels.GetUntracked(), s.projectDraft(s.selected); pick != nil && d != nil && pick.source == d.Target && pick.agent == d.Agent && pick.permission != "" {
		d.PermissionControl, d.Permission = str(pick.permissionOptions, "id"), pick.permission
		d.permissionOptions = pick.permissionOptions
		s.updateProjectEffort(d)
		s.saveProjectDrafts()
	}
	s.setReferences(false, s.homeReferences)
	s.homeReferences = nil
	s.changeDraft(s.homeDraft.GetUntracked())
	s.homeDraft.Set("")
	s.homeChoice = composerDestination{}
	s.homeModels.Set(nil)
}

func (s *State) local(cx *core.Scope) core.Node {
	return core.Scroll{TestID: "local-dashboard", Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 4, Right: 4, Bottom: 12}}, Children: []core.Node{s.localOverview(cx, ""), s.defaultHostButton(cx, control.LocalTarget), s.deviceCacheButton(cx, control.LocalTarget)}},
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
	l := locales.For(cx)
	return core.View{Style: core.Style{Gap: 20}, Children: []core.Node{
		label(cx, l.PasswordAccessHint(), 13, true),
		actionRow(button(cx, "set-password", l.SetPasswordTitle(), nil, "outline", func() { s.dialogReturn = "local-access"; s.dialog.Set("password") }), core.Show{When: func() bool { s.read(); return flag(s.host, "passwordEnabled") }, Then: func(cx *core.Scope) core.Node {
			return s.actionButton(cx, "clear-password", l.DisablePasswordAccess(), nil, "ghost", func() { s.call("clear-password", "host.password", Object{"clearPassword": true}, nil) })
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
			return row(controllerIdentity(cx, g, authorizedAt), spacer(), s.actionButton(cx, action, l.RevokeAuthorization(), nil, "ghost", func() {
				s.call(action, "host.revoke", Object{"client": client}, nil)
			}))
		})}},
	}}
}

// Resolve permissions independently so a slow settings read never delays the model list.
func (s *State) discoverHomePermission(parent context.Context, cx *core.Scope, target, agent, path string) {
	go func() {
		v, err := rpc(parent, s.api, target, agent, "", "composer.settings", Object{"options": Object{"cwd": path}, "fresh": true})
		if err != nil {
			return
		}
		cx.Post(func() {
			pick := s.homeModels.GetUntracked()
			if parent.Err() != nil || pick == nil || pick.source != target || pick.agent != agent || pick.workspace != path || pick.loading {
				return
			}
			for _, c := range objects(v) {
				if str(c, "kind") == "permission" && len(objects(c["choices"])) > 0 {
					next := *pick
					next.permissionOptions = c
					s.homeModels.Set(&next)
					break
				}
			}
		})
	}()
}

func (s *State) homePermissionPicker(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		pick := s.homeModels.Get()
		if pick == nil || pick.permissionOptions == nil || pick.loading {
			return nil
		}
		c := copyObject(pick.permissionOptions)
		if pick.permission != "" {
			c["selected"], c["selectedLabel"], c["selectedPermission"] = pick.permission, "", ""
		} else if str(c, "selected") == "" {
			c["selectedLabel"] = locales.For(cx).AgentDefault()
		}
		id, selected, title, options, modes, fullIDs, full := composerOptions(cx, c)
		return permissionPicker(cx, id, title, selected, options, modes, fullIDs, full, s.narrowLayout(), func(value string) {
			if value == selected {
				return
			}
			apply := func() {
				if s.homeModels.GetUntracked() != pick || s.selected != nil {
					return
				}
				next := *pick
				next.permission = value
				s.homeModels.Set(&next)
			}
			if fullIDs[value] {
				s.confirmFullAccess(pick.source, pick.agent, apply)
			} else {
				apply()
			}
		})
	})
}
