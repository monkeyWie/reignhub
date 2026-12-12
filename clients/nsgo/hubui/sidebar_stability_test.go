package hubui

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSidebarPositionDuringDeviceSync(t *testing.T) {
	const list = "id:session-list"
	page := func(start, count int) []Object {
		rows := make([]Object, count)
		for i := range rows {
			id := fmt.Sprintf("task-%02d", start+i)
			rows[i] = Object{"id": id, "providerId": "pi", "title": id, "recencyAt": start + i + 1, "cwd": "/repo"}
		}
		return rows
	}
	pair := &pairingFixture{demoAPI: newDemoAPI(), finish: make(chan error, 1)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &staticWorkspaceAPI{pair})
		s.deviceListReady = true
		s.savedDevices = []Object{{"id": "local", "local": true}, {"id": "remote"}}
		s.mergeDevices()
		s.applyEnvironmentPage("local", "pi", page(0, 40), true)
		return s.directory(cx)
	}, nsgotest.Size(390, 620), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	update := func(rows []Object, complete bool) {
		app.Post(func() { s.cx.Post(func() { s.applyEnvironmentPage("remote", "pi", rows, complete) }) })
		app.Settle()
	}
	listTop := func() core.Points { return globalBounds(app.Find(list)).Origin.Y }
	firstY := globalBounds(app.Find(sessionSelector("local", "pi", "task-39"))).Origin.Y - listTop()
	for _, n := range []int{3, 10} {
		update(page(40, n), n == 10)
		if offset := app.Find(list).Offset.Y; offset != 0 {
			t.Fatalf("new device delivered %d rows, top moved by %v", n, offset)
		}
		row := sessionSelector("remote", "pi", fmt.Sprintf("task-%02d", 39+n))
		if y := globalBounds(app.Find(row)).Origin.Y - listTop(); y != firstY {
			t.Fatalf("new first row starts %v points from the viewport top", y)
		}
	}
	app.Scroll(list, 330)
	app.Settle()
	anchor := sessionSelector("remote", "pi", "task-44")
	before := globalBounds(app.Find(anchor)).Origin.Y
	update(page(40, 12), true)
	if y := globalBounds(app.Find(anchor)).Origin.Y; y < before-1 || y > before+1 || app.Find(list).Offset.Y <= 0 {
		t.Fatalf("sync moved the reading position from %v to %v", before, y)
	}
	app.Post(func() { s.cx.Post(func() { s.connect(Object{"code": "123456", "service": DefaultService}) }) })
	app.WaitUntil(time.Second, func() bool { return pair.calls.Load() == 1 })
	if app.Find(list).Offset.Y <= 0 {
		t.Fatal("pending pairing reset the directory")
	}
	pair.finish <- nil
	app.WaitUntil(time.Second, func() bool { return s.target == "demo-device" && app.Find(list).Offset.Y == 0 })
}

func TestSessionRowSurvivesCatalogueRefresh(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	row := sessionRowID("working", s.sessions[0])
	rowID := app.Find("id:" + row).ID
	spinnerID := app.Find("id:running-" + row).ID
	rotation := app.Find("id:running-" + row).Animated.Rotate
	var totalRotation float32
	for i := range 12 {
		app.Post(func() {
			s.cx.Post(func() {
				w := s.workspaces["local"]
				incoming := make([]Object, len(w.sessions))
				for j, entry := range w.sessions {
					incoming[j] = copyObject(entry)
					incoming[j]["updatedAt"] = int64(1794960000000 + i*1000)
				}
				s.applyEnvironmentPage("local", "codex-app", incoming, false)
			})
		})
		app.Advance(150 * time.Millisecond)
		if app.Find("id:"+row).ID != rowID || app.Find("id:running-"+row).ID != spinnerID {
			t.Fatal("directory metadata refresh remounted the row or restarted its spinner")
		}
		if nsgotest.Target() == "" {
			next := app.Find("id:running-" + row).Animated.Rotate
			delta := next - rotation
			if delta < 0 {
				delta += 360
			}
			if delta <= 0 || delta > 90 {
				t.Fatal("spinner stalled or jumped during a metadata refresh", rotation, next)
			}
			totalRotation += delta
			rotation = next
		}
	}
	if nsgotest.Target() == "" && totalRotation < 360 {
		t.Fatal("spinner did not progress through a continuous rotation during refresh")
	}
	indent := globalBounds(app.Find("id:" + row)).Origin.X
	app.Post(func() { s.cx.Post(func() { s.setGrouping(groupAgent) }) })
	app.Settle()
	if globalBounds(app.Find("id:"+row)).Origin.X != indent {
		t.Fatal("project grouping moved a Working row")
	}
	app.Post(func() { s.cx.Post(func() { s.setGrouping(groupProject) }) })
	app.Settle()
	if nsgotest.Target() == "macos" {
		return // Native test hover delivery is covered separately from identity.
	}
	app.Hover("id:" + row)
	app.Advance(450 * time.Millisecond)
	app.WaitFor("id:session-hover-card", time.Second)
	cardID := app.Find("id:session-hover-card").ID
	for range 8 {
		app.Post(func() {
			s.cx.Post(func() {
				s.catalogueVersion++
				s.changed()
			})
		})
		app.Advance(150 * time.Millisecond)
		if !app.Exists("id:session-hover-card") || app.Find("id:session-hover-card").ID != cardID {
			t.Fatal("directory refresh dismissed or rebuilt an open tooltip")
		}
	}
	app.Screenshot("session-hover-during-refresh")
}
