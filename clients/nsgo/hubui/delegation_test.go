package hubui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func checkDelegationAlignment(t *testing.T, app *nsgotest.App, card string) {
	t.Helper()
	editor := globalBounds(app.Find("id:composer-card"))
	bar := globalBounds(app.Find("id:delegation-bar-fixture"))
	first := globalBounds(app.Find(card))
	if first.Origin.X != editor.Origin.X || bar.Size.Width != editor.Size.Width {
		t.Fatalf("delegation card %+v, bar %+v, composer %+v", first, bar, editor)
	}
}

func TestDelegationLight(t *testing.T) { testDelegation(t, "light") }
func TestDelegationDark(t *testing.T)  { testDelegation(t, "dark") }
func TestDelegationPhone(t *testing.T) { testDelegation(t, "phone") }

func testDelegation(t *testing.T, theme string) {
	env := core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}
	size := nsgotest.Size(1050, 720)
	if theme == "phone" {
		env.OS = core.OSAndroid
		env.Idiom = core.IdiomPhone
		size = nsgotest.Size(320, 568)
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setAppearance(choose(theme == "dark", "dark", "light"))
		s.selected = s.sessions[0]
		s.sessions[0]["status"] = "completed"
		s.sessions[1]["status"] = "completed"
		s.sessions[1]["delegated"] = true
		s.workspaces["remote"] = workspaceCache{providers: []Object{{"id": "claude-code", "name": "Claude Code"}, {"id": "zcode", "name": "ZCode"}}}
		s.setDelegationLinks([]Object{
			{"id": "first", "parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture", "target": "remote", "agent": "claude-code", "session": "review", "state": "completed", "model": "claude-sonnet-4-6", "modelName": "Claude Sonnet 4.6", "effort": "xhigh"},
			{"id": "second", "profileName": "跨端回归测试", "parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture", "target": "remote", "agent": "zcode", "session": "another", "state": "needsApproval", "model": `{"providerId":"example","modelId":"GLM-5.3"}`, "effort": "max", "active": true},
		})
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "completed", "items": []Object{{"id": "request", "role": "user", "text": "请让另一台设备复现同步问题，并检查断线恢复。"}, {"id": "answer", "role": "assistant", "text": "Claude Code 已复现断线后的同步问题。ZCode 正在等待你批准运行测试。"}}}}}
		later := Object{"id": "later", "status": "completed", "items": []Object{{"id": "q", "role": "user", "text": "再看看下一项。"}, {"id": "a", "role": "assistant", "text": "这是后续回复。"}}}
		s.transcript["turns"] = append(objects(s.transcript["turns"]), later)
		s.rebuildMessages()
		return s.workspaceView(cx)
	}, size, nsgotest.Environment(env))
	app.WaitFor("id:delegation-first", time.Second*3)
	app.WaitFor("text:等待审批", time.Second)
	app.Advance(250 * time.Millisecond)
	checkDelegationAlignment(t, app, "id:delegation-first")
	if globalBounds(app.Find("id:delegation-first")).Origin.Y >= globalBounds(app.Find("text:再看看下一项。")).Origin.Y {
		t.Fatal("child followed a later turn")
	}
	app.WaitFor("id:delegation-first >> text:Linux Studio", time.Second)
	app.Find("id:delegation-first >> text:Claude Sonnet 4.6")
	app.Find("id:delegation-first >> text:极高")
	app.Find("id:delegation-second >> text:GLM-5.3")
	app.Find("id:delegation-second >> text:跨端回归测试")
	app.Find("id:delegation-second >> id:host-platform-remote")
	app.Find("id:delegation-second >> text:·")
	if app.Exists("id:delegation-second >> text:Linux Studio") {
		t.Fatal("profile duplicated device name")
	}
	if app.Exists("id:delegation-first >> text:已完成") || app.Exists("id:delegation-first >> text:主会话已收到") || app.Exists("id:delegation-first >> text:Claude Code") {
		t.Fatal("unexpected label in completed card")
	}
	if theme == "phone" {
		a, b := globalBounds(app.Find("id:delegation-first")), globalBounds(app.Find("id:delegation-second"))
		if b.Origin.Y < a.Origin.Y+a.Size.Height || a.Origin.X != b.Origin.X {
			t.Fatal("approval card clipped on phone", a, b)
		}
	}
	app.Screenshot("delegation-" + theme)
	if app.Exists("id:tree:delegated") || app.Exists("text:审查多设备同步与断线恢复") {
		t.Fatal("linked child or collaboration group appeared in sidebar")
	}
	activateTestControl(app, "delegation-first")
	app.WaitFor("text:返回主会话", time.Second*2)
	activateTestControl(app, "delegation-first")
	app.WaitFor("text:等待审批", time.Second*2)
}

type delegationFeed struct {
	API
	updates chan Object
}

func (f *delegationFeed) Call(ctx context.Context, method string, params Object, target string, req Object) (any, error) {
	if method != "host.agentActivity.watch" {
		return f.API.Call(ctx, method, params, target, req)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case batch := <-f.updates:
		return batch, nil
	}
}

type remoteDelegationFeed struct {
	API
	updates chan Object
}

func (*remoteDelegationFeed) CanHost() bool { return false }

func (f *remoteDelegationFeed) Call(ctx context.Context, method string, params Object, target string, req Object) (any, error) {
	if method != "client.call" || target != "remote" || str(req, "method") != "host.agentActivity.watch" {
		return f.API.Call(ctx, method, params, target, req)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case batch := <-f.updates:
		return batch, nil
	}
}

func TestDelegationRemoteController(t *testing.T) {
	updates := make(chan Object, 1)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.api = &remoteDelegationFeed{API: s.api, updates: updates}
		s.selected = s.sessions[1]
		s.selected["providerId"] = "codex-app"
		s.target = "remote"
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "inProgress", "items": []Object{{"id": "request", "role": "user", "text": "让远程 Agent 检查这个问题。"}, {"id": "reply", "role": "assistant", "text": "正在远程处理。"}}}}}
		s.rebuildMessages()
		s.observeAgentActivity()
		return s.workspaceView(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Locale: "zh-CN", Idiom: core.IdiomPhone}))
	updates <- Object{"revision": "remote-start", "links": []Object{{
		"id": "remote-task", "profileName": "代码审查", "parentAgent": "codex-app", "parentSession": "review", "parentTurn": "fixture",
		"target": "local", "agent": "zcode", "session": "child", "state": "inProgress", "active": true,
	}}}
	app.WaitFor("id:delegation-remote-task >> text:运行中", 3*time.Second)
	app.Find("id:delegation-remote-task >> text:代码审查")
	if !strings.Contains(app.Find("id:delegation-remote-task").Props.Label, "Linux Studio") {
		t.Fatal("remote delegation card did not identify its host")
	}
	if app.Exists("id:tree:delegated") {
		t.Fatal("remote child leaked into the sidebar")
	}
}

func TestDelegationLocalZCode(t *testing.T) {
	updates := make(chan Object, 2)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.setAppearance("dark")
		s.api = &delegationFeed{API: s.api, updates: updates}
		s.host["delegationEnabled"] = true
		s.selected = s.sessions[0]
		local := s.workspaces["local"]
		local.providers = append(local.providers, Object{"id": "zcode", "name": "ZCode"})
		s.workspaces["local"] = local
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "inProgress", "items": []Object{
			{"id": "request", "role": "user", "text": "用本机 ZCode 看看这个 JS SDK 有没有优化空间。"},
			{"id": "reply", "role": "assistant", "text": "已请本机 ZCode 审查当前项目的 JS SDK。"},
		}}}}
		s.rebuildMessages()
		s.observeAgentActivity()
		return s.workspaceView(cx)
	}, nsgotest.Size(1060, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
	app.Settle()
	if app.Exists("id:delegation-bar-fixture") {
		t.Fatal("link appeared before submission")
	}
	updates <- Object{"revision": "start", "links": []Object{}}
	updates <- Object{"revision": "submitted", "links": []Object{
		{"id": "local-review", "parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture", "target": "local", "agent": "zcode", "session": "new-child", "state": "inProgress", "active": true},
	}}
	const card = "id:delegation-local-review"
	app.WaitFor(card+" >> text:运行中", 3*time.Second)
	app.Settle()
	checkDelegationAlignment(t, app, card)
	app.Screenshot("delegation-local-zcode")
	app.Focus(card)
	// The child has not reached the directory yet.
	activateTestControl(app, "delegation-local-review")
	app.WaitFor(card+" >> text:返回主会话", 2*time.Second)
	activateTestControl(app, "delegation-local-review")
	app.WaitFor(card+" >> text:运行中", 2*time.Second)
}

func TestDelegationDirectoryPlacement(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects the headless directory state")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.loadSidebarPreferences()
		return core.View{Style: fill}
	})
	app.Settle()
	link := Object{"parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture", "target": "local", "agent": "zcode", "session": "review-z", "state": "inProgress", "active": true}
	child := s.linkedSession(link, false)
	child["status"], child["cwd"], child["title"] = "running", "/work/reign", "SDK review"
	scratch := Object{"deviceId": "local", "providerId": "zcode", "id": "scratch", "cwd": "/home/u/.zcode/workspace/1797824349601-12345678-1234-4567-abcd-1234567890ab", "title": "SDK scratch"}
	ordinary := Object{"deviceId": "local", "providerId": "zcode", "id": "regular", "cwd": "/home/u/.zcode/workspace/regular", "title": "regular"}
	s.sessions = []Object{child, scratch, ordinary}
	s.observeSessionActivity("local", s.sessions)
	s.setDelegationLinks([]Object{link})
	section := func(id string) string {
		rows := s.catalogueRows()
		for _, row := range append(rows.working, rows.browse...) {
			if row.ID == "tree:delegated" {
				t.Fatal("unexpected collaboration group")
			}
			if str(row.Session, "id") == id {
				return row.Section
			}
		}
		return ""
	}
	s.selected = s.linkedSession(link, true)
	for _, state := range []string{"preparing", "unsent"} {
		link["state"] = state
		if section("review-z") != "" || len(s.delegationCards(s.cx, "fixture")) != 0 {
			t.Fatalf("%s child presented as a submitted task or ordinary session", state)
		}
	}
	link["state"] = "inProgress"
	for _, group := range []string{groupFlat, groupProject, groupDevice, groupAgent} {
		s.grouping = group
		if section("review-z") != "" || section("scratch") != "" || section("regular") == "" {
			t.Fatalf("unexpected directory placement in %s", group)
		}
	}
	child["delegated"] = true
	s.setDelegationLinks(nil)
	s.loadSidebarPreferences()
	s.observeSessionActivity("local", s.sessions)
	if section("review-z") != "" {
		t.Fatal("restart promoted child to ordinary session")
	}
	s.sessionSearch = "SDK"
	if section("review-z") == "" || section("scratch") == "" {
		t.Fatal("search lost access to hidden items")
	}
	s.sessionSearch = ""
	s.pinned[sessionIdentity(child)] = 1
	if section("review-z") != "working" {
		t.Fatal("explicitly pinned active child was hidden")
	}
	delete(s.pinned, sessionIdentity(child))
	s.pinned[sessionIdentity(scratch)] = 1
	if section("scratch") != "pinned" {
		t.Fatal("pinning did not override scratch grouping")
	}
	link["state"] = "changed"
	link["active"] = false
	delete(child, "delegated")
	s.setDelegationLinks([]Object{link})
	if section("review-z") != "" {
		t.Fatal("an extra input exposed the linked child in Working")
	}
	if cards := s.delegationCards(s.cx, "fixture"); len(cards) != 1 || cards[0].status != taskCaption(s.cx, "inProgress") {
		t.Fatal("a running child should keep the same caption after a follow-up")
	}
	child["status"] = "idle"
	s.observeSessionActivity("local", []Object{child})
	if cards := s.delegationCards(s.cx, "fixture"); len(cards) != 1 || cards[0].state != "completed" {
		t.Fatal("a finished follow-up left the card running")
	}
	delete(s.sessionActivity, sessionIdentity(child))
	for _, tc := range []struct{ status, want string }{{"completed", "completed"}, {"failed", "failed"}, {"interrupted", "interrupted"}, {"notLoaded", "unknown"}, {"running", "unknown"}, {"", "unknown"}} {
		child["status"] = tc.status
		cards := s.delegationCards(s.cx, "fixture")
		if len(cards) != 1 || cards[0].state != tc.want || tc.want == "unknown" && cards[0].status != "" {
			t.Fatalf("cold child %q: %+v", tc.status, cards)
		}
	}
	link["state"] = "reconnecting"
	if cards := s.delegationCards(s.cx, "fixture"); len(cards) != 1 || cards[0].state != "reconnecting" || cards[0].status == "" {
		t.Fatal("lost actual reconnect state")
	}
	link["state"] = "changed"
	child["status"] = "idle"
	if section("review-z") != "" {
		t.Fatal("a finished follow-up exposed the linked child in the default list")
	}
	s.setDelegationLinks(nil)
	if section("review-z") == "" {
		t.Fatal("an unmarked independent session should be visible")
	}
}

type quitController struct {
	API
	idle bool
}

func (c quitController) PrepareDelegationQuit() bool { return c.idle }

func TestDelegationQuit(t *testing.T) {
	for _, scenario := range []string{"cancel", "confirm", "idle", "forced"} {
		t.Run(scenario, func(t *testing.T) {
			var trayQuit func()
			var shown int
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s := workspaceLayoutFixture(cx)
				s.api = quitController{s.api, scenario == "idle"}
				s.setAppearance(choose(scenario == "confirm", "dark", "light"))
				show := func() { shown++ }
				s.guardDelegationQuit(cx, show)
				menu := s.trayMenu(show)
				trayQuit = menu[len(menu)-1].OnSelect
				return s.workspaceView(cx)
			}, nsgotest.Size(1024, 700), nsgotest.PendingAlerts(), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
			app.Settle()
			if scenario == "cancel" {
				app.Post(trayQuit)
			} else {
				app.RequestQuit(scenario == "forced")
			}
			app.WaitUntil(2*time.Second, func() bool { return app.Quits != 0 || len(app.Alerts()) > 0 })
			if scenario == "idle" || scenario == "forced" {
				if app.Quits != 1 || len(app.Alerts()) != 0 {
					t.Fatal("idle or forced quit blocked")
				}
				return
			}
			app.RequestQuit(false)
			if app.Quits != 0 || len(app.Alerts()) != 1 || previewValue(app, func() int { return shown }) != 1 {
				t.Fatal("expected one warning with the workspace visible")
			}
			actions := app.Alerts()[0].Actions
			if len(actions) != 2 || actions[0].Role != core.AlertCancel || actions[1].Role != core.AlertDestructive {
				t.Fatal("expected safe dismissal and explicit quit")
			}
			if scenario == "cancel" {
				app.Answer(0)
				app.Settle()
				if app.Quits != 0 {
					t.Fatal("cancel quit the app")
				}
				app.RequestQuit(false)
				app.WaitUntil(2*time.Second, func() bool { return len(app.Alerts()) == 1 })
				app.Answer(-1)
				app.Settle()
				if app.Quits != 0 {
					t.Fatal("dismissal quit the app")
				}
				return
			}
			app.Answer(1)
			app.WaitUntil(2*time.Second, func() bool { return app.Quits == 1 })
		})
	}
}

func TestDelegationTurnPlacementAcrossPages(t *testing.T) {
	s := &State{selected: Object{"deviceId": "local", "providerId": "codex-app", "id": "parent"}}
	for _, turn := range []string{"first", "first", "last", "not-loaded", ""} {
		s.delegationLinks = append(s.delegationLinks, Object{"parentAgent": "codex-app", "parentSession": "parent", "parentTurn": turn, "state": "completed"})
	}
	s.messageRows = []Message{{ID: "1", Turn: "first"}, {ID: "2", Turn: "first"}, {ID: "3", Turn: "other"}, {ID: "4", Turn: "last"}}
	s.insertActivityRows()
	if len(s.messageRows) != 6 || s.messageRows[2].ID != "delegation:first" || s.messageRows[5].ID != "delegation:last" {
		t.Fatalf("unexpected card placement: %v", s.messageRows)
	}
	s.messageRows = []Message{{ID: "5", Turn: "next"}}
	s.insertActivityRows()
	if len(s.messageRows) != 1 {
		t.Fatal("unloaded turn's children followed the selected page")
	}
}

func TestDelegationWorkingAcrossControllers(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects the headless directory state")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		return core.View{Style: fill}
	})
	app.Settle()
	parent := Object{"deviceId": "local", "providerId": "codex-app", "id": "build", "status": "completed", "title": "Main"}
	child := Object{"deviceId": "remote", "providerId": "zcode", "id": "review", "status": "running", "delegated": true, "title": "Review"}
	other := Object{"deviceId": "remote", "providerId": "codex-app", "id": "build", "status": "idle", "title": "Other"}
	s.sessions = []Object{parent, child, other}
	s.observeSessionActivity("local", []Object{parent})
	s.observeSessionActivity("remote", []Object{child, other})
	link := Object{"parentAgent": "codex-app", "parentSession": "build", "target": "remote", "agent": "zcode", "session": "review", "state": "inProgress", "active": true}
	sibling := copyObject(link)
	sibling["session"] = "second"
	expect := func(want Object) {
		t.Helper()
		rows := s.catalogueRows()
		if want == nil && len(rows.working) != 0 || want != nil && (len(rows.working) != 1 || sessionIdentity(rows.working[0].Session) != sessionIdentity(want)) {
			t.Fatal("wrong working section", rows.working)
		}
		for _, r := range rows.browse {
			if str(r.Session, "id") == "review" {
				t.Fatal("child visible in browse")
			}
		}
	}
	expect(nil)
	s.setDelegationLinks([]Object{link, sibling})
	expect(parent)
	if sessionRunning(parent) || str(parent, "activeTurnId") != "" {
		t.Fatal("native parent turn fabricated")
	}
	parent["status"] = "waiting"
	s.observeSessionActivity("local", []Object{parent})
	expect(parent)
	if s.directoryWaiting(parent) || !sessionWaiting(parent) {
		t.Fatal("active children should only override waiting in the directory")
	}
	link["active"], link["state"] = false, "completed"
	s.setDelegationLinks([]Object{link, sibling})
	expect(parent)
	s.setDelegationLinks(nil)
	expect(nil)
	// A controller without local links receives the active parent from its host.
	other["delegationRunning"] = true
	expect(nil)
	s.observeSessionActivity("remote", []Object{other})
	expect(other)
	s.devices[1]["connected"] = false
	expect(nil)
	s.devices[1]["connected"] = true
	delete(other, "delegationRunning")
	s.observeSessionActivity("remote", []Object{other})
	expect(nil)
	parent["status"] = "running"
	s.observeSessionActivity("local", []Object{parent})
	expect(parent)
}

func TestDelegationControllerRoutes(t *testing.T) {
	const service = "https://fixture.example"
	s := &State{
		host: Object{"deviceId": "mac", "serviceUrl": service + "/"},
		devices: []Object{
			{"id": "local", "local": true},
			{"id": "remote-air", "host": "air", "service": service},
		},
	}
	for _, tc := range []struct{ source, target, want string }{
		{"windows", "local", "windows"},
		{"windows", service + "|mac", "local"},
		{"windows", service + "|mac|another-pairing", "local"},
		{"windows", service + "|air|another-pairing", "remote-air"},
		{"windows", service + "|mac-other", service + "|mac-other"},
		{"windows", "https://other.example|mac", "https://other.example|mac"},
		{"local", "local", "local"},
		{"local", service + "|air|retired", service + "|air|retired"},
	} {
		link := Object{"parentTarget": tc.source, "target": tc.target}
		if got := s.delegationTarget(link); got != tc.want {
			t.Errorf("%+v resolved to %q", tc, got)
		}
		if got := str(s.linkedSession(link, true), "deviceId"); got != tc.source {
			t.Errorf("parent changed to %q", got)
		}
	}
}

type incomingDelegationAPI struct{ *remoteDelegationFeed }

func (*incomingDelegationAPI) CanHost() bool { return true }
func (a *incomingDelegationAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && target == "local" && str(r, "session") == "build" {
		switch str(r, "method") {
		case "watch":
			if flag(r, "probe") {
				return Object{"epoch": "local-child", "cursor": 1, "reset": true}, nil
			}
		case "transcript":
			return Object{"session": Object{"id": "build", "providerId": "codex-app", "status": "idle"}, "turns": []Object{{"id": "result", "status": "completed", "items": []Object{{"id": "answer", "role": "assistant", "type": "agentMessage", "text": "已完成本机验证。"}}}}}, nil
		}
	}
	return a.remoteDelegationFeed.Call(ctx, method, p, target, r)
}

func TestDelegationRemoteParentLocalChild(t *testing.T) {
	updates := make(chan Object, 1)
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setAppearance("dark")
		s.api = &incomingDelegationAPI{&remoteDelegationFeed{API: s.api, updates: updates}}
		s.devices[1]["name"] = "Windows PC"
		s.selected = s.sessions[1]
		s.selected["providerId"] = "codex-app"
		s.selected["status"] = "running"
		s.observeSessionActivity("remote", []Object{s.selected})
		s.target = "remote"
		// The cached directory has two running rows and no child marker.
		s.workingExpanded.Set(true)
		s.rebuildMessages()
		s.observeAgentActivity()
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
	updates <- Object{"revision": "first", "links": []Object{{
		"id": "incoming", "parentAgent": "codex-app", "parentSession": "review", "parentTurn": "fixture",
		"target": "https://fixture.example|mac", "agent": "codex-app", "session": "build", "state": "changed",
	}}}
	const card = "id:delegation-incoming"
	app.WaitFor(card, 2*time.Second)
	if app.Exists(card + " >> text:重新连接中") {
		t.Fatal("unresolved route is not a reconnect")
	}
	app.WaitFor("id:section:working >> text:2", time.Second)
	// Host identity can arrive after the remote listener's only snapshot.
	app.Post(func() {
		host := copyObject(s.host)
		host["serviceUrl"], host["deviceId"] = "https://fixture.example", "mac"
		s.applyHostInfo(host)
		s.changed()
	})
	app.WaitFor(card+" >> text:Studio MacBook Pro", 2*time.Second)
	app.WaitFor(card+" >> text:运行中", time.Second)
	app.WaitFor("id:section:working >> text:1", time.Second)
	app.WaitFor("id:working-list >> text:审查多设备同步与断线恢复", time.Second)
	if app.Exists("id:session-sidebar >> text:重构会话目录与设备连接") {
		t.Fatal("local child appeared alongside the Windows parent")
	}
	app.Post(func() {
		child := copyObject(s.sessions[0])
		child["status"] = "idle"
		s.applyEnvironmentPage("local", "codex-app", []Object{child}, true)
		s.changed()
	})
	app.WaitForGone(card+" >> text:运行中", 2*time.Second)
	if app.Exists("id:session-sidebar >> text:重构会话目录与设备连接") {
		t.Fatal("child moved to the default list after completing")
	}
	if app.Exists(card+" >> text:运行中") || app.Exists(card+" >> text:重新连接中") {
		t.Fatal("a completed local child was reported as running")
	}
	app.Screenshot("delegation-incoming")
	activateTestControl(app, "delegation-incoming")
	app.WaitFor(card+" >> text:Windows PC", 2*time.Second)
	app.WaitFor(card+" >> text:返回主会话", 2*time.Second)
	app.WaitFor("text:已完成本机验证。", 2*time.Second)
	app.Screenshot("delegation-local-transcript")
	activateTestControl(app, "delegation-incoming")
	app.WaitFor(card+" >> text:Studio MacBook Pro", 2*time.Second)
}
