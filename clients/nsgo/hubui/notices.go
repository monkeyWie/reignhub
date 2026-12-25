package hubui

import (
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const noticeDuration = 3 * time.Second

func topFeedbackStyle() core.Style {
	return core.Style{Left: core.Pt(0), Width: core.Pct(100), Top: core.Pt(12), Padding: core.Edges{Left: 18, Right: 18}, PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}, AlignItems: core.AlignCenter}
}

// Reserve this fallback for actions without a visible result or a local surface.
func (s *State) showNotice(message string) {
	if s.noticeTimer != nil {
		s.noticeTimer()
		s.noticeTimer = nil
	}
	s.noticeGeneration++
	generation := s.noticeGeneration
	s.notice = message
	s.changed()
	if message != "" {
		s.noticeTimer = s.cx.AfterFunc(noticeDuration, func() {
			if s.noticeGeneration == generation {
				s.noticeTimer = nil
				s.notice = ""
				s.changed()
			}
		})
	}
}

func (s *State) noticeOverlay(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { s.read(); return s.notice != "" && (s.error == "" || s.hasSessionError()) }, Then: func(cx *core.Scope) core.Node {
		text := dynamicText(cx, func() string { s.read(); return s.notice }, 12, false)
		text.Role = core.RoleStatus
		text.Style.TextAlign = core.TextAlignCenter
		text.Style.FlexShrink, text.Style.MinWidth = core.Shrink(1), core.Pt(0)
		return core.Overlay{TestID: "notice-overlay", Topmost: true, PointerEvents: core.PointerEventsBoxNone,
			Style: topFeedbackStyle(),
			Children: []core.Node{core.View{TestID: "notice", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MaxWidth: core.Pct(100), Padding: core.Symmetric(6, 10), CornerRadius: 16, BorderWidth: 1, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 4}, Blur: 16, Color: core.RGBA(0, .12)}}}, StyleFunc: func() core.Style {
				p := palette(cx)
				return core.Style{Background: p.elevated, BorderColor: p.border}
			}, Children: []core.Node{
				core.View{Style: core.Style{MinWidth: core.Pt(0), MaxWidth: core.Pt(360), FlexShrink: core.Shrink(1)}, Children: []core.Node{text}},
				contextualIconButton(cx, "dismiss-notice", locales.For(cx).DismissNotice(), lucide.X, func() { s.showNotice("") }),
			}}},
		}
	}}
}
