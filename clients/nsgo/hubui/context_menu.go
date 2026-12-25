package hubui

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

type contextMenu struct {
	TestID   string
	Open     *core.Signal[bool]
	OnOpen   func()
	Trigger  core.Node
	Children []core.Node
}

func (m contextMenu) Render(cx *core.Scope) core.Node {
	return base.ContextMenu{TestID: m.TestID, Trigger: m.Trigger, Children: m.Children,
		Margin: 8, Offset: 2, PopupStyleFunc: func() core.Style { return contextMenuSurface(cx) },
		Open: m.Open.Get, OnOpenChange: func(open bool, _ base.Reason) {
			m.Open.Set(open)
			if open && m.OnOpen != nil {
				m.OnOpen()
			}
		}}
}

type contextMenuItem struct {
	TestID, Text string
	Icon         func() *core.SVG
	Disabled     func() bool
	OnSelect     func()
}

func contextMenuRowHeight(cx *core.Scope) core.Points {
	return choose(cx.Env().Desktop(), core.Points(32), 44)
}

func contextMenuRow(cx *core.Scope) core.Style {
	return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(contextMenuRowHeight(cx)),
		Gap: 8, Padding: core.Symmetric(4, 9), CornerRadius: 7, Disabled: ui.Dimmed()}
}

func contextMenuHighlight(cx *core.Scope) core.Style {
	fill := core.Style{Background: palette(cx).readingText.Faded(.10)}
	return core.Style{Hover: &fill, FocusVisible: &fill, Active: &fill}
}

func (item contextMenuItem) face(cx *core.Scope) core.Group {
	ink := func() core.Color { return palette(cx).readingText }
	return core.Group{
		core.Icon{SVG: item.Icon(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0)}, StyleFunc: ui.Colored(ink)},
		core.Text{Content: item.Text, MaxLines: 1, Style: core.Style{FontSize: 13.5, LineHeight: 19, FontWeight: ui.Medium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: ui.Colored(ink)},
	}
}

func (item contextMenuItem) Render(cx *core.Scope) core.Node {
	return base.MenuItem{TestID: item.TestID, Label: item.Text, Disabled: item.Disabled, OnSelect: item.OnSelect,
		Style: contextMenuRow(cx), StyleFunc: func() core.Style { return contextMenuHighlight(cx) }, Children: item.face(cx)}
}

func contextMenuSurface(cx *core.Scope) core.Style {
	c := palette(cx)
	// Inline menus inherit the message's text styles. A selectable label
	// captures the press before it reaches the menu item on macOS.
	st := core.Style{UserSelect: core.UserSelectNone, Cursor: core.CursorDefault,
		MinWidth: core.Pt(min(206, cx.Env().Window().Width-16)), MaxWidth: core.Pt(cx.Env().Window().Width - 16), Padding: core.All(5), CornerRadius: 12,
		TextDecoration: core.TextDecorationNone, FontStyle: core.FontStyleNormal, FontWeight: core.FontWeightNormal,
		BorderWidth: 1, BorderColor: c.readingText.Faded(.17), Shadows: []core.BoxShadow{ui.Shadow(0, 5, 18, 0, ui.Black(.18))}}
	if cx.Env().IncreaseContrast() {
		st.Background, st.BorderColor = c.elevated, c.mutedText
		return st
	}
	if conversationGlass(cx) {
		st.GlassEffect = core.GlassRegular
		return st
	}
	st.Background = c.elevated.Faded(.80)
	st.BackdropFilters = []core.Filter{core.Blur(18)}
	return st
}
