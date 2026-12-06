package hubui

import (
	"fmt"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestWorkingSectionResizesFromTheBottom(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		return s.directory(cx)
	}, nsgotest.Size(340, 640), nsgotest.Environment(core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	const working = "id:working-section"
	bounds := func(id string) core.Bounds { return globalBounds(app.Find(id)) }
	atBottom := func() core.Bounds {
		t.Helper()
		box := bounds(working)
		if box.Origin.Y+box.Size.Height != bounds("id:sidebar-footer").Origin.Y {
			t.Fatal("Working did not meet the footer", box)
		}
		return box
	}
	first := s.sessions[0]
	agent := globalBounds(app.Find("id:platform-" + sessionRowID("working", first)).Parent.Children[2])
	chevron := bounds("id:working-disclosure")
	if chevron.Origin.X+chevron.Size.Width/2 != agent.Origin.X+agent.Size.Width/2 {
		t.Fatal("Working chevron and Agent icon are on different axes", chevron, agent)
	}
	if app.Exists("id:"+sessionRowID("all", first)) || app.Exists("id:section:recent") {
		t.Fatal("duplicated working session or obsolete heading")
	}
	one := atBottom()
	checkFade := func(top, bottom core.Points) {
		t.Helper()
		app.WaitUntil(time.Second, func() bool {
			return app.FindMounted("id:working-list-fade-top").Frame.Size.Height == top &&
				app.FindMounted("id:working-list-fade-bottom").Frame.Size.Height == bottom
		})
	}
	if app.FindMounted("id:session-list-fade-top").Frame.Size.Height != 0 || app.FindMounted("id:session-list-fade-bottom").Frame.Size.Height != 0 {
		t.Fatal("short session list has a visible edge fade")
	}
	const heading = "id:section:working"
	if nsgotest.Target() == "" {
		resting := app.Find(heading).Style
		app.Hover(heading)
		if !reflect.DeepEqual(app.Find(heading).Style, resting) {
			t.Fatal("pointer hover changed the Working heading's appearance")
		}
		app.HoverOut()
	}
	previewIcon := app.Find("id:working-disclosure").Drawing
	app.Press(heading)
	app.WaitUntil(time.Second, func() bool { return app.Find(heading).Props.Expanded })
	if reflect.DeepEqual(previewIcon, app.Find("id:working-disclosure").Drawing) || atBottom() != one {
		t.Fatal("toggling one working session should change the chevron and keep the row height")
	}
	app.Press(heading)
	second := s.sessions[1]
	app.Post(func() {
		second["status"] = "running"
		s.observeSessionActivity("remote", []Object{second})
		s.filtersChanged()
	})
	app.WaitUntil(time.Second, func() bool { return app.Find(heading).Props.Label == "工作中 · 2" })
	firstRow, secondRow := "id:"+sessionRowID("working", first), "id:"+sessionRowID("working", second)
	if atBottom() != one || !app.Exists(secondRow) || app.Exists(firstRow) {
		t.Fatal("collapsed Working should show only the most recently active session")
	}
	app.Press(heading)
	app.WaitFor(firstRow, time.Second)
	if !app.Exists(secondRow) || atBottom().Size.Height != one.Size.Height+workingRowHeight {
		t.Fatal("expanding two working sessions should show both rows")
	}
	app.Post(func() {
		for i := range 11 {
			s.sessions = append(s.sessions, Object{"id": fmt.Sprint(i), "title": fmt.Sprintf("Task %d", i), "deviceId": "local", "providerId": "pi", "status": "running", "recencyAt": 1000 - i})
		}
		s.observeSessionActivity("local", s.sessions[3:])
		s.filtersChanged()
	})
	app.WaitUntil(time.Second, func() bool { return app.Find("id:section:working").Props.Label == "工作中 · 13" })
	app.WaitUntil(time.Second, func() bool { return atBottom() == bounds("id:sidebar-session-area") })
	app.Press(heading)
	app.WaitUntil(time.Second, func() bool { return atBottom() == one })
	last := "id:" + sessionRowID("working", s.sessions[len(s.sessions)-1])
	if !app.Exists(secondRow) || app.Exists(firstRow) || app.Exists(last) {
		t.Fatal("collapsing a long working list should restore the one-row preview")
	}
	app.Screenshot("working-section-preview")
	app.Press("id:section:working")
	app.WaitUntil(time.Second, func() bool { return atBottom() == bounds("id:sidebar-session-area") })
	checkFade(0, 12)
	app.Scroll("id:working-list", 40)
	checkFade(12, 12)
	app.Scroll("id:working-list", app.Find("id:working-list").Content.Height)
	app.WaitFor(last, time.Second)
	// The virtual list measures its final rows as they enter the viewport.
	list := app.Find("id:working-list")
	if list.Offset.Y+list.Frame.Size.Height < list.Content.Height {
		app.Scroll("id:working-list", list.Content.Height)
	}
	checkFade(12, 0)
	app.Screenshot("working-section-expanded")
	app.Post(func() {
		for _, ss := range s.sessions {
			ss["status"] = "completed"
		}
		s.filtersChanged()
	})
	app.WaitUntil(time.Second, func() bool { return !app.Exists(working) })
	app.Find("id:" + sessionRowID("all", first))
	if bounds("id:session-list") != bounds("id:sidebar-session-area") {
		t.Fatal("empty Working left a gap")
	}
	app.Post(func() {
		first["status"] = "running"
		s.observeSessionActivity("local", []Object{first})
		s.filtersChanged()
	})
	app.WaitFor(heading, time.Second)
	if !app.Find(heading).Props.Expanded || atBottom() != one {
		t.Fatal("the next working session lost the selected expansion state")
	}
}

func TestProjectSortMenuOrdersBranchesAndSessions(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.grouping = groupProject
		s.sessions = []Object{
			{"id": "a1", "deviceId": "local", "providerId": "pi", "cwd": "/A", "createdAt": 10, "recencyAt": 90000},
			{"id": "a2", "deviceId": "local", "providerId": "pi", "cwd": "/A", "createdAt": 20, "recencyAt": 20000},
			{"id": "b", "deviceId": "local", "providerId": "pi", "cwd": "/B", "createdAt": 30},
			{"id": "unknown", "deviceId": "local", "providerId": "pi", "cwd": "/C"},
		}
		return s.directory(cx)
	}, nsgotest.Size(800, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	check := func(want ...string) {
		t.Helper()
		var ids []string
		for _, r := range s.directoryRows().browse {
			if r.Session != nil {
				ids = append(ids, str(r.Session, "id"))
			}
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("session order %v, want %v", ids, want)
		}
	}
	check("a1", "a2", "b", "unknown")
	previous := "activity"
	for _, choice := range []string{"newest", "oldest"} {
		openSessionFilters(app)
		app.Press("id:session-sorting")
		app.WaitFor("id:sort-"+previous, time.Second)
		if !app.Find("id:sort-" + previous).Props.Checked {
			t.Fatal("missing selected order", previous)
		}
		app.Press("id:sort-" + choice)
		app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-filter-panel") })
		if choice == "newest" {
			check("b", "a2", "a1", "unknown")
		} else {
			check("a1", "a2", "b", "unknown")
		}
		previous = choice
	}
}

func TestWorkingSessionsKeepProjectOrder(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.grouping = groupProject
		s.sessions = []Object{
			{"id": "latest", "deviceId": "local", "providerId": "pi", "cwd": "/A", "recencyAt": 90},
			{"id": "older", "deviceId": "local", "providerId": "pi", "cwd": "/A", "recencyAt": 10},
			{"id": "only", "deviceId": "local", "providerId": "pi", "cwd": "/B", "recencyAt": 80},
			{"id": "middle", "deviceId": "local", "providerId": "pi", "cwd": "/C", "recencyAt": 50},
		}
		for _, status := range []string{"idle", "running", "completed"} {
			s.sessions[0]["status"], s.sessions[2]["status"] = status, status
			s.observeSessionActivity("local", s.sessions)
			rows := s.directoryRows()
			var paths, leaves, working []string
			for _, row := range rows.browse {
				if row.Kind == "project" {
					paths = append(paths, row.Path)
				}
				if row.Session != nil {
					leaves = append(leaves, str(row.Session, "id"))
				}
			}
			for _, row := range rows.working {
				working = append(working, str(row.Session, "id"))
			}
			if !slices.Equal(paths, []string{"/A", "/B", "/C"}) {
				t.Fatalf("%s project order %v", status, paths)
			}
			order := s.sidebarProjectOrder()
			for i, path := range paths {
				if order[deviceProjectKey{"local", sessionProjectKey(Object{"deviceId": "local", "cwd": path})}] != i+1 {
					t.Fatalf("%s picker order %v", status, order)
				}
			}
			if status == "running" {
				if !slices.Equal(working, []string{"latest", "only"}) || !slices.Equal(leaves, []string{"older", "middle"}) {
					t.Fatalf("running rows %v, project rows %v", working, leaves)
				}
			} else if len(working) != 0 || !slices.Equal(leaves, []string{"latest", "older", "only", "middle"}) {
				t.Fatalf("%s rows %v, project rows %v", status, working, leaves)
			}
		}
		return core.View{}
	})
}

func TestUnifiedTreeIdentityGroupingAndStableOrder(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.devices = []Object{{"id": "local", "local": true, "connected": true}, {"id": "remote", "name": "Linux", "connected": true}, {"id": "offline", "connected": false}}
		s.sessions = []Object{
			{"deviceId": "local", "providerId": "codex-app", "id": "same", "title": "Local", "projectDir": "/mac/repo", "projectKey": "git:shared:.", "createdAt": 30, "recencyAt": 100000, "updatedAt": 100, "status": "running"},
			{"deviceId": "remote", "providerId": "codex-app", "id": "same", "title": "Remote", "projectDir": "/linux/repo", "projectKey": "git:shared:.", "createdAt": 20, "recencyAt": 200000, "updatedAt": 200, "status": "waiting"},
			{"deviceId": "remote", "providerId": "pi", "id": "third", "projectDir": "/linux/repo", "projectKey": "git:shared:.", "createdAt": 10, "recencyAt": 500000, "updatedAt": 500, "status": "idle"},
			{"deviceId": "offline", "providerId": "pi", "id": "old", "title": "Offline", "projectDir": "/linux/repo", "createdAt": 0, "recencyAt": 1000000, "updatedAt": 1000, "status": "running"},
		}
		s.observeSessionActivity("local", []Object{s.sessions[0]})
		s.pinned[sessionIdentity(s.sessions[0])] = 1
		check := func() {
			rows := s.directoryRows().browse
			counts := map[string]int{}
			ids := map[string]bool{}
			var all []string
			for _, r := range rows {
				if ids[r.ID] {
					t.Error("duplicate row identity", r.ID)
				}
				ids[r.ID] = true
				if r.Session != nil {
					counts[r.Section]++
					if r.Section == "all" {
						all = append(all, r.Title)
					}
				}
			}
			working := s.directoryRows().working
			if len(working) != 1 || working[0].Title != "Local" || counts["pinned"] != 0 || counts["all"] != 3 {
				t.Fatal("wrong membership", working, counts)
			}
			if all[0] != "Offline" {
				t.Fatal("activity ordering", all)
			}
		}
		check()
		root := s.sessionTree(uniqueSessions(s.sessions))
		if len(root) != 2 || root[0].Kind != "project" || root[1].Count != 3 || root[1].Target != "" {
			t.Error("project aggregation", root)
		}
		s.sessions[0]["updatedAt"] = 900 // activity cannot reorder All
		s.sessions[1]["updatedAt"] = 1000
		check()
		s.grouping = groupDevice
		root = s.sessionTree(uniqueSessions(s.sessions))
		if len(root) != 3 || root[0].Kind != "device" || root[0].Children[0].Kind != "project" {
			t.Fatal("device grouping")
		}
		s.grouping = groupAgent
		root = s.sessionTree(uniqueSessions(s.sessions))
		if root[0].Children[0].Kind != "agent" || root[0].Children[0].Children[0].Kind != "project" {
			t.Fatal("agent grouping")
		}
		// A shared path string is not enough to merge unrelated devices.
		a := copyObject(s.sessions[0])
		b := copyObject(a)
		delete(a, "projectKey")
		delete(b, "projectKey")
		b["deviceId"] = "remote"
		s.grouping = groupProject
		if len(s.sessionTree([]Object{a, b})) != 2 {
			t.Fatal("unrelated filesystem paths merged across devices")
		}
		return core.View{}
	})
}

func TestSidebarPreferencesPersistAndLiveStatusUpdates(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.devices = []Object{{"id": "local", "connected": true}}
		s.target = "local"
		ss := Object{"deviceId": "local", "providerId": "pi", "id": "one", "createdAt": 123, "status": "idle"}
		s.sessions = []Object{ss}
		s.selected = ss
		return button(cx, "save-sidebar", "Save", nil, "ghost", func() {
			s.togglePinned(ss)
			s.projectSort = sortOldestCreated
			s.setGrouping(groupAgent)
			s.collapsed["section:all"] = true
			s.collapsed["section:recent"] = true
			s.collapsed["section:pinned"] = true
			s.sidebarHidden.Set(true)
			s.saveSidebarPreferences()
			next := newState(cx, newDemoAPI())
			if next.projectSort != sortOldestCreated || next.grouping != groupAgent || next.pinned[sessionIdentity(ss)] == 0 || next.collapsed["section:all"] {
				t.Error("preferences not restored")
			}
			if !next.sidebarHidden.GetUntracked() {
				t.Error("sidebar visibility was not restored")
			}
			next.devices, next.sessions = s.devices, []Object{copyObject(ss)}
			next.sessions[0]["status"] = "running"
			if len(next.directoryRows().working) != 0 {
				t.Fatal("cached running status appeared before the host confirmed it")
			}
			next.observeSessionActivity("local", next.sessions)
			pinnedVisible := false
			for _, row := range next.directoryRows().browse {
				pinnedVisible = pinnedVisible || row.Section == "pinned" && !row.Header
			}
			if pinnedVisible || len(next.directoryRows().working) != 1 {
				t.Error("running pin should appear once in Working")
			}
			s.setTranscript(Object{"turns": []Object{{"id": "turn", "status": "inProgress"}}})
			if !s.sessionActive(s.sessions[0]) || sessionCreated(s.sessions[0]) != 123000 {
				t.Error("live status did not show running work or changed creation time")
			}
			s.setTranscript(Object{"turns": []Object{{"id": "turn", "status": "completed"}}})
			if s.sessionActive(s.sessions[0]) {
				t.Error("completed turn retained a running status")
			}
		})
	})
	app.Press("id:save-sidebar")
	app.Advance(time.Millisecond)
}

func projectGroups(sessions []Object) []*sessionTreeNode {
	return (&State{grouping: groupProject}).sessionTree(uniqueSessions(sessions))
}

func TestFlatListAndGroupedViewsSharePins(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.sessions[1]["title"] = "Review the remote project build and attachment downloads"
		return s.directory(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	id := sessionRowID("all", s.sessions[1])
	pin := sessionRowID("pinned", s.sessions[2])
	working := sessionRowID("working", s.sessions[0])
	check := func(flat bool) {
		t.Helper()
		if app.Exists("id:section:all") || app.Exists("id:section:pinned") || app.Exists("id:project-"+id) != flat {
			t.Fatal("incorrect view headings or project line")
		}
		pinned := globalBounds(app.Find("id:" + pin))
		row := globalBounds(app.Find("id:" + id))
		if pinned.Origin.Y+pinned.Size.Height >= row.Origin.Y {
			t.Fatal("pin did not precede regular sessions")
		}
		mark := globalBounds(app.Find("id:pinned-mark-" + pin))
		title := globalBounds(app.Find("id:" + pin + " >> text:" + str(s.sessions[2], "title")))
		if mark.Origin.X+mark.Size.Width > title.Origin.X || mark.Origin.Y < title.Origin.Y || mark.Origin.Y+mark.Size.Height > title.Origin.Y+title.Size.Height {
			t.Fatal("pin must sit immediately before the session title", mark, title)
		}
		for _, card := range []struct {
			id      string
			session Object
		}{{pin, s.sessions[2]}, {working, s.sessions[0]}} {
			project := globalBounds(app.Find("id:project-" + card.id + " >> text:" + projectDirectory(card.session).Title))
			title := globalBounds(app.Find("id:" + card.id + " >> text:" + str(card.session, "title")))
			device := globalBounds(app.Find("id:platform-" + card.id))
			if project.Origin.Y+project.Size.Height > title.Origin.Y || title.Origin.Y+title.Size.Height > device.Origin.Y {
				t.Fatal("standalone card should show project, title and device on successive lines", card.id, project, title, device)
			}
		}
	}
	check(true)
	project := globalBounds(app.Find("id:project-" + id))
	title := globalBounds(app.Find("id:" + id + " >> text:Review the remote project build and attachment downloads"))
	status := globalBounds(app.Find("id:status-" + id))
	if title.Origin.Y <= project.Origin.Y || status.Origin.Y >= title.Origin.Y || title.Origin.X+title.Size.Width <= status.Origin.X {
		t.Fatal("flat title is not using the row below the status")
	}
	app.Screenshot("sidebar-flat-sessions")
	for _, view := range []string{groupProject, groupDevice, groupAgent, groupFlat} {
		openSessionFilters(app)
		app.Press("id:session-grouping")
		app.Press("id:group-" + view)
		app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-filter-panel") })
		check(view == groupFlat)
		if view == groupProject {
			app.Screenshot("sidebar-grouped-standalone-cards")
		}
	}
}

func TestListViewPreferenceMigration(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		for _, tc := range []struct{ stored, want string }{
			{`{"grouping":"project","pinned":{"x":2}}`, groupFlat},
			{`{"grouping":"device","pinned":{"x":2}}`, groupDevice},
			{`{"view":"project","pinned":{"x":2}}`, groupProject},
		} {
			if err := cx.Storage().SetItem("session-sidebar", tc.stored); err != nil {
				t.Fatal(err)
			}
			s := newState(cx, newDemoAPI())
			if s.grouping != tc.want || s.pinned["x"] != 2 {
				t.Fatal("lost migrated preference", tc.stored, s.grouping)
			}
		}
		return core.View{}
	})
}
