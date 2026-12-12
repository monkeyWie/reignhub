package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func (s *State) emptyCatalogue(cx *core.Scope) core.Node {
	l := locales.For(cx)
	failed := core.NewMemo(cx, func() string {
		s.read()
		for _, d := range s.devices {
			id := str(d, "id")
			if h := s.connections[id]; h != nil && h.issues["catalogue"] != "" {
				return id
			}
		}
		return ""
	})
	return core.View{TestID: "session-list-placeholder", Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{
		core.Show{When: func() bool { return failed.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Group{label(cx, l.SessionsUnavailable(), 13, true), button(cx, "empty-sessions-action", l.ViewDetails(), nil, "ghost", func() {
				s.connectionDetailTarget = failed.GetUntracked()
				s.dialog.Set("connection-status")
			})}
		}, Else: func(cx *core.Scope) core.Node {
			return core.Show{When: func() bool { s.read(); return s.cataloguePending() }, Then: func(cx *core.Scope) core.Node {
				return s.loadingRing("sessions-loading", l.SessionsLoading(), 16)
			}, Else: func(cx *core.Scope) core.Node {
				return label(cx, l.NoProjectSessions(), 13, true)
			}}
		}},
	}}
}
