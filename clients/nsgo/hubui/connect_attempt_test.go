package hubui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const pairingInput = "id:connection-code >> label:/.+/"

type pairingFixture struct {
	*demoAPI
	steps           chan qroute.Progress
	finish          chan error
	calls, canceled atomic.Int32
}

func (*pairingFixture) CanHost() bool { return false }
func (f *pairingFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.connect" {
		return f.demoAPI.Call(ctx, method, p, target, r)
	}
	f.calls.Add(1)
	qroute.Report(ctx, "approval", "请在被控电脑的 ReignHub 中允许此次连接", 125*time.Second)
	for {
		select {
		case <-ctx.Done():
			f.canceled.Add(1)
			return nil, ctx.Err()
		case step := <-f.steps:
			qroute.Observer(ctx)(step)
		case err := <-f.finish:
			if err != nil {
				return nil, err
			}
			return []Object{{"id": "demo-device", "service": str(p, "service"), "connectionId": str(p, "code"), "name": "MacBook Pro", "connected": true, "path": "P2P · WebRTC"}}, nil
		}
	}
}
func startPairing(t *testing.T) (*nsgotest.App, *pairingFixture) {
	t.Helper()
	f := &pairingFixture{demoAPI: newDemoAPI(), steps: make(chan qroute.Progress, 2), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.PendingAlerts(), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.WaitFor("id:connect-device", time.Second)
	app.Press("id:connect-device")
	app.Type(pairingInput, "123456")
	app.Press("id:connect-submit")
	app.WaitFor("id:connection-loading", time.Second)
	app.WaitFor("text:请在被控电脑的 ReignHub 中允许此次连接", time.Second)
	return app, f
}
func TestPairingProgressStaysVisibleAndCanBeCanceled(t *testing.T) {
	app, f := startPairing(t)
	spinner := app.Find("id:connection-loading").ID
	f.steps <- qroute.Progress{ID: "tcp1", Stage: "candidate", Path: "P2P · TCP", State: "running"}
	app.WaitFor("id:network-state-P2P-TCP", time.Second)
	if app.Find("id:connection-loading").ID != spinner {
		t.Fatal("progress remounted the dialog")
	}
	app.Screenshot("phone-pairing-progress")
	app.Press("id:connect-cancel")
	app.WaitUntil(time.Second, func() bool { return f.canceled.Load() == 1 })
	if app.Exists("id:dialog-connecting") || app.Exists("id:error-banner") || f.calls.Load() != 1 {
		t.Fatal("cancel retained progress, showed an error, or duplicated the request")
	}
}
func TestPairingFailureSupportsRetryWithoutLosingDevice(t *testing.T) {
	app, f := startPairing(t)
	f.finish <- errors.New("等待主机授权超时")
	app.WaitFor("text:等待授权未完成", time.Second)
	if app.Exists("id:connection-loading") || app.Exists("id:error-banner") {
		t.Fatal("failure is still loading or duplicated as a toast")
	}
	app.Screenshot("phone-pairing-failed")
	app.Press("id:connect-retry")
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 2 })
	f.finish <- nil
	app.WaitFor("id:session-sidebar", 3*time.Second)
	if app.Exists("id:dialog-connecting") {
		t.Fatal("success did not dismiss progress")
	}
}
func TestPairingFailureEditKeepsServiceAndDeviceID(t *testing.T) {
	app, f := startPairing(t)
	f.finish <- errors.New("被控设备离线")
	app.WaitFor("text:被控电脑不在线", time.Second)
	app.Press("id:connect-edit")
	app.WaitFor(pairingInput, time.Second)
	if app.Find(pairingInput).Text != "123456" || app.Find("id:connection-service").Text != DefaultService {
		t.Fatal("editing discarded the target")
	}
}

type retryProgressFixture struct {
	*demoAPI
	steps  chan qroute.Progress
	finish chan error
	calls  atomic.Int32
}

func (*retryProgressFixture) CanHost() bool { return false }
func (f *retryProgressFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.reconnect" {
		return f.demoAPI.Call(ctx, method, p, target, r)
	}
	f.calls.Add(1)
	qroute.Report(ctx, "signal", "正在建立信令连接", 12*time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case step := <-f.steps:
			if observe := qroute.Observer(ctx); observe != nil {
				observe(step)
			}
		case err := <-f.finish:
			if err != nil {
				return nil, err
			}
			return f.demoAPI.Call(ctx, method, p, target, r)
		}
	}
}
func TestRetryKeepsStatusPanelAndShowsActualTransportSteps(t *testing.T) {
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan qroute.Progress, 8), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	openDemoChat(t, app)
	app.Type("id:chat-input", "重试时保留草稿")
	app.Press("id:connection-status-demo-device")
	app.Press("id:connection-retry")
	app.WaitFor("id:connection-loading", time.Second)
	if app.Exists("id:dialog-connecting") || !app.Exists("id:dialog-connection-status") {
		t.Fatal("retry opened a separate progress panel")
	}
	spinner := app.Find("id:connection-loading").ID
	f.steps <- qroute.Progress{ID: "stun:cf", Stage: "udp", Message: "公共 STUN 节点", Detail: "stun:stun.cloudflare.com:3478 · 并行探测", State: "info"}
	f.steps <- qroute.Progress{ID: "stun:self", Stage: "udp", Message: "自建 STUN 节点", Detail: "stun:probe.example.com:26331 · 并行探测", State: "info"}
	f.steps <- qroute.Progress{ID: "tcp", Stage: "tcp", Message: "探测 TCP 公网映射", Detail: "probe.example.com:26331", State: "running"}
	f.steps <- qroute.Progress{ID: "path", Stage: "relay", Message: "正在使用加密中继", Detail: "wss://reignhub.app/p2p/v1/relay", State: "success"}
	f.steps <- qroute.Progress{ID: "relay1", Stage: "candidate", Path: "Relay · WebSocket", State: "running"}
	app.WaitFor("id:network-state-Relay-WebSocket", time.Second)
	if app.Exists("text:stun:stun.cloudflare.com:3478 · 并行探测") || app.Exists("text:wss://reignhub.app/p2p/v1/relay") {
		t.Fatal("raw endpoints visible")
	}
	app.Press("id:copy-connection-log")
	app.WaitFor("role:button 日志已复制", time.Second)
	if !strings.Contains(app.Clipboard, "stun:probe.example.com:26331") || !strings.Contains(app.Clipboard, "ReignHub connection diagnostics") {
		t.Fatalf("incomplete connection report: %s", app.Clipboard)
	}
	if app.Find("id:connection-loading").ID != spinner {
		t.Fatal("progress remounted the status panel")
	}
	app.Screenshot("phone-retry-connection-details")
	f.finish <- errors.New("网络验证失败")
	app.WaitFor("id:connection-retry", time.Second)
	app.Press("id:connection-retry")
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 2 })
	app.WaitFor("id:connection-loading", time.Second)
	if app.Exists("id:network-state-Relay-WebSocket") {
		t.Fatal("stale candidate survived retry")
	}
	app.Press("id:copy-connection-log")
	if !strings.Contains(app.Clipboard, "网络验证失败") {
		t.Fatal("prior failure missing from the exported log")
	}
	f.finish <- nil
	app.WaitFor("id:connection-retry", time.Second)
	if app.Exists("id:connection-error-raw") || app.Exists("id:error-banner") {
		t.Fatal("successful retry retained stale failure")
	}
	app.Back()
	if app.Find("id:chat-input").Text != "重试时保留草稿" {
		t.Fatal("retry discarded draft")
	}
}
func TestCanceledRetryStopsTimerAndAllowsAnotherRetry(t *testing.T) {
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan qroute.Progress, 8), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	openDemoChat(t, app)
	app.Press("id:connection-status-demo-device")
	app.Press("id:connection-retry")
	app.WaitFor("id:connection-loading", time.Second)
	app.Press("id:connect-cancel")
	waitCompactConnection(app, "未连接")
	app.Press("id:connection-status-demo-device")

	app.WaitUntil(2*time.Second, func() bool { return f.calls.Load() == 1 })
	if app.Exists("id:connection-loading") || app.Exists("id:connection-retrying") {
		t.Fatal("canceled task still claims to be connecting")
	}
	app.Press("id:copy-connection-log")
	if !strings.Contains(app.Clipboard, "用户取消连接") || !strings.Contains(app.Clipboard, "active=false complete=false") {
		t.Fatal("cancel was not recorded as a terminal attempt")
	}

	app.Press("id:connection-retry")
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 2 })
	app.WaitFor("id:connection-loading", time.Second)
	f.finish <- nil
	app.WaitFor("id:connection-retry", time.Second)
}

func TestManualRetryReplacesStuckAttemptAndIgnoresOldCompletion(t *testing.T) {
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan qroute.Progress, 8), finish: make(chan error, 1)}
	app, s := conversationFixture(t, f, 390, Object{}, false)
	old := make(chan *connectAttempt, 1)
	app.Post(func() {
		s.cx.Post(func() {
			s.reconnectDevice("demo-device")
			old <- s.connection("demo-device").attempt
		})
	})
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 1 })
	previous := <-old
	app.Post(func() { s.cx.Post(func() { s.reconnectDevice("demo-device") }) })
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 2 })
	check := make(chan bool, 1)
	app.Post(func() {
		s.cx.Post(func() {
			h := s.connection("demo-device")
			check <- !previous.active && !previous.finished.IsZero() && h.attempt != previous && h.attempt.active && h.reconnecting
		})
	})
	app.WaitUntil(time.Second, func() bool {
		select {
		case ok := <-check:
			if !ok {
				t.Fatal("replacement corrupted by canceled attempt")
			}
			return true
		default:
			return false
		}
	})
	f.finish <- nil
	waitCompactConnection(app, "连接正常")
	// Reproduce the exact stale flags from the diagnostic report. Retry must
	// start a fresh task rather than silently returning on reconnecting=true.
	app.Post(func() {
		s.cx.Post(func() {
			s.connection("demo-device").reconnecting = true
			s.connection("demo-device").attempt = &connectAttempt{started: time.Now().Add(-time.Hour)}
			s.reconnectDevice("demo-device")
		})
	})
	app.WaitUntil(time.Second, func() bool { return f.calls.Load() == 3 })
	f.finish <- nil
	waitCompactConnection(app, "连接正常")
}

func answerRelayChange(t *testing.T, app *nsgotest.App, selector string, confirm bool) {
	t.Helper()
	before := app.Find(selector).Props.Checked
	app.Press(selector)
	app.WaitUntil(time.Second, func() bool { return len(app.Alerts()) == 1 })
	alert := app.Alerts()[0]
	if app.Find(selector).Props.Checked != before || len(alert.Actions) != 2 || alert.Actions[0].Role != core.AlertCancel {
		t.Fatal("relay mode changed before confirmation or cancel was unavailable")
	}
	app.Answer(choose(confirm, 1, 0))
	app.WaitUntil(time.Second, func() bool { return app.Find(selector).Props.Checked == (before != confirm) })
}

func TestSwitchRelayWhileAwaitingPairingApproval(t *testing.T) {
	app, f := startPairing(t)
	answerRelayChange(t, app, "id:connection-relay-only", false)
	answerRelayChange(t, app, "id:connection-relay-only", true)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:connection-relay-only").Props.Checked })
	app.Find("text:请在被控电脑的 ReignHub 中允许此次连接")
	if f.calls.Load() != 1 || f.canceled.Load() != 0 {
		t.Fatal("route change repeated approval")
	}
	f.finish <- errors.New("等待主机授权超时")
	app.WaitFor("id:connect-edit", time.Second)
	app.Press("id:connect-edit")
	if !app.Find("id:relay-only").Props.Checked {
		t.Fatal("editing reset forced relay")
	}
	answerRelayChange(t, app, "id:relay-only", false)
	answerRelayChange(t, app, "id:relay-only", true)
}
func TestDeviceCanChangeRelayDuringReconnect(t *testing.T) {
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan qroute.Progress, 4), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.PendingAlerts())
	openDemoChat(t, app)
	app.Press("id:connection-status-demo-device")
	answerRelayChange(t, app, "id:connection-relay-only", false)
	if f.calls.Load() != 0 {
		t.Fatal("cancelling restarted the connection")
	}
	answerRelayChange(t, app, "id:connection-relay-only", true)
	app.WaitFor("id:connection-loading", time.Second)
	if !app.Find("id:connection-relay-only").Props.Checked {
		t.Fatal("new mode was not applied")
	}
	answerRelayChange(t, app, "id:connection-relay-only", false)
	answerRelayChange(t, app, "id:connection-relay-only", true)
	f.finish <- nil
	app.WaitFor("id:connection-retry", time.Second)
	if f.calls.Load() != 1 {
		t.Fatal("restart duplicated the setup request")
	}
}
