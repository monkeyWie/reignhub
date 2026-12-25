package hubui

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) requestSessionRemoval(ss Object) {
	s.removalTarget = copyObject(ss)
	s.dialog.Set("remove-session")
}

func (s *State) removalBlocked(ss Object) string {
	l := s.messages()
	key := sessionIdentity(ss)
	if d := s.projectDraft(ss); d != nil {
		if s.pendingSends[d.key()] != "" {
			return l.RemovalBusy()
		}
		return ""
	}
	if str(ss, "providerId") == projectDraftProvider {
		return l.RemovalUnsupported()
	}
	if s.pendingSends[str(ss, "deviceId")+"|"+str(ss, "providerId")+"|"+str(ss, "id")] != "" {
		return l.RemovalBusy()
	}
	if s.uncertainRemovals[key] {
		return l.RemovalUncertain()
	}
	if !s.connectionReady(str(ss, "deviceId")) {
		return l.RemovalOffline()
	}
	caps := s.sessionMenuCapabilities(ss)
	if !flag(caps, "sessionDetach") {
		if caps != nil && s.sessionAgent(ss) == "codex-app" && str(ss, "deviceId") != control.LocalTarget {
			return l.RemovalUpdateHost()
		}
		return l.RemovalUnsupported()
	}
	for _, current := range s.sessions {
		if sessionIdentity(current) == key {
			ss = current
			break
		}
	}
	if sessionRunning(ss) {
		return l.RemovalBusy()
	}
	return ""
}

func (s *State) removalSummary(cx *core.Scope, ss Object) core.Node {
	agent, device := s.sessionAgent(ss), str(ss, "deviceId")
	name := cmp.Or(strings.Join(strings.Fields(str(ss, "title")), " "), locales.For(cx).UnnamedSession())
	source := s.environmentName(device) + " · " + s.providerName(device, agent)
	title := singleLine(cx, func() string { return name }, 14, false)
	title.Style.FontWeight = core.FontWeightMedium
	title.TestID = "removal-session-title"
	details := core.View{Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), FlexGrow: 1, Gap: 1},
		Children: []core.Node{title, singleLine(cx, func() string { return source }, 12, true)}}
	icon := core.View{Style: core.Style{Width: core.Pt(38), Height: core.Pt(38), CornerRadius: 10, FlexShrink: core.Shrink(0),
		AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} },
		Children:  []core.Node{agentGlyph(cx, agent, 21)}}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10},
		Tooltip:  tooltipCard(cx, label(cx, name, 13, false), label(cx, source, 12, true)),
		Children: []core.Node{icon, details}}
}

func (s *State) removeSessionDialog(cx *core.Scope) core.Node {
	ss := copyObject(s.removalTarget)
	key := sessionIdentity(ss)
	action := "remove-session:" + key
	mounted := true
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if mounted {
			s.closeDialog()
		}
	}
	l := locales.For(cx)
	draft := s.projectDraft(ss) != nil
	deleteOriginal := core.NewSignal(cx, false)
	failure := core.NewSignal(cx, "")
	pending := func() bool { return s.actionPending(action) }
	blocked := func() string {
		s.read()
		if reason := s.removalBlocked(ss); reason != "" {
			return reason
		}
		if deleteOriginal.Get() && !flag(s.sessionMenuCapabilities(ss), "sessionDelete") {
			return l.RemovalDeleteUnsupported()
		}
		return ""
	}
	body := []core.Node{s.removalSummary(cx, ss)}
	if !draft && flag(s.sessionMenuCapabilities(ss), "sessionDelete") {
		option := ui.Checkbox{TestID: "delete-original-session", Text: l.RemovalDeleteOriginal(), Checked: deleteOriginal.Get,
			HintFunc: func() string { return choose(deleteOriginal.Get(), l.RemovalIrreversible(), "") },
			Disabled: func() bool { return pending() || s.uncertainRemovals[key] },
			OnChange: func(on bool) { failure.Set(""); deleteOriginal.Set(on) },
			Style:    core.Style{MinHeight: core.Pt(choose(ui.Touch(cx), core.Points(44), 28)), FlexGrow: 1, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
		}
		warning := core.Show{When: deleteOriginal.Get, Then: func(cx *core.Scope) core.Node {
			t := label(cx, l.RemovalIrreversible(), 12, true)
			t.StyleFunc = func() core.Style { return core.Style{Color: ui.ColorsOf(cx).Now().Danger} }
			return t
		}}
		body = append(body, sectionDivider(cx), core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{option, warning}})
	}
	body = append(body, core.Dynamic(func(cx *core.Scope) core.Node {
		if reason := cmp.Or(blocked(), failure.Get()); reason != "" {
			return label(cx, reason, 13, true)
		}
		if draft {
			return label(cx, l.RemovalDraftHint(), 13, true)
		}
		return nil
	}))
	submit := func() {
		if reason := blocked(); reason != "" {
			return
		}
		if d := s.projectDraft(ss); d != nil {
			delete(s.projectDrafts, d.ID)
			s.saveProjectDrafts()
			s.discardSessionDraft(d.Target, projectDraftProvider, d.ID)
			s.clearRemovedSelection(d.Target, projectDraftProvider, d.ID)
			delete(s.pinned, key)
			s.saveSidebarPreferences()
			s.publishWorkspaces()
			close()
			return
		}
		method := "session.detach"
		if deleteOriginal.GetUntracked() {
			method = "session.delete"
		}
		failure.Set("")
		s.runAction(action, func(ctx context.Context) (any, error) {
			_, err := rpc(ctx, s.api, str(ss, "deviceId"), str(ss, "providerId"), str(ss, "id"), method, nil)
			// Publish all outcomes on the UI loop, including when the dialog was
			// closed or navigation changed while this write was in flight.
			return removalResult{err}, nil
		}, func(value any) {
			err := value.(removalResult).err
			if err != nil {
				if control.OutcomeUnknown(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					if s.uncertainRemovals == nil {
						s.uncertainRemovals = map[string]bool{}
					}
					s.uncertainRemovals[key] = true
					s.saveSidebarPreferences()
					s.error = l.RemovalUncertain()
					// Only a new directory read may resolve this write's outcome.
					s.cancelTargetCatalogue(str(ss, "deviceId"))
					s.pollCatalogues()
				} else if mounted {
					failure.Set(err.Error())
				} else {
					s.error = err.Error()
				}
				return
			}
			s.finishSessionRemoval(ss)
			close()
		})
	}
	confirm := core.Dynamic(func(cx *core.Scope) core.Node {
		const id = "confirm-remove-session"
		disabled := func() bool { return pending() || blocked() != "" }
		style := core.Style{MinWidth: core.Pt(132), Height: core.Pt(choose(ui.Touch(cx), core.Points(44), 36)), CornerRadius: 10}
		if draft || deleteOriginal.Get() {
			return ui.Button{TestID: id, Text: choose(draft, l.RemovalDraftAction(), l.RemovalDeleteAction()), Variant: ui.ButtonDanger,
				Style: style, Busy: pending, Disabled: disabled, OnPress: submit}
		}
		b := busyButton(cx, id, l.RemovalDetachAction(), nil, "primary", pending, submit).(core.View)
		b.Style = b.Style.Merge(style)
		b.Disabled = disabled
		return b
	})
	return modalDialog(cx, ui.Dialog{TestID: "dialog-remove-session", Title: l.RemoveSession(),
		Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		}, Style: core.Style{Width: core.Pt(384), Gap: 10},
		Children: body,
		Footer:   []core.Node{button(cx, "cancel-remove-session", l.CancelRemoval(), nil, "ghost", close), confirm},
	}, close)
}

type removalResult struct{ err error }

func (s *State) finishSessionRemoval(ss Object) {
	target, agent, id := str(ss, "deviceId"), str(ss, "providerId"), str(ss, "id")
	s.cancelTargetCatalogue(target)
	if s.removedSessions == nil {
		s.removedSessions = map[string]bool{}
	}
	// Match the same native thread across directory entries on this device.
	matches := func(row Object) bool {
		return str(row, "id") == id && agentFamily(str(row, "providerId")) == agentFamily(agent)
	}
	s.removedSessions[sessionIdentity(ss)] = true
	delete(s.pinned, sessionIdentity(ss))
	delete(s.unreadSessions, activityIdentity(ss))
	delete(s.sessionActivity, sessionIdentity(ss))
	delete(s.uncertainRemovals, sessionIdentity(ss))
	w := s.workspace(target)
	kept := make([]Object, 0, len(w.sessions))
	for _, row := range w.sessions {
		if matches(row) {
			entry := copyObject(row)
			entry["deviceId"] = target
			s.removedSessions[sessionIdentity(entry)] = true
			delete(s.pinned, sessionIdentity(entry))
			delete(s.sessionActivity, sessionIdentity(entry))
		} else {
			kept = append(kept, row)
		}
	}
	w.sessions = kept
	s.workspaces[target] = w
	s.clearComposerCache(target, agent, id)
	s.discardSessionDraft(target, agent, id)
	s.clearRemovedSelection(target, agent, id)
	s.publishWorkspaces()

	s.saveSidebarPreferences()
	s.pollCatalogues()
}

func (s *State) clearRemovedSelection(target, agent, id string) {
	s.forgetRoutes(target, agent, id)
	if s.target == target && str(s.selected, "id") == id && agentFamily(str(s.selected, "providerId")) == agentFamily(agent) && s.cancelEntry == nil {
		s.showHome()
	}
}

// Clear acknowledged cache fences only after a complete directory has durably
// observed absence. Later native unarchives may then appear normally.
func (s *State) reconcileSessionRemovals(target, agent string, incoming []Object) {
	present := map[string]bool{}
	for _, ss := range incoming {
		present[str(ss, "id")] = true
	}
	changed := false
	for _, markers := range []map[string]bool{s.removedSessions, s.uncertainRemovals} {
		for key := range markers {
			identity := decodeSessionIdentity(key)
			if len(identity) == 3 && identity[0] == target && identity[1] == agent && !present[identity[2]] {
				s.clearComposerCache(target, agent, identity[2])
				s.discardSessionDraft(target, agent, identity[2])
				s.clearRemovedSelection(target, agent, identity[2])
				if s.dialog.GetUntracked() == "remove-session" && sessionIdentity(s.removalTarget) == key {
					s.closeDialog()
				}
				if s.uncertainRemovals[key] {
					l := s.messages()

					if s.error == l.RemovalUncertain() {
						s.error = ""
					}
				}
				delete(markers, key)
				delete(s.pinned, key)
				delete(s.unreadSessions, activityIdentity(Object{"deviceId": target, "providerId": agent, "id": identity[2]}))
				delete(s.sessionActivity, key)
				changed = true
			}
		}
	}
	if changed {
		s.saveSidebarPreferences()
	}
}
