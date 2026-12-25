package hubui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCollapsedGroupsCarryUnreadToVisibleParent(t *testing.T) {
	var s *State
	var groups []directoryRow
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.grouping = groupAgent
		s.sessions[0]["status"] = "idle"
		s.unreadSessions[activityIdentity(s.sessions[0])] = true
		for _, r := range s.directoryRows().browse {
			if r.Header && r.Target == "local" && r.Kind != "section" {
				groups = append(groups, r)
			}
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 1100), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	if len(groups) != 3 {
		t.Fatalf("expected device, Agent, project: %v", groups)
	}
	if searchX, groupX := globalBounds(app.Find("id:session-search-icon")).Origin.X, globalBounds(app.Find("id:"+groups[0].ID+"-icon")).Origin.X; searchX != groupX {
		t.Fatalf("search icon starts at %v, top-level group starts at %v", searchX, groupX)
	}
	for _, group := range groups {
		if app.Exists("id:unread-" + group.ID) {
			t.Fatal("expanded parent duplicates the child's dot")
		}
	}
	for i := len(groups) - 1; i >= 0; i-- {
		app.Press("id:" + groups[i].ID)
		app.WaitFor("id:unread-"+groups[i].ID, time.Second)
		if i+1 < len(groups) && app.Exists("id:unread-"+groups[i+1].ID) {
			t.Fatal("hidden descendant retains a visible dot")
		}
	}
	for _, group := range groups {
		app.WaitFor("id:unread-"+group.ID, time.Second)
		app.Press("id:" + group.ID)
	}
	row := sessionRowID("all", s.sessions[0])
	app.WaitFor("id:unread-"+row, time.Second)
	app.Press("id:" + row)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:unread-" + row) })
	app.Post(func() {
		s.cx.Post(func() {
			s.unreadSessions[activityIdentity(s.sessions[2])] = true

			s.saveSidebarPreferences()
		})
	})
	app.WaitFor("id:unread-"+sessionRowID("pinned", s.sessions[2]), time.Second)
	if app.Exists("id:unread-section:all") {
		t.Fatal("pin leaked unread into another section")
	}
}

func TestCollapsedUnreadRespectsFiltersAndGrouping(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.sessions[0]["status"] = "idle"
		s.unreadSessions[activityIdentity(s.sessions[0])] = true
		for _, grouping := range []string{groupProject, groupDevice, groupAgent} {
			s.grouping = grouping
			s.filters = sessionFilters{Devices: map[string]bool{"remote": true}}
			for _, row := range s.directoryRows().browse {
				if row.Unread {
					t.Fatal("filtered session contributed unread", grouping, row)
				}
			}
			s.filters = sessionFilters{}
			found := false
			for _, row := range s.directoryRows().browse {
				found = found || row.Kind == "project" && row.Unread
			}
			if !found {
				t.Fatal("project lost unread", grouping)
			}
		}
		return core.View{}
	})
}

type projectCreationAPI struct {
	*staticWorkspaceAPI
	writes chan questionSubmission
}

func (f *projectCreationAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.call" || str(r, "method") != "create" {
		return f.staticWorkspaceAPI.Call(ctx, method, p, target, r)
	}
	w := questionSubmission{target: target, request: r, result: make(chan error, 1)}
	select {
	case f.writes <- w:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case err := <-w.result:
		row := Object{"id": "created", "providerId": str(r, "provider"), "cwd": str(object(r["options"]), "cwd"), "title": "Created fixture"}
		if id := str(object(r["options"]), "projectId"); id != "" {
			row["project"], row["projectAssigned"] = Object{"id": id}, true
		}
		return row, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestProjectChoicesFollowSidebarOrder(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.sessions = []Object{
			{"id": "a", "deviceId": "local", "providerId": "pi", "cwd": "/local/alpha", "createdAt": 60},
			{"id": "b", "deviceId": "remote", "providerId": "codex-app", "cwd": "/remote/beta", "createdAt": 40},
			{"id": "z", "deviceId": "remote", "providerId": "pi", "cwd": "/remote/zulu", "projectKey": "shared", "createdAt": 90},
			{"id": "c", "deviceId": "remote", "providerId": "pi", "cwd": "/remote/cedar", "createdAt": 20},
			{"id": "clone", "deviceId": "local", "providerId": "codex-app", "cwd": "/local/zulu", "projectKey": "shared", "createdAt": 10},
			{"id": "pin", "deviceId": "local", "providerId": "pi", "cwd": "/local/alpha", "createdAt": 500},
		}
		s.pinned[sessionIdentity(s.sessions[len(s.sessions)-1])] = 1
		s.collapsed["section:all"] = true
		registered := map[string][]Object{"remote": {{"root": "/remote/000-extra"}}}
		for _, tc := range []struct {
			grouping string
			paths    []string
		}{
			{groupProject, []string{"/local/zulu", "/remote/zulu", "/local/alpha", "/remote/beta", "/remote/cedar"}},
			{groupDevice, []string{"/remote/zulu", "/remote/beta", "/remote/cedar", "/local/alpha", "/local/zulu"}},
			{groupAgent, []string{"/remote/zulu", "/remote/cedar", "/remote/beta", "/local/alpha", "/local/zulu"}},
		} {
			s.grouping = tc.grouping
			choices := s.projectChoices(nil, registered, s.sidebarProjectOrder())
			var paths []string
			for _, loc := range choices {
				paths = append(paths, loc.Path)
			}
			if len(paths) != 6 {
				t.Fatalf("%s expected one row per device and project: %v", tc.grouping, paths)
			}
			if paths[len(paths)-1] != "/remote/000-extra" {
				t.Fatal("registered-only project displaced a sidebar project", paths)
			}
			paths = paths[:len(paths)-1]
			if !slices.Equal(paths, tc.paths) {
				t.Errorf("%s project order = %v, want %v", tc.grouping, paths, tc.paths)
			}
		}
		return core.View{}
	})
}

func TestProjectPickerMergesCheckoutsPerDevice(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.sessions = []Object{
			{"id": "one", "deviceId": "local", "providerId": "pi", "projectKey": "git:example", "cwd": "/repo", "recencyAt": 10},
			{"id": "two", "deviceId": "local", "providerId": "codex-app", "projectKey": "git:example", "cwd": "/checkout", "recencyAt": 20},
			{"id": "three", "deviceId": "local", "providerId": "pi", "cwd": "/checkout", "recencyAt": 30},
			{"id": "four", "deviceId": "remote", "providerId": "pi", "projectKey": "git:example", "cwd": "/checkout"},
		}
		registered := map[string][]Object{"local": {{"providerId": "codex-app", "id": "project", "nativeCreateId": "project", "root": "/checkout", "name": "Example"}}}
		choices := s.projectChoices(nil, registered, s.sidebarProjectOrder())
		if len(choices) != 2 {
			t.Fatalf("expected one choice on each device, got %d", len(choices))
		}
		for _, c := range choices {
			if c.Target == "local" && (c.Path != "/checkout" || c.Title != "Example" || c.Count != 3 || len(c.Directories) != 2 || c.multiRoot || c.nativeIDs["/checkout"]["codex-app"] != "project") {
				t.Fatalf("unexpected local checkout or native assignment: %+v", c)
			}
		}
		return core.View{}
	})
}

func TestNativeProjectChoicesKeepAssignmentAndRoots(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		for _, agent := range s.workspaces["local"].providers {
			if str(agent, "id") == "codex-app" {
				object(agent["capabilities"])["projectCreate"] = true
			}
		}
		pr := Object{"id": "game", "name": "Game", "root": "/game", "roots": []string{"/game", "/assets"}}
		ss := Object{"id": "one", "deviceId": "local", "providerId": "codex-app", "cwd": "/game", "projectAssigned": true, "project": pr}
		other := copyObject(ss)
		other["id"] = "two"
		other["project"] = Object{"id": "review", "name": "Review", "roots": []string{"/game", "/docs"}}
		s.sessions = []Object{ss, other}
		scoped := s.projectChoices(&directoryRow{Target: "local", Provider: "codex-app", Project: sessionProjectKey(ss)}, nil, nil)
		if len(scoped) != 1 || scoped[0].Project != sessionProjectKey(ss) || scoped[0].Path != "/game" || len(scoped[0].Directories) != 2 {
			t.Fatal("expected a single multi-root project", scoped)
		}
		choices := s.projectChoices(nil, nil, nil)
		if len(choices) != 2 || choices[0].ID == choices[1].ID {
			t.Fatal("distinct native projects sharing a directory must have separate rows", choices)
		}
		loc := scoped[0]
		native := loc.nativeIDs[projectPath(loc.Path)]
		d := s.newProjectDraft(projectLocation{Target: loc.Target, Provider: "pi", Title: loc.Title, Path: loc.Path, NativeProjects: native}, "/game", "/assets")
		s.selected = d
		draft := s.projectDraft(d)
		if draft.nativeProjectID() != "" {
			t.Fatal("Pi received a Codex project ID")
		}
		s.selectProjectAgent(draft, "codex-app")
		if draft.nativeProjectID() != "game" || sessionProjectKey(s.selected) != sessionProjectKey(ss) {
			t.Fatal("switching to the owner lost the native project")
		}

		return core.View{}
	})
}

func TestProjectCreateUsesDevicePathsAndRecovers(t *testing.T) {
	var s *State
	var project directoryRow
	f := &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 4)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		s.grouping = groupProject
		s.sessions[0]["status"] = "idle"
		s.sessions[0]["projectDir"] = "/local/reign"
		s.sessions[1]["projectDir"] = `C:\work\reign`
		s.sessions[1]["providerId"] = "pi"
		s.sessions[1]["gitInfo"] = Object{"repository": "github.com/team/reign"}
		for _, r := range s.directoryRows().browse {
			if r.Kind == "project" {
				project = r
				break
			}
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Type("id:chat-input", "保留当前草稿")
	if nsgotest.Target() == "macos" {
		app.Focus("id:" + project.ID)
	} else {
		app.Hover("id:" + project.ID)
	}
	app.WaitUntil(time.Second, func() bool { return app.Find("id:actions-"+project.ID).Style.Opacity > .5 })
	if nsgotest.Target() == "macos" {
		app.Focus("id:create-" + project.ID)
	} else {
		app.Hover("id:create-" + project.ID)
	}
	app.Advance(500 * time.Millisecond)
	app.WaitFor("text:新建会话", time.Second)
	if app.Find("id:create-"+project.ID).Style.Background != 0 || app.Exists("id:group-info-card") {
		t.Fatal("project action has a filled tile or overlapping information panel")
	}
	app.Screenshot("project-create-hover")
	if nsgotest.Target() != "macos" {
		app.Press("id:create-" + project.ID)
	} else {
		app.RightClick("id:" + project.ID)
		app.Press("id:project-create-action")
	}
	remoteProject := "id:" + (deviceProjectKey{"remote", sessionProjectKey(s.sessions[1])}).rowID()
	app.WaitFor(remoteProject, time.Second)
	if app.Find("id:dialog-create").Props.Label != "新建会话" || app.Find("id:project-search").Style.BorderWidth != 0 || app.Exists("id:dialog-create >> role:header") {
		t.Fatal("project picker should open with a borderless search and an accessible dialog name")
	}
	app.WaitUntil(time.Second, func() bool { return app.Find("id:project-search").Focused })
	row := app.Find(remoteProject)
	if len(row.Children) != 2 || row.Children[0].Text != "reign" {
		t.Fatal("project row should contain the project name and a single metadata row")
	}
	metadata := row.Children[1].Children
	if len(metadata) != 2 || metadata[1].Text != `Linux Studio · C:\work\reign` {
		t.Fatal("expected only the device icon and the device/path caption")
	}
	if app.Exists("id:dialog-create-close") || globalBounds(app.Find("id:project-search-icon")).Origin.X != globalBounds(row.Children[0]).Origin.X {
		t.Fatal("the picker should start at the project list inset and omit the close button")
	}
	app.Screenshot("project-picker-search")
	app.Post(func() { s.setAppearance("dark") })
	app.Settle()
	if nsgotest.Target() != "macos" {
		app.HoverAt("id:project-search", core.Point{X: 17, Y: 16})
		app.WaitUntil(time.Second, func() bool { return app.Find("id:project-search-surface").Style.Background != 0 })
	}
	app.Screenshot("project-picker-search-dark")
	if nsgotest.Target() == "macos" {
		app.Focus(remoteProject)
	} else {
		app.Hover(remoteProject)
	}
	app.Advance(500 * time.Millisecond)
	app.WaitFor("id:group-info-card", time.Second)
	app.Find(`id:group-info-card >> text:C:\work\reign`)
	if len(f.writes) != 0 {
		t.Fatal("previewing a project created a session")
	}
	app.Screenshot("project-picker-paths")
	if s.collapsed[project.Group] || str(s.selected, "id") != "design" {
		t.Fatal("opening project changed selection")
	}
	app.Press("id:project-picker-filters")
	openFilterDimension(app, "device")
	app.Press("id:" + sessionFilterID("device", "remote"))
	leaveFilterDimension(app, "device")
	openFilterDimension(app, "agent")
	app.Press("id:" + sessionFilterID("agent", "pi"))
	leaveFilterDimension(app, "agent")
	closeSectionFilters(app)
	if app.Exists("id:"+(deviceProjectKey{"local", sessionProjectKey(s.sessions[0])}).rowID()) || s.filters.count() != 0 {
		t.Fatal("creation did not independently filter the device and Agent")
	}
	app.Type("id:project-search", "no-matching-project")
	app.WaitUntil(time.Second, func() bool { return !app.Exists(remoteProject) })
	assertSearchMessageCentered(t, app, "project-search-results", "没有匹配的项目")
	app.Screenshot("project-search-empty-dark")
	app.Press("id:project-search-clear")
	app.WaitFor(remoteProject, time.Second)
	if app.Exists("id:project-search-clear") || app.Exists("id:"+(deviceProjectKey{"local", sessionProjectKey(s.sessions[0])}).rowID()) {
		t.Fatal("clearing project search should retain the active filters")
	}
	app.Type("id:project-search", "REIGN")
	app.Screenshot("project-create-remote-directory")
	app.Press(remoteProject)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	if len(f.writes) != 0 || s.projectDraft(s.selected) == nil {
		t.Fatal("project selection must only open a draft")
	}
	app.Find("id:start-composer >> id:composer-card")
	app.Find("text:想在 reign 中做点什么？")
	if app.Exists("id:chat-message-list") {
		t.Fatal("new sidebar project displayed an empty transcript")
	}
	app.Screenshot("new-session-selected-project")
	input := app.Find("id:chat-input")
	card := globalBounds(app.Find("id:composer-card"))
	app.Type("id:chat-input", "first message")
	app.Press("id:model-selector")
	if app.Find("id:chat-input").ID != input.ID || globalBounds(app.Find("id:composer-card")) != card {
		t.Fatal("opening the model picker moved the project composer")
	}
	if !app.Find("id:project-agent-pi").Props.Selected {
		t.Fatal("the Agent filter did not set the initial draft Agent")
	}
	app.Press("id:project-agent-codex-app")
	app.Key("Escape")
	app.WaitUntil(time.Second, func() bool { return s.sessionAgent(s.selected) == "codex-app" })
	if app.Exists("id:dialog-switch-agent") || s.switchSelection != nil {
		t.Fatal("new session asked for confirmation")
	}
	if len(f.writes) != 0 || app.Find("id:chat-input").Text != "first message" {
		t.Fatal("switching Agents changed the draft or issued a host create")
	}

	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	w := <-f.writes
	if w.target != "remote" || str(w.request, "provider") != "codex-app" || str(object(w.request["options"]), "cwd") != `C:\work\reign` {
		t.Fatal("creation used another device's Agent/path", w.target, w.request)
	}
	app.Post(func() { s.send("send") })
	if !app.Find("id:send-message").Props.Disabled || len(f.writes) > 0 {
		t.Fatal("duplicate create")
	}
	w.result <- errors.New("Fixture rejected before creation")
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:send-message").Props.Disabled })
	if app.Find("id:chat-input").Text != "first message" || s.drafts["local|pi|design"].Text != "保留当前草稿" {
		t.Fatal("failed creation lost draft")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	(<-f.writes).result <- nil
	app.WaitUntil(time.Second, func() bool { return str(s.selected, "id") == "created" })
	app.Press("id:new-session")
	app.WaitFor("id:project-search", time.Second)
	if app.Find("id:project-search").Text != "" {
		t.Fatal("global creation retained old project context")
	}
	app.Type("id:project-search", "reign")
	app.Key("Escape")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	app.Press("id:new-session")
	app.WaitFor("id:project-search", time.Second)
	app.PressAt("id:dialog-create", core.Point{X: 8, Y: -12})
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
}

func TestProjectCreateTouchAndOfflineScope(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless fixture supplies finger input")
	}
	var s *State
	var project directoryRow
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.grouping = groupAgent
		for _, r := range s.directoryRows().browse {
			if r.Kind == "project" && r.Target == "remote" {
				project = r
				break
			}
		}
		s.devices[1]["connected"] = false
		return core.View{Style: fill, Children: []core.Node{s.directory(cx), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	if app.Exists("id:create-" + project.ID) {
		t.Fatal("touch shows hover-only action")
	}
	app.LongPress("id:" + project.ID)
	app.WaitFor("id:project-create-action", time.Second)
	app.Press("id:project-create-action")
	app.WaitFor("id:project-search", time.Second)
	if s.collapsed[project.Group] || app.Exists("id:project-choices") {
		t.Fatal("offline project fell back to an unrelated device/path")
	}
	app.PressAt("id:dialog-create", core.Point{X: 8, Y: -12})
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	app.Post(func() {
		s.devices[1]["connected"] = true
		s.openSessionCreation(nil)
	})
	remoteID := (deviceProjectKey{"remote", sessionProjectKey(s.sessions[1])}).rowID()
	localProject := "id:" + (deviceProjectKey{"local", sessionProjectKey(s.sessions[0])}).rowID()
	app.WaitFor(localProject, time.Second)
	longPath := app.Find(localProject).Children[1].Children[1]
	if longPath.Text != "本机 · "+str(s.sessions[0], "cwd") || globalBounds(longPath).Size.Height <= longPath.TextStyle.LineHeight {
		t.Fatal("the full project path should wrap on a narrow screen")
	}
	app.ScrollTo("id:project-choices", core.Point{})
	app.WaitFor("id:"+remoteID, time.Second)
	app.LongPress("id:" + remoteID)
	app.WaitFor("id:project-info-device >> text:Linux Studio", time.Second)
	app.Find(`id:group-info-card >> text:"/srv/reign"`)
	if app.Exists("id:create-session-confirm-loading") {
		t.Fatal("holding a project should only open its details")
	}
}

type folderPickerAPI struct {
	*projectCreationAPI
	folderCreated bool
	project       Object
	loadedNext    atomic.Bool
}

func (f *folderPickerAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && target == "remote" {
		switch str(r, "method") {
		case "projects":
			if str(r, "provider") == "codex-app" && f.project != nil {
				return []Object{f.project}, nil
			}
			return []Object{}, nil
		case "project.save":
			opts := object(r["params"])
			roots := projectRoots(Object{"project": opts})
			f.project = Object{"id": "native-project", "name": cmp.Or(str(opts, "name"), projectDirectory(Object{"cwd": roots[0]}).Title), "root": roots[0], "roots": roots}
			return f.project, nil
		case "project.read", "project.sync":
			pr := copyObject(f.project)
			if str(r, "provider") == "pi" {
				pr["id"] = "pi-project"
			}
			return pr, nil
		}
	}
	if method == "client.call" && str(r, "provider") == "codex-app" && target == "remote" {
		const home = "/fixture/home"
		opts := object(r["params"])
		path := str(opts, "path")
		switch str(r, "method") {
		case "directory.list":
			path = strings.TrimSuffix(path, "/")
			switch path {
			case "/fixture/many":
				if str(r, "cursor") == "next" {
					f.loadedNext.Store(true)
					return Object{"path": path, "folders": []Object{{"name": "z", "path": path + "/z"}}}, nil
				}
				dirs := []Object{}
				for i := 0; i < 72; i++ {
					name := fmt.Sprintf("folder-%02d", i)
					dirs = append(dirs, Object{"name": name, "path": path + "/" + name})
				}
				return Object{"path": path, "folders": dirs, "nextCursor": "next"}, nil
			case "", home:
				var folders []Object
				for _, name := range []string{"bin", "Public", "Library", "Workbuddy", "work", "Documents"} {
					folders = append(folders, Object{"name": name, "path": home + "/" + name})
				}
				return Object{"path": home, "parent": "/fixture", "folders": folders}, nil
			case home + "/work":
				return Object{"path": path, "parent": home}, nil
			case home + "/work/new":
				if f.folderCreated {
					return Object{"path": path, "parent": home + "/work"}, nil
				}
			}
			return nil, errors.New("fixture folder not found")
		case "directory.create":
			if path != home+"/work" || str(opts, "name") != "new" {
				return nil, errors.New("wrong folder")
			}
			f.folderCreated = true
			return Object{"path": home + "/work/new"}, nil
		}
	}
	return f.projectCreationAPI.Call(ctx, method, p, target, r)
}

func TestNewProjectBrowsesAndCreatesOnSelectedHost(t *testing.T) {
	f := &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 1)}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		for _, w := range s.workspaces {
			for _, a := range w.providers {
				object(a["capabilities"])["projectManage"] = true
			}
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Press("id:new-session")
	app.Press("id:choose-other-folder")
	if app.Exists("id:new-session-cwd") {
		t.Fatal("browsing before host selection")
	}
	assertProjectFieldAlignment(t, app)
	app.Screenshot("project-editor-empty")
	app.Press("id:project-change-device")
	app.Press("id:project-device-remote")
	app.Press("id:project-add-folder")
	child := "id:" + sessionFilterID("folder", "/fixture/home/work")
	app.WaitFor(child, time.Second)
	field := "id:new-session-cwd"
	replace := func(text string) {
		app.Clear(field)
		app.Type(field, text)
	}
	replace("~/B")
	for _, name := range []string{"bin", "Library", "Public", "Workbuddy"} {
		app.WaitFor("id:"+sessionFilterID("folder", "/fixture/home/"+name), time.Second)
	}
	if app.Exists(child) || !app.Find("id:folder-use").Props.Disabled {
		t.Fatal("a substring query includes an unrelated folder or can be confirmed")
	}
	app.Screenshot("folder-browser-filter")
	result := func(name string) string { return "id:" + sessionFilterID("folder", "/fixture/home/"+name) }
	app.Key("down")
	app.WaitUntil(time.Second, func() bool { return app.Find(result("Library")).Props.Selected })
	app.Key("down")
	app.WaitUntil(time.Second, func() bool { return app.Find(result("Public")).Props.Selected })
	app.Key("up")
	app.WaitUntil(time.Second, func() bool { return app.Find(result("Library")).Props.Selected })
	replace("~/work")
	app.Key("Enter")
	if !app.Exists(field) || !app.Find("id:folder-use").Props.Disabled {
		t.Fatal("exact name was confirmed without its trailing separator")
	}
	app.Key("down")
	app.Key("down")
	app.WaitUntil(time.Second, func() bool { return app.Find(child).Props.Selected })
	app.Key("Enter")
	app.WaitUntil(time.Second, func() bool {
		return app.Find(field).Focused && app.Find(field).Text == "~/work/" && !app.Find("id:folder-new").Props.Disabled
	})
	replace("/fixture/many/")
	app.WaitFor("id:"+sessionFilterID("folder", "/fixture/many/folder-00"), time.Second)
	app.Scroll("id:folder-list", 5000)
	app.WaitUntil(time.Second, f.loadedNext.Load)
	replace("~/")
	app.WaitFor(child, time.Second)
	replace("/fixture/many/z")
	app.WaitFor("id:"+sessionFilterID("folder", "/fixture/many/z"), time.Second)
	if !app.Find("id:folder-use").Props.Disabled {
		t.Fatal("a match from a later page confirmed its parent")
	}
	replace("~/missing/")
	app.WaitFor("id:folder-retry", time.Second)
	if !app.Find("id:folder-use").Props.Disabled {
		t.Fatal("missing directory can be added")
	}
	replace("/fixture/home/work/")
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:folder-new").Props.Disabled })
	app.Press("id:folder-new")
	app.Type("id:folder-name", "new")
	app.Press("id:folder-create")
	app.WaitUntil(time.Second, func() bool {
		return app.Find("id:new-session-cwd").Text == "/fixture/home/work/new/" && !app.Find("id:folder-use").Props.Disabled
	})
	app.Press("id:folder-use")
	app.Press("id:project-add-folder")
	app.WaitFor(child, time.Second)
	app.WaitUntil(time.Second, func() bool { return app.Find(field).Focused })
	app.Key("Enter")
	app.WaitFor("id:project-name", time.Second)
	app.Press("id:project-change-device")
	app.Press("id:project-device-local")
	if !app.Find("id:create-session-confirm").Props.Disabled {
		t.Fatal("a different host inherited the roots")
	}
	app.Press("id:project-change-device")
	app.Press("id:project-device-remote")
	app.Press("id:primary-" + sessionFilterID("root", "/fixture/home"))
	app.Screenshot("remote-project-folder")
	app.Press("id:primary-" + sessionFilterID("root", "/fixture/home/work/new"))
	app.Press("id:create-session-confirm")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	if len(f.writes) != 0 {
		t.Fatal("created before first message")
	}
	app.Type("id:chat-input", "fixture")
	app.Press("id:model-selector")
	app.WaitFor("id:project-agent-pi", time.Second)
	if !app.Find("id:project-agent-codex-app").Props.Selected || !app.Find("id:project-agent-claude-code").Props.Disabled {
		t.Fatal("unexpected draft Agent availability")
	}
	app.Press("id:project-agent-pi")
	app.Key("Escape")
	app.WaitUntil(time.Second, func() bool { return s.sessionAgent(s.selected) == "pi" })
	if app.Exists("id:dialog-switch-agent") || s.switchSelection != nil {
		t.Fatal("new session asked for confirmation")
	}
	if app.Find("id:chat-input").Text != "fixture" || len(f.writes) != 0 {
		t.Fatal("switching Agent consumed draft")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	w := <-f.writes
	if w.target != "remote" || str(w.request, "provider") != "pi" || str(object(w.request["options"]), "cwd") != "/fixture/home/work/new" || str(object(w.request["options"]), "projectId") != "pi-project" {
		t.Fatal("incorrect host path", w)
	}
	w.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
}

func TestRegisteredProjectSelectionPhone(t *testing.T)   { checkRegisteredProjectSelection(t, true) }
func TestRegisteredProjectSelectionDesktop(t *testing.T) { checkRegisteredProjectSelection(t, false) }

func checkRegisteredProjectSelection(t *testing.T, phone bool) {
	t.Helper()
	size := nsgotest.Size(1024, 800)
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	if phone {
		size = nsgotest.Size(360, 720)
		env = core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
	}

	path := "/device/source/very-long-repository-name/mobile-app/checkout"
	project := Object{"id": "native-project", "name": "Mobile workspace", "root": path, "roots": []string{path, "/fixture/home/work"}}
	f := &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 1)}, project: project}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		s.setAppearance(choose(phone, "dark", "light"))
		for _, a := range s.workspaces["remote"].providers {
			if str(a, "id") == "codex-app" {
				caps := object(a["capabilities"])
				caps["projectManage"], caps["projectCreate"], caps["projectList"] = true, true, true
			}
		}
		s.openSessionCreation(nil)
		return s.workspaceView(cx)
	}, size, nsgotest.Environment(env))
	ss := Object{"deviceId": "remote", "providerId": "codex-app", "projectAssigned": true, "project": project, "cwd": path}
	rowID := (deviceProjectKey{"remote", sessionProjectKey(ss)}).rowID()
	app.WaitFor("id:"+rowID, time.Second)
	if app.Exists("id:edit-" + rowID) {
		t.Fatal("the project picker should only offer selection")
	}
	app.Find("id:choose-other-folder")
	app.Advance(350 * time.Millisecond)
	app.Screenshot(choose(phone, "project-selection-phone-dark", "project-selection-desktop-light"))
	app.Press("id:" + rowID)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	d := s.projectDraft(s.selected)
	if d == nil || d.ProjectID != "native-project" || d.ProjectAgent != "codex-app" || d.Path != path || len(d.ProjectRoots) != 2 || d.ProjectRoots[1] != "/fixture/home/work" || len(f.writes) != 0 {
		t.Fatal("selecting an existing project should open a draft with its original ownership and directories")
	}
}

func TestNewProjectPhoneKeepsPrimaryAfterRemoval(t *testing.T) {
	f := &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 1)}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.api = f
		s.setAppearance("dark")
		for _, a := range s.workspaces["remote"].providers {
			if str(a, "id") == "codex-app" {
				object(a["capabilities"])["projectManage"] = true
			}
		}
		s.openSessionCreation(nil)
		return s.workspaceView(cx)
	}, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.Press("id:choose-other-folder")
	app.WaitFor("id:project-name", time.Second)
	assertProjectFieldAlignment(t, app)
	app.Screenshot("project-editor-phone-dark")
	app.Press("id:project-add-folder")
	app.WaitFor("id:"+sessionFilterID("folder", "/fixture/home/Library"), time.Second)
	app.Clear("id:new-session-cwd")
	app.Type("id:new-session-cwd", "~/b")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:" + sessionFilterID("folder", "/fixture/home/work")) })
	app.Screenshot("folder-browser-phone-filter")
	app.Press("id:back-to-projects")
	app.WaitFor("id:project-name", time.Second)
	const path = "/fixture/home"
	for _, root := range []string{path, path + "/work"} {
		app.Press("id:project-add-folder")
		app.WaitFor("id:"+sessionFilterID("folder", path+"/work"), time.Second)
		if root != path {
			app.Press("id:" + sessionFilterID("folder", root))
		}
		app.WaitUntil(time.Second, func() bool {
			return !app.Find("id:folder-use").Props.Disabled
		})
		app.Press("id:folder-use")
		app.WaitFor("id:project-name", time.Second)
	}
	app.Press("id:name-" + sessionFilterID("root", path))
	if app.Find("id:path-"+sessionFilterID("root", path)).Text != path {
		t.Fatal("incomplete folder path")
	}
	app.Press("id:remove-" + sessionFilterID("root", path))
	app.Press("id:create-session-confirm")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-create") })
	if str(f.project, "root") != "/fixture/home/work" || str(f.project, "name") != "work" || len(projectRoots(Object{"project": f.project})) != 1 {
		t.Fatal("first remaining folder should become the new project's primary folder")
	}
}

func assertProjectFieldAlignment(t *testing.T, app *nsgotest.App) {
	t.Helper()
	name := globalBounds(app.Find("id:project-name"))
	device := globalBounds(app.Find("id:project-change-device"))
	if name.Origin.X != device.Origin.X || name.Size != device.Size || name.Size.Height < 40 || name.Origin.Y+name.Size.Height >= device.Origin.Y {
		t.Fatalf("name and device fields: %v, %v", name, device)
	}
}

func TestFolderQueryUsesRemoteSeparators(t *testing.T) {
	for _, tc := range []struct {
		input, home, parent, leaf string
		windows                   bool
	}{
		{"~/b", "/home/u", "", "b", false},
		{"~/Public/", "/home/u", "/home/u/Public/", "", false},
		{"/", "/home/u", "/", "", false},
		{"/tmp/a\\b", "/home/u", "/tmp/", "a\\b", false},
		{"~\\src\\", "C:\\Users\\me", "C:\\Users\\me\\src\\", "", true},
		{"D:/Work/books", "C:\\Users\\me", "D:\\Work\\", "books", true},
		{"D:\\", "C:\\Users\\me", "D:\\", "", true},
		{"\\\\server\\share\\music", "C:\\Users\\me", "\\\\server\\share\\", "music", true},
	} {
		dir, q := folderQuery(tc.input, tc.home, tc.windows)
		if dir != tc.parent || q != tc.leaf {
			t.Errorf("%q: got parent %q, leaf %q", tc.input, dir, q)
		}
	}
}
