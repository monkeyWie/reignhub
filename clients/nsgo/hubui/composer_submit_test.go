package hubui

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestComposerShiftReturnInsertsNewlineWithoutSending(t *testing.T) {
	if nsgotest.Target() == "" {
		t.Skip("modified native editor keys require a platform/browser target")
	}
	f := &delayedSendAPI{demoAPI: newDemoAPI(), release: make(chan struct{})}
	close(f.release)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.devices = []Object{{"id": "demo-device", "connected": true}}
		s.target = "demo-device"
		s.providers = demoProviders()
		s.selected = Object{"id": "demo-chat", "providerId": "codex-app"}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		return s.conversation(cx, true)
	}, nsgotest.Size(1000, 844), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	editor := app.Find("id:chat-input").ID
	app.Type("id:chat-input", "第一行 🙂")
	app.Key("shift+enter")
	app.Type("id:chat-input", "第二行")
	if v := app.Find("id:chat-input"); v.Text != "第一行 🙂\n第二行" || v.ID != editor || f.sends.Load() != 0 {
		t.Fatalf("Shift+Return submitted or lost newline: %q, sends=%d", v.Text, f.sends.Load())
	}
	// Use actual native selection keys: the headless Select helper only emits
	// a selection notification and does not move a platform editor's caret.
	app.Key("mod+a")
	app.Key("shift+enter")
	if v := app.Find("id:chat-input"); v.Text != "\n" || f.sends.Load() != 0 {
		t.Fatalf("newline did not replace the selected range: %q", v.Text)
	}
	app.Type("id:chat-input", "单独回车发送")
	app.Key("enter")
	app.WaitUntil(time.Second, func() bool { return f.sends.Load() == 1 && app.Find("id:chat-input").Text == "" })
}

func TestComposerReturnClearsWithoutReplacingEditor(t *testing.T) {
	f := &delayedSendAPI{demoAPI: newDemoAPI(), release: make(chan struct{})}
	close(f.release)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, f)
		s.devices = []Object{{"id": "demo-device", "connected": true}}
		s.target = "demo-device"
		s.providers = demoProviders()
		s.selected = Object{"id": "demo-chat", "providerId": "codex-app"}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		return s.conversation(cx, true)
	}, nsgotest.Size(1000, 844), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	editor := app.Find("id:chat-input").ID
	for i := 0; i < 12; i++ {
		app.Type("id:chat-input", fmt.Sprintf("检查回车发送 %d 🙂", i))
		app.Submit("id:chat-input")
		app.WaitUntil(time.Second, func() bool { return f.sends.Load() == int32(i+1) && !app.Exists("id:send-loading") })
		if v := app.Find("id:chat-input"); v.Text != "" || v.ID != editor {
			t.Fatalf("Return %d left text %q or replaced editor", i, v.Text)
		}
	}
	app.Type("id:chat-input", "下一条草稿")
	app.Settle()
	if app.Find("id:chat-input").Text != "下一条草稿" {
		t.Fatal("new draft lost")
	}
}

func TestComposerSwitchesOneButtonBetweenSendAndStop(t *testing.T) {
	f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 4)}
	active := Object{"turns": []Object{{"id": "active", "status": "inProgress"}}}
	app, s := conversationFixture(t, f, 390, active, true)
	app.Post(func() {
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"interrupt": true, "steer": true}}}
		s.changed()
	})
	const button = "id:send-message"
	id := app.Find(button).ID
	check := func(label string, disabled, busy bool) {
		t.Helper()
		app.WaitUntil(time.Second, func() bool {
			v := app.Find(button)
			return v.ID == id && v.Props.Label == label && v.Props.Disabled == disabled && v.Props.Busy == busy
		})
	}
	request := func(method string) retryRequest {
		t.Helper()
		select {
		case r := <-f.requests:
			if str(r.params, "method") != method || str(r.params, "turn") != "active" {
				t.Fatalf("expected %s on the active turn, got %v", method, r.params)
			}
			return r
		case <-time.After(time.Second):
			t.Fatalf("missing %s request", method)
			return retryRequest{}
		}
	}
	check("停止生成", false, false)
	app.Submit("id:chat-input") // Return in an empty editor must not interrupt.
	app.Type("id:chat-input", "continue here")
	check("发送消息", false, false)
	app.Press(button)
	send := request("steer")
	check("正在发送", true, true)
	spinner := app.Find("id:send-loading").ID
	app.Type("id:chat-input", "next draft")
	check("正在发送", true, true)
	app.Clear("id:chat-input")
	if app.Find("id:send-loading").ID != spinner || app.Exists("text:发送中…") {
		t.Fatal("editing replaced the spinner or the message showed a second sending indicator")
	}
	send.result <- nil
	check("停止生成", false, false)
	app.Post(func() { s.uploads = []*Upload{{Name: "notes.txt", Status: "uploading"}}; s.changed() })
	check("发送消息", true, false)
	app.Post(func() { s.uploads[0].Status = "ready"; s.changed() })
	check("发送消息", false, false)
	app.Post(func() { s.uploads = nil; s.changed() })
	check("停止生成", false, false)
	app.Press(button)
	stop := request("interrupt")
	check("正在停止生成", true, true)
	app.Type("id:chat-input", "keep this draft")
	stop.result <- nil
	check("发送消息", false, false)
	if app.Find("id:chat-input").Text != "keep this draft" || len(f.requests) != 0 {
		t.Fatal("interrupt completion changed the draft or issued another request")
	}
}

func TestUnreachableOwnerPreservesDraftUntilExplicitSendAfterRecovery(t *testing.T) {
	f := &retryMessageAPI{demoAPI: newDemoAPI(), requests: make(chan retryRequest, 4)}
	row := Object{"id": "demo-chat", "providerId": "codex-app"}
	unreachable := copyObject(row)
	unreachable["writeAccess"] = "readOnly"
	turns := []Object{{"id": "active", "status": "inProgress"}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.selected, s.target = row, "demo-device"
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"steer": true, "interrupt": true}}}
		s.applyCataloguePage("codex-app", []Object{row}, true)
		// Stale history must neither clear nor later revive the writer lock.
		s.setTranscript(Object{"session": row, "turns": turns})
		return s.conversation(cx, true)
	}, nsgotest.Size(1000, 844), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	const draft = "再检查一下这个问题"
	app.Type("id:chat-input", draft)
	app.Post(func() {
		s.applyCataloguePage("codex-app", []Object{unreachable}, true)
		s.setTranscript(Object{"session": row, "turns": turns})
	})
	app.WaitFor("id:locked-composer", time.Second)
	if app.Exists("id:chat-input") || app.Exists("id:send-message") || s.draft.GetUntracked() != draft {
		t.Fatal("locked composer lost its draft or offered a write")
	}
	app.Post(func() {
		s.applyCataloguePage("codex-app", []Object{row}, true)
		s.setTranscript(Object{"session": unreachable, "turns": turns})
	})
	app.WaitFor("id:send-message", time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:send-message").Props.Disabled })
	if len(f.requests) != 0 || app.Find("id:chat-input").Text != draft || app.Find("id:send-message").Props.Label != "发送消息" {
		t.Fatal("recovery consumed the draft or kept the session blocked")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.requests) == 1 })
	request := <-f.requests
	if str(request.params, "method") != "steer" || str(request.params, "text") != draft {
		t.Fatalf("recovery submitted the wrong operation: %v", request.params)
	}
	request.result <- nil
}

// Replay an editor's late change notification after submission. Delivery and
// navigation may complete independently of the native text callback.
func TestSubmittedDraftEchoDoesNotRestoreOrEraseNewInput(t *testing.T) {
	f := &delayedSendAPI{demoAPI: newDemoAPI(), release: make(chan struct{})}
	app, s := conversationFixture(t, f, 390, Object{}, true)
	const sent = "  同样的内容 🙂  "
	app.Type("id:chat-input", sent)
	app.Press("id:send-message")
	app.WaitFor("id:send-loading", time.Second)
	app.Post(func() { s.cx.Post(func() { s.changeDraft(sent) }) })
	app.Settle()
	if app.Find("id:chat-input").Text != "" {
		t.Fatal("late submitted-value echo restored consumed draft")
	}
	app.Type("id:chat-input", sent)
	close(f.release)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:send-loading") })
	if app.Find("id:chat-input").Text != sent {
		t.Fatal("new identical draft was consumed by old completion")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return f.sends.Load() == 2 && !app.Exists("id:send-loading") })
	if app.Find("id:chat-input").Text != "" {
		t.Fatal("second explicit send was not consumed")
	}
	// A delayed submit must not restore input or send again while disconnected.
	app.Post(func() {
		s.cx.Post(func() {
			s.devices[0]["connected"] = false
			s.draft.Set("离线草稿")
			s.submitDraft(sent, "send")
		})
	})
	app.Settle()
	if app.Find("id:chat-input").Text != "离线草稿" || f.sends.Load() != 2 {
		t.Fatal("offline submit replaced/replayed draft")
	}
}

// Drive AppKit's marked-text and commit operations through a visual wrap.
func TestComposerPinyinAcrossSoftWrap(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the AppKit text input client")
	}
	const field = "id:chat-input"
	f := &delayedSendAPI{demoAPI: newDemoAPI(), release: make(chan struct{})}
	close(f.release)
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Focus(field)
	setDraft := func(text string) {
		app.Post(func() { s.changeDraft(text) })
		app.Settle()
	}
	// Measure the second-line boundary with the actual font and viewport.
	setDraft("行\n行")
	height := app.Find(field).Frame.Size.Height
	count := sort.Search(200, func(n int) bool {
		setDraft(strings.Repeat("字", n))
		return app.Find(field).Frame.Size.Height > height
	})
	if count < 2 || count == 200 {
		t.Fatal("could not locate the wrap boundary", height, count)
	}
	prefix := strings.Repeat("字", count-1)
	setDraft(prefix)
	app.Key("mod+end")
	app.Compose(field, "h")
	app.Compose(field, "hou")
	app.Commit(field, "后")
	if got := app.Find(field).Text; got != prefix+"后" {
		t.Fatalf("candidate did not replace the marked pinyin: suffix %q", strings.TrimPrefix(got, prefix))
	}
	if app.Find(field).Frame.Size.Height <= height || s.draft.GetUntracked() != prefix+"后" || f.sends.Load() != 0 {
		t.Fatal("wrapped candidate did not remain in the expanded draft")
	}
}

func TestAndroidSendDuringComposition(t *testing.T) {
	if nsgotest.Target() != "android" {
		t.Skip("requires Android InputConnection and a native composing span")
	}
	f := &delayedSendAPI{demoAPI: newDemoAPI(), release: make(chan struct{})}
	app, s := conversationFixture(t, f, 360, Object{}, true)
	const field = "id:chat-input"
	app.Press(field)
	app.Type(field, "检查文件 🙂 ")
	app.Compose(field, "test")
	app.Settle()
	editor := app.Find(field).ID
	before := previewValue(app, func() string { return s.draft.GetUntracked() })
	if before != "检查文件 🙂 test" || !previewValue(app, func() bool { return s.composerComposing }) {
		t.Fatalf("missing native preedit in draft: %q", before)
	}
	app.Screenshot("ime-before-send")
	app.Press("id:send-message")
	app.WaitUntil(2*time.Second, func() bool { return f.sends.Load() == 1 })
	app.Advance(300 * time.Millisecond)
	app.Screenshot("ime-after-send")
	if !previewValue(app, func() bool {
		sent := s.outgoing[s.key()]
		return !s.composerComposing && s.draft.GetUntracked() == "" && len(sent) == 1 && sent[0].Text == before
	}) {
		t.Fatal("the editor must finish composing and queue the complete draft once")
	}
	if app.Find(field).Text != "" || app.Find(field).ID != editor || !app.Find(field).Focused {
		t.Fatalf("unexpected editor after send, focused=%v text=%q", app.Find(field).Focused, app.Find(field).Text)
	}
	app.Type(field, "下一条")
	close(f.release)
	app.WaitForGone("id:send-loading", 2*time.Second)
	if app.Find(field).Text != "下一条" || f.sends.Load() != 1 {
		t.Fatal("send completion clobbered the next draft or sent twice")
	}
}
