package hubui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type sessionMenuAPI struct {
	API
	writes chan Object
}

func (f *sessionMenuAPI) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if method == "client.call" && target == "remote" && str(r, "session") == "review" {
		switch str(r, "method") {
		case "session.rename":
			f.writes <- r
			if str(r, "text") == "reject" {
				return nil, errors.New("fixture declined rename")
			}
			return nil, nil
		case "session.fork":
			f.writes <- r
			return Object{"id": "native-fork", "providerId": r["provider"], "cwd": "/srv/reign", "title": "Native fork"}, nil
		case "transcript":
			return Object{"session": Object{"id": "review"}, "turns": []Object{{"id": "t", "items": []Object{{"id": "r", "role": "assistant", "text": "Portable context"}}}}}, nil
		}
	}
	return f.API.Call(ctx, method, params, target, r)
}

func TestSessionMenuActionsDesktop(t *testing.T) { testSessionMenu(t, false) }
func TestSessionMenuActionsPhone(t *testing.T)   { testSessionMenu(t, true) }
func testSessionMenu(t *testing.T, phone bool) {
	t.Helper()
	var s *State
	var source, local Object
	f := &sessionMenuAPI{writes: make(chan Object, 4)}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		f.API = s.api
		s.api = f
		source, local = s.sessions[1], s.sessions[2]
		source["providerId"] = "codex-app"
		source["gitInfo"] = Object{"remoteUrl": "git@host:team/reign.git"}
		caps := object(s.workspace("remote").providers[0]["capabilities"])
		caps["sessionRename"], caps["sessionFork"] = true, true
		if phone {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(375), 1100), 800), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	row := "id:" + sessionRowID("all", source)
	menu := func(sel string) {
		app.WaitUntil(time.Second, func() bool { return !app.Exists("id:session-pin-action") })
		if phone && !app.Exists("id:mobile-sidebar") {
			showSessionDirectory(t, app)
		}
		if phone && nsgotest.Target() != "web" && nsgotest.Target() != "macos" {
			app.LongPress(sel)
		} else {
			app.RightClick(sel)
		}
		app.WaitFor("id:session-pin-action", time.Second)
	}
	menu(row)
	if app.Exists("id:session-edit-project") {
		t.Fatal("Agent without project management offered directory lookup")
	}
	ids := []string{"session-pin-action", "session-rename-action", "session-fork-action", "session-remove-action", "session-open-folder", "session-copy-path", "session-copy-git"}
	lastY := core.Points(-1)
	for _, id := range ids {
		node := app.Find("id:" + id)
		b := globalBounds(node)
		if len(node.Children) < 2 || node.Children[0].Text != "" || node.Children[1].Text == "" || b.Size.Height != choose(phone, core.Points(44), 32) {
			t.Fatalf("expected a leading icon, text and a full-height target for %s: %v", id, b.Size)
		}
		if b.Origin.Y <= lastY {
			t.Fatalf("unexpected menu order at %s", id)
		}
		lastY = b.Origin.Y
	}
	if !app.Find("id:session-open-folder").Props.Disabled || app.Find("id:session-copy-git").Props.Disabled {
		t.Fatal("remote folder or Git availability")
	}
	if !phone {
		app.Hover("id:session-rename-action")
	}
	app.Screenshot("session-menu-" + choose(phone, "phone-dark", "desktop-light"))
	if !phone {
		app.Post(func() { s.setAppearance("dark") })
		app.Hover("id:session-copy-git")
		app.Screenshot("session-menu-desktop-dark")
		app.Post(func() { s.setAppearance("light") })
	}
	app.Press("id:session-copy-path")
	if nsgotest.Target() == "" && app.Clipboard != "/srv/reign" {
		t.Fatal("copied a different path", app.Clipboard)
	}
	menu(row)
	app.Press("id:session-copy-git")
	if nsgotest.Target() == "" && app.Clipboard != "git@host:team/reign.git" {
		t.Fatal("wrong Git address", app.Clipboard)
	}
	menu("id:" + sessionRowID("pinned", local))
	if !app.Find("id:session-copy-git").Props.Disabled {
		t.Fatal("missing origin is actionable")
	}
	app.Press("id:session-copy-path")
	menu(row)
	app.Press("id:session-rename-action")
	app.Clear("id:session-name")
	app.Type("id:session-name", "reject")
	app.Press("id:confirm-rename-session")
	app.WaitFor("text:fixture declined rename", time.Second)
	app.Clear("id:session-name")
	app.Type("id:session-name", "Reviewed")
	app.Press("id:confirm-rename-session")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-rename-session") })
	if s.key() != "local|pi|design" || len(f.writes) != 2 {
		t.Fatal("rename targeted the open session", s.key())
	}
	if phone && !app.Exists("id:mobile-sidebar") {
		showSessionDirectory(t, app)
	}
	if !strings.Contains(app.Find(row).Props.Label, "Reviewed") {
		t.Fatal("new title missing")
	}
	menu(row)
	if app.Find("id:session-fork-action").Props.Label != "创建分叉" {
		t.Fatal("unexpected fork menu label")
	}
	app.Press("id:session-fork-action")
	app.WaitFor("id:fork-original", time.Second)
	if app.Exists("id:project-search") || app.Exists("id:choose-other-folder") {
		t.Fatal("session fork opened a destination browser")
	}
	app.Screenshot("session-fork-" + choose(phone, "phone", "desktop"))
	app.Press("id:fork-other-agent")
	const search = "id:fork-agent-search"
	app.WaitFor(search, time.Second)
	pi := app.Find("id:fork-agent-pi")
	claude := app.Find("id:fork-agent-claude-code")
	if app.Exists("id:fork-agent-codex-app") || !claude.Props.Disabled || globalBounds(pi).Origin.Y >= globalBounds(claude).Origin.Y {
		t.Fatal("incorrect destination Agents or availability order")
	}
	if !phone {
		app.WaitUntil(time.Second, func() bool { return app.Find(search).Focused })
	}
	app.Screenshot("fork-agent-picker-" + choose(phone, "phone", "desktop"))
	app.Type(search, "CLAUDE-CODE")
	if app.Exists("id:fork-agent-pi") || !app.Find("id:fork-agent-claude-code").Props.Disabled {
		t.Fatal("filtering by Agent ID changed availability or kept unrelated results")
	}
	app.Type(search, "xyz")
	app.WaitFor("id:fork-agent-empty", time.Second)
	app.Press(search + "-clear")
	app.WaitFor("id:fork-agent-pi", time.Second)
	if !app.Exists("id:fork-agent-claude-code") || app.Exists(search+"-clear") {
		t.Fatal("clearing the query did not restore the list")
	}
	if phone {
		app.Type(search, " PI ")
		if app.Exists("id:fork-agent-claude-code") {
			t.Fatal("unrelated result in filtered list")
		}
		app.Press("id:fork-agent-pi")
		app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil })
		d := s.projectDraft(s.selected)
		if d.Target != "remote" || d.Agent != "pi" || d.Path != "/srv/reign" || d.History == nil || len(d.History.Messages) != 1 || d.History.Messages[0].Text != "Portable context" || len(f.writes) != 2 {
			t.Fatal("portable fork lost its source workspace or context")
		}
	} else {
		app.Key("Escape")
		app.WaitUntil(time.Second, func() bool { return !app.Exists(search) })
		menu(row)
		app.Press("id:session-fork-action")
		app.WaitFor("id:fork-original", time.Second)
		app.Press("id:fork-original")
		app.WaitUntil(time.Second, func() bool { return s.key() == "remote|codex-app|native-fork" })
		if len(f.writes) != 3 {
			t.Fatal("wrong number of mutations")
		}
	}
}

// The destination restriction belongs to the sidebar, not the transport.
func TestPortableForkWithExplicitDestination(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = &sessionMenuAPI{API: s.api}
		return s.workspaceView(cx)
	})
	app.Post(func() {
		s.forkSessionAt(copyObject(s.sessions[1]), projectLocation{Target: "local", Provider: "pi", Path: "/work/design"})
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil })
	d := s.projectDraft(s.selected)
	if d.Target != "local" || d.Agent != "pi" || d.Path != "/work/design" || d.History == nil || len(d.History.Messages) != 1 {
		t.Fatal("explicit destination was lost")
	}
}
