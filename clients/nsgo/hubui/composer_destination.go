package hubui

import (
	"context"
	"slices"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const preferredHostKey = "new-session-default-device"

type composerDestination struct{ host, agent, path string }

func (s *State) setPreferredHost(id string) {
	if err := s.cx.Storage().SetItem(preferredHostKey, id); err != nil {
		s.error = err.Error()
	} else {
		s.preferredHost = id
	}
	s.changed()
}

// Keep presentation order independent of the connection and catalogue order.
func (s *State) preferredFirst(devices []Object) []Object {
	i := slices.IndexFunc(devices, func(d Object) bool { return str(d, "id") == s.preferredHost })
	if i <= 0 {
		return devices
	}
	rows := slices.Clone(devices)
	copy(rows[1:i+1], devices[:i])
	rows[0] = devices[i]
	return rows
}

func (s *State) defaultHostButton(cx *core.Scope, id string) core.Node {
	selected := core.NewMemo(cx, func() bool { s.read(); return s.preferredHost == id })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		active := selected.Get()
		b := button(cx, "default-device-"+id, choose(active, l.ClearDefaultDevice(), l.SetDefaultDevice()), choose(active, lucide.StarOff, lucide.Star), "ghost", func() {
			s.setPreferredHost(choose(active, "", id))
		}).(core.View)
		b.Style.JustifyContent, b.Style.MinHeight, b.Style.Gap = core.JustifyStart, core.Pt(44), 12
		return b
	})
}

func (s *State) defaultHostBadge(cx *core.Scope, id string) core.Node {
	return core.Show{When: func() bool { s.read(); return s.preferredHost == id }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "default-badge-" + id, Style: core.Style{CornerRadius: 6, Padding: core.Symmetric(2, 6), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{label(cx, locales.For(cx).DefaultDeviceBadge(), 11, true)}}
	}}
}

func (s *State) homeDestination() composerDestination {
	s.read()
	if s.homeChoice.host != "" {
		return s.homeChoice
	}
	// Presence updates may reorder availability while the editor has focus.
	// Never redirect already composed text to a newly available machine.
	if s.homeDraft.Get() != "" {
		if pick := s.homeModels.GetUntracked(); pick != nil && pick.source != "" {
			return composerDestination{host: pick.source, agent: pick.agent}
		}
	}
	for _, id := range []string{s.preferredHost, control.LocalTarget} {
		if id != "" {
			if agent := s.firstProjectAgent(id); agent != "" {
				return composerDestination{host: id, agent: agent}
			}
		}
	}
	for _, d := range s.devices {
		id := str(d, "id")
		if agent := s.firstProjectAgent(id); agent != "" {
			return composerDestination{host: id, agent: agent}
		}
	}
	return composerDestination{}
}

func (s *State) destination(home bool) composerDestination {
	s.read()
	if home {
		r := s.homeDestination()
		if pick := s.homeModels.Get(); pick != nil && pick.source == r.host && pick.agent == r.agent && r.path == "" {
			r.path = pick.workspace
		}
		return r
	}
	if d := s.projectDraft(s.selected); d != nil {
		return composerDestination{host: d.Target, agent: d.Agent, path: d.Path}
	}
	return composerDestination{}
}

func (s *State) destinationBusy(home bool) bool {
	s.read()
	if home {
		return s.actionPending("home-workspace")
	}
	d := s.projectDraft(s.selected)
	return d == nil || d.Creating || !s.draftReady() || s.bindingProject() || s.attachmentReads[s.key()] > 0
}

// Keep the destination row aligned with the card and outside its border.
func (s *State) draftComposer(cx *core.Scope, card core.View, home bool) core.View {
	return core.View{
		Style:    core.Style{Width: card.Style.Width, MaxWidth: card.Style.MaxWidth, MinWidth: core.Pt(0), FlexShrink: core.NoShrink},
		Children: []core.Node{card, s.destinationBar(cx, home)},
	}
}

func (s *State) destinationBar(cx *core.Scope, home bool) core.Node {
	dest := core.NewMemo(cx, func() composerDestination { return s.destination(home) })
	return core.Show{When: func() bool { return dest.Get().host != "" }, Then: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		host := core.NewMemo(cx, func() string { return dest.Get().host })
		name := func() string { s.read(); return s.environmentName(host.Get()) }
		path := func() string {
			r := dest.Get()
			if r.path != "" {
				return r.path
			}
			if p := s.homeModels.Get(); home && p != nil && p.loading {
				return l.LoadingWorkspace()
			}
			return l.WorkingDirectory()
		}
		control := func(id, title string, value func() string, icon core.Node, width float32) core.Node {
			text := singleLine(cx, value, 12, true)
			text.EllipsizeMode = core.EllipsizeMiddle
			hint := func() string { return title + " · " + value() }
			return core.View{TestID: id, Role: core.RoleButton, LabelFunc: hint, Tooltip: tooltipCard(cx, dynamicText(cx, hint, 12, false)),
				Disabled: func() bool {
					return s.destinationBusy(home) || id == "draft-folder" && !s.canCreateAt(dest.Get().host, dest.Get().agent)
				},
				OnPress: func(core.PressEvent) { s.dialog.Set(id) },
				Style:   core.Style{Direction: core.Row, Gap: 5, AlignItems: core.AlignCenter, MinHeight: core.Pt(choose(ui.Touch(cx), core.Points(44), 30)), CornerRadius: 8, Padding: core.Symmetric(2, 6), MaxWidth: core.Pct(width), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: func() core.Style {
					st := pressStyle(cx)
					st.Disabled = &core.Style{Opacity: core.Alpha(.55)}
					return st
				},
				Children: []core.Node{icon, text, glyph(cx, lucide.ChevronDown, 11)}}
		}
		device := control("draft-device", l.ChooseProjectDevice(), name, core.Dynamic(func(cx *core.Scope) core.Node { return s.hostGlyph(cx, host.Get(), 14) }), 43)
		folder := control("draft-folder", l.WorkingDirectory(), path, glyph(cx, lucide.Folder, 14), 100)
		return core.View{TestID: "draft-destination", Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinWidth: core.Pt(0),
			Margin: core.Edges{Top: 4}, Padding: core.Symmetric(0, choose(s.narrowLayout(), core.Points(6), 10)),
		}, Children: []core.Node{device, folder}}
	}}
}

func (s *State) destinationDialog(cx *core.Scope, dialog ui.Dialog, kind string, close func()) core.Node {
	home := s.selected == nil
	route := s.destination(home)
	key, generation := s.key(), s.sessionGeneration
	l := locales.For(cx)
	alive := true
	cx.Cleanup(func() { alive = false })
	valid := func() bool {
		return alive && s.dialog.GetUntracked() == kind && key == s.key() && generation == s.sessionGeneration && !s.destinationBusy(home) && s.destination(home).host == route.host
	}
	problem := core.NewSignal(cx, "")
	errorView := core.Show{When: func() bool { return problem.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, problem.Get, 13, false) }}
	apply := func(next composerDestination) {
		if !valid() {
			close()
			return
		}
		if !s.canCreateAt(next.host, next.agent) {
			problem.Set(l.DraftDeviceUnavailable())
			return
		}
		if home {
			s.homeChoice = next
			s.restoreSession = nil
			s.changed()
		} else if !s.retargetDraft(s.projectDraft(s.selected), next) {
			problem.Set(s.error)
			return
		}
		close()
	}
	if kind == "draft-folder" {
		dialog.Label = l.WorkingDirectory()
		choice := folderChoice{target: route.host, agent: route.agent, initial: route.path, label: l.UseWorkingDirectory(), back: close, close: close, use: func(path string) {
			if path == route.path {
				close()
				return
			}
			next := route
			next.path = path
			apply(next)
		}}
		if home {
			choice.extra = button(cx, "home-project", l.HomeChooseProject(), lucide.Folders, "ghost", func() {
				if valid() {
					s.createProject = nil
					s.dialog.Set("create:home")
				}
			})
		}
		choice.extra = core.Group{choice.extra, errorView}
		return s.browseFolder(cx, dialog, choice)
	}
	dialog.Label = l.ChooseProjectDevice()
	loading := core.NewSignal(cx, "")
	chooseHost := func(host string) {
		if host == route.host {
			close()
			return
		}
		agent := route.agent
		if !s.canCreateAt(host, agent) {
			agent = s.firstProjectAgent(host)
		}
		if agent == "" || !valid() || loading.GetUntracked() != "" {
			return
		}
		next := composerDestination{host: host, agent: agent}
		if home {
			apply(next)
			return
		}
		loading.Set(host)
		problem.Set("")
		ctx, cancel := context.WithCancel(s.ctx)
		cx.Cleanup(cancel)
		s.runActionResult(ctx, "draft-workspace:"+key+":"+host, false, func(ctx context.Context) (any, error) {
			return s.homeWorkspacePath(ctx, host, agent)
		}, func(v any, err error) {
			if !valid() {
				close()
				return
			}
			loading.Set("")
			if err != nil {
				problem.Set(err.Error())
				return
			}
			next.path = v.(string)
			apply(next)
		})
	}
	devices := core.Each(func() []Object { s.read(); return s.preferredFirst(s.devices) }, func(d Object) string { return str(d, "id") }, func(cx *core.Scope, d func() Object, _ func() int) core.Node {
		id := str(d(), "id")
		name := func() string { s.read(); return s.environmentName(id) }
		reason := func() string {
			s.read()
			if !s.connectionReady(id) {
				return l.DeviceOffline()
			}
			if s.firstProjectAgent(id) == "" {
				return l.NoCreateAgent()
			}
			return ""
		}
		return core.View{TestID: "draft-choose-" + id, Role: core.RoleButton, LabelFunc: name, AccessibilityDescriptionFunc: reason,
			Disabled: func() bool { return loading.Get() != "" || reason() != "" }, OnPress: func(core.PressEvent) { chooseHost(id) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(7, 10), CornerRadius: 9, MinHeight: core.Pt(46), MinWidth: core.Pt(0)},
			StyleFunc: func() core.Style {
				st := pressStyle(cx)
				if id == route.host {
					st.Background = palette(cx).muted
				}
				st.Disabled = &core.Style{Opacity: core.Alpha(.55)}
				return st
			},
			Children: []core.Node{s.hostGlyph(cx, id, 17), singleLine(cx, name, 14, false), s.defaultHostBadge(cx, id), spacer(), singleLine(cx, reason, 12, true),
				core.Show{When: func() bool { return loading.Get() == id }, Then: func(cx *core.Scope) core.Node {
					return s.loadingRing("draft-workspace-loading", l.LoadingWorkspace(), 15)
				}},
				core.Show{When: func() bool { return id == route.host }, Then: func(cx *core.Scope) core.Node { return glyph(cx, lucide.Check, 16) }},
			}}
	})
	dialog.Children = []core.Node{core.Scroll{StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .55)} }, Children: []core.Node{devices}},
		errorView}
	return modalWithHeader(cx, dialog, dialogHeader(cx, "draft-device-close", dialog.Label, close))
}
