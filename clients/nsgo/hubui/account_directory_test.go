package hubui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Hold each handshake open independently so serial dialing cannot pass the test.
type accountDirectoryFixture struct {
	*environmentFixture
	started   chan string
	gates     map[string]chan struct{}
	mu        sync.Mutex
	connected map[string]bool
	hosts     []string
	listErr   error
}

type registeredHostFixture struct {
	*environmentFixture
	devices []Object
	sent    chan string
}

func (f *registeredHostFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.list" {
		return f.devices, nil
	}
	if method == "client.cached" {
		return Object{"sessions": []Object{{"id": "same", "providerId": "codex-app", "title": "Windows", "cwd": "/repo"}}}, nil
	}
	if method == "client.call" && str(r, "method") == "send" {
		f.sent <- target
		return Object{}, nil
	}
	return f.environmentFixture.Call(ctx, method, p, target, r)
}

func TestRegisteredHostReplacesDisconnectedPairingAfterHandshake(t *testing.T) {
	f := &registeredHostFixture{environmentFixture: &environmentFixture{demoAPI: newDemoAPI()}, sent: make(chan string, 2)}
	old := Object{"id": "old", "service": DefaultService, "name": "Windows", "public": "same-key"}
	current := Object{"id": "current", "service": DefaultService, "name": "Windows", "public": "same-key"}
	verified := copyObject(current)
	verified["connected"], verified["hasConnected"], verified["accountLinked"] = true, true, true
	f.devices = []Object{old, verified}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.ready = true
		s.savedDevices = []Object{old}
		s.applyAccountDirectory(DefaultService, []Object{current})
		return s.workspaceView(cx)
	}, nsgotest.Size(1200, 850))
	previous := sessionSelector("old", "codex-app", "same")
	app.WaitFor(previous, 3*time.Second)
	app.Post(func() { s.acceptConnection("current", f.devices) })
	live := sessionSelector("current", "codex-app", "same")
	app.WaitUntil(3*time.Second, func() bool { return !app.Exists(previous) && app.Exists(live) })
	if len(s.devices) != 1 || len(s.savedDevices) != 2 {
		t.Fatal("expected one visible route with both saved records retained")
	}
	app.Press(live)
	app.WaitFor("text:消息来自 current", 3*time.Second)
	app.Type("id:chat-input", "fixture")
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:send-message").Props.Disabled })
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.sent) > 0 })
	if got := <-f.sent; got != "current" {
		t.Fatalf("message went to %q", got)
	}
}

func TestAccountRouteRequiresSameServiceAndVerifiedKey(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.accountOrigin = DefaultService
		s.accountDevices = []Object{{"id": "new", "service": DefaultService, "public": "key"}}
		s.savedDevices = []Object{
			{"id": "old", "service": DefaultService, "public": "key"},
			{"id": "other", "service": DefaultService, "public": "other-key"},
			{"id": "self-host", "service": "https://example.test", "public": "key"},
			{"id": "active", "service": DefaultService, "public": "key", "connected": true},
			{"id": "new", "service": DefaultService, "public": "key", "hasConnected": true, "accountLinked": true},
		}
		s.mergeDevices()
		return core.View{}
	})
	app.Settle()
	if len(s.devices) != 4 || str(s.devices[0], "id") != "other" || len(s.retiredDevices) != 1 || s.retiredDevice("old") == nil {
		t.Fatal("hid an independent device or kept the stale pairing")
	}
	app.Post(func() { s.accountDevices = nil; s.mergeDevices() })
	app.Settle()
	if str(s.devices[0], "id") != "old" || len(s.devices) != 4 || len(s.retiredDevices) != 0 {
		t.Fatal("removing account access did not restore the original pairing")
	}
}

type retiredDeviceFixture struct {
	*demoAPI
	phone    bool
	current  Object
	removals chan Object
}

func (f *retiredDeviceFixture) CanHost() bool { return !f.phone }

func (f *retiredDeviceFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "client.forget":
		f.removals <- p
		return nil, nil
	case "client.list":
		return []Object{f.current}, nil
	}
	return f.demoAPI.Call(ctx, method, p, target, r)
}

func TestRetiredDeviceCleanupDesktop(t *testing.T) { testRetiredDeviceCleanup(t, false) }
func TestRetiredDeviceCleanupPhone(t *testing.T)   { testRetiredDeviceCleanup(t, true) }

func testRetiredDeviceCleanup(t *testing.T, phone bool) {
	current := Object{"id": "new", "name": "Studio PC", "platform": "windows", "service": DefaultService, "public": "key", "hasConnected": true, "accountLinked": true, "connected": true}
	old := Object{"id": "old", "name": "Studio PC", "connectionId": "123456", "platform": "windows", "service": DefaultService, "public": "key", "accountLinked": phone}
	f := &retiredDeviceFixture{demoAPI: newDemoAPI(), phone: phone, current: current, removals: make(chan Object, 2)}
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}
	if phone {
		env = core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: true}
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		s.accountOrigin = DefaultService
		s.accountDevices = []Object{{"id": "new", "service": DefaultService, "public": "key"}}
		s.savedDevices = []Object{old, current}
		s.mergeDevices()
		s.dialog.Set("devices")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(choose(phone, core.Points(320), core.Points(1024)), 760), nsgotest.Environment(env), nsgotest.Measure())
	app.Find("id:device-new")
	if app.Exists("id:device-old") || app.Exists("id:clear-retired-old") {
		t.Fatal("retired route was exposed before expanding the section")
	}
	open := func() {
		app.Press("id:retired-devices")
		app.WaitFor("id:clear-retired-old", time.Second)
		app.Find("text:123456")
		app.Press("id:clear-retired-old")
		app.WaitFor("id:confirm-forget", time.Second)
	}
	open()
	app.Screenshot(choose(phone, "retired-confirm-phone", "retired-confirm-desktop"))
	app.Press("id:dialog-cancel")
	open()
	app.Post(func() { old["connected"] = true; s.mergeDevices(); s.changed() })
	app.Settle()
	app.Find(choose(phone, "text:设备状态已变化", "text:Device status changed"))
	if len(f.removals) != 0 || !app.Find("id:confirm-forget").Props.Disabled {
		t.Fatal("confirmation was accepted after the old device reconnected")
	}
	app.Press("id:dialog-cancel")
	app.Post(func() { old["connected"] = false; s.mergeDevices(); s.changed() })
	app.WaitFor("id:retired-devices", time.Second)
	app.Press("id:retired-devices")
	app.Screenshot(choose(phone, "retired-list-phone", "retired-list-desktop"))
	app.Press("id:clear-retired-old")
	app.Press("id:confirm-forget")
	app.WaitFor("id:device-new", 3*time.Second)
	if app.Exists("id:retired-devices") || len(f.removals) != 1 {
		t.Fatal("retired device remained after cleanup or cleanup was repeated")
	}
	if p := <-f.removals; str(p, "id") != "old" || !flag(p, "disconnectedOnly") {
		t.Fatal("cleanup targeted the wrong device or skipped connection checks")
	}
}

func (f *accountDirectoryFixture) list() []Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := []Object{{"id": "local", "local": true, "connected": true}}
	for _, id := range []string{"first", "second"} {
		if f.connected[id] {
			rows = append(rows, Object{"id": id, "connected": true, "autoReconnect": true, "accountLinked": true, "service": DefaultService})
		}
	}
	return rows
}
func (f *accountDirectoryFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "host.account.status":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.listErr != nil {
			return nil, f.listErr
		}
		hosts := f.hosts
		if hosts == nil {
			hosts = []string{"second", "first"}
		}
		rows := []Object{}
		for _, id := range hosts {
			rows = append(rows, Object{"id": id, "name": id, "connectionId": id, "service": DefaultService})
		}
		return Object{"linked": true, "devices": rows, "service": DefaultService}, nil
	case "client.list":
		return f.list(), nil
	case "client.accountConnect":
		id := str(p, "code")
		select {
		case f.started <- id:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-f.gates[id]:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		f.mu.Lock()
		f.connected[id] = true
		f.mu.Unlock()
		return f.list(), nil
	}
	return f.environmentFixture.Call(ctx, method, p, target, r)
}

func TestSignedInDirectoryDiscoversHostsAfterStartup(t *testing.T) {
	f := &accountDirectoryFixture{
		environmentFixture: &environmentFixture{demoAPI: newDemoAPI()},
		started:            make(chan string, 4), connected: map[string]bool{},
		gates: map[string]chan struct{}{"first": make(chan struct{}), "second": make(chan struct{})},
		hosts: []string{},
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.initialize()
		return s.workspaceView(cx)
	}, nsgotest.Size(1320, 1000))
	app.WaitUntil(3*time.Second, func() bool { return flag(s.accountStatus, "linked") && !s.accountStatusLoading })
	f.mu.Lock()
	f.hosts = []string{"first"}
	f.mu.Unlock()
	// Let the normal periodic poll observe an elapsed directory interval.
	app.Post(func() { s.cx.Post(func() { s.accountChecked = time.Now().Add(-time.Minute) }) })
	close(f.gates["first"])
	first := sessionSelector("first", "codex-app", "same")
	app.WaitFor(first, 6*time.Second)
	app.Press("id:remote-devices")
	row := app.Find("id:device-first").ID

	resume := func() {
		app.Post(func() { s.cx.Post(func() { s.setBackground(true); s.setBackground(false) }) })
		app.Settle()
	}
	f.mu.Lock()
	f.hosts = []string{"second", "first"}
	f.listErr = errors.New("fixture directory unavailable")
	f.mu.Unlock()
	resume()
	app.WaitUntil(3*time.Second, func() bool { return !s.accountStatusLoading })
	if !app.Exists(first) || app.Find("id:device-first").ID != row || app.Exists("id:device-second") {
		t.Fatal("failed directory read changed the visible hosts")
	}
	f.mu.Lock()
	f.listErr = nil
	f.mu.Unlock()
	close(f.gates["second"])
	resume()
	app.WaitFor(sessionSelector("second", "codex-app", "same"), 5*time.Second)
	if !app.Exists(first) || app.Find("id:device-first").ID != row || len(f.started) != 2 {
		t.Fatal("discovering a new host disrupted the existing host")
	}
}
func TestAccountHostsConnectConcurrentlyAndAggregateWithoutSelection(t *testing.T) {
	f := &accountDirectoryFixture{environmentFixture: &environmentFixture{demoAPI: newDemoAPI()}, started: make(chan string, 4), gates: map[string]chan struct{}{"first": make(chan struct{}), "second": make(chan struct{})}, connected: map[string]bool{}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(1320, 1000))
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.WaitFor("id:device-first", 5*time.Second)
	app.WaitFor("id:device-second", time.Second)
	app.Back()
	app.WaitUntil(3*time.Second, func() bool { return len(f.started) == 2 })
	if a, b := <-f.started, <-f.started; a == b {
		t.Fatal("duplicate account handshake", a)
	}
	close(f.gates["second"])
	app.WaitFor(sessionSelector("second", "codex-app", "same"), 5*time.Second)
	if app.Exists(sessionSelector("first", "codex-app", "same")) {
		t.Fatal("unconnected host published a live session")
	}
	close(f.gates["first"])
	app.WaitFor(sessionSelector("first", "codex-app", "same"), 5*time.Second)
	app.WaitFor(sessionSelector("second", "codex-app", "same"), time.Second)
	if app.Exists("id:dialog-connecting") {
		t.Fatal("background connection interrupted navigation")
	}
}

type mobileAccountFixture struct{ *accountDirectoryFixture }

func (*mobileAccountFixture) CanHost() bool { return false }
func (f *mobileAccountFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "client.account.status":
		method = "host.account.status"
	}
	return f.accountDirectoryFixture.Call(ctx, method, p, target, r)
}

func TestControllerWithoutLoginSkipsAccountSnapshot(t *testing.T) {
	f := &mobileAccountFixture{&accountDirectoryFixture{environmentFixture: &environmentFixture{demoAPI: newDemoAPI()}}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.refreshAccountStatus()
		return core.View{}
	})
	app.Settle()
	if s.accountStatusLoading || s.accountStatus["linked"] != false || s.accountWatchOrigin != "" {
		t.Fatal("fresh controller started account discovery")
	}
}

func TestSignedInPhoneOpensAccountDirectory(t *testing.T) {
	f := &mobileAccountFixture{&accountDirectoryFixture{environmentFixture: &environmentFixture{demoAPI: newDemoAPI()}, started: make(chan string, 4), gates: map[string]chan struct{}{"first": make(chan struct{}), "second": make(chan struct{})}, connected: map[string]bool{}}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem("account-service", DefaultService); err != nil {
			t.Fatal(err)
		}
		return RootWithAPI(cx, f, true)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.WaitFor("id:device-first", 5*time.Second)
	app.WaitFor("id:device-second", time.Second)
	app.Back()
	if !app.Exists("id:home-input") {
		t.Fatal("signed-in phone lost its home composer")
	}
	close(f.gates["first"])
	app.WaitFor(sessionSelector("first", "codex-app", "same"), 5*time.Second)
}

type combinedDirectoryFixture struct {
	*accountDirectoryFixture
	snapshots, lists, presence atomic.Int32
}

func (f *combinedDirectoryFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	switch method {
	case "host.account.status":
		f.snapshots.Add(1)
		return Object{"linked": true, "devices": []Object{}}, nil
	case "host.account.watch":
		<-ctx.Done()
		return nil, ctx.Err()
	case "host.account.devices":
		f.lists.Add(1)
	case "client.presence":
		f.presence.Add(1)
	}
	return f.accountDirectoryFixture.Call(ctx, method, p, target, r)
}

func TestHealthyDirectoryUsesCombinedSnapshotsAndSkipsConnectedPresence(t *testing.T) {
	f := &combinedDirectoryFixture{accountDirectoryFixture: &accountDirectoryFixture{environmentFixture: &environmentFixture{demoAPI: newDemoAPI()}}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.refreshAccountStatus()
		return core.View{}
	})
	app.WaitUntil(2*time.Second, func() bool { return s.accountWatchOrigin != "" && !s.accountStatusLoading })
	app.Post(func() {
		s.accountWatchReady = true
		s.devices = []Object{{"id": "a", "connected": true}, {"id": "b", "connected": true}, {"id": "c", "connected": true}}
		// Run each scheduled presence check across one day of stable transports.
		for range 24 * 60 * 2 {
			s.directoryChecked = time.Time{}
			s.refreshDevicePresence()
		}
		if s.accountRefreshInterval() != 6*time.Hour {
			t.Errorf("healthy watch scheduled status after %v", s.accountRefreshInterval())
		}
		s.stopAccountWatch()
	})
	app.Settle()
	if f.snapshots.Load() != 1 || f.lists.Load() != 0 || f.presence.Load() != 0 {
		t.Fatalf("snapshot=%d list=%d presence=%d", f.snapshots.Load(), f.lists.Load(), f.presence.Load())
	}
}
