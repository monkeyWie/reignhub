package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

// Creating survives restart. Without a live request it describes the draft,
// not a new failure each time the conversation is opened.
func (s *State) draftCreationUnconfirmed() bool {
	s.read()
	d := s.projectDraft(s.selected)
	return d != nil && d.Creating && s.pendingSend() == ""
}

func (s *State) draftCreationStatus() core.Node {
	return core.Show{When: s.draftCreationUnconfirmed, Then: func(cx *core.Scope) core.Node {
		t := label(cx, locales.For(cx).CreationUnconfirmed(), 13, true)
		t.TestID, t.Role = "draft-creation-status", core.RoleStatus
		t.Style.TextAlign, t.Style.MaxWidth = core.TextAlignCenter, core.Pct(100)
		t.Style.Margin.Bottom = 8
		return t
	}}
}

func (s *State) sendBlockedReason(cx *core.Scope) string {
	l := locales.For(cx)
	if s.draftCreationUnconfirmed() {
		return l.CreationUnconfirmed()
	}
	if !s.connected() {
		return l.SendDisconnected()
	}
	if d := s.projectDraft(s.selected); d != nil && !s.canCreateAt(d.Target, d.Agent) {
		return l.SendAgent()
	}
	if !s.canWriteSession() || s.composerWrites[s.key()] {
		return l.SendChecking()
	}
	if !s.draftReady() || s.bindingProject() {
		return l.SendDraft()
	}
	if s.waitingForQueue() {
		return l.QueuePending()
	}
	if activeTurn(s.transcript) != nil && !s.agentCapability("steer") && !s.agentCapability("queueInput") {
		return l.SendWaiting()
	}
	return l.SendAttachments()
}
