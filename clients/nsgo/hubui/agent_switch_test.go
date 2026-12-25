package hubui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type switchFixture struct {
	*firstMessageFixture
	pages map[string]Object
	fail  atomic.Bool
}

func (f *switchFixture) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "models" && str(r, "provider") == "codex-app" && str(object(r["options"]), "cwd") == "/work/design" {
		return []Object{{"id": "first", "default": true}, {"id": "alternate", "name": "Alternate", "effort": Object{"id": "effort", "selected": "low", "choices": []Object{{"id": "low"}, {"id": "high"}}}}}, nil
	}
	if method == "client.call" && str(r, "method") == "transcript" && str(r, "session") == "design" {
		if f.fail.Load() {
			return nil, errors.New("offline fixture")
		}
		return f.pages[str(r, "cursor")], nil
	}
	return f.firstMessageFixture.Call(ctx, method, params, target, r)
}
func switchPage(next string, items ...Object) Object {
	return Object{"session": Object{"id": "design"}, "turns": []Object{{"id": "turn", "items": items}}, "nextCursor": next}
}

func TestAgentSwitchQuotesOnlyRecentConversation(t *testing.T) {
	first := switchHistory{Messages: []quotedMessage{{"user", "old"}, {"assistant", "answer"}}}
	recent := Object{"id": "u", "role": "user", "text": first.prompt("follow up")}
	f := &switchFixture{pages: map[string]Object{"": switchPage("older", recent, Object{"role": "tool", "text": "command output", "id": "tool"}, Object{"role": "assistant", "text": "latest", "id": "reply"}), "older": switchPage("", Object{"id": "earliest", "role": "user", "text": strings.Repeat("猫", 30000)}, recent)}}
	h, err := readSwitchHistory(context.Background(), f, "local", "pi", "design")
	if err != nil || !h.Partial || len(h.Messages) != 5 || !utf8.ValidString(h.Messages[0].Text) || !slices.Equal(h.Messages[1:], []quotedMessage{{"user", "old"}, {"assistant", "answer"}, {"user", "follow up"}, {"assistant", "latest"}}) {
		t.Fatal(err)
	}
	for _, body := range []string{"next", "", historyBoundary + "literal"} {
		got, decoded := splitHistoryPrompt(h.prompt(body))
		if got != body || decoded == nil || !slices.Equal(h.Messages, decoded.Messages) {
			t.Fatal("lost history or edited the new request")
		}
	}
	f.pages["older"] = switchPage("older")
	if _, err := readSwitchHistory(context.Background(), f, "local", "pi", "design"); err == nil {
		t.Fatal("repeated cursor accepted")
	}
}
func TestCustomAgentAvailabilityPreservesCatalogueOrder(t *testing.T) {
	rows := []Object{{"id": "offline", "state": "unavailable"}, {"id": "z", "state": "connected"}, {"id": "disabled", "enabled": false, "state": "ready"}, {"id": "a", "state": "ready"}}
	list := visibleProviders(rows)
	var ids []string
	for _, p := range list {
		ids = append(ids, str(p, "id"))
	}
	if !slices.Equal(ids, []string{"z", "a", "offline", "disabled"}) || str(rows[0], "id") != "offline" {
		t.Fatal(ids)
	}
}
func TestDefaultAgentOrderAcrossPickers(t *testing.T) {
	want := []string{"codex-app", "claude-code", "antigravity", "cursor", "opencode", "gemini", "pi", "muse-code", "deepseek-harness", "grok-build", "zcode", "kiro", "another"}
	var rows []Object
	names, ready := map[string]string{}, map[string]bool{}
	for _, id := range slices.Backward(want) {
		rows = append(rows, Object{"id": id, "state": "ready", "capabilities": Object{"create": true}})
		names[id], ready[id] = id, true
	}
	check := func(want []string) {
		t.Helper()
		list, filters := visibleProviders(rows), sortedAgentOptions(names, ready)
		for i, id := range want {
			if str(list[i], "id") != id || filters[i].Key != id {
				t.Fatalf("position %d: picker %v, filter %v, want %s", i, list[i], filters[i], id)
			}
		}
	}
	check(want)
	rows[len(rows)-1]["enabled"], ready["codex-app"] = false, false
	check(append(slices.Clone(want[1:]), "codex-app"))
	rows[len(rows)-1]["enabled"], ready["codex-app"] = true, true
	check(want)
}

func TestConfirmedAgentSwitchDesktop(t *testing.T) { testConfirmedAgentSwitch(t, false) }
func TestConfirmedAgentSwitchPhone(t *testing.T)   { testConfirmedAgentSwitch(t, true) }
func testConfirmedAgentSwitch(t *testing.T, phone bool) {
	t.Helper()
	f := &switchFixture{firstMessageFixture: &firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 8)}, pages: map[string]Object{"": switchPage("before", Object{"id": "response", "role": "assistant", "text": "old answer"}), "before": switchPage("", Object{"id": "question", "role": "user", "text": "old question"})}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		if phone {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(375), 1024), 760), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	app.Type("id:chat-input", "continue here")
	app.Press("id:model-selector")
	app.Press("id:project-agent-codex-app")
	app.WaitFor("role:button Alternate", time.Second)
	app.Press("id:project-agent-pi")
	app.Key("Escape")
	if app.Exists("id:dialog-switch-agent") || s.sessionAgent(s.selected) != "pi" {
		t.Fatal("browsing other Agents committed a change")
	}
	open := func() {
		app.Press("id:model-selector")
		app.Press("id:project-agent-codex-app")
		app.WaitFor("role:button Alternate", time.Second)
		app.Press("role:button Alternate")
		if app.Exists("id:dialog-switch-agent") || s.model == "alternate" {
			t.Fatal("model preview committed before dismissal")
		}
		if phone {
			app.Key("Escape")
		} else {
			app.Key("ctrl+t")
			if nsgotest.Target() == "macos" || nsgotest.Target() == "web" {
				outside := core.Point{X: 20, Y: 50}
				app.MouseDownAt("id:timeline", outside, core.MouseButtonLeft)
				app.MouseUpAt("id:timeline", outside, core.MouseButtonLeft)
			} else {
				app.Focus("id:chat-input")
			}
		}
		app.WaitFor("id:dialog-switch-agent", time.Second)
	}
	open()
	app.Screenshot("switch-agent-confirm-" + choose(phone, "phone-dark", "desktop-light"))
	app.Press("id:cancel-switch-agent")
	if s.sessionAgent(s.selected) != "pi" || len(f.writes) != 0 {
		t.Fatal("cancel switched Agent")
	}
	open()
	f.fail.Store(true)
	app.Press("id:confirm-switch-agent")
	app.WaitFor("text:无法读取原会话的消息。 offline fixture", time.Second)
	f.fail.Store(false)
	app.Press("id:confirm-switch-agent")
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil && !app.Exists("id:dialog-switch-agent") })
	if app.Exists("id:model-search") || s.sessionAgent(s.selected) != "codex-app" || s.projectDraft(s.selected).Model != "alternate" || s.draft.GetUntracked() != "continue here" || len(f.writes) != 0 || s.drafts["local|pi|design"].Text != "continue here" {
		t.Fatal("source or branch draft was lost")
	}
	if len(s.messageRows) != 2 || s.messageRows[1].Text != "old answer" {
		t.Fatal("branch missing source messages", s.messageRows)
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
	create := <-f.writes
	if str(object(create.request["options"]), "model") != "alternate" || create.target != "local" || str(create.request, "provider") != "codex-app" || str(object(create.request["options"]), "cwd") != "/work/design" {
		t.Fatal(create.request)
	}
	create.result <- nil
	if !phone {
		app.WaitUntil(time.Second, func() bool { return len(f.requests) >= 1 })
		settings := <-f.requests
		if str(settings, "method") != "composer.configure" || str(object(settings["params"]), "value") != "high" {
			t.Fatal("staged effort lost", settings)
		}
	}
	app.WaitUntil(time.Second, func() bool { return len(f.requests) == 1 })
	send := <-f.requests
	body, h := splitHistoryPrompt(str(send, "text"))
	if str(send, "method") != "send" || str(send, "session") != "created" || body != "continue here" || h == nil || len(h.Messages) != 2 || h.Messages[0].Text != "old question" {
		t.Fatal(send)
	}
	app.WaitFor("id:inherited-history", time.Second)
	app.Advance(300 * time.Millisecond)
	app.PressAt("id:inherited-history", core.Point{X: 18, Y: 16})
	app.WaitFor("text:old answer", time.Second)
}

type pendingAgentModels struct {
	API
	cancelled chan struct{}
}

func (f *pendingAgentModels) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "models" && str(r, "provider") == "codex-app" {
		<-ctx.Done()
		f.cancelled <- struct{}{}
		return []Object{{"id": "late", "name": "Late model", "default": true}}, nil
	}
	return f.API.Call(ctx, method, params, target, r)
}

func TestCancelAgentSwitchDuringDiscovery(t *testing.T) {
	var s *State
	const attempts = 4
	cancelled := make(chan struct{}, attempts)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = &pendingAgentModels{s.api, cancelled}
		s.model = "original"
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Type("id:chat-input", "preserve draft")
	for i := range attempts {
		app.Press("id:model-selector")
		app.WaitFor("id:model-search", time.Second)
		app.Press("id:project-agent-codex-app")
		app.WaitFor("id:loading-agent-models", time.Second)
		switch i % 3 {
		case 0:
			if nsgotest.Target() == "" {
				app.Focus("id:chat-input")
				break
			}
			outside := core.Point{X: 20, Y: 50}
			app.MouseDownAt("id:timeline", outside, core.MouseButtonLeft)
			app.MouseUpAt("id:timeline", outside, core.MouseButtonLeft)
		case 1:
			app.Press("id:model-selector")
		default:
			app.Key("Escape")
		}
		app.WaitFor("id:dialog-switch-agent", 2*time.Second)
		app.Press("id:cancel-switch-agent")
		app.WaitUntil(time.Second, func() bool {
			return s.switchSelection == nil && len(cancelled) == i+1 && !app.Exists("id:dialog-switch-agent")
		})
		app.Settle()
		if app.Exists("id:model-search") || s.sessionAgent(s.selected) != "pi" || s.model != "original" || app.Find("id:chat-input").Text != "preserve draft" {
			t.Fatal("cancelling the preview changed the conversation")
		}
	}
}

func TestDraftAgentSwitchDesktop(t *testing.T) { testDraftAgentSwitch(t, false) }
func TestDraftAgentSwitchPhone(t *testing.T)   { testDraftAgentSwitch(t, true) }

func testDraftAgentSwitch(t *testing.T, phone bool) {
	t.Helper()
	f := &switchFixture{firstMessageFixture: &firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 8)}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(350), 1024), 760), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "local", Provider: "pi", Path: "/work/design"}))
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil })
	app.Type("id:chat-input", "keep this draft")
	draft := s.projectDraft(s.selected)
	editor := app.Find("id:chat-input").ID
	app.Press("id:model-selector")
	app.WaitFor("id:project-agent-codex-app", 2*time.Second)
	app.Press("id:project-agent-codex-app")
	app.WaitFor("role:button Alternate", time.Second)
	app.Press("role:button Alternate")
	if !phone {
		app.WaitFor("id:effort-thumb", 2*time.Second)
		if nsgotest.Target() == "macos" {
			app.MouseDown("id:effort-stop-high", core.MouseButtonLeft)
			app.MouseUp("id:effort-stop-high", core.MouseButtonLeft)
		} else {
			app.Key("ctrl+t")
		}
		app.WaitFor("id:effort-heading >> text:高", time.Second)
	}
	if !phone && nsgotest.Target() == "macos" {
		app.MouseDownAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
		app.MouseUpAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
	} else {
		app.Key("Escape")
	}
	app.WaitUntil(time.Second, func() bool { return draft.Agent == "codex-app" && draft.Model == "alternate" })
	app.Settle()
	if app.Exists("id:dialog-switch-agent") || s.switchSelection != nil || s.projectDraft(s.selected) != draft || app.Find("id:chat-input").ID != editor || app.Find("id:chat-input").Text != "keep this draft" {
		t.Fatal("switch requested confirmation or replaced the draft")
	}
	if !phone && draft.Effort != "high" || len(f.writes) != 0 || len(f.requests) != 0 {
		t.Fatal("choice lost or written before first send", draft.Effort)
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	create := <-f.writes
	if str(create.request, "provider") != "codex-app" || str(object(create.request["options"]), "model") != "alternate" {
		t.Fatal("wrong first send destination", create.request)
	}
	create.result <- nil
	app.WaitUntil(time.Second, func() bool { return str(s.selected, "id") == "created" })
}

type draftPermissionFixture struct {
	*firstMessageFixture
	applied  atomic.Bool
	mismatch bool
}

func (f *draftPermissionFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "provider") == "zcode" {
		switch str(r, "method") {
		case "directory.workspace":
			return Object{"path": "/work/design"}, nil
		case "models":
			return []Object{{"id": "glm", "name": "GLM", "default": true}, {"id": "other", "name": "Other"}}, nil
		case "composer.settings":
			if str(r, "session") == "" && str(object(r["options"]), "cwd") != "/work/design" {
				return nil, errors.New("wrong workspace")
			}
			selected := "build"
			if f.applied.Load() && !f.mismatch {
				selected = "edit"
			}
			return []Object{{"id": "permission", "kind": "permission", "label": "权限", "selected": selected, "choices": []Object{
				{"id": "build", "permissionMode": "ask"}, {"id": "edit", "permissionMode": "accept-edits"}, {"id": "yolo", "permissionMode": "full", "fullAccess": true},
			}}}, nil
		case "composer.configure":
			if str(r, "session") != "created" || str(object(r["params"]), "value") != "edit" {
				return nil, errors.New("wrong permission")
			}
			f.applied.Store(true)
		}
	}
	return f.firstMessageFixture.Call(ctx, method, p, target, r)
}
func TestDraftZCodeDesktop(t *testing.T)     { testDraftZCode(t, false, false) }
func TestDraftZCodePhone(t *testing.T)       { testDraftZCode(t, true, false) }
func TestDraftZCodeUnconfirmed(t *testing.T) { testDraftZCode(t, false, true) }
func testDraftZCode(t *testing.T, phone, mismatch bool) {
	t.Helper()
	f := &draftPermissionFixture{firstMessageFixture: &firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 16)}, mismatch: mismatch}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		if phone {
			s.setAppearance("dark")
		}
		w := s.workspaces["local"]
		w.providers = append(w.providers, Object{"id": "zcode", "name": "ZCode", "enabled": true, "state": "ready", "capabilities": Object{"create": true, "send": true, "composerSettings": true, "imageInput": true, "fileInput": true}})
		s.workspaces["local"] = w
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(340), 1024), 760), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "local", Provider: "pi", Path: "/work/design"}))
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil })
	app.Type("id:chat-input", "查看附件")
	app.Press("id:model-selector")
	app.WaitFor("id:project-agent-zcode", 2*time.Second)
	app.Press("id:project-agent-zcode")
	app.WaitFor("role:button GLM", time.Second)
	if !phone && nsgotest.Target() == "macos" {
		app.MouseDownAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
		app.MouseUpAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
	} else {
		app.Key("Escape")
	}
	app.WaitFor("id:attach-files", time.Second)
	app.WaitFor("id:composer-setting-permission", time.Second)
	app.Advance(350 * time.Millisecond)
	app.Press("id:composer-setting-permission")
	app.WaitFor("role:button 自动接受编辑", time.Second)
	app.Press("role:button 自动接受编辑")
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected).Permission == "edit" })
	app.Press("id:model-selector")
	app.WaitFor("role:button Other", 2*time.Second)
	app.Press("role:button Other")
	if !phone && nsgotest.Target() == "macos" {
		app.MouseDownAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
		app.MouseUpAt("id:composer-card", core.Point{X: 12, Y: 8}, core.MouseButtonLeft)
	} else {
		app.Key("Escape")
	}
	app.Settle()
	if !app.Exists("id:composer-setting-permission") || s.projectDraft(s.selected).Permission != "edit" || f.applied.Load() || len(f.writes) != 0 {
		t.Fatal("draft settings lost or applied too early")
	}
	app.Post(func() { s.addUpload("例子.txt", "text/plain", []byte("fixture")) })
	app.WaitUntil(time.Second, func() bool { return len(s.uploads) == 1 && !app.Find("id:send-message").Props.Disabled })
	app.Settle()
	app.Find("id:model-agent-zcode")
	tile := globalBounds(app.Find("id:upload-例子.txt"))
	if tile.Size.Height > 34 {
		t.Fatalf("file has empty status row %+v", tile)
	}
	app.Screenshot(choose(phone, "zcode-draft-phone", "zcode-draft-desktop"))
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	create := <-f.writes
	if str(create.request, "provider") != "zcode" {
		t.Fatal("wrong destination")
	}
	create.result <- nil
	if mismatch {
		app.WaitUntil(time.Second, func() bool { return s.pendingSend() == "" && s.failure != nil })
		if app.Find("id:chat-input").Text != "查看附件" {
			t.Fatal("lost draft")
		}
		for len(f.requests) > 0 {
			if str(<-f.requests, "method") == "send" {
				t.Fatal("sent without permission")
			}
		}
		return
	}
	app.WaitUntil(time.Second*2, func() bool { return len(f.requests) >= 5 })
	for _, op := range []string{"composer.configure", "attachment.begin", "attachment.write", "attachment.finish", "send"} {
		r := <-f.requests
		if str(r, "method") != op || str(r, "session") != "created" {
			t.Fatal("unexpected request", r)
		}
	}
}

func TestHomeZCodeControls(t *testing.T) {
	f := &draftPermissionFixture{firstMessageFixture: &firstMessageFixture{&projectCreationAPI{&staticWorkspaceAPI{newDemoAPI()}, make(chan questionSubmission, 2)}, make(chan Object, 8)}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		w := s.workspaces["local"]
		w.providers = []Object{{"id": "zcode", "name": "ZCode", "enabled": true, "state": "ready", "capabilities": Object{"create": true, "send": true, "composerSettings": true, "imageInput": true, "fileInput": true}}}
		s.workspaces["local"] = w
		s.providers = w.providers
		s.showHome()
		s.width.Set(320)
		return s.workspaceView(cx)
	}, nsgotest.Size(320, 690), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.WaitFor("id:model-agent-zcode", time.Second)
	app.WaitFor("id:attach-files", time.Second)
	app.WaitFor("id:composer-setting-permission", time.Second)
	app.Press("id:composer-setting-permission")
	app.WaitFor("role:button 自动接受编辑", time.Second)
	app.Press("role:button 自动接受编辑")
	app.WaitUntil(time.Second, func() bool { return s.homeModels.GetUntracked().permission == "edit" })
	app.Settle()
	app.Screenshot("home-zcode")
	if f.applied.Load() || len(f.writes) != 0 {
		t.Fatal("a draft setting opened a live session")
	}
	for _, id := range []string{"id:attach-files", "id:model-selector", "id:composer-setting-permission", "id:home-send"} {
		b := globalBounds(app.Find(id))
		if b.Origin.X < 0 || b.Origin.X+b.Size.Width > 320 {
			t.Fatalf("clipped %s %+v", id, b)
		}
	}
}
