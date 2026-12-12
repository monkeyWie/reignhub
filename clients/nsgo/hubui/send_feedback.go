package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func (s *State) sendBlockedReason(cx *core.Scope) string {
	l := locales.For(cx)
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
	if activeTurn(s.transcript) != nil && !s.agentCapability("steer") {
		return l.SendWaiting()
	}
	return l.SendAttachments()
}
