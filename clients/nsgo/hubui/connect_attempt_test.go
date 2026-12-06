package hubui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const pairingInput = "id:connection-code >> label:/.+/"

type pairingFixture struct {
	*demoAPI
	steps           chan connectivity.Progress
	finish          chan error
	calls, canceled atomic.Int32
}

func (*pairingFixture) CanHost() bool { return false }
func (f *pairingFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.connect" {
		return f.demoAPI.Call(ctx, method, p, target, r)
	}
	f.calls.Add(1)
	connectivity.Report(ctx, "approval", "请在被控电脑的 ReignHub 中允许此次连接", 125*time.Second)
	for {
		select {
		case <-ctx.Done():
			f.canceled.Add(1)
			return nil, ctx.Err()
		case step := <-f.steps:
			connectivity.Observer(ctx)(step)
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
	f := &pairingFixture{demoAPI: newDemoAPI(), steps: make(chan connectivity.Progress, 2), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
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
	f.steps <- connectivity.Progress{ID: "tcp1", Stage: "candidate", Path: "P2P · TCP", State: "running"}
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
	steps  chan connectivity.Progress
	finish chan error
	calls  atomic.Int32
}

func (*retryProgressFixture) CanHost() bool { return false }
func (f *retryProgressFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.reconnect" {
		return f.demoAPI.Call(ctx, method, p, target, r)
	}
	f.calls.Add(1)
	connectivity.Report(ctx, "signal", "正在建立信令连接", 12*time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case step := <-f.steps:
			if observe := connectivity.Observer(ctx); observe != nil {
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
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan connectivity.Progress, 8), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	openDemoChat(t, app)
	app.Type("id:chat-input", "重试时保留草稿")
	app.Press("id:connection-status-demo-device")
	app.Press("id:connection-retry")
	app.WaitFor("id:connection-loading", time.Second)
	if app.Exists("id:dialog-connecting") || !app.Exists("id:dialog-connection-status") {
		t.Fatal("retry opened a separate progress panel")
	}
	spinner := app.Find("id:connection-loading").ID
	f.steps <- connectivity.Progress{ID: "stun:cf", Stage: "udp", Message: "公共 STUN 节点", Detail: "stun:stun.cloudflare.com:3478 · 并行探测", State: "info"}
	f.steps <- connectivity.Progress{ID: "stun:self", Stage: "udp", Message: "自建 STUN 节点", Detail: "stun:probe.example.com:26331 · 并行探测", State: "info"}
	f.steps <- connectivity.Progress{ID: "tcp", Stage: "tcp", Message: "探测 TCP 公网映射", Detail: "probe.example.com:26331", State: "running"}
	f.steps <- connectivity.Progress{ID: "path", Stage: "relay", Message: "正在使用加密中继", Detail: "wss://reignhub.app/p2p/v2/relay", State: "success"}
	f.steps <- connectivity.Progress{ID: "relay1", Stage: "candidate", Path: "Relay · WebSocket", State: "running"}
	app.WaitFor("id:network-state-Relay-WebSocket", time.Second)
	if app.Exists("text:stun:stun.cloudflare.com:3478 · 并行探测") || app.Exists("text:wss://reignhub.app/p2p/v2/relay") {
		t.Fatal("raw endpoints visible")
	}
	app.Press("id:copy-connection-log")
	app.WaitFor("role:button 已复制", time.Second)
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
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan connectivity.Progress, 8), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844))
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
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan connectivity.Progress, 8), finish: make(chan error, 1)}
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

func TestSwitchRelayWhileAwaitingPairingApproval(t *testing.T) {
	app, f := startPairing(t)
	app.Press("id:connection-relay-only")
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
}
func TestDeviceCanChangeRelayDuringReconnect(t *testing.T) {
	f := &retryProgressFixture{demoAPI: newDemoAPI(), steps: make(chan connectivity.Progress, 4), finish: make(chan error, 1)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(390, 844))
	openDemoChat(t, app)
	app.Press("id:connection-status-demo-device")
	app.Press("id:connection-relay-only")
	app.WaitFor("id:connection-loading", time.Second)
	if !app.Find("id:connection-relay-only").Props.Checked {
		t.Fatal("new mode was not applied")
	}
	app.Press("id:connection-relay-only")
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:connection-relay-only").Props.Checked })
	f.finish <- nil
	app.WaitFor("id:connection-retry", time.Second)
	if f.calls.Load() != 1 {
		t.Fatal("restart duplicated the setup request")
	}
}
