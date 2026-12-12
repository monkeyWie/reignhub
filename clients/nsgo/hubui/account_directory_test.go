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
