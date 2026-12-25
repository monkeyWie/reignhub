package hubui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestConnectionPanelLight(t *testing.T) { testConnectionPanel(t, false) }
func TestConnectionPanelDark(t *testing.T)  { testConnectionPanel(t, true) }
func testConnectionPanel(t *testing.T, dark bool) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.devices = []Object{{"id": "fixture", "name": "MacBook Pro", "connected": true, "path": "P2P · QUIC", "relayNodes": []Object{{"state": "assigned", "tcp": "203.0.113.8:26332", "wss": "relay.example.test:443"}}, "network": Object{
			"signal": "disconnected", "paths": Object{"P2P · QUIC": "active", "P2P · TCP": "unavailable", "P2P · WebRTC": "connecting", "Relay · WebSocket": "standby"}, "responseMs": 51, "connectedMs": 32000, "uploadBps": 4500, "downloadBps": 25100, "lastProgressMs": 1340, "pendingRequests": 1,
			"routes": []Object{
				{"path": "P2P · QUIC", "state": "active", "latencyMs": 19, "localAddress": "198.51.100.4:52138", "peerAddress": "203.0.113.27:45216", "localSTUN": "203.0.113.8:26331", "peerSTUN": "203.0.113.8:26331"},
				{"path": "P2P · TCP", "state": "unavailable", "via": "direct", "endpoint": "192.0.2.5:4242"},
				{"path": "P2P · WebRTC", "state": "connecting", "via": "service", "endpoint": "control.test", "candidateAddresses": []Object{
					{"side": "local", "address": "192.168.1.4:51001", "protocol": "UDP", "kind": "host"}}},
				{"path": "Relay · WebSocket", "via": "service", "endpoint": "hub.example.test:443", "state": "standby", "latencyMs": 48},
				{"path": "Relay · WSS", "state": "standby", "via": "node", "endpoint": "relay.example.test:443", "latencyMs": 34},
				{"path": "P2P · QUIC", "state": "standby", "latencyMs": 2, "via": "node", "endpoint": "signal.test:443"},
				{"path": "P2P · WebRTC", "state": "unavailable", "via": "node", "endpoint": "signal.test:443"}},
			"candidateAddresses": []Object{
				{"side": "local", "address": "198.51.100.4:52138", "protocol": "UDP", "kind": "srflx", "server": "203.0.113.8:26331"},
				{"side": "peer", "address": "203.0.113.27:45216", "protocol": "UDP", "kind": "srflx", "server": "203.0.113.8:26331"},
				{"side": "local", "address": "192.168.1.4:51000", "protocol": "UDP", "kind": "host"},
				{"side": "peer", "address": "[2001:db8::20]:51023", "protocol": "UDP", "kind": "host"}},
			"probeNodes": Object{"UDP · stun.example.test:3478": "success", "TCP4 · 203.0.113.8:26331": "warning", "TCP6 · 203.0.113.8:26331": "success", "UDP · 203.0.113.8:26331": "info"}}}}
		s.devicePresence = map[string]Object{"fixture": {"serviceState": "unreachable", "serviceCheckedAt": time.Now().UnixMilli()}}
		return s.connectionPanel(cx, "fixture", nil, false)
	}, nsgotest.Size(320, 640), nsgotest.Environment(core.Environment{Locale: "zh-CN", Dark: dark, OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.WaitFor("id:network-state-P2P-UDP", time.Second)
	if app.Exists("id:network-state-P2P-TCP") {
		t.Fatal("failed path was initially expanded")
	}
	for key, want := range map[string]string{"device": "在线", "P2P-UDP": "使用中", "Relay-WebSocket|service|hub.example.test:443": "备用", "P2P-WebRTC": "连接中"} {
		if got := app.Find("id:network-state-" + key).Text; got != want {
			t.Fatalf("%s: %q, want %q", key, got, want)
		}
	}
	name := globalBounds(app.Find("id:connection-device-name"))
	metrics := globalBounds(app.Find("id:active-channel-metrics"))
	server := globalBounds(app.Find("text:中控服务器"))
	paths := globalBounds(app.Find("text:传输路径"))
	stun := globalBounds(app.Find("id:candidate-addresses"))
	if app.Exists("text:Go 中继节点") {
		t.Fatal("relay was listed outside transport paths")
	}
	app.Find("text:203.0.113.8:26332")
	app.Find("text:已分配")
	relay := globalBounds(app.Find("id:connection-relay-only"))
	retry := globalBounds(app.Find("id:connection-retry"))
	if name.Origin.Y+name.Size.Height > metrics.Origin.Y || metrics.Origin.Y+metrics.Size.Height > server.Origin.Y || server.Origin.Y >= paths.Origin.Y || paths.Origin.Y >= stun.Origin.Y {
		t.Fatalf("connection panel order: device=%v metrics=%v service=%v paths=%v", name, metrics, server, paths)
	}
	if relay.Origin.X+relay.Size.Width > retry.Origin.X+1 || relay.Origin.Y >= retry.Origin.Y+retry.Size.Height || retry.Origin.Y >= relay.Origin.Y+relay.Size.Height {
		t.Fatalf("relay and retry should sit side by side: %v %v", relay, retry)
	}
	app.Find("text:设备查询 · 未连通     信令通道 · 未连接")
	if len(app.Query("text:P2P 直连 · UDP")) != 1 || len(app.Query("text:P2P 直连 · WebRTC")) != 1 {
		t.Fatal("duplicate P2P protocol summaries")
	}
	app.Find("text:延迟")
	if app.Find("id:network-latencyMs").Text != "19 ms" {
		t.Fatal("active channel latency")
	}
	if app.Exists("id:candidate-column-local") || app.Exists("text:STUN 服务") {
		t.Fatal("disclosure must start collapsed")
	}
	for _, address := range []string{"198.51.100.4:52138", "203.0.113.27:45216", "192.0.2.5:4242", "192.168.1.4:51001"} {
		if app.Exists("text:" + address) {
			t.Fatalf("collapsed route list exposed candidate %s", address)
		}
	}
	app.Screenshot(fmt.Sprintf("network-current-%t", dark))
	if len(app.Query("text:19 ms")) != 2 {
		t.Fatal("expected identical path and card latency")
	}
	app.Find("text:34 ms")
	app.Find("text:relay.example.test:443")
	app.Find("text:hub.example.test:443")
	app.Find("text:中继 · WSS")
	app.Find("text:中继 · WebSocket")
	app.ScrollIntoView("id:failed-routes")
	app.Press("id:failed-routes")
	if app.Find("id:network-state-P2P-TCP").Text != "未连通" {
		t.Fatal("failed path missing")
	}
	app.Press("id:failed-routes")
	app.ScrollIntoView("id:candidate-addresses")
	app.Press("id:candidate-addresses")
	app.Find("id:candidate-column-local")
	if app.Exists("id:candidate-column-peer") {
		t.Fatal("narrow window should show one address group")
	}
	app.Find("text:198.51.100.4:52138")
	app.Find("text:192.168.1.4:51001")
	app.ScrollIntoView("id:address-tab-peer")
	app.Press("id:address-tab-peer")
	app.Find("id:candidate-column-peer")
	app.Find("text:203.0.113.27:45216")
	app.Find("text:192.0.2.5:4242")
	if app.Exists("id:candidate-column-local") {
		t.Fatal("local addresses still mounted")
	}
	if app.Exists("text:control.test") {
		t.Fatal("signaling endpoint shown as a device address")
	}
	app.Find("text:UDP · 当前直连采用\nTCP · 已返回映射")
	app.Find("text:UDP · 已返回映射")
	app.Find("text:[2001:db8::20]:51023")
	app.ScrollIntoView("text:STUN 服务")
	app.Settle()
	app.Screenshot(fmt.Sprintf("network-candidates-%t", dark))
	const copyLog = "id:copy-connection-log"
	copyAction := app.Find(copyLog)
	if copyAction.Props.Label != "复制日志" || app.Exists(copyLog+" >> text:复制日志") || copyAction.Bounds().Size.Width != 44 {
		t.Fatal("expected an accessible icon-only copy button")
	}
	app.Press(copyLog)
	if !strings.Contains(app.Clipboard, "responseMs=51") || !strings.Contains(app.Clipboard, "Route: P2P · QUIC = active") {
		t.Fatal("missing diagnostic detail")
	}
	app.Post(func() {
		m := object(s.devices[0]["network"])
		m["responseMs"] = 1529
		objects(m["routes"])[0]["latencyMs"] = 175
		s.changed()
	})
	app.WaitUntil(time.Second, func() bool { return len(app.Query("text:175 ms")) == 2 })
	if app.Find(copyLog).Props.Label != "日志已复制" || app.Find(copyLog).ID != copyAction.ID {
		t.Fatal("live samples cleared copy feedback or replaced the action")
	}
	app.FastForward(3 * time.Second)
	app.WaitFor("role:button 复制日志", time.Second)
	identity := app.Find("id:network-state-Relay-WebSocket|service|hub.example.test:443").ID
	app.Post(func() {
		s.cx.Post(func() {
			m := object(s.devices[0]["network"])
			delete(m, "connectedMs")
			object(m["paths"])["P2P · QUIC"] = "unavailable"
			object(m["paths"])["Relay · WebSocket"] = "active"
			routes := objects(m["routes"])
			routes[0]["state"] = "unavailable"
			delete(routes[0], "latencyMs")
			delete(routes[0], "localSTUN")
			delete(routes[0], "peerSTUN")
			routes[2]["state"] = "standby"
			routes[2]["localSTUN"] = "stun-a.test:3478"
			routes[2]["peerSTUN"] = "stun-b.test:3478"
			routes[3]["state"] = "active"
			s.devices[0]["path"] = "Relay · WebSocket"
			s.changed()
		})
	})
	app.WaitUntil(time.Second, func() bool {
		return app.Find("id:network-state-Relay-WebSocket|service|hub.example.test:443").Text == "使用中"
	})
	if app.Find("id:network-latencyMs").Text != "48 ms" {
		t.Fatal("did not follow active relay")
	}
	app.Post(func() { delete(objects(object(s.devices[0]["network"])["routes"])[3], "latencyMs"); s.changed() })
	app.WaitUntil(time.Second, func() bool { return app.Find("id:network-latencyMs").Text == "—" })
	if app.Find("id:network-connectedMs").Text != "—" {
		t.Fatal("current-channel card lost partial metrics")
	}
	app.Find("text:stun-a.test:3478")
	app.Find("text:stun-b.test:3478")
	app.Find("text:UDP · 已配置\nTCP · 已返回映射")
	if app.Exists("text:UDP · 当前直连采用\nTCP · 已返回映射") {
		t.Fatal("former STUN address still visible")
	}
	if app.Find("id:network-state-Relay-WebSocket|service|hub.example.test:443").ID != identity {
		t.Fatal("route switch remounted row")
	}
	app.Screenshot(fmt.Sprintf("connection-overview-%t", dark))
	app.ScrollIntoView("text:stun.example.test:3478")
	app.Settle()
	app.Screenshot(fmt.Sprintf("connection-routes-%t", dark))
}

func TestConnectionScrollPhone(t *testing.T) {
	testConnectionScroll(t, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}, 360, 640)
}
func TestConnectionScrollDesktop(t *testing.T) {
	testConnectionScroll(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}, 800, 540)
}
func testConnectionScroll(t *testing.T, env core.Environment, width, height core.Points) {
	env.Locale = "zh-CN"
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		installScrollbars(cx)
		s = newState(cx, newDemoAPI())
		s.dialog.Set("connection-status")
		var routes []Object
		for i := range 24 {
			routes = append(routes, Object{"path": "Relay · TCP", "state": "unavailable", "via": "node", "endpoint": fmt.Sprintf("relay-%02d.test:26332", i+10)})
		}
		s.devices = []Object{{"id": "remote", "name": "Windows", "connected": true, "network": Object{
			"connectedMs": 10000, "routes": routes, "probeNodes": Object{"UDP · stun.example.test:3478": "success"},
		}}}
		return s.connectionPanel(cx, "remote", nil, false)
	}, nsgotest.Size(width, height), nsgotest.Environment(env))
	if env.Idiom == core.IdiomDesktop {
		if app.Exists("text:复制日志") {
			t.Fatal("log action has a persistent text label")
		}
		app.Hover("id:copy-connection-log")
		app.Advance(450 * time.Millisecond)
		app.WaitFor("text:复制日志", time.Second)
		app.Screenshot("network-copy-tooltip")
		app.HoverOut()
	}
	last := "id:candidate-addresses"
	app.Press("id:failed-routes")
	app.Settle()
	head := app.Find("id:connection-device-header").Bounds()
	metrics := app.Find("id:active-channel-metrics").Bounds()
	footer := app.Find("id:connection-retry").Bounds()
	if app.Find(last).Bounds().Origin.Y < footer.Origin.Y {
		t.Fatal("fixture must overflow")
	}
	app.ScrollIntoView(last)
	app.Settle()
	b := app.Find(last).Bounds()
	if b.Origin.Y < metrics.Origin.Y+metrics.Size.Height-1 || b.Origin.Y+b.Size.Height > footer.Origin.Y+1 {
		t.Fatalf("last row outside viewport: %v, header %v, footer %v", b, head, footer)
	}
	if app.Find("id:active-channel-metrics").Bounds() != metrics || app.Find("id:connection-device-header").Bounds() != head || app.Find("id:connection-retry").Bounds() != footer {
		t.Fatal("header or footer moved with the list")
	}
	app.Screenshot(fmt.Sprintf("connection-scroll-bottom-%d", int(width)))
	app.ScrollIntoView("text:中控服务器")
	app.Settle()
	if app.Find("id:active-channel-metrics").Bounds() != metrics || app.Find(last).Bounds().Origin.Y < footer.Origin.Y {
		t.Fatal("scrolling back moved the metrics or failed to return to the service")
	}
	if env.OS == core.OSAndroid {
		app.Drag("id:dialog-connection-status-handle", core.Point{Y: 80})
		app.WaitUntil(time.Second, func() bool { return s.dialog.GetUntracked() == "" })
	}
}

func TestConnectionAttemptAddressesStayWithTheirDial(t *testing.T) {
	a := &connectAttempt{active: true}
	pool := qroute.NewPathPool(qroute.WithProgress(t.Context(), a.record), qroute.PathOps[int]{})
	defer pool.Close()
	service := "192.0.2.1:443"
	node := "192.0.2.2:443"
	endService := pool.BeginDial("a", "P2P · WebRTC", "service", service)
	endNode := pool.BeginDial("b", "P2P · WebRTC", "node", node)
	observe := func(id, side, address string) {
		pool.ObserveDial(id, a.record)(qroute.Progress{Stage: "address", Address: qroute.CandidateAddress{
			Side: side, Address: address, Protocol: "UDP", Kind: "host",
		}})
	}
	local, peer := "192.0.2.20:10000", "[2001:db8::1]:20000"
	observe("a", "local", local)
	observe("b", "local", local)
	observe("a", "peer", peer)
	s := &State{api: newDemoAPI(), devices: []Object{{"id": "fixture"}}}
	check := func(routes []Object, serviceState string) {
		t.Helper()
		if len(routes) != 2 {
			t.Fatalf("got %d dials", len(routes))
		}
		for _, r := range routes {
			var left, right string
			for _, c := range objects(r["candidateAddresses"]) {
				if str(c, "side") == "local" {
					left = str(c, "address")
				} else {
					right = str(c, "address")
				}
			}
			if left != local {
				t.Fatalf("wrong controller endpoint: %+v", r)
			}
			switch str(r, "endpoint") {
			case service:
				if right != peer || str(r, "state") != serviceState {
					t.Fatalf("wrong service dial: %+v", r)
				}
			case node:
				if right != "" {
					t.Fatalf("another dial's peer appeared on the node: %+v", r)
				}
			default:
				t.Fatal("unexpected dial", r)
			}
		}
	}
	check(s.networkOverview("fixture", a).routes, "connecting")
	endService(context.DeadlineExceeded)
	endNode(context.DeadlineExceeded)
	a.finish(time.Now(), context.DeadlineExceeded)
	check(s.networkOverview("fixture", a).routes, "unavailable")
	_, metrics := pool.Diagnostics()
	check(objects(metrics["routes"]), "unavailable")
	if len(objects(metrics["candidateAddresses"])) != 2 {
		t.Fatal("shared addresses should appear once in the device overview")
	}
	next := &connectAttempt{active: true}
	next.inherit(a)
	if n := s.networkOverview("fixture", next); len(n.routes) != 0 || len(n.addresses) != 0 {
		t.Fatal("a retry inherited stale candidates")
	}
}
