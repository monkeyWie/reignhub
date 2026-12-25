package hubui

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

var sheetBackdrop = core.Style{Background: core.RGB(0x111116).Faded(.28)}

func bottomSheetStyle(cx *core.Scope) core.Style {
	keyboard := cx.Env().KeyboardHeight()
	bottom := core.Points(8)
	if keyboard == 0 {
		bottom = max(bottom, core.Insets(cx).Bottom)
	}
	return core.Style{
		// NSGo lifts bottom sheets by the keyboard height.
		Width:      core.Pct(100),
		MaxHeight:  core.Pt(max(0, cx.Env().Window().Height-keyboard-max(16, cx.Env().SafeArea().Top))),
		Background: palette(cx).elevated, CornerRadii: core.Corners{TopLeft: 24, TopRight: 24},
		Padding:    core.Edges{Top: 8, Bottom: bottom, Left: 16, Right: 16},
		PaddingEnv: core.EnvEdges{Left: core.EnvSafeArea, Right: core.EnvSafeArea}, Gap: 8,
	}
}

func bottomSheet(cx *core.Scope, sheet base.Sheet) base.Sheet {
	sheet.CloseOnSwipe = !sheet.NoCloseOnBackdropPress
	sheet.BackdropStyle = sheetBackdrop
	sheet.PopupStyleFunc = func() core.Style { return bottomSheetStyle(cx) }
	handle := sheetHandle(cx)
	if sheet.CloseOnSwipe && cx.Env().OS() == core.OSAndroid && sheet.Open != nil && sheet.OnOpenChange != nil {
		// Android's sheet-wide pan intercepts vertical drags in child scroll views.
		sheet.CloseOnSwipe = false
		handle = sheetSwipeHandle(cx, sheet.TestID+"-handle", func() {
			if sheet.OnCancel != nil {
				sheet.OnCancel()
			}
			sheet.OnOpenChange(false, base.ReasonSwipe)
		})
	}
	sheet.Children = append([]core.Node{handle}, sheet.Children...)
	return sheet
}

func sheetSwipeHandle(cx *core.Scope, id string, close func()) core.View {
	return core.View{TestID: id, Style: core.Style{Height: core.Pt(20), FlexShrink: core.Shrink(0), JustifyContent: core.JustifyCenter},
		Children: []core.Node{sheetHandle(cx)}, PanActivation: core.PanActivation{ActiveOffsetY: 8, FailOffsetX: 12},
		OnPan: func(e core.PanEvent) {
			if e.Phase == core.GestureEnded && e.Translation.Y > 40 {
				close()
			}
		}}
}

func sheetHandle(cx *core.Scope) core.Node {
	return core.View{Style: core.Style{AlignSelf: core.AlignCenter, FlexShrink: core.Shrink(0), Width: core.Pt(32), Height: core.Pt(4), CornerRadius: 2}, StyleFunc: func() core.Style {
		return core.Style{Background: palette(cx).mutedText.Faded(.35)}
	}}
}
