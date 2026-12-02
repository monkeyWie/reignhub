package hubui

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// Move the existing field and buttons between grid cells so a change of height
// preserves the platform editor, its selection and any active composition.
func (s *State) compactComposerBody(cx *core.Scope, field editorInput, attach, model, action core.Node, editing *core.Signal[bool], expanded func() bool) core.Node {
	body := &core.Ref{}
	keyboardWasOpen := false
	cx.Effect(func() {
		open := cx.Env().KeyboardHeight() > 0
		if open != keyboardWasOpen && field.Ref.HoldsFocus() {
			editing.Set(open)
		}
		keyboardWasOpen = open
	})
	line := func(n int) core.GridLines { return core.GridLines{Start: core.GridLine(n)} }
	actionRow := func(column int) core.Style {
		return core.Style{GridRow: line(choose(expanded(), 2, 1)), GridColumn: line(column)}
	}
	activate := func() {
		if !field.Disabled() {
			editing.Set(true)
		}
	}
	return core.View{Ref: body, Style: core.Style{Display: core.DisplayGrid, GridTemplateColumns: "auto minmax(0, 1fr) auto", AlignItems: core.AlignCenter},
		OnFocusOut: func() {
			cx.RequestAnimationFrame(func(time.Time) {
				if !body.HoldsFocus() {
					editing.Set(false)
				}
			})
		}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				column := line(2)
				if expanded() {
					column = core.GridLines{Start: core.GridLine(1), End: core.GridLine(4)}
				}
				// Android can paint a scrolled multiline editor beyond its own
				// frame. Keep its vertical inset outside the clipped viewport.
				return core.Style{GridColumn: column, GridRow: line(1), MinWidth: core.Pt(0), Margin: core.Symmetric(8, 0), Overflow: core.Hidden}
			}, OnTouch: func(e core.TouchEvent) {
				if e.Phase == core.TouchEnd {
					activate()
				}
			}, OnMouseUp: func(core.MouseButtonEvent) { activate() }, Children: []core.Node{field}},
			core.View{StyleFunc: func() core.Style { return actionRow(1) }, Children: []core.Node{attach}},
			core.Show{When: expanded, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{GridRow: line(2), GridColumn: line(2), Direction: core.Row, AlignItems: core.AlignCenter, MinWidth: core.Pt(0)}, Children: []core.Node{s.composerSettingsRow(cx), spacer(), model}}
			}},
			core.View{Style: core.Style{Padding: core.Symmetric(4, 3)}, StyleFunc: func() core.Style { return actionRow(3) }, Children: []core.Node{action}},
		}}
}
