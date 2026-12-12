package hubui

import (
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) brand(cx *core.Scope, size core.Points, iconOnly bool) core.Node {
	var content core.Node
	if iconOnly {
		content = core.Image{
			SourceFunc: func() core.ImageSource {
				return core.ImageSource{Data: sidebarBrandMark(cx)}
			},
			ResizeMode: core.Contain,
			Style:      core.Style{Width: core.Pt(size), Height: core.Pt(size)},
		}
	} else {
		title := label(cx, "ReignHub", size, false)
		title.Style.FontWeight = core.FontWeightBold
		content = title
	}
	brand := core.View{TestID: "brand-home", Label: "ReignHub", Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{content}}
	if iconOnly {
		target := choose(ui.Touch(cx), core.Points(44), core.Points(32))
		brand.Style.Width, brand.Style.Height = core.Pt(target), core.Pt(target)
		brand.Tooltip = tooltipCard(cx, label(cx, "ReignHub", 12, false))
	}
	brand.Role, brand.Label = core.RoleButton, "ReignHub · "+locales.For(cx).WorkspaceHome()
	brand.OnPress = func(core.PressEvent) { s.navigation.record(nil); s.showHome() }
	brand.StyleFunc = func() core.Style {
		return core.Style{Hover: &core.Style{Opacity: core.Alpha(.8)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus}}
	}
	return brand
}

func (s *State) sidebarBrand(cx *core.Scope) core.Node {
	if s.mobileClient {
		v := s.brand(cx, 18, false).(core.View)
		v.Style.MinHeight = core.Pt(44)
		return v
	}
	return s.brand(cx, 28, true)
}

func (s *State) workspaceBack() bool {
	if s.dismissWorkspaceLayer() || s.moveWorkspace(-1) {
		return true
	}
	return s.rootBack()
}

func (s *State) dismissWorkspaceLayer() bool {
	if s.mobileSidebarOpen.GetUntracked() {
		s.closeMobileSidebar()
		return true
	}
	if s.mobilePreview.GetUntracked() != nil && s.previewFraction.GetUntracked() > 0 {
		s.previewFraction.Set(0)
		return true
	}
	return false
}

const rootBackInterval = 2 * time.Second

func (s *State) clearRootBack() {
	if !s.rootBackDeadline.IsZero() {
		s.rootBackDeadline = time.Time{}
		s.changed()
	}
}

func (s *State) rootBack() bool {
	if isWeb() || s.cx.Env().OS() != core.OSAndroid {
		return true
	}
	now := s.cx.Now()
	if now.Before(s.rootBackDeadline) {
		s.clearRootBack()
		mobile.ExitApp(s.cx)
		return true
	}
	deadline := now.Add(rootBackInterval)
	s.rootBackDeadline = deadline
	s.changed()
	s.cx.AfterFunc(rootBackInterval, func() {
		if s.rootBackDeadline == deadline {
			s.clearRootBack()
		}
	})
	return true
}

func (s *State) exitHintOverlay(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { s.read(); return !s.rootBackDeadline.IsZero() }, Then: func(cx *core.Scope) core.Node {
		message := label(cx, locales.For(cx).ExitBackHint(), 14, false)
		message.Role = core.RoleStatus
		message.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).background} }
		return core.Overlay{Topmost: true, PointerEvents: core.PointerEventsNone,
			Style: core.Style{Left: core.Pt(0), Top: core.Pt(0), Width: core.Pct(100), Height: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			Children: []core.Node{core.View{TestID: "exit-hint", Style: core.Style{Padding: core.Symmetric(10, 18), CornerRadius: 12},
				StyleFunc: func() core.Style { return core.Style{Background: palette(cx).foreground} }, Children: []core.Node{message}}},
		}
	}}
}
