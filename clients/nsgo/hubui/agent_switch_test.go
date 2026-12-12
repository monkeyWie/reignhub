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
func TestAgentAvailabilityPreservesCatalogueOrder(t *testing.T) {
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
			app.Focus("id:chat-input")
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
	app.Press("id:inherited-history")
	app.WaitFor("text:old answer", time.Second)
}
