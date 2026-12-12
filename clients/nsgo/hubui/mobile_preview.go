package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const initialPreviewFraction float32 = .58

func (s *State) releasePreviewMapping(m *webpreview.Mapping) {
	for win, p := range s.previewWindows {
		if p.mapping == m {
			win.Close()
		}
	}
	if p := s.mobilePreview.GetUntracked(); p != nil && p.mapping == m {
		s.mobilePreview.Set(nil)
		s.previewFraction.Set(0)
	}
}

func (s *State) restorePreviewButton(cx *core.Scope) core.Node {
	if !isMobile(cx) {
		return nil
	}
	return core.Show{When: func() bool { return s.mobilePreview.Get() != nil && s.previewFraction.Get() == 0 }, Then: func(cx *core.Scope) core.Node {
		b := contextualIconButton(cx, "restore-web-preview", locales.For(cx).RestoreWebPreview(), lucide.PanelsTopLeft, func() { s.previewFraction.Set(initialPreviewFraction) })
		b.Style.Width, b.Style.Height = core.Pt(44), core.Pt(44)
		return b
	}}
}

// Keep the conversation and browser mounted independently. Dragging and keyboard
// resizes adjust their layout without reloading the service page.
func (s *State) withMobilePreview(cx *core.Scope, workspace core.Node) core.Node {
	if !isMobile(cx) {
		return workspace
	}
	var height core.Points
	preview := core.Dynamic(func(cx *core.Scope) core.Node {
		p := s.mobilePreview.Get()
		if p == nil {
			return nil
		}
		return core.Untracked(cx, func() core.Node {
			closePreview := func() { s.mobilePreview.Set(nil); s.previewFraction.Set(0) }
			children := s.previewContent(cx, *p, closePreview, func() { s.previewFraction.Set(0) })
			var start float32
			grip := core.View{TestID: "web-preview-divider", Role: core.RoleButton, Label: locales.For(cx).ResizeWebPreview(),
				Style: core.Style{Height: core.Pt(32), FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				OnPress: func(core.PressEvent) {
					if s.previewFraction.GetUntracked() == 1 {
						s.previewFraction.Set(initialPreviewFraction)
					} else {
						s.previewFraction.Set(1)
					}
				},
				OnPan: func(e core.PanEvent) {
					switch e.Phase {
					case core.GestureBegan:
						start = s.previewFraction.GetUntracked()
					case core.GestureCancelled:
						s.previewFraction.Set(start)
						return
					}
					if height <= 0 {
						return
					}
					f := max(float32(.12), min(float32(1), start+float32(e.Translation.Y/height)))
					if e.Phase == core.GestureEnded {
						if f < .25 {
							f = 0
						} else if f > .86 {
							f = 1
						}
					}
					s.previewFraction.Set(f)
				}, Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(34), Height: core.Pt(4), CornerRadius: 2}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).mutedText.Faded(.55)} }}},
			}
			return core.View{TestID: "web-preview", StyleFunc: func() core.Style {
				f := s.previewFraction.Get()
				return core.Style{Height: core.Pct(f * 100), Display: choose(f == 0, core.DisplayNone, core.DisplayFlex), Overflow: core.Hidden, FlexShrink: core.Shrink(0), Background: palette(cx).background}
			}, Children: append(children, grip)}
		})
	})
	return core.View{Style: fill, OnLayout: func(b core.Bounds) { height = b.Size.Height }, Children: []core.Node{preview, core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
		return core.Style{Display: choose(s.previewFraction.Get() == 1, core.DisplayNone, core.DisplayFlex)}
	}, Children: []core.Node{workspace}}}}
}
