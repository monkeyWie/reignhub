package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

var messageOverflow = core.NewKey("message horizontal overflow", false)

type workspaceScrollbars struct{ base.ScrollbarTheme }

func (w *workspaceScrollbars) Scrollbar(cx *core.Scope, ref *core.Ref, horizontal bool) core.Node {
	theme := &w.ScrollbarTheme
	if horizontal && messageOverflow.Use(cx) {
		// The reader must be able to discover clipped columns before the first swipe.
		// NSGo hides even an always-on thumb when the content fits the viewport.
		message := *theme
		message.Mode = base.ScrollbarAlways
		bar := message.Scrollbar(cx, ref, true)
		if cx.Env().OS() != core.OSMacOS {
			return bar
		}
		// AppKit text selection claims drags inside the selectable message.
		// Mark just the track as a pan region so its scrollbar responder
		// receives the whole gesture, including release after a drag.
		return core.View{
			PointerEvents: core.PointerEventsBoxNone,
			Style:         core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: theme.Horizontal.Style.Height},
			OnPan:         func(core.PanEvent) {},
			Children:      []core.Node{bar},
		}
	}
	return theme.Scrollbar(cx, ref, horizontal)
}

func installScrollbars(cx *core.Scope) {
	cx.SetScrollbars(newWorkspaceScrollbars(cx))
}

func newWorkspaceScrollbars(cx *core.Scope) *workspaceScrollbars {
	thumb := func() core.Style {
		return core.Style{Background: palette(cx).mutedText.Faded(.45)}
	}
	l := locales.For(cx)
	return &workspaceScrollbars{base.ScrollbarTheme{
		Mode:           base.ScrollbarScrolling,
		Motion:         base.ScrollbarMotion{Idle: 700, Enter: 100, Exit: 180},
		MinThumbLength: 32,
		Vertical: &base.ScrollbarLook{
			Label:      l.ScrollbarVertical(),
			Style:      core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(0), Width: core.Pt(8), Padding: core.All(2)},
			ThumbStyle: core.Style{CornerRadius: 2}, ThumbStyleFunc: thumb,
		},
		Horizontal: &base.ScrollbarLook{
			Label:      l.ScrollbarHorizontal(),
			Style:      core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: core.Pt(8), Padding: core.All(2)},
			ThumbStyle: core.Style{CornerRadius: 2}, ThumbStyleFunc: thumb,
		},
	}}
}
