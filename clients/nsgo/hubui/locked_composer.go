package hubui

import (
	"context"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type sessionWriteAccess uint8

const (
	writeUnconfirmed sessionWriteAccess = iota
	writeAllowed
	writeLocked
)

// The selected thread can confirm its writer while the directory is still
// syncing. A current directory lock or removal supersedes that confirmation.
func (s *State) sessionWriteAccess() sessionWriteAccess {
	if s.selected == nil || !s.connected() {
		return writeUnconfirmed
	}
	if str(s.selected, "providerId") != "codex-app" {
		return writeAllowed
	}
	if c := s.catalogues[s.target]; c != nil {
		access, listed := c.codexAccess[str(s.selected, "id")]
		if access != writeUnconfirmed || !listed && c.codexAccess != nil && c.completed["codex-app"] {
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
		}, func(_ any, err error) {
			if !current() {
				return
			}
			if err != nil {
				feedback.Set(err.Error())
				return
			}
			s.cancelTargetCatalogue(target)
			session := copyObject(s.selected)
			delete(session, "codexOwnerUnreachable")
			delete(session, "codexOwnerCheckPending")
			s.applyEnvironmentPage(target, providerID, []Object{session}, false)
			s.startSessionWatch()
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
	info := core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
		glyph(cx, lucide.LockKeyhole, 17),
		core.View{Style: core.Style{Gap: 4, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{title, label(cx, l.LockedChatHint(), 13, true)}},
	}}
	compact := core.NewSignal(cx, cx.Env().Window().Width < compactBreakpoint)
	actions := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: 0}, Children: []core.Node{
		core.Show{When: func() bool { return !compact.Get() }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(24), Margin: core.Edges{Right: 8}}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} }}
		}}, retryButton, fork,
	}}
	card := core.View{TestID: "locked-composer", OnLayout: func(b core.Bounds) { compact.Set(b.Size.Width < compactBreakpoint) }, Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(860), Padding: core.Symmetric(14, 18), CornerRadius: 18, BorderWidth: 1, Gap: 8}, StyleFunc: func() core.Style {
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
	return core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.Edges{Top: 6, Left: 18, Right: 18, Bottom: 18}}, Children: []core.Node{s.messageQueueView(cx), card}}
}
