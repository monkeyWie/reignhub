package hubui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func sidebarInteractionFixture(cx *core.Scope) *State {
	s := newState(cx, newDemoAPI())
	s.loadAppearance()
	s.setAppearance("light")
	s.devices = []Object{{"id": "local", "local": true, "connected": true}, {"id": "remote", "name": "Linux Studio", "connected": true}}
	s.workspaces = map[string]workspaceCache{"local": {providers: demoProviders()}, "remote": {providers: demoProviders()}}
	s.sessions = []Object{
		{"id": "build", "deviceId": "local", "providerId": "codex-app", "title": "重构会话目录与设备连接", "model": "gpt-6.1-sol", "cwd": "/work/" + strings.Repeat("nested-project/", 8) + "reign", "projectKey": "shared", "createdAt": 300, "recencyAt": 800000, "updatedAt": 800, "status": "running"},
		{"id": "review", "deviceId": "remote", "providerId": "claude-code", "title": "审查多设备同步与断线恢复", "cwd": "/srv/reign", "projectKey": "shared", "createdAt": 200, "recencyAt": 900000, "updatedAt": 900, "status": "waiting"},
		{"id": "design", "deviceId": "local", "providerId": "pi", "title": "完成侧边栏交互设计", "cwd": "/work/design", "createdAt": 100, "status": "idle"},
	}
	for _, ss := range s.sessions {
		s.observeSessionActivity(str(ss, "deviceId"), []Object{ss})
	}
	s.pinned[sessionIdentity(s.sessions[2])] = 1
	return s
}

func TestCommandPaletteKeyboard(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.setAppearance(theme)
				return s.workspaceView(cx)
			}, nsgotest.Size(1140, 790), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
			app.Key("mod+k")
			const search = "id:command-palette >> role:textbox"
			app.WaitFor(search, time.Second)
			app.Screenshot("command-palette-" + theme)
			app.Type(search, "快捷")
			app.WaitFor("id:command-palette >> text:快捷键", time.Second)
			app.Key("enter")
			app.WaitFor("id:shortcut-commands", time.Second)
			if app.Exists("id:command-palette") {
				t.Fatal("command palette stayed open over shortcut settings")
			}
		})
	}
}

func TestSessionHoverContextMenuAndFilters(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.sessions[0]["status"] = "idle"
		s.api = &staticWorkspaceAPI{s.api}
		s.host = Object{"name": "Studio Mac"}
		s.devices[1]["platform"] = "linux"
		return core.View{Style: fill, Children: []core.Node{core.View{Style: core.Style{Height: core.Pct(100)}, StyleFunc: func() core.Style { return core.Style{Width: core.Pt(min(390, cx.Env().Window().Width))} }, Children: []core.Node{s.directory(cx)}}}}
	}, nsgotest.Size(800, 1000), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop, OS: core.OSMacOS}))
	local := "id:" + sessionRowID("all", s.sessions[0])
	remote := "id:" + sessionRowID("all", s.sessions[1])
	localRow := app.Find(local)
	if app.Find("id:platform-" + sessionRowID("all", s.sessions[0])).Parent.Children[1].Text != "本机" || !strings.Contains(localRow.Props.Label, "本机 · Codex") {
		t.Fatal("session row lost its local device or Agent identity")
	}

	if nsgotest.Target() != "macos" {
		app.Hover(local)
		app.Advance(450 * time.Millisecond)
		app.WaitFor("id:session-hover-card", time.Second)
	}
	app.RightClick(local)
	app.WaitFor("id:session-pin-action", time.Second)
	if app.Exists("id:session-hover-card") {
		t.Fatal("hover overlaps context menu")
	}
	app.Screenshot("sidebar-context-menu")
	app.Press("id:session-pin-action")
	app.WaitFor("id:"+sessionRowID("pinned", s.sessions[0]), time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-pin-action") })
	if s.selected != nil {
		t.Fatal("context action opened a conversation")
	}
	app.RightClick("id:" + sessionRowID("pinned", s.sessions[0]))
	app.WaitFor("role:menuitem 取消置顶", time.Second)
	app.Press("id:session-pin-action")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-pin-action") })
	if s.pinned[sessionIdentity(s.sessions[0])] != 0 {
		t.Fatal("unpin did not remove the pin")
	}
	if app.Exists("id:session-grouping") {
		t.Fatal("grouping is still permanently visible")
	}
	openSessionFilters(app)
	app.WaitFor("id:session-filter-panel", time.Second)
	app.Screenshot("sidebar-filters-light")
	openFilterDimension(app, "device")
	app.Screenshot("sidebar-filter-devices-light")
	app.Press("id:" + sessionFilterID("device", "remote"))
	leaveFilterDimension(app, "device")
	if app.Exists(local) || !app.Exists(remote) {
		t.Fatal("device filter did not update sections")
	}
	openFilterDimension(app, "agent")
	app.Press("id:" + sessionFilterID("agent", "codex-app"))
	leaveFilterDimension(app, "agent")
	app.WaitFor("id:all-filter-empty", time.Second)
	if app.Exists(remote) {
		t.Fatal("filters did not intersect")
	}
	app.Press("id:reset-session-filters")
	if !app.Exists(local) || !app.Exists(remote) {
		t.Fatal("reset did not restore sessions")
	}
	if !app.Exists("id:filter-menu-project") || app.Exists("id:project-filter-search") {
		t.Fatal("the project filter should be collapsed in the main menu")
	}
	closeSectionFilters(app)
	app.Post(func() { s.cx.Post(func() { s.setAppearance("dark") }) })
	app.Settle()

	longName := strings.Repeat("Linux Studio ", 8) + "West"
	app.Post(func() { s.devices[1]["name"] = longName; s.changed() })
	for _, size := range []core.Size{{Width: 320, Height: 640}, {Width: 390, Height: 844}} {
		app.Resize(size.Width, size.Height)
		app.Settle()
		row := app.Find(remote)
		metadata := app.Find("id:platform-" + sessionRowID("all", s.sessions[1])).Parent
		host := globalBounds(app.Find("id:platform-" + sessionRowID("all", s.sessions[1])))
		name, agent := metadata.Children[1], globalBounds(metadata.Children[2])
		label, status := globalBounds(name), globalBounds(app.Find("id:status-"+sessionRowID("all", s.sessions[1])))
		if name.Text != longName || name.MaxLines != 1 || !strings.Contains(row.Props.Label, longName) ||
			host.Origin.X+host.Size.Width > label.Origin.X || label.Origin.X+label.Size.Width > agent.Origin.X+0.5 ||
			agent.Origin.X+agent.Size.Width/2 != status.Origin.X+status.Size.Width/2 || agent.Origin.Y < status.Origin.Y+status.Size.Height {
			t.Fatalf("device label and trailing Agent at width %v: %v %v %v %v", size.Width, host, label, agent, status)
		}
		openSessionFilters(app)
		app.WaitFor("id:session-filter-panel", time.Second)
		bounds := globalBounds(app.Find("id:session-filter-panel"))
		if bounds.Origin.X < 0 || bounds.Origin.X+bounds.Size.Width > size.Width+.5 || bounds.Origin.Y < 0 || bounds.Origin.Y+bounds.Size.Height > size.Height+.5 {
			t.Fatal("filter panel overflows", size, bounds)
		}
		app.Screenshot(fmt.Sprintf("sidebar-filters-%d-dark", int(size.Width)))
		openFilterDimension(app, "agent")
		app.Screenshot(fmt.Sprintf("sidebar-filter-agents-%d-dark", int(size.Width)))
		closeSectionFilters(app)
	}
}

func TestSessionTitleSearchShowsMatchingRows(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node { s = sidebarInteractionFixture(cx); return s.directory(cx) }, nsgotest.Size(390, 840))
	local := "id:" + sessionRowID("working", s.sessions[0])
	remoteID := sessionRowID("all", s.sessions[1])
	remote := "id:" + remoteID
	checkAlignment := func() {
		t.Helper()
		searchX := globalBounds(app.Find("id:session-search-icon")).Origin.X
		folderX := globalBounds(app.Find("id:project-" + remoteID).Children[0]).Origin.X
		if searchX != folderX {
			t.Fatalf("search icon starts at %v, project folder starts at %v", searchX, folderX)
		}
	}
	checkAlignment()
	if nsgotest.Target() != "macos" {
		app.HoverAt("id:session-search", core.Point{X: 16, Y: 16})
		app.WaitUntil(time.Second, func() bool { return app.Find("id:session-search-surface").Style.Background != 0 })
		checkAlignment()
		app.Screenshot("session-search-hover")
		app.HoverOut()
		app.WaitUntil(time.Second, func() bool { return app.Find("id:session-search-surface").Style.Background == 0 })
	}
	app.Type("id:session-search", "审查多设备")
	app.WaitUntil(time.Second, func() bool { return !app.Exists(local) && app.Exists(remote) })
	checkAlignment()
	if app.Exists("id:filters:all") {
		t.Fatal("search added a count banner")
	}
	app.Press("id:session-search-clear")
	app.WaitFor(local, time.Second)
	if input := app.Find("id:session-search"); input.Text != "" || !input.Focused || app.Exists("id:session-search-clear") {
		t.Fatal("clearing should empty and refocus the search field")
	}
}

func TestSessionSearchRestoresReadingPosition(t *testing.T) {
	testSessionSearchPosition(t, false)
}

func TestSessionSearchRestoresWorkingPosition(t *testing.T) {
	testSessionSearchPosition(t, true)
}

func testSessionSearchPosition(t *testing.T, working bool) {
	t.Helper()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.sessions = nil
		for i := range 45 {
			title := fmt.Sprintf("Task %02d", i)
			if i%2 == 0 {
				title = "Review " + title
			}
			s.sessions = append(s.sessions, Object{"id": fmt.Sprint(i), "deviceId": "local", "providerId": "pi",
				"title": title, "cwd": "/work/app", "status": choose(working, "running", "idle"), "recencyAt": 1000 - i})
		}
		s.observeSessionActivity("local", s.sessions)
		s.workingExpanded.Set(working)
		return s.directory(cx)
	}, nsgotest.Size(390, 620))
	const field = "id:session-search"
	list := choose(working, "id:working-list", "id:session-list")
	rowPrefix := choose(working, "session-working-", "session-all-")
	for _, empty := range []bool{false, true} {
		app.Scroll(list, 341)
		app.Focus(field)
		app.Settle()
		top := globalBounds(app.Find(list)).Origin.Y
		var anchor string
		var before core.Points
		for _, v := range app.Query("role:button") {
			y := globalBounds(v).Origin.Y - top
			if strings.HasPrefix(v.Props.TestID, rowPrefix) && y >= 0 && y < 90 {
				anchor, before = "id:"+v.Props.TestID, y
				break
			}
		}
		if anchor == "" || app.Find(list).Offset.Y <= 0 {
			t.Fatal("expected a visible session in the middle of the directory")
		}
		app.Type(field, "Review")
		saved := s.beforeSessionSearch
		app.Scroll(list, 180)
		if empty {
			app.Type(field, " missing")
			app.WaitFor("id:search-empty", time.Second)
			app.Post(func() {
				newest := copyObject(s.sessions[0])
				newest["id"], newest["recencyAt"] = "newest", 2000
				s.sessions = append(s.sessions, newest)
				s.observeSessionActivity("local", []Object{newest})
				s.filtersChanged()
			})
			app.WaitUntil(time.Second, func() bool { return len(s.sessions) == 46 })
			app.Clear(field)
		} else {
			app.Press(field + "-clear")
		}
		app.WaitFor(list, time.Second)
		var lastY, scroll core.Points
		t.Cleanup(func() {
			if t.Failed() {
				t.Logf("empty=%v row=%s before=%v after=%v scroll=%v bookmark=%+v", empty, anchor, before, lastY, scroll, saved)
			}
		})
		app.WaitUntil(time.Second, func() bool {
			scroll = app.Find(list).Offset.Y
			if !app.Exists(anchor) {
				return false
			}
			y := globalBounds(app.Find(anchor)).Origin.Y - globalBounds(app.Find(list)).Origin.Y
			lastY = y
			return y >= before-1 && y <= before+1
		})
	}
}

func TestSessionContextMenuLongPress(t *testing.T) {
	if nsgotest.Target() == "web" || nsgotest.Target() == "macos" {
		t.Skip("desktop automation sends a held mouse press, not a finger; touch is covered by the headless phone fixture")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node { s = sidebarInteractionFixture(cx); return s.directory(cx) }, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomPhone, OS: core.OSAndroid}))
	local := "id:" + sessionRowID("working", s.sessions[0])
	app.LongPress(local)
	app.WaitFor("id:session-pin-action", time.Second)
	app.Press("id:session-pin-action")
	if s.pinned[sessionIdentity(s.sessions[0])] == 0 || s.selected != nil {
		t.Fatal("long press failed to pin without opening conversation")
	}
}

func TestSessionFilterIdentityAndMembership(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		// Identical leaf names and paths are separate without a shared host key.
		a, b := copyObject(s.sessions[0]), copyObject(s.sessions[1])
		delete(a, "projectKey")
		delete(b, "projectKey")
		a["cwd"], b["cwd"] = "/work/reign", "/work/reign"
		s.sessions = append(s.sessions, a, b)
		a["id"], b["id"] = "local-project", "remote-project"
		s.observeSessionActivity("local", []Object{a})
		if sessionProjectKey(a) == sessionProjectKey(b) {
			t.Fatal("project paths crossed devices")
		}
		s.filters.Agents = map[string]bool{"codex-app": true, "claude-code": true}
		if len(s.filteredSessions()) != 4 {
			t.Fatal("agent multi-selection lost sessions")
		}
		s.filters.Devices = map[string]bool{"remote": true}
		if len(s.filteredSessions()) != 2 {
			t.Fatal("dimensions did not intersect")
		}
		s.filters = sessionFilters{Agents: map[string]bool{"pi": true}}
		rows := s.directoryRows()
		if len(rows.browse) != 1 || rows.browse[0].Section != "pinned" || len(rows.working) != 0 {
			t.Fatal("global filter membership", rows)
		}
		return core.View{}
	})
}

func TestProjectFilterMergesSameDeviceNames(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.sessions = []Object{
			{"id": "first", "providerId": "pi", "deviceId": "local", "cwd": "/one/reignhub"},
			{"id": "second", "providerId": "codex-app", "deviceId": "local", "cwd": "/two/main", "projectAssigned": true, "project": Object{"name": "reignhub", "id": "multi", "roots": []string{"/two/main", "/two/cloud"}}},
			{"id": "remote", "providerId": "pi", "deviceId": "remote", "cwd": "/other/reignhub"},
		}
		opts := s.projectFilterOptions()
		if len(opts) != 2 {
			t.Fatal("expected one choice per device", opts)
		}
		local := projectFilterKey(s.sessions[0])
		for _, opt := range opts {
			if opt.key == local && (len(opt.project.Directories) != 3 || !strings.Contains(opt.searchable, "/two/cloud")) {
				t.Fatal("lost merged paths")
			}
		}
		s.filters.Projects = map[string]bool{local: true}
		if len(s.filteredSessions()) != 2 {
			t.Fatal("missing same-name sessions")
		}
		s.filters.Devices = map[string]bool{"remote": true}
		s.filtersChanged()
		opts = s.projectFilterOptions()
		if len(opts) != 1 || opts[0].project.Target != "remote" || len(s.filters.Projects) != 0 || len(s.filteredSessions()) != 1 {
			t.Fatal("device change retained an invisible project filter")
		}
		return core.View{}
	})
}

func TestProjectFilterFollowsNativeRootChanges(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		project := Object{"id": "game", "name": "Game", "root": "/game"}
		codex := Object{"id": "editor", "providerId": "codex-app", "deviceId": "local", "projectAssigned": true, "project": project, "projectDir": "/game", "projectKey": "game-repo"}
		same := copyObject(codex)
		same["id"], same["cwd"] = "art", "/assets"
		pi := Object{"id": "pi", "deviceId": "remote", "providerId": "pi", "cwd": "/another/game", "projectKey": "game-repo"}
		s.sessions = []Object{codex, same, pi}
		for _, step := range []struct {
			roots  []string
			groups int
		}{
			{[]string{"/game"}, 1}, {[]string{"/game", "/assets"}, 2}, {[]string{"/game"}, 1},
		} {
			project["roots"] = step.roots
			s.filters = sessionFilters{}
			opts := s.projectFilterOptions()
			if len(opts) != 2 || len(s.sessionTreeBy(s.sessions, groupProject)) != step.groups {
				t.Fatal("tree/filter groups", step, opts)
			}
			key := sessionProjectKey(codex)
			s.filters.Projects = map[string]bool{projectFilterKey(codex): true}
			if len(s.filteredSessions()) != 2 {
				t.Fatal("filter members", step)
			}
			if step.groups == 2 {
				for _, field := range []string{"deviceId", "providerId"} {
					other := copyObject(codex)
					other[field] = "other"
					if sessionProjectKey(other) == key {
						t.Fatal("native id crossed", field)
					}
				}
				legacy := copyObject(codex)
				delete(legacy, "projectAssigned")
				if sessionProjectKey(legacy) != sessionProjectKey(pi) {
					t.Fatal("unconfirmed membership claimed a multi-root group")
				}
			}
		}
		return core.View{}
	})
}

func TestPinnedFiltersKeepOrderAndWorkspace(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.pinned[sessionIdentity(s.sessions[1])] = 2
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	order := s.pinnedOrder()
	selected := sessionIdentity(s.selected)
	app.Type("id:chat-input", "keep this draft")
	editor := app.Find("id:chat-input").ID
	local := "id:" + sessionRowID("pinned", s.sessions[2])
	remote := "id:" + sessionRowID("pinned", s.sessions[1])
	openSessionFilters(app)
	app.Find("id:session-grouping")
	panel := app.Find("id:session-filter-panel").ID
	openFilterDimension(app, "device")
	choice := "id:" + sessionFilterID("device", "remote")
	checkbox := app.Find(choice).ID
	app.Press(choice)
	app.WaitUntil(time.Second, func() bool { return !app.Exists(local) && app.Exists(remote) })
	if !app.Find(choice).Props.Checked || app.Find(choice).ID != checkbox || app.Find("id:session-filter-panel").ID != panel {
		t.Fatal("selection closed/replaced its menu or lost its checked state")
	}
	// Multiple selections are a union and can be toggled without dismissal.
	app.Press("id:" + sessionFilterID("device", "local"))
	app.WaitFor(local, time.Second)
	app.Press("id:" + sessionFilterID("device", "local"))
	leaveFilterDimension(app, "device")
	openFilterDimension(app, "agent")
	app.Press("id:" + sessionFilterID("agent", "pi"))
	app.WaitFor("id:all-filter-empty", time.Second)
	app.Find("id:session-filters")
	for _, ss := range s.sessions[1:] {
		if app.Exists("id:" + sessionRowID("all", ss)) {
			t.Fatal("filtered pin leaked into Projects")
		}
	}
	leaveFilterDimension(app, "agent")
	app.Screenshot("pinned-filter-empty-menu")
	app.Press("id:reset-session-filters")
	app.WaitFor(local, time.Second)
	app.WaitFor(remote, time.Second)
	if !slices.Equal(s.pinnedOrder(), order) || sessionIdentity(s.selected) != selected || app.Find("id:chat-input").ID != editor || app.Find("id:chat-input").Text != "keep this draft" {
		t.Fatal("filtering changed pin order, selection or draft")
	}
	closeSectionFilters(app)
}

func TestPinnedFilterSheetReturnsAndClears(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		return s.directory(cx)
	}, nsgotest.Size(390, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	openSessionFilters(app)
	openFilterDimension(app, "device")
	if app.Exists("id:filter-menu-agent") {
		t.Fatal("sheet displays more than one menu level")
	}
	app.Press("id:" + sessionFilterID("device", "remote"))
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:working-section") })
	app.Press("id:back-filter-menu-device")
	app.WaitFor("id:filter-menu-device", time.Second)
	if app.Exists("id:filter-device-all") {
		t.Fatal("Back left child choices visible")
	}
	app.Press("id:reset-session-filters")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:working-section") })
	app.Screenshot("pinned-filter-sheet")
	app.DragAt("id:filter-sheet-handle", core.Point{X: 100, Y: 5}, core.Point{Y: 12}, core.Point{Y: 40}, core.Point{Y: 84})
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-filter-panel") })
}

func TestFilterMenuKeyboardSelection(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.filters.Devices = map[string]bool{"local": true}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(24)}), Children: []core.Node{s.sessionFiltersButton(cx)}}
	}, nsgotest.Size(800, 600), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("id:session-filters")
	app.WaitFor("id:filter-menu-device", time.Second)
	app.Focus("id:filter-menu-device")
	app.Key("right")
	app.WaitFor("id:filter-device-all", time.Second)
	choice := "id:" + sessionFilterID("device", "remote")
	// Navigate with real keys: directly focusing the choice would hide a
	// framework regression that updates only its reported menu focus.
	app.Key("home")
	app.Key("down")
	app.Key("down")
	app.Key("space")
	app.WaitUntil(time.Second, func() bool { return app.Exists(choice) && app.Find(choice).Props.Checked })
	leaveFilterDimension(app, "device")
	app.Key("down") // Projects
	app.Key("down") // Agents
	app.Key("enter")
	app.WaitFor("id:filter-agent-all", time.Second)
	closeSectionFilters(app)
}

func TestProjectFilterSearchAndMultiSelect(t *testing.T) {
	for _, phone := range []bool{false, true} {
		if phone && nsgotest.Target() == "macos" || !phone && nsgotest.Target() == "android" {
			continue
		}
		t.Run(choose(phone, "phone", "desktop"), func(t *testing.T) {
			width := core.Points(1000)
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
			if phone {
				width = 360
				env.OS, env.Idiom = core.OSAndroid, core.IdiomPhone
			}
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = sidebarInteractionFixture(cx)
				if phone {
					s.setAppearance("dark")
				}
				for i := range 22 {
					s.sessions = append(s.sessions, Object{"id": fmt.Sprint("extra-", i), "deviceId": "remote", "providerId": "pi", "cwd": fmt.Sprintf("/work/archive-%02d", i)})
				}
				return s.directory(cx)
			}, nsgotest.Size(width, 800), nsgotest.Environment(env))
			openSessionFilters(app)
			proj := app.Find("id:filter-menu-project").Bounds()
			if proj.Origin.Y <= app.Find("id:filter-menu-device").Bounds().Origin.Y {
				t.Fatal("device must precede project")
			}
			openFilterDimension(app, "project")
			search := "id:project-filter-search"
			shared := "id:" + sessionFilterID("project", projectFilterKey(s.sessions[1]))
			design := "id:" + sessionFilterID("project", projectFilterKey(s.sessions[2]))
			if b := app.Find("id:project-filter-results").Bounds(); b.Size.Height > 231 || b.Size.Height < 100 {
				t.Fatal("unbounded or collapsed results", b)
			}
			app.Type(search, "/SRV/ReIgN")
			app.WaitFor(shared+" >> text:Linux Studio", time.Second)
			if app.Exists("id:"+sessionFilterID("project", projectFilterKey(s.sessions[0]))) || app.Exists(shared+` >> text:"/srv/reign"`) {
				t.Fatal("expected a device-specific result without a visible path")
			}
			if !app.Exists(shared) || app.Exists(design) {
				t.Fatal("project lookup must match paths case-insensitively")
			}
			app.Advance(400 * time.Millisecond)
			app.Settle()
			if !phone {
				app.Hover(shared)
				app.Advance(500 * time.Millisecond)
				app.WaitUntil(time.Second, func() bool { return len(app.Query("id:group-info-location")) == 1 })
				app.HoverOut()
			}
			app.Press(shared)
			if !app.Find(shared).Props.Checked || len(s.filteredSessions()) != 1 {
				t.Fatal("a project selection must stay on its device")
			}
			app.Advance(400 * time.Millisecond)
			app.Settle()
			app.Press(search + "-clear")
			app.WaitUntil(2*time.Second, func() bool { return app.Find(search).Text == "" })
			app.Type(search, "design")
			app.WaitFor(design+" >> text:design", time.Second)
			app.Find(design + " >> text:本机")
			if !phone {
				app.Hover(design)
				app.Advance(500 * time.Millisecond)
				app.WaitFor("id:group-info-card", time.Second)
				app.Find(`id:group-info-card >> text:"/work/design"`)
				app.HoverOut()
			}
			app.Press(design)
			if !app.Find(design).Props.Checked || len(s.filteredSessions()) != 2 {
				t.Fatal("changing the search lost the earlier selection")
			}
			app.Advance(400 * time.Millisecond)
			app.Settle()
			app.Press(search + "-clear")
			app.WaitUntil(2*time.Second, func() bool { return app.Find(search).Text == "" })
			app.Type(search, "no-such-project")
			app.WaitFor("text:没有匹配的项目", time.Second)
			assertSearchMessageCentered(t, app, "project-filter-empty", "没有匹配的项目")
			app.Screenshot(choose(phone, "project-filter-empty-phone", "project-filter-empty-desktop"))
			app.Advance(400 * time.Millisecond)
			app.Settle()
			app.Press(search + "-clear")
			app.WaitUntil(2*time.Second, func() bool { return app.Find(search).Text == "" })
			if phone && nsgotest.Target() == "" {
				env.KeyboardHeight = 300
				app.SetEnvironment(env)
			}
			app.Settle()
			app.Screenshot("project-filter-" + choose(phone, "phone-dark", "desktop-light"))
			if phone {
				app.Press("id:back-filter-menu-project")
			} else {
				app.Focus("id:filter-project-all")
				leaveFilterDimension(app, "project")
			}
			openFilterDimension(app, "device")
			app.Press("id:" + sessionFilterID("device", "remote"))
			if got := s.filteredSessions(); len(got) != 1 || str(got[0], "id") != "review" {
				t.Fatal("project and device filters must intersect")
			}
			if phone {
				app.Press("id:back-filter-menu-device")
			} else {
				leaveFilterDimension(app, "device")
			}
			app.Press("id:reset-session-filters")
			if s.filters.count() != 0 || len(s.filteredSessions()) != 25 {
				t.Fatal("reset did not restore the full directory")
			}
		})
	}
}
