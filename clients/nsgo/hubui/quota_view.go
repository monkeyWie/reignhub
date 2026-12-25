package hubui

import (
	"reflect"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) quotaTimeText(unixSeconds int64) string {
	reset := s.localTime(time.Unix(unixSeconds, 0))
	if reset.Format(time.DateOnly) == s.localTime(time.Now()).Format(time.DateOnly) {
		return reset.Format("15:04")
	}
	return reset.Format("01/02 15:04")
}

func (s *State) quotaSendDialog(cx *core.Scope) core.Node {
	l := locales.For(cx)
	close := func() {
		if !cx.Disposed() && s.dialog.GetUntracked() == "quota-send" {
			s.dismissQuotaSend()
		}
	}
	body := dynamicText(cx, func() string {
		if at := s.quotaResetAt(); at > 0 {
			return l.QuotaSendTime(s.quotaTimeText(at))
		}
		return l.QuotaResetUnknown()
	}, 14, false)
	body.TestID = "quota-send-time"
	confirm := busyButton(cx, "quota-send-confirm", l.QuotaConfirm(), nil, "primary", s.quotaBusy, s.confirmQuotaSend).(core.View)
	confirm.Disabled = func() bool { return s.quotaBusy() || s.quotaResetAt() <= 0 }
	return modalDialog(cx, ui.Dialog{
		TestID: "quota-send-dialog", Title: l.QuotaSendTitle(), Open: func() bool { return true },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		},
		Style:    core.Style{Width: core.Pt(min(380, cx.Env().Window().Width-32)), Gap: 12},
		Children: []core.Node{body},
		Footer:   []core.Node{button(cx, "quota-send-dismiss", l.QuotaDismiss(), nil, "ghost", close), confirm},
	}, close)
}

func (s *State) quotaSendRows(cx *core.Scope) core.Node {
	rows := core.NewMemoFunc(cx, s.quotaRows, func(a, b []Object) bool { return reflect.DeepEqual(a, b) })
	return core.Show{When: func() bool { return len(rows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{TestID: "quota-sends", Label: locales.For(cx).QuotaPending(),
			Behavior: core.ScrollBehavior{KeyboardShouldPersistTaps: core.KeyboardTapsHandled},
			Style:    core.Style{Width: core.Pct(100), MaxWidth: core.Pt(composerMaxWidth), MinHeight: core.Pt(0), MaxHeight: core.Pt(88), FlexShrink: core.Shrink(1), Padding: core.Edges{Left: 8, Right: 2}},
			Children: []core.Node{core.Each(rows.Get, func(row Object) string { return str(row, "id") }, func(cx *core.Scope, row func() Object, _ func() int) core.Node {
				return s.quotaSendRow(cx, row)
			})},
		}
	}}
}

func (s *State) quotaSendRow(cx *core.Scope, row func() Object) core.Node {
	l := locales.For(cx)
	id := str(core.Untracked(cx, row), "id")
	status := func() string { return str(row(), "status") }
	statusText := func() string {
		switch status() {
		case "waiting":
			if at := number(row(), "resetsAt"); at > 0 {
				return l.QuotaWaiting(s.quotaTimeText(at))
			}
			return l.QuotaPending()
		case "sending":
			return l.QuotaSending()
		case "failed":
			return l.QuotaFailed()
		default:
			return l.QuotaUncertain()
		}
	}
	preview := singleLine(cx, func() string {
		return strings.Join(strings.Fields(persistence.Snippet(str(row(), "text"))), " ")
	}, 13, false)
	preview.Style.FlexGrow = 1
	when := ui.Tabular(singleLine(cx, statusText, 12, true))
	when.Style.FlexShrink = core.NoShrink
	when.StyleFunc = func() core.Style {
		if status() == "failed" || status() == "uncertain" {
			return core.Style{Color: cx.Palette().Warning}
		}
		return core.Style{Color: palette(cx).mutedText}
	}
	icon := core.Icon{SVGFunc: func() *core.SVG {
		if status() == "failed" || status() == "uncertain" {
			return lucide.CircleAlert()
		}
		return lucide.Clock()
	}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}, StyleFunc: when.StyleFunc}
	size := choose(ui.Touch(cx), core.Points(44), 32)
	cancelling := core.NewMemo(cx, func() bool { return s.quotaCancelling(id) })
	action := core.Dynamic(func(cx *core.Scope) core.Node {
		if status() == "sending" {
			return s.loadingRing("quota-loading-"+id, l.QuotaSending(), 14)
		}
		title := choose(status() == "waiting", l.QuotaCancel(), l.QuotaRemove())
		if cancelling.Get() {
			return s.loadingRing("quota-loading-"+id, title, 14)
		}
		b := labelledIconButton(cx, "quota-cancel-"+id, title, lucide.X, func() {
			if status() != "sending" && !s.quotaCancelling(id) {
				s.cancelQuotaSend(id)
			}
		}).(core.View)
		b.Style.Width, b.Style.Height, b.Style.MinHeight = core.Pt(size), core.Pt(size), core.Pt(size)
		b.Style.Padding = core.All(6)
		b.StyleFunc = func() core.Style { return contextualIconStyle(cx) }
		return b
	})
	return core.View{TestID: "quota-send-" + id,
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinWidth: core.Pt(0), Gap: 7, FlexShrink: core.NoShrink},
		Children: []core.Node{icon, when, preview, core.View{Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{action}}},
	}
}
