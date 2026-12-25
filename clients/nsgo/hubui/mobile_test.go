package hubui

import (
	"context"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type mobileDemo struct{ *demoAPI }

func (*mobileDemo) CanHost() bool { return false }
func (d *mobileDemo) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.presence" {
		return []Object{{"id": "third", "online": false, "checkedAt": time.Now().Unix()}}, nil
	}
	if method == "client.list" {
		return []Object{
			{"id": "demo-device", "name": "MacBook Pro", "connectionId": "123456", "path": "P2P · WebRTC", "connected": true},
			{"id": "second", "name": "开发工作站", "connectionId": "654321", "path": "Relay · WebSocket", "connected": true},
			{"id": "third", "name": "离线电脑", "connectionId": "111222", "connected": false},
		}, nil
	}
	return d.demoAPI.Call(ctx, method, p, target, r)
}
func TestMobileMultiDeviceNavigation(t *testing.T) {
	testMobileDeviceAndScanner(t, core.OS("android"), false)
}

func TestMobileRemoteAccessEmptyAndPaired(t *testing.T) {
	var s *State
	var scanner bool
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &mobileDemo{newDemoAPI()})
		scanner = isMobile(cx)
		s.setAppearance("dark")
		s.installWorkspaceNavigation()
		return s.workspaceView(cx)
	}, nsgotest.Size(320, 640), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.WaitFor("id:device-list-empty", time.Second)
	const header = "id:dialog-devices-close-header >> id:"
	add := globalBounds(app.Find(header + "connect-device"))
	login := globalBounds(app.Find(header + "devices-login"))
	if add.Size != login.Size || login.Size.Width < 44 || add.Origin.Y != login.Origin.Y || add.Origin.X+add.Size.Width > login.Origin.X {
		t.Fatal("pairing and sign-in must have aligned touch targets, with sign-in on the right", add, login)
	}
	if scanner {
		scan := globalBounds(app.Find(header + "scan-qr"))
		if scan.Size != add.Size || scan.Origin.Y != add.Origin.Y || scan.Origin.X < add.Origin.X+add.Size.Width || scan.Origin.X+scan.Size.Width > login.Origin.X {
			t.Fatal("the scanner must sit between pairing and sign-in", add, scan, login)
		}
	}
	if globalBounds(app.Find("id:device-control-list")).Size.Height < 95 {
		t.Fatal("empty list collapsed")
	}
	app.Screenshot("remote-access-empty-dark")
	app.Post(func() {
		s.cx.Post(func() {
			s.devices = []Object{{"id": "studio", "name": "Studio MacBook Pro", "platform": "macos", "connected": true}}
			s.setAppearance("light")
			s.changed()
		})
	})
	app.WaitFor("id:device-studio", time.Second)
	if app.Exists("id:device-list-empty") || !app.Exists("id:devices-login") {
		t.Fatal("paired device did not replace only the empty guidance")
	}
	app.Screenshot("remote-access-paired-light")
	app.Post(func() { s.cx.Post(func() { s.accountStatus = Object{"linked": true}; s.changed() }) })
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:devices-login") })
	app.Find("id:device-studio")
}

func TestMobileScannerEvents(t *testing.T) { testMobileDeviceAndScanner(t, core.OS("android"), true) }
func testMobileDeviceAndScanner(t *testing.T, os core.OS, scan bool) {
	api := &mobileDemo{newDemoAPI()}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, api, true) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomPhone, Locale: "zh-CN", ScanCode: true}))
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.WaitFor("id:device-second", time.Second)
	app.Find("id:device-control-list >> id:device-demo-device")
	if app.Exists("id:device-pairing-section") {
		t.Fatal("controller-only device displayed host pairing information")
	}
	if app.Exists("text:Relay · WebSocket") || app.Exists("text:P2P · WebRTC") {
		t.Fatal("device list exposed connection paths instead of presence")
	}
	app.WaitFor(`text:"离线"`, time.Second)
	if !scan {
		app.Screenshot("mobile-devices")
	}
	if app.Exists("id:dialog-devices-close") {
		t.Fatal("phone device sheet has a close button")
	}
	app.DragAt("id:dialog-devices", core.Point{X: 140, Y: 8}, core.Point{Y: 16}, core.Point{Y: 60}, core.Point{Y: 100})
	app.WaitFor(sessionSelector("second", "codex-app", "demo-chat"), time.Second)
	app.Press(sessionSelector("second", "codex-app", "demo-chat"))
	app.WaitFor("id:chat-input", time.Second)
	showSessionDirectory(t, app)
	pressWorkspaceBack(t, app)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	showSessionDirectory(t, app)
	app.WaitFor(sessionSelector("demo-device", "codex-app", "demo-chat"), time.Second)
	if !scan {
		return
	}
	app.ScanCode = func(opts nsgotest.CodeScan) (*core.ScannedCode, error) {
		if !opts.Wants(core.CodeQR) {
			t.Fatal("scanner did not request QR codes")
		}
		return &core.ScannedCode{Kind: core.CodeQR, Text: "invalid fixture"}, nil
	}
	app.Press("id:remote-devices")
	app.Press("id:scan-qr")
	app.Find("text:不是有效的 ReignHub 设备二维码，请扫描电脑上的设备二维码。")
	code := pairingCode(Object{"service": DefaultService, "connectionId": "654321", "public": "fixture-public"})
	app.ScanCode = func(nsgotest.CodeScan) (*core.ScannedCode, error) {
		return &core.ScannedCode{Kind: core.CodeQR, Text: code}, nil
	}
	app.Press("id:scan-camera")
	app.Find("id:dialog-connect")
	if app.Find(pairingInput).Text != "654321" {
		t.Fatal("scan did not prefill target ID")
	}
	if app.Exists("id:dialog-scan") {
		t.Fatal("camera must close after a valid scan")
	}
	app.Press("id:dialog-cancel")
	app.ScanCode = nil
	app.Press("id:scan-qr")
	pressWorkspaceBack(t, app)
	if app.Exists("id:dialog-scan") {
		t.Fatal("system back did not dismiss camera")
	}
	app.Find("id:session-sidebar")
}
func TestBrowserDeviceNames(t *testing.T) {
	for _, tc := range []struct{ ua, want string }{
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/142.0.0 Safari/537.36", "Chrome 142"},
		{"Mozilla/5.0 (Windows NT 10.0) Chrome/142 Safari/537.36 Edg/142", "Microsoft Edge 142"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS) Version/18.0 Mobile Safari/604.1", "Safari 18"},
		{"Mozilla/5.0 (Linux; Android 15) Chrome/142.0.0 Safari/537.36", "Chrome 142"},
		{"Mozilla/5.0 (iPhone) CriOS/142.0 Mobile Safari/604.1", "Chrome 142"},
		{"Mozilla/5.0 (Linux) Firefox/142.0", "Firefox 142"},
		{"Mozilla/5.0 Chrome/157 Safari/537.36 Edg/157.0.123", "Microsoft Edge 157"},
		{"Mozilla/5.0 Chrome/142 SamsungBrowser/29.0", "Samsung Internet 29"},
		{"Mozilla/5.0 Chrome/142 OPR/123.0", "Opera 123"},
		{"Mozilla/5.0 (iPhone) FxiOS/145.1 Mobile Safari/604.1", "Firefox 145"},
		{"Mozilla/5.0 Safari/604.1", "Safari"},
		{"unknown", locales.Current().BrowserClientName()},
	} {
		if got := browserDeviceName(tc.ua); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
	if got := deviceName(Object{"name": "RAS", "connectionId": "123456"}); got != locales.Current().DeviceWithCode("123456") {
		t.Fatal(got)
	}
}
