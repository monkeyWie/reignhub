package hubui

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type staticWorkspaceAPI struct{ API }

func (f *staticWorkspaceAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	// Layout fixtures supply their own directory and conversation. Pending reads
	// must not replace those with the unrelated demo catalogue during navigation.
	switch method {
	case "client.list", "client.cached", "client.sync", "client.call", "host.info", "providers":
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.API.Call(ctx, method, p, target, r)
}

func workspaceLayoutFixture(cx *core.Scope) *State {
	s := sidebarInteractionFixture(cx)
	s.api = &staticWorkspaceAPI{s.api}
	s.ready = true
	s.target, s.selected = "local", s.sessions[2]
	for _, ss := range s.sessions {
		id := str(ss, "deviceId")
		w := s.workspaces[id]
		w.sessions = append(w.sessions, ss)
		s.workspaces[id] = w
	}
	s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "completed", "items": []Object{{"id": "answer", "role": "assistant", "text": "侧边栏收起后，当前会话保持不变。"}}}}}
	s.rebuildMessages()
	s.host = Object{"name": "Studio MacBook Pro", "connectionId": "123456", "status": "在线 · 可连接", "grants": []Object{
		{"client": "phone", "name": "测试手机", "platform": "android"},
		{"client": "browser", "name": "Chrome", "kind": "browser"},
	}}
	s.installWorkspaceNavigation()
	installScrollbars(cx)
	return s
}

func TestSidebarTogglePreservesWorkspace(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 820), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Type("id:chat-input", "保留未发送草稿")
	input := app.Find("id:chat-input").ID
	sidebar := app.Find("id:session-list").ID
	before := globalBounds(app.Find("id:conversation"))
	toggle := globalBounds(app.Find("id:toggle-sidebar"))
	directory := globalBounds(app.Find("id:sidebar-container"))
	if before.Origin.Y != directory.Origin.Y || before.Size.Height != directory.Size.Height {
		t.Fatal("sidebar and conversation do not share top/bottom edges", before, directory)
	}
	if app.Find("id:conversation").Style.CornerRadius != app.Find("id:session-sidebar").Style.CornerRadius || app.Find("id:conversation").Style.BorderWidth != 0 {
		t.Fatal("conversation has an extra rounded frame beside the flat sidebar")
	}
	checkHeading := func(toggle core.Bounds) {
		t.Helper()
		back := globalBounds(app.Find("id:navigate-back"))
		forward := globalBounds(app.Find("id:navigate-forward"))
		for id, arrow := range map[string]core.Bounds{"new-session": back, "session-filters": forward} {
			button := globalBounds(app.Find("id:" + id))
			if math.Abs(float64((arrow.Origin.X+arrow.Size.Width/2)-(button.Origin.X+button.Size.Width/2))) > 1 {
				t.Fatalf("%s and its navigation arrow have different center lines: %v, %v", id, button, arrow)
			}
		}
		if toggle.Origin.X+toggle.Size.Width > back.Origin.X+1 || back.Origin.X+back.Size.Width > forward.Origin.X+1 || forward.Origin.X+forward.Size.Width > globalBounds(app.Find("id:sidebar-container")).Size.Width {
			t.Fatal("sidebar and navigation controls overlap or extend outside the sidebar", toggle, back, forward)
		}
		if gap := directory.Origin.X + globalBounds(app.Find("id:sidebar-container")).Size.Width - forward.Origin.X - forward.Size.Width; math.Abs(float64(gap-sidebarActionInset)) > 1 {
			t.Fatal("navigation is not aligned with the sidebar trailing inset", gap)
		}
		brand := globalBounds(app.Find("id:brand-home"))
		if math.Abs(float64(toggle.Origin.Y+toggle.Size.Height/2-brand.Origin.Y-brand.Size.Height/2)) > 1 || brand.Origin.X+brand.Size.Width > toggle.Origin.X {
			t.Fatal("sidebar heading must share one row", brand, toggle)
		}
	}
	checkHeading(toggle)
	if app.Exists("id:window-toolbar") {
		bar := globalBounds(app.Find("id:window-toolbar"))
		if math.Abs(float64(toggle.Origin.Y+toggle.Size.Height/2-bar.Origin.Y-bar.Size.Height/2)) > 1 || app.Find("id:toggle-sidebar").Props.WindowDrag != core.WindowDragOff {
			t.Fatal("toggle is not centered on the native title bar or starts dragging")
		}
	}
	stripe := app.Find("id:sidebar-titlebar-surface")
	stripeBounds := globalBounds(stripe)
	if stripe.Style.Background != app.Find("id:session-sidebar").Style.Background || stripeBounds.Origin.X != directory.Origin.X || stripeBounds.Size.Width != directory.Size.Width {
		t.Fatal("sidebar does not continue through the title bar", stripeBounds, directory)
	}
	app.Post(func() { s.cx.Post(func() { s.sessionWidth.Set(360) }) })
	app.Settle()
	resizedToggle := globalBounds(app.Find("id:toggle-sidebar"))
	checkHeading(resizedToggle)
	app.Post(func() { s.sessionWidth.Set(260) })
	app.Settle()
	checkHeading(globalBounds(app.Find("id:toggle-sidebar")))
	app.Post(func() { s.cx.Post(func() { s.sessionWidth.Set(300) }) })
	app.Settle()
	app.Screenshot("sidebar-toggle-expanded-light")
	app.Press("id:toggle-sidebar")
	after := globalBounds(app.Find("id:conversation"))
	if after.Size.Width < before.Size.Width+260 || after.Origin.X > 10 {
		t.Fatal("collapsed sidebar still consumes conversation space", before, after)
	}
	if app.Find("id:chat-input").ID != input || app.Find("id:chat-input").Text != "保留未发送草稿" {
		t.Fatal("toggling remounted the editor or lost the draft")
	}
	app.Find("role:button 展开侧边栏")
	app.Screenshot("sidebar-toggle-collapsed-light")
	app.Press("id:toggle-sidebar")
	if app.Find("id:session-list").ID != sidebar || globalBounds(app.Find("id:conversation")) != before {
		t.Fatal("restore remounted the directory or changed its width")
	}
	sidebarMenuAction(app, "theme-toggle")
	app.Screenshot("sidebar-toggle-expanded-dark")
	app.Press("id:toggle-sidebar")
	app.Resize(649, 820)
	app.WaitFor("id:mobile-menu", time.Second)
	app.Press("id:mobile-menu")
	app.WaitFor("id:session-sidebar", time.Second)
	if app.Exists("id:toggle-sidebar") {
		t.Fatal("compact navigation inherited wide sidebar controls")
	}
	app.Resize(650, 820)
	app.WaitFor("role:button 展开侧边栏", time.Second)
	app.Press("id:toggle-sidebar")
	app.WaitFor("id:session-sidebar", time.Second)
}

func TestLocalManagementFlatSurface(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Press("id:remote-devices")
	app.Press("id:device-local")
	app.WaitFor("id:device-code", time.Second)
	app.Screenshot("local-management-flat-light")
	app.Press("id:dialog-local-close")
	app.Press("id:dialog-devices-close")
	sidebarMenuAction(app, "theme-toggle")
	app.Press("id:remote-devices")
	app.Press("id:device-local")
	app.Screenshot("local-management-flat-dark")
	app.Resize(390, 844)
	app.WaitFor("id:copy-device-id", time.Second)
	for _, id := range []string{"copy-device-id", "show-qr", "configure-service"} {
		bounds := globalBounds(app.Find("id:" + id))
		if bounds.Origin.X < 0 || bounds.Origin.X+bounds.Size.Width > 390 {
			t.Fatal("local management action overflows the narrow dialog", id, bounds)
		}
	}
	app.Screenshot("local-management-flat-390-dark")
}
