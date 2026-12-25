package hubui

import (
	"context"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type sessionWriteAccess uint8

const (
	writeUnconfirmed sessionWriteAccess = iota
	writeAllowed
	writeLocked
)

func reportedWriteAccess(row Object) sessionWriteAccess {
	switch provider.WriteAccess(str(row, "writeAccess")) {
	case provider.WriteReadOnly:
		return writeLocked
	case provider.WriteAllowed:
		return writeAllowed
	default:
		return writeUnconfirmed
	}
}

func (s *State) recordWriteAccess(target, agent, id string, access sessionWriteAccess) {
	c := s.catalogue(target)
	if c.writeAccess == nil {
		c.writeAccess = map[string]map[string]sessionWriteAccess{}
	}
	if c.writeAccess[agent] == nil {
		c.writeAccess[agent] = map[string]sessionWriteAccess{}
	}
	c.writeAccess[agent][id] = access
	if w := s.stream; access == writeLocked && w != nil && w.target == target && w.provider == agent && w.session == id {
		w.writerReady = false
	}
}

// The selected thread can confirm its writer while the directory is still
// syncing. A current directory lock or removal supersedes that confirmation.
func (s *State) sessionWriteAccess() sessionWriteAccess {
	if s.selected == nil || !s.connected() {
		return writeUnconfirmed
	}
	if s.projectDraft(s.selected) != nil {
		return writeAllowed
	}
	if c := s.catalogues[s.target]; c != nil {
		agent := str(s.selected, "providerId")
		access, listed := c.writeAccess[agent][str(s.selected, "id")]
		if access != writeUnconfirmed || !listed && c.writeAccess[agent] != nil && c.completed[agent] {
			return access
		}
	}
	if w := s.stream; w != nil && w.writerReady && w.current() {
		return writeAllowed
	}
	return writeUnconfirmed
}

func (s *State) lockedComposer(cx *core.Scope) core.Node {
	l := locales.For(cx)
	target, providerID, id := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	key, generation := s.key(), s.sessionGeneration
	current := func() bool {
		return s.key() == key && s.sessionGeneration == generation && s.sessionWriteAccess() == writeLocked
	}
	retrying, forking := "retry-owner:"+key, "fork-chat:"+key
	feedback := core.NewSignal(cx, "")
	uncertain := core.NewSignal(cx, false)
	retry := busyButton(cx, "retry-chat", l.RetryChat(), nil, "ghost", func() bool { return s.actionPending(retrying) }, func() {
		feedback.Set("")
		s.runActionResult(s.ctx, retrying, false, func(ctx context.Context) (any, error) {
			return rpc(ctx, s.api, target, providerID, id, "watch", Object{"probe": true})
		}, func(v any, err error) {
			if !current() {
				return
			}
			if err != nil {
				feedback.Set(err.Error())
				return
			}
			access := reportedWriteAccess(object(v))
			if access == writeAllowed {
				s.cancelTargetCatalogue(target)
				s.recordWriteAccess(target, providerID, id, access)
				s.startSessionWatch()
			} else {
				s.cancelTargetCatalogue(target)
				s.pollCatalogues()
				if access == writeLocked {
					feedback.Set(l.LockedChat())
				}
			}
			s.changed()
		})
	})
	forkChat := func() {
		feedback.Set("")
		s.runActionResult(s.ctx, forking, false, func(ctx context.Context) (any, error) {
			return rpc(ctx, s.api, target, providerID, id, "session.fork", nil)
		}, func(v any, err error) {
			branch := copyObject(object(v))
			if err != nil && !transportError(err) && !control.OutcomeUnknown(err) {
				if current() {
					feedback.Set(err.Error())
				}
				return
			}
			s.cancelTargetCatalogue(target)
			if err != nil || str(branch, "providerId") != providerID || str(branch, "id") == "" || str(branch, "id") == id {
				if current() {
					uncertain.Set(true)
					feedback.Set(l.ForkUnconfirmed())
				}
				s.pollCatalogues()
				return
			}
			branch["deviceId"] = target
			s.applyEnvironmentPage(target, providerID, []Object{branch}, false)
			if s.key() == key && s.sessionGeneration == generation {
				s.selectSession(branch)
			}
		})
	}
	busy := func() bool { return s.actionPending(retrying) || s.actionPending(forking) }
	fork := core.Show{When: func() bool { return s.agentCapability("sessionFork") }, Then: func(cx *core.Scope) core.Node {
		btn := busyButton(cx, "fork-chat", l.ForkChat(), nil, "ghost", func() bool { return s.actionPending(forking) }, forkChat).(core.View)
		btn.Disabled = func() bool { return uncertain.Get() || busy() }
		return btn
	}}
	retryButton := retry.(core.View)
	retryButton.Disabled = busy
	title := label(cx, l.LockedChat(), 14, false)
	title.Style.FontWeight = core.FontWeightSemibold
	info := core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
		glyph(cx, lucide.LockKeyhole, 17),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{title, label(cx, l.LockedChatHint(), 13, true)}},
	}}
	compact := core.NewSignal(cx, cx.Env().Window().Width < compactBreakpoint)
	actions := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.Shrink(0)}, Children: []core.Node{
		core.Show{When: func() bool { return !compact.Get() }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(24), Margin: core.Edges{Right: 8}}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} }}
		}}, retryButton, fork,
	}}
	card := core.View{TestID: "locked-composer", OnLayout: func(b core.Bounds) { compact.Set(b.Size.Width < compactBreakpoint) }, Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(composerMaxWidth), FlexShrink: core.NoShrink, Padding: core.Symmetric(14, 18), CornerRadius: 18, BorderWidth: 1, Gap: 8}, StyleFunc: func() core.Style {
		c := palette(cx)
		return core.Style{Background: c.elevated, BorderColor: c.border}
	}, Children: []core.Node{
		core.View{Style: core.Style{Gap: 8}, StyleFunc: func() core.Style {
			if compact.Get() {
				return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
			}
			return core.Style{Direction: core.Row, AlignItems: core.AlignCenter}
		}, Children: []core.Node{info, actions}},
		core.Show{When: func() bool { return feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, feedback.Get, 12, true) }},
	}}
	return core.View{Style: core.Style{AlignItems: core.AlignCenter, MinHeight: core.Pt(0), Padding: core.Edges{Top: 6, Left: 18, Right: 18, Bottom: 18}}, Children: []core.Node{s.messageQueueView(cx), card}}
}
