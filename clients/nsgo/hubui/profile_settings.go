package hubui

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type profileSettingsState struct {
	rows   *core.Signal[[]swarm.Profile]
	reload func()
}

type profileCreation struct {
	name   string
	saved  func(swarm.Profile)
	cancel func()
}

// The composer keeps its own draft and caret while the same form used by
// Settings is open. Deliver a result only to the invocation that opened it.
func (s *State) createSwarmProfile(name string, saved func(swarm.Profile), cancel func()) {
	if !s.api.CanHost() || s.dialog.GetUntracked() != "" {
		cancel()
		return
	}
	s.profileCreation = &profileCreation{name, saved, cancel}
	s.dialog.Set("profile-create")
}

func (s *State) profileCreationDialog(cx *core.Scope) core.Node {
	request := s.profileCreation
	if request == nil || !s.api.CanHost() {
		return nil
	}
	close := func(result *swarm.Profile) {
		if s.profileCreation != request || s.dialog.GetUntracked() != "profile-create" {
			return
		}
		s.profileCreation = nil
		s.dialog.Set("")
		s.cx.Post(func() {
			if result != nil {
				request.saved(*result)
			} else {
				request.cancel()
			}
		})
	}
	cx.Cleanup(func() {
		if s.profileCreation == request {
			s.profileCreation = nil
		}
	})
	return s.profileEditor(cx, swarm.Profile{Name: request.name}, locales.For(cx).SwarmCreate(), close)
}

func (s *State) profileSettings(cx *core.Scope, height func() core.Points) core.Node {
	l := locales.For(cx)
	page := &profileSettingsState{rows: core.NewSignalFunc[[]swarm.Profile](cx, nil, nil)}
	s.profileSettingsState = page
	loading, problem := core.NewSignal(cx, false), core.NewSignal(cx, "")
	var stop context.CancelFunc
	cx.Cleanup(func() {
		if stop != nil {
			stop()
		}
		if s.profileSettingsState == page {
			s.profileSettingsState = nil
		}
	})
	page.reload = func() {
		if stop != nil {
			stop()
		}
		ctx, cancel := context.WithCancel(s.ctx)
		stop = cancel
		loading.Set(true)
		problem.Set("")
		go func() {
			list, err := loadSwarmProfiles(ctx, s.api)
			cx.Post(func() {
				defer cancel()
				if ctx.Err() != nil {
					return
				}
				loading.Set(false)
				if err != nil {
					problem.Set(err.Error())
					return
				}
				page.rows.Set(list)
			})
		}()
	}
	page.reload()
	hasProfiles := core.NewMemo(cx, func() bool { return len(page.rows.Get()) > 0 })
	add := func() { s.openSettingsDialog("profile-create") }
	return core.View{TestID: "swarm-settings", StyleFunc: func() core.Style { return core.Style{MinHeight: core.Pt(height())} }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			s.read()
			switch str(s.host, "delegationIssue") {
			case "":
				return nil
			case "skill":
				return label(cx, l.DelegationSkillIssue(), 13, true)
			default:
				return label(cx, l.DelegationStartIssue(), 13, true)
			}
		}),
		core.Show{When: hasProfiles.Get, Then: func(cx *core.Scope) core.Node {
			title := settingsGroupTitle(cx, l.SwarmProfiles())
			title.Style.Margin = core.Edges{}
			b := button(cx, "add-profile", l.SwarmCreate(), lucide.Plus, "outline", add).(core.View)
			b.Style.MinHeight, b.Style.Padding, b.Style.CornerRadius = core.Pt(32), core.Symmetric(6, 10), 8
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 0)}, Children: []core.Node{title, spacer(), core.Show{When: func() bool { s.read(); return flag(s.host, "delegationEnabled") }, Then: func(*core.Scope) core.Node { return b }}}}
		}},
		core.Each(page.rows.Get, func(p swarm.Profile) string { return p.ID }, func(cx *core.Scope, get func() swarm.Profile, _ func() int) core.Node { return s.profileRow(cx, get) }),
		core.Dynamic(func(cx *core.Scope) core.Node {
			var content core.Node
			switch {
			case problem.Get() != "":
				t := label(cx, problem.Get(), 13, true)
				t.Style.TextAlign = core.TextAlignCenter
				content = core.Group{t, button(cx, "profiles-retry", l.NetworkRetry(), lucide.RefreshCw, "outline", page.reload)}
			case hasProfiles.Get():
				return nil
			case loading.Get():
				content = s.loadingRing("profiles-loading", l.ReferenceLoading(), 18)
			default:
				content = s.swarmEmpty(cx, add)
			}
			return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Padding: core.Symmetric(20, 0)}, Children: []core.Node{content}}
		}),
	}}
}

func profileDeviceLabel(l locales.Messages, device, name string) string {
	if device == control.LocalTarget {
		return l.SwarmCurrentDevice()
	}
	return cmp.Or(name, l.ReferenceOffline())
}

func (s *State) profileRow(cx *core.Scope, get func() swarm.Profile) core.Node {
	l := locales.For(cx)
	id := core.Untracked(cx, get).ID
	edit := func() { s.openSettingsDialog("profile-edit:" + id) }
	more := func() []core.Node {
		return []core.Node{
			contextMenuItem{TestID: "profile-edit-" + id, Text: l.SwarmEdit(), Icon: lucide.Pencil, OnSelect: edit},
			contextMenuItem{TestID: "profile-copy-" + id, Text: l.SwarmDuplicate(), Icon: lucide.Copy, OnSelect: func() { s.openSettingsDialog("profile-copy:" + id) }},
			ui.MenuSeparator{},
			contextMenuItem{TestID: "profile-delete-" + id, Text: l.SwarmDelete(), Icon: lucide.Trash, OnSelect: func() { s.openSettingsDialog("profile-delete:" + id) }},
		}
	}
	detail := func() string {
		p := get()
		return profileDetails(l, control.ProfileTarget(p), profileDeviceLabel(l, p.Device, p.DeviceName))
	}
	line := core.View{TestID: "profile-row-" + id, Role: core.RoleButton, LabelFunc: func() string { return get().Name + " · " + detail() }, OnPress: func(core.PressEvent) { edit() },
		Style:     fill.Merge(core.Style{Direction: core.Row, Gap: 10, Padding: core.Symmetric(8, 8), AlignItems: core.AlignCenter, CornerRadius: 9, MinHeight: core.Pt(58)}),
		StyleFunc: func() core.Style { return pressStyle(cx) },
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node { return agentGlyph(cx, get().Agent, 21) }),
			core.View{Style: fill.Merge(core.Style{Gap: 2}), Children: []core.Node{
				singleLine(cx, func() string { return get().Name }, 14, false), singleLine(cx, detail, 12, true),
			}},
		}}
	size := contextMenuRowHeight(cx)
	menu := base.Menu{TestID: "profile-more-" + id, LabelFunc: func() string { return get().Name + " · " + l.SwarmMore() },
		Trigger: glyph(cx, lucide.Ellipsis, 17), Tooltip: tooltipCard(cx, label(cx, l.SwarmMore(), 12, false)), Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
		Style:     core.Style{Width: core.Pt(size), Height: core.Pt(size), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 8, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return contextualIconStyle(cx) }, PopupStyleFunc: func() core.Style { return contextMenuSurface(cx) }, Children: more()}
	return contextMenu{TestID: "profile-menu-" + id, Open: core.NewSignal(cx, false), Trigger: core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Margin: core.Symmetric(0, -8)}, Children: []core.Node{line, menu}}, Children: more()}
}

func (s *State) profileSettingsDialog(cx *core.Scope, kind string) core.Node {
	l := locales.For(cx)
	page := s.profileSettingsState
	if page == nil || !s.api.CanHost() {
		return nil
	}
	var p swarm.Profile
	action, id, _ := strings.Cut(kind, ":")
	if action != "profile-create" {
		rows := page.rows.GetUntracked()
		index := slices.IndexFunc(rows, func(v swarm.Profile) bool { return v.ID == id })
		if index < 0 {
			return nil
		}
		p = rows[index]
	}
	close := func(_ *swarm.Profile) { s.closeDialog() }
	title := l.SwarmCreate()
	switch action {
	case "profile-edit":
		title = l.SwarmEdit()
	case "profile-copy":
		title = l.SwarmDuplicate()
		p.ID, p.Revision, p.Name = "", "", l.SwarmCopyName(p.Name)
	case "profile-delete":
		return s.confirmProfileDelete(cx, p)
	}
	return s.profileEditor(cx, p, title, close)
}

func (s *State) confirmProfileDelete(cx *core.Scope, p swarm.Profile) core.Node {
	l := locales.For(cx)
	key := "profile-write:" + p.ID
	mounted := true
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if mounted {
			s.closeDialog()
		}
	}
	problem := core.NewSignal(cx, "")
	remove := busyButton(cx, "profile-delete-confirm", l.SwarmDelete(), nil, "primary", func() bool { return s.actionPending(key) }, func() {
		problem.Set("")
		s.runActionResult(s.ctx, key, false, func(ctx context.Context) (any, error) { return nil, deleteSwarmProfile(ctx, s.api, p) }, func(_ any, err error) {
			if err != nil {
				message := s.profileWriteError(l, err)
				if mounted {
					problem.Set(message)
				} else {
					s.showNotice(message)
				}
				return
			}
			if page := s.profileSettingsState; page != nil {
				page.reload()
			}
			close()
		})
	})
	return modalDialog(cx, ui.Dialog{TestID: "dialog-profile-delete", Title: l.SwarmDeleteConfirm(p.Name), Role: core.RoleAlertDialog, Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	},
		Children: []core.Node{profileError(cx, problem.Get)}, Footer: []core.Node{button(cx, "profile-delete-cancel", l.CancelRemoval(), nil, "outline", close), remove}}, close)
}

func profileError(cx *core.Scope, message func() string) core.Node {
	return core.Show{When: func() bool { return message() != "" }, Then: func(cx *core.Scope) core.Node {
		t := dynamicText(cx, message, 13, false)
		t.Role = core.RoleStatus
		t.StyleFunc = func() core.Style { return core.Style{Color: ui.ColorsOf(cx).Now().Danger} }
		return t
	}}
}

func (s *State) profileWriteError(l locales.Messages, err error) string {
	switch {
	case strings.Contains(err.Error(), swarm.ErrConflict.Error()):
		return l.SwarmConflict()
	case strings.Contains(err.Error(), swarm.ErrStale.Error()):
		if page := s.profileSettingsState; page != nil {
			page.reload()
		}
		return l.SwarmStale()
	case strings.Contains(err.Error(), swarm.ErrInvalid.Error()):
		return l.SwarmInvalid()
	}
	return err.Error()
}
