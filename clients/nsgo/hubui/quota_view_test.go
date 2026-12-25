package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
)

func TestQuotaToggleKeepsStopAndClosesDeliveryMenu(t *testing.T) {
	active := Object{"turns": []Object{{"id": "current", "status": "inProgress"}}}
	app, s := conversationFixture(t, newDemoAPI(), 390, active, true)
	app.Post(func() {
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{
			"send": true, "usage": true, "queueInput": true, "steer": true, "interrupt": true,
		}}}
		s.changed()
	})
	button := app.Find("id:send-message").ID
	app.Type("id:chat-input", "继续检查")
	app.LongPress("id:send-message")
	app.WaitFor("id:send-delivery-queue", time.Second)
	update := func(percent float64) {
		app.Post(func() {
			s.observeUsage(usageRoute{s.target, "codex-app"}, provider.Usage{
				ObservedAt: time.Now().UnixMilli(),
				Windows:    []provider.UsageWindow{{Shared: true, UsedPercent: percent, ResetsAt: time.Now().Add(time.Hour).Unix()}},
			})
		})
	}
	update(100)
	app.WaitFor("id:quota-send-icon", time.Second)
	app.WaitForGone("id:send-delivery-queue", time.Second)
	app.Clear("id:chat-input")
	app.WaitForGone("id:quota-send-icon", time.Second)
	if stop := app.Find("id:send-message"); stop.ID != button || stop.Props.Label != "停止生成" || stop.Props.Disabled {
		t.Fatal("quota prevented stopping a running turn")
	}
	app.Type("id:chat-input", "继续检查")
	app.WaitFor("id:quota-send-icon", time.Second)
	update(5)
	app.WaitForGone("id:quota-send-icon", time.Second)
	if send := app.Find("id:send-message"); send.ID != button || send.Props.Disabled {
		t.Fatal("send button changed after quota recovered")
	}
}

func TestQuotaRowStatusAndLayout(t *testing.T)      { checkQuotaRow(t, false) }
func TestQuotaRowStatusAndLayoutPhone(t *testing.T) { checkQuotaRow(t, true) }

func checkQuotaRow(t *testing.T, phone bool) {
	t.Helper()
	var touch bool
	var status *core.Signal[string]
	width := choose(phone, core.Points(320), 760)
	env := core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Dark: phone, Locale: choose(phone, "zh-CN", "en-US")}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		touch = ui.Touch(cx)
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.timezone = time.FixedZone("UTC+8", 8*3600)
		s.setAppearance(choose(phone, "dark", "light"))
		status = core.NewSignal(cx, "waiting")
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(10)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			s.quotaSendRow(cx, func() Object {
				return Object{"id": "one", "status": status.Get(), "resetsAt": time.Date(2077, 3, 24, 16, 5, 0, 0, time.UTC).Unix(), "text": strings.Repeat("检查 build.go 的修改是否已通过验证。\n", 24)}
			}),
		}}
	}, nsgotest.Size(width, 640), nsgotest.Environment(env), nsgotest.Measure())
	app.WaitFor("text:03/25 00:05", time.Second)
	check := func() {
		t.Helper()
		cancel := globalBounds(app.Find("id:quota-cancel-one"))
		row := globalBounds(app.Find("id:quota-send-one"))
		if cancel.Size.Width <= 0 || cancel.Origin.X+cancel.Size.Width > width || row.Size.Height > 44 || touch && cancel.Size.Height < 44 {
			t.Fatalf("scheduled row or cancel action overflowed: %+v %+v", row, cancel)
		}
	}
	check()
	app.Screenshot("quota-row-" + choose(phone, "phone-dark", "desktop-light"))
	app.Post(func() { status.Set("sending") })
	app.WaitFor("id:quota-loading-one", time.Second)
	if app.Exists("id:quota-cancel-one") {
		t.Fatal("offered to cancel a send in progress")
	}
	for _, state := range []string{"failed", "uncertain"} {
		app.Post(func() { status.Set(state) })
		app.WaitFor("id:quota-cancel-one", time.Second)
		check()
		if label := app.Find("id:quota-cancel-one").Props.Label; label != choose(phone, "移除记录", "Dismiss") {
			t.Fatal("failed send still offers cancellation", label)
		}
	}
}
