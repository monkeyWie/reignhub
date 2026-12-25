package hubui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type sessionRemovalFixture struct {
	*demoAPI
	calls  chan string
	result chan error
}

func (f *sessionRemovalFixture) Call(ctx context.Context, method string, params Object, target string, request Object) (any, error) {
	if method == "client.call" && str(request, "method") == "providers" {
		// These tests explicitly supply each directory reconciliation.
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if method == "client.call" && (str(request, "method") == "session.detach" || str(request, "method") == "session.delete") {
		f.calls <- str(request, "method") + "/" + target + "/" + str(request, "provider") + "/" + str(request, "session")
		select {
		case err := <-f.result:
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.demoAPI.Call(ctx, method, params, target, request)
}

func TestSessionRemovalRoutesAndPreservesOtherConversation(t *testing.T) {
	f := &sessionRemovalFixture{newDemoAPI(), make(chan string, 4), make(chan error, 4)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = f
		for _, ss := range s.sessions {
			ss["status"] = "idle"
		}
		s.target, s.selected = "remote", s.sessions[1]
		s.draft.Set("keep this draft")
		return core.View{Style: fill, Children: []core.Node{s.directory(cx), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(800, 1000), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop, OS: core.OSMacOS}))
	remove := "id:" + sessionRowID("pinned", s.sessions[2])
	app.RightClick(remove)
	app.Press("id:session-remove-action")
	app.WaitFor("id:confirm-remove-session", time.Second)
	if app.Exists("id:delete-original-session") {
		t.Fatal("Pi did not advertise native deletion")
	}
	app.Press("id:cancel-remove-session")
	if len(f.calls) != 0 {
		t.Fatal("dismissal submitted removal")
	}
	app.RightClick(remove)
	app.Press("id:session-remove-action")
	app.Press("id:confirm-remove-session")
	app.WaitUntil(time.Second, func() bool { return len(f.calls) == 1 })
	if route := <-f.calls; route != "session.detach/local/pi/design" {
		t.Fatal("wrong removal route", route)
	}
	if !app.Find("id:confirm-remove-session").Props.Busy {
		t.Fatal("removal has no pending feedback")
	}
	app.Screenshot("session-removal-confirmation")
	f.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists(remove) })
	if app.Exists("id:section:pinned") {
		t.Fatal("empty pinned section stayed visible")
	}
	if str(s.selected, "id") != "review" || s.draft.GetUntracked() != "keep this draft" {
		t.Fatal("removal changed another conversation")
	}
	if !s.removedSessions[sessionIdentity(Object{"deviceId": "local", "providerId": "pi", "id": "design"})] {
		t.Fatal("stale cache not fenced")
	}
}

func TestUnknownRemovalCannotBeResubmitted(t *testing.T) {
	f := &sessionRemovalFixture{newDemoAPI(), make(chan string, 4), make(chan error, 4)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = f
		s.target, s.selected = "local", s.sessions[2]
		s.draft.Set("removed session draft")
		return core.View{Style: fill, Children: []core.Node{s.directory(cx),
			button(cx, "partial-directory", "Partial directory", nil, "ghost", func() { s.applyEnvironmentPage("local", "pi", nil, false) }),
			button(cx, "present-directory", "Present directory", nil, "ghost", func() { s.applyEnvironmentPage("local", "pi", []Object{s.selected}, true) }),
			button(cx, "absent-directory", "Absent directory", nil, "ghost", func() { s.applyEnvironmentPage("local", "pi", nil, true) }),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(800, 1000), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop}))
	ss := s.sessions[2]
	app.RightClick("id:" + sessionRowID("pinned", ss))
	app.Press("id:session-remove-action")
	app.Press("id:confirm-remove-session")
	app.WaitUntil(time.Second, func() bool { return len(f.calls) == 1 })
	f.result <- &control.ResponseError{Code: control.WriteOutcomeUnknown, Message: "ack lost"}
	app.WaitUntil(time.Second, func() bool {
		return app.Find("id:confirm-remove-session").Props.Disabled && !app.Find("id:confirm-remove-session").Props.Busy
	})
	app.Press("id:cancel-remove-session")
	app.RightClick("id:" + sessionRowID("pinned", ss))
	app.Press("id:session-remove-action")
	if !app.Find("id:confirm-remove-session").Props.Disabled || len(f.calls) != 1 {
		t.Fatal("unknown write was made retryable")
	}
	app.Press("id:cancel-remove-session")
	app.Press("id:partial-directory")
	app.Press("id:present-directory")
	if !s.uncertainRemovals[sessionIdentity(ss)] || s.selected == nil || s.draft.GetUntracked() != "removed session draft" {
		t.Fatal("partial or still-present directory settled an uncertain write")
	}
	app.Press("id:absent-directory")
	if s.uncertainRemovals[sessionIdentity(ss)] || s.pinned[sessionIdentity(ss)] != 0 || s.selected != nil || s.draft.GetUntracked() != "" || len(f.calls) != 1 {
		t.Fatal("confirmed absence did not clear the removed conversation without replay")
	}
}

func TestRemovalReconciliationClosesOnlyMatchingConversationAndDialog(t *testing.T) {
	for _, name := range []string{"removed", "other"} {
		t.Run(name, func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = sidebarInteractionFixture(cx)
				s.target, s.selected = "local", s.sessions[2]
				if name == "other" {
					s.target, s.selected = "remote", s.sessions[1]
				}
				s.draft.Set("draft")
				s.uncertainRemovals = map[string]bool{sessionIdentity(s.sessions[2]): true}
				s.requestSessionRemoval(s.selected)
				return button(cx, "reconcile-removal", "Reconcile", nil, "ghost", func() { s.applyEnvironmentPage("local", "pi", nil, true) })
			})
			app.Press("id:reconcile-removal")
			if name == "other" {
				if str(s.selected, "id") != "review" || s.draft.GetUntracked() != "draft" || s.dialog.GetUntracked() != "remove-session" {
					t.Fatal("reconciliation changed another conversation or dialog")
				}
			} else if s.selected != nil || s.draft.GetUntracked() != "" || s.dialog.GetUntracked() == "remove-session" {
				t.Fatal("reconciliation kept the removed conversation or confirmation open")
			}
		})
	}
}

func TestSessionTooltipAndContextualActions(t *testing.T) {
	if nsgotest.Target() == "macos" {
		t.Skip("native automation also fails the unchanged message-navigation hover control; covered headlessly and in browser")
	}
	var state *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		state = s
		s.sessions[0]["title"] = strings.Repeat("部署流程与构建记录", 5)
		s.sessions[0]["status"] = "idle"
		item := directoryRow{ID: "fixture", Title: str(s.sessions[0], "title"), Path: str(s.sessions[0], "cwd"), Session: s.sessions[0], Section: "all"}
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(390), Margin: core.Edges{Top: 80}}, Children: []core.Node{s.sessionRow(cx, func() directoryRow { return item }, &listTouchBrake{})}},
		}}
	}, nsgotest.Size(800, 420), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop, OS: core.OSMacOS}))
	app.SetEnvironment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop, OS: core.OSMacOS})
	row := sessionSelector("local", "codex-app", "build")
	id := sessionRowID("all", state.sessions[0])
	titleRight := func() core.Points {
		b := globalBounds(app.Find(row).Children[0])
		return b.Origin.X + b.Size.Width
	}
	bounds := globalBounds(app.Find(row))
	if gap := bounds.Origin.X + bounds.Size.Width - titleRight(); gap < 0 || gap > 10 {
		t.Fatalf("idle title leaves %v points unused", gap)
	}
	app.Post(func() { state.sessions[0]["status"] = "running"; state.changed() })
	app.WaitFor("id:running-"+id, time.Second)
	if gap := globalBounds(app.Find("id:status-"+id)).Origin.X - titleRight(); gap < 0 || gap > 8 {
		t.Fatalf("title leaves %v points before the running indicator", gap)
	}
	app.Hover(row)
	app.Advance(500 * time.Millisecond)
	app.WaitFor("id:session-hover-card", time.Second)
	checkActionSpace := func() {
		t.Helper()
		if gap := globalBounds(app.Find("id:actions-"+id)).Origin.X - titleRight(); gap < 0 || gap > 8 {
			t.Fatalf("title leaves %v points before visible actions", gap)
		}
	}
	checkActionSpace()
	card := app.Find("id:session-hover-card")
	b := globalBounds(card)
	if b.Size.Width < 100 || b.Size.Width > 340 || b.Size.Height < 50 || card.Parent.Style.BorderWidth == 0 {
		t.Fatal("invalid tooltip surface", b)
	}
	app.Screenshot("session-hover-card-and-actions")
	app.HoverOut()
	app.Key("tab")
	app.Focus(row)
	app.Key("tab")
	checkActionSpace()
	app.Key("enter")
	if state.pinned[sessionIdentity(state.sessions[0])] == 0 {
		t.Fatal("keyboard did not activate pin action")
	}
	app.Screenshot("session-keyboard-actions")
}

func TestSessionRemovalOptInDesktop(t *testing.T) { testSessionRemovalOptIn(t, false) }
func TestSessionRemovalOptInPhone(t *testing.T)   { testSessionRemovalOptIn(t, true) }

func testSessionRemovalOptIn(t *testing.T, phone bool) {
	f := &sessionRemovalFixture{newDemoAPI(), make(chan string, 4), make(chan error, 4)}
	var s *State
	var ss Object
	env := core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop}
	if phone {
		env.OS, env.Idiom = core.OSAndroid, core.IdiomPhone
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = sidebarInteractionFixture(cx)
		s.api = f
		if phone {
			s.setAppearance("dark")
		}
		ss = s.sessions[0]
		ss["status"] = "idle"
		ss["title"] = "修复邮件验证码、设备同步与新设备登录时的多个问题，检查通知是否准确送达"
		if phone {
			ss["deviceId"] = "remote"
			ss["title"] = strings.Repeat("重构会话目录与设备连接", 5)
		}
		return core.View{Style: fill, Children: []core.Node{
			button(cx, "remove-fixture", "Remove", nil, "ghost", func() { s.requestSessionRemoval(ss) }),
			core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(choose(phone, core.Points(320), 640), 568), nsgotest.Environment(env))
	const box = "id:delete-original-session"
	const confirm = "id:confirm-remove-session"
	open := func() {
		t.Helper()
		app.Press("id:remove-fixture")
		if app.WaitFor(box, time.Second).Props.Checked || app.Find(confirm).Props.Disabled || app.Find(confirm).Props.Label != "从 ReignHub 移除" {
			t.Fatal("native deletion must start unchecked and the action must identify ReignHub")
		}
	}
	open()
	app.Settle()
	if app.Find("id:removal-session-title").Frame.Size.Height > 22 {
		t.Fatal("a long title wrapped in the removal dialog")
	}
	before := globalBounds(app.Find(confirm))
	app.Screenshot("removal-default-" + choose(phone, "phone", "desktop"))
	app.Press(box)
	app.WaitFor("text:无法撤销", time.Second)
	app.Settle()
	if got := globalBounds(app.Find(confirm)); app.Find(confirm).Props.Label != "永久删除会话" || got != before {
		t.Fatal("the destructive action should replace the default in place", before, got)
	}
	app.Screenshot("removal-checked-" + choose(phone, "phone", "desktop"))
	app.Press("id:cancel-remove-session")
	app.WaitUntil(time.Second, func() bool { return !app.Exists(box) })
	if len(f.calls) != 0 {
		t.Fatal("cancel sent a write")
	}
	if !phone {
		app.Post(func() { s.setAppearance("dark") })
	}
	open()
	if !phone {
		app.Screenshot("removal-default-dark")
		app.Press(box)
		app.Settle()
		app.Screenshot("removal-checked-dark")
		app.Press(box)
		app.WaitUntil(time.Second, func() bool {
			return app.Find(confirm).Props.Label == "从 ReignHub 移除" && !app.Exists("text:无法撤销")
		})
	}
	want := "session.detach/local/codex-app/build"
	if phone {
		app.Press(box)
		want = "session.delete/remote/codex-app/build"
	}
	app.Press(confirm)
	app.WaitUntil(time.Second, func() bool { return len(f.calls) == 1 })
	if got := <-f.calls; got != want || !app.Find(box).Props.Disabled {
		t.Fatal("unexpected scope or mutable pending choice", got)
	}
	if phone {
		f.result <- context.DeadlineExceeded
		app.WaitUntil(time.Second, func() bool { return !app.Find(confirm).Props.Busy })
		if !app.Find(confirm).Props.Disabled || !app.Find(box).Props.Disabled || len(f.calls) != 0 {
			t.Fatal("ambiguous deletion allowed replay")
		}
	} else {
		f.result <- nil
		app.WaitUntil(time.Second, func() bool { return !app.Exists(confirm) })
	}
}

func TestRemoteCodexRemovalNeedsHostCapability(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		ss := Object{"deviceId": "remote", "providerId": "codex-app", "id": "example", "title": "Example", "status": "idle"}
		s.workspaces["remote"] = workspaceCache{providers: []Object{{"id": "codex-app", "state": "connected", "capabilities": Object{"history": true}}}}
		s.requestSessionRemoval(ss)
		return s.removeSessionDialog(cx)
	}, nsgotest.Size(390, 700), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomPhone}))
	app.WaitFor("text:请更新被控端的 ReignHub 后再移除会话。", time.Second)
	if !app.Find("id:confirm-remove-session").Props.Disabled || app.Exists("id:delete-original-session") {
		t.Fatal("offered an unsupported removal")
	}
}
