package hubui

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type projectEditAPI struct {
	*folderPickerAPI
	reads, saves           atomic.Int32
	rejectRead, rejectSave atomic.Bool
	listings               atomic.Int32
	registered             []Object
}

func (f *projectEditAPI) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if method == "client.call" {
		switch str(r, "method") {
		case "projects":
			f.listings.Add(1)
			if target != "remote" || str(r, "provider") != "codex-app" {
				return nil, errors.New("unexpected project lookup")
			}
			return f.registered, nil
		case "project.read", "project.save":
			if target != "remote" || str(r, "provider") != "codex-app" || str(object(r["params"]), "id") != "native-project" {
				return nil, errors.New("wrong project owner")
			}
			if str(r, "method") == "project.read" {
				f.reads.Add(1)
				if f.rejectRead.Load() {
					return nil, errors.New("read failed")
				}
			} else {
				f.saves.Add(1)
				if f.rejectSave.Load() {
					return nil, errors.New("save failed")
				}
			}
		}
	}
	return f.folderPickerAPI.Call(ctx, method, params, target, r)
}

func TestSessionEditProjectDesktop(t *testing.T) { testSessionEditProject(t, false) }
func TestSessionEditProjectPhone(t *testing.T)   { testSessionEditProject(t, true) }

func TestSessionEditProjectPinned(t *testing.T)  { testProjectMenuSection(t, "pinned", false) }
func TestSessionEditProjectWorking(t *testing.T) { testProjectMenuSection(t, "working", true) }

func testProjectMenuSection(t *testing.T, section string, mobile bool) {
	const dir = "/srv/reign"
	api := &projectEditAPI{folderPickerAPI: &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}},
		project: Object{"id": "native-project", "name": "Primary", "root": "/other", "roots": []string{"/other", dir}}}}
	api.registered = []Object{api.project, {"id": "unrelated", "root": "/another/reign", "name": "Primary"}}
	if mobile {
		api.registered = append(api.registered, Object{"id": "second", "name": "Secondary", "root": dir})
	}
	var s *State
	var source Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = api
		source = s.sessions[1]
		source["providerId"] = "codex-app"
		source["status"] = choose(section == "working", "running", "completed")
		source["recencyAt"] = int64(1000000)
		s.observeSessionActivity("remote", []Object{source})
		s.pinned[sessionIdentity(source)] = 5
		caps := object(s.workspace("remote").providers[0]["capabilities"])
		caps["projectManage"], caps["projectList"] = true, true
		if mobile {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(mobile, core.Points(360), 1100), 780), nsgotest.Environment(core.Environment{OS: choose(mobile, core.OSAndroid, core.OSMacOS), Idiom: choose(mobile, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	if mobile {
		showSessionDirectory(t, app)
	}
	row := "id:" + sessionRowID(section, source)
	if mobile && nsgotest.Target() != "macos" && nsgotest.Target() != "web" {
		app.LongPress(row)
	} else {
		app.RightClick(row)
	}
	app.WaitFor("id:session-pin-action", time.Second)
	if !app.Exists("id:session-edit-project") || app.Find("id:session-edit-project").Props.Disabled || api.listings.Load() != 0 {
		t.Fatal("missing edit action or eager project discovery", section)
	}
	app.Press("id:session-edit-project")
	if mobile {
		app.WaitFor("id:project-edit-choices", time.Second)
		if api.reads.Load() != 0 || app.Exists("id:project-save") {
			t.Fatal("picked a project before disambiguation")
		}
		app.Advance(300 * time.Millisecond)
		app.Screenshot("project-edit-choices-phone")
		app.Press("id:project-edit-choice-0")
	}
	app.WaitFor("id:project-name", time.Second)
	if api.listings.Load() != 1 || api.reads.Load() != 1 || app.Find("id:project-name").Text != "Primary" {
		t.Fatal("did not verify the project for the invoked row")
	}
	app.Clear("id:project-name")
	app.Type("id:project-name", "Revised")
	app.Press("id:project-save")
	app.WaitForGone("id:dialog-edit-project", time.Second)
	if api.saves.Load() != 1 || str(api.project, "name") != "Revised" || s.pinned[sessionIdentity(source)] != 5 || s.sessionWorking(source) != (section == "working") {
		t.Fatal("project edit failed or disturbed the session")
	}
	if ss := s.workspace("remote").sessions[0]; assignedProjectID(ss) != "" || str(ss, "cwd") != dir || s.target != "local" {
		t.Fatal("editing a matching project changed session membership or navigation")
	}
}

func TestSessionEditProjectLookupRecovery(t *testing.T) {
	api := &projectEditAPI{folderPickerAPI: &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}},
		project: Object{"id": "native-project", "name": "Moved", "root": "/elsewhere"}}}
	var source Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.api = api
		source = s.sessions[1]
		source["providerId"], source["projectDir"] = "codex-app", "C:\\Work\\Reign"
		caps := object(s.workspace("remote").providers[0]["capabilities"])
		caps["projectManage"], caps["projectList"] = true, true
		return s.workspaceView(cx)
	}, nsgotest.Size(1000, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.RightClick("id:" + sessionRowID("all", source))
	app.WaitFor("id:session-edit-project", time.Second)
	app.Press("id:session-edit-project")
	app.WaitFor("id:project-reload", time.Second)
	if app.Exists("id:project-save") || api.reads.Load() != 0 {
		t.Fatal("empty project list allowed editing")
	}
	mirror := Object{"id": "mirrored", "origin": Object{"provider": "codex-app", "id": "native-project"}, "root": "c:/work/reign/"}
	api.registered = []Object{mirror, {"id": "native-project", "root": "C:/work/reign"}}
	app.Press("id:project-reload")
	app.WaitUntil(time.Second, func() bool { return api.reads.Load() == 1 && app.Exists("id:project-reload") })
	if app.Exists("id:project-save") {
		t.Fatal("source project no longer included the folder")
	}
	api.registered = append(api.registered, Object{"id": "another", "name": "Project", "root": "C:/work/reign"})
	app.Press("id:project-reload")
	app.WaitFor("id:project-edit-choices", time.Second)
	app.Advance(300 * time.Millisecond)
	app.Screenshot("project-edit-choices-desktop")
	if app.Exists("id:project-edit-choice-2") || api.listings.Load() != 3 || api.saves.Load() != 0 {
		t.Fatal("unexpected duplicate options, stale read or write on retry")
	}
}

func TestSessionEditProjectScope(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		return core.View{}
	})
	app.Post(func() {
		for _, ss := range s.sessions {
			ss["cwd"], ss["projectAssigned"] = "/old", true
			ss["project"] = Object{"id": "one", "name": "Shared", "root": "/old"}
		}
		s.sessions[1]["providerId"] = "codex-app"
		for _, d := range []*projectDraft{
			{ID: "bound", Target: "local", ProjectID: "one", ProjectAgent: "codex-app"},
			{ID: "other", Target: "local", ProjectID: "two", ProjectAgent: "codex-app"},
			{ID: "remote", Target: "remote", ProjectID: "one", ProjectAgent: "codex-app"},
		} {
			d.Agent, d.Path, d.ProjectName, d.ProjectKey = "pi", "/old", "Shared", "old-repo"
			s.projectDrafts[d.ID] = d
		}
		s.selected = s.draftSummary(s.projectDrafts["bound"])
		s.applyProjectEdit(projectEditRef{"local", "codex-app", "one"}, Object{"id": "one", "name": "Updated", "root": "/new", "roots": []string{"/new", "/second"}})
	})
	app.WaitUntil(time.Second, func() bool { return str(s.selected, "cwd") == "/new" })
	bound := s.projectDrafts["bound"]
	if bound.ProjectName != "Updated" || bound.ProjectKey != "" || !slices.Equal(bound.ProjectRoots, []string{"/new", "/second"}) {
		t.Fatal("bound draft retained stale project metadata")
	}
	for _, id := range []string{"other", "remote"} {
		if d := s.projectDrafts[id]; d.Path != "/old" || d.ProjectName != "Shared" || d.ProjectKey != "old-repo" {
			t.Fatal("unrelated draft changed", id)
		}
	}
	for _, ss := range s.sessions {
		if s.projectDraft(ss) != nil {
			continue
		}
		want := choose(str(ss, "id") == "build", "Updated", "Shared")
		if str(object(ss["project"]), "name") != want || str(ss, "cwd") != "/old" {
			t.Fatal("unexpected change to session metadata or working directory", str(ss, "id"))
		}
	}
}

func testSessionEditProject(t *testing.T, phone bool) {
	const path = "/fixture/mobile/checkout"
	api := &projectEditAPI{folderPickerAPI: &folderPickerAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 1)}, project: Object{"id": "native-project", "name": "Mobile workspace", "root": path, "roots": []string{path, "/fixture/services/api"}}}}
	var s *State
	var source Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = api
		source = s.sessions[1]
		source["providerId"] = "pi"
		source["projectAssigned"] = true
		source["project"] = Object{"id": "copy", "origin": Object{"provider": "codex-app", "id": "native-project"}, "name": "Stale name", "root": path}
		for _, agent := range s.workspace("remote").providers {
			if str(agent, "id") == "codex-app" {
				object(agent["capabilities"])["projectManage"] = true
			}
		}
		if phone {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(360), 1060), 780), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: choose(phone, "zh-CN", "en-US")}))
	row := "id:" + sessionRowID("all", source)
	open := func() {
		if phone && !app.Exists("id:mobile-sidebar") {
			showSessionDirectory(t, app)
		}
		if phone && nsgotest.Target() != "macos" && nsgotest.Target() != "web" {
			app.LongPress(row)
		} else {
			app.RightClick(row)
		}
		app.WaitFor("id:session-edit-project", time.Second)
		if app.Find("id:session-edit-project").Props.Disabled {
			t.Fatal("original project unavailable")
		}
		app.Advance(300 * time.Millisecond)
		if api.reads.Load() == 0 {
			app.Screenshot("session-project-menu-" + choose(phone, "phone", "desktop"))
		}
		app.Press("id:session-edit-project")
	}
	api.rejectRead.Store(true)
	open()
	app.WaitFor("id:project-reload", time.Second)
	if app.Exists("id:project-save") {
		t.Fatal("saving stale session data enabled")
	}
	api.rejectRead.Store(false)
	app.Press("id:project-reload")
	app.WaitFor("id:project-name", time.Second)
	app.Find("id:project-fixed-device")
	if app.Find("id:project-name").Text != "Mobile workspace" || app.Exists("id:project-change-device") {
		t.Fatal("missing source name or unlocked device")
	}
	app.Advance(300 * time.Millisecond)
	app.Screenshot("session-project-form-" + choose(phone, "phone", "desktop"))
	app.Press("id:project-cancel")
	app.WaitForGone("id:dialog-edit-project", time.Second)
	if api.saves.Load() != 0 {
		t.Fatal("cancel wrote a project")
	}
	open()
	app.WaitFor("id:project-name", time.Second)
	app.Clear("id:project-name")
	app.Type("id:project-name", "Updated")
	app.Press("id:project-add-folder")
	app.WaitFor("id:"+sessionFilterID("folder", "/fixture/home/work"), time.Second)
	app.Press("id:folder-use")
	app.WaitFor("id:project-save", time.Second)
	app.Press("id:primary-" + sessionFilterID("root", "/fixture/home"))
	app.Press("id:remove-" + sessionFilterID("root", path))
	api.rejectSave.Store(true)
	app.Press("id:project-save")
	app.WaitUntil(time.Second, func() bool { return api.saves.Load() == 1 && !app.Find("id:project-save").Props.Disabled })
	if app.Find("id:project-name").Text != "Updated" {
		t.Fatal("lost failed edit")
	}
	api.rejectSave.Store(false)
	app.Press("id:project-save")
	app.WaitForGone("id:dialog-edit-project", time.Second)
	if api.saves.Load() != 2 || str(api.project, "name") != "Updated" || !slices.Equal(projectRoots(Object{"project": api.project}), []string{"/fixture/home", "/fixture/services/api"}) {
		t.Fatal("edit lost name or ordered roots")
	}
	if s.target != "local" || len(s.projectDrafts) != 0 || len(api.writes) != 0 {
		t.Fatal("editing switched session or created a draft")
	}
	if pr := object(s.workspace("remote").sessions[0]["project"]); str(pr, "name") != "Updated" || str(pr, "id") != "copy" {
		t.Fatal("saved metadata lost source link")
	}
}
