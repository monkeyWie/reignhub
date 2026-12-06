package hubui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type questionSubmission struct {
	target  string
	request Object
	result  chan error
}
type questionAPI struct {
	*demoAPI
	lock      sync.Mutex
	approvals []Object
	writes    chan questionSubmission
}

func (f *questionAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "approvals" {
		f.lock.Lock()
		defer f.lock.Unlock()
		return append([]Object{}, f.approvals...), nil
	}
	if method == "client.call" && str(r, "method") == "decide" {
		submission := questionSubmission{target, r, make(chan error, 1)}
		select {
		case f.writes <- submission:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case err := <-submission.result:
			if err == nil {
				f.lock.Lock()
				kept := []Object{}
				for _, a := range f.approvals {
					if str(a, "id") != str(r, "approval") {
						kept = append(kept, a)
					}
				}
				f.approvals = kept
				f.lock.Unlock()
			}
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.demoAPI.Call(ctx, method, p, target, r)
}
func questionUIFixture(t *testing.T, width core.Points, dark, optional bool, questions ...Object) (*nsgotest.App, *questionAPI) {
	t.Helper()
	return questionUIFixtureEnv(t, width, core.Environment{Dark: dark}, optional, questions...)
}

func questionUIFixtureEnv(t *testing.T, width core.Points, env core.Environment, optional bool, questions ...Object) (*nsgotest.App, *questionAPI) {
	t.Helper()
	if len(questions) == 0 {
		questions = []Object{
			{"id": "scope", "question": "这次调整希望应用到哪些设备？", "options": []Object{{"label": "仅当前设备", "description": "只调整这台设备上的显示方式。"}, {"label": "所有已连接设备", "description": "保持本机与远程设备的体验一致。"}}},
			{"id": "notes", "question": "还有其他要求吗？"},
		}
	}
	f := &questionAPI{demoAPI: newDemoAPI(), writes: make(chan questionSubmission, 4), approvals: []Object{
		{"id": "question", "sessionId": "demo-chat", "allowSkip": optional, "questions": questions},
		{"id": "foreign", "sessionId": "unopened-session", "questions": []Object{{"id": "other", "question": "Must not show"}}},
	}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		// Test the real session subscription and decisions with an isolated
		// directory. OS window occlusion must not suspend this form fixture.
		s := newState(cx, f)
		s.loadAppearance()
		s.setAppearance(choose(env.Dark, "dark", "light"))
		s.ready = true
		s.devices = []Object{{"id": "demo-device", "name": "Test device", "connected": true}}
		s.workspaces = map[string]workspaceCache{"demo-device": {providers: demoProviders()}}
		for _, session := range f.sessions {
			session = copyObject(session)
			session["deviceId"] = "demo-device"
			s.sessions = append(s.sessions, session)
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(width, 844), nsgotest.Environment(env))
	openDemoChat(t, app)
	app.WaitFor("id:question-card-question", 3*time.Second)
	return app, f
}
func awaitQuestion(t *testing.T, f *questionAPI) questionSubmission {
	t.Helper()
	select {
	case write := <-f.writes:
		return write
	case <-time.After(3 * time.Second):
		t.Fatal("question answer not sent")
		return questionSubmission{}
	}
}

func TestQuestionOptionsCustomAnswersAndRecovery(t *testing.T) {
	for _, width := range []core.Points{390, 1100} {
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%g-dark-%t", width, dark), func(t *testing.T) {
				app, f := questionUIFixture(t, width, dark, false)
				if app.Exists("id:question-card-foreign") || app.Exists("id:approve-question") || app.Exists("id:question-skip-question") {
					t.Fatal("question shown as unrelated permission or skippable sync request")
				}
				if !app.Find("id:question-submit-question").Props.Disabled {
					t.Fatal("empty answer can submit")
				}
				activateTestControl(app, "question-option-question-0-1")
				app.WaitFor("id:question-input-question-1", time.Second)
				if len(f.writes) != 0 {
					t.Fatal("submitted before all required questions were answered")
				}
				app.Type("id:question-input-question-1", "保留键盘操作")
				activateTestControl(app, "question-back-question")
				if !app.Find("id:question-option-question-0-1").Props.Checked {
					t.Fatal("back navigation lost choice")
				}
				if !app.Find("id:question-submit-question").Props.Disabled {
					t.Fatal("Send must apply only to custom text")
				}
				app.Screenshot(fmt.Sprintf("question-options-%g-dark-%t", width, dark))
				activateTestControl(app, "question-option-question-0-1")
				app.WaitFor("id:question-input-question-1", time.Second)
				activateTestControl(app, "question-submit-question")
				write := awaitQuestion(t, f)
				if write.target != "demo-device" || str(write.request, "session") != "demo-chat" || str(write.request, "provider") != "codex-app" {
					t.Fatalf("answer routed incorrectly: %+v", write)
				}
				answers := object(object(write.request["decision"])["answers"])
				if object(answers["scope"])["answers"].([]string)[0] != "所有已连接设备" || object(answers["notes"])["answers"].([]string)[0] != "保留键盘操作" {
					t.Fatalf("wrong answers: %v", answers)
				}
				app.WaitFor("id:question-submit-question-loading", time.Second)
				if !app.Find("id:question-input-question-1").Props.Disabled {
					t.Fatal("pending answer remains editable")
				}
				app.PressAt("id:question-submit-question", core.Point{X: 8, Y: 8})
				if len(f.writes) != 0 {
					t.Fatal("duplicate submission")
				}
				write.result <- errors.New("Fixture: connection rejected before submission")
				app.WaitUntil(time.Second, func() bool { return !app.Find("id:question-submit-question").Props.Disabled })
				activateTestControl(app, "question-submit-question")
				retry := awaitQuestion(t, f)
				retry.result <- nil
				app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
			})
		}
	}
}

func TestQuestionDesktopReturnAdvancesAndSends(t *testing.T) {
	if nsgotest.Target() != "macos" && nsgotest.Target() != "web" && nsgotest.Target() != "windows" && nsgotest.Target() != "linux" {
		t.Skip("requires desktop editor key events")
	}
	app, f := questionUIFixture(t, 1100, false, true)
	const first, last = "id:question-input-question-0", "id:question-input-question-1"
	app.Type(first, " ")
	app.Key("enter")
	if !app.Exists(first) || !app.Find("id:question-submit-question").Props.Disabled {
		t.Fatal("Return accepted a blank optional answer")
	}
	app.Type(first, "第一行")
	app.Key("shift+enter")
	app.Type(first, "第二行")
	app.Key("enter")
	app.WaitFor(last, time.Second)
	if len(f.writes) != 0 {
		t.Fatal("Return submitted before the last question")
	}
	app.Type(last, "完成")
	app.Key("enter")
	write := awaitQuestion(t, f)
	answers := object(object(write.request["decision"])["answers"])
	if object(answers["scope"])["answers"].([]string)[0] != "第一行\n第二行" || object(answers["notes"])["answers"].([]string)[0] != "完成" {
		t.Fatalf("unexpected answers: %v", answers)
	}
	write.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
}

func TestQuestionMobileReturnInsertsNewline(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a simulated phone keyboard")
	}
	app, f := questionUIFixtureEnv(t, 390, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}, false, Object{"id": "notes", "question": "还有其他要求吗？"})
	const field = "id:question-input-question-0"
	app.Type(field, "第一行")
	app.Submit(field)
	app.Type(field, "第二行")
	if got := app.Find(field).Text; got != "第一行\n第二行" || len(f.writes) != 0 {
		t.Fatalf("mobile Return changed the answer to %q, submissions=%d", got, len(f.writes))
	}
	activateTestControl(app, "question-submit-question")
	write := awaitQuestion(t, f)
	answers := object(object(write.request["decision"])["answers"])
	if object(answers["notes"])["answers"].([]string)[0] != "第一行\n第二行" {
		t.Fatalf("multiline answer lost: %v", answers)
	}
	write.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
}

func TestQuestionLongAnswerOnPhone(t *testing.T)     { testQuestionLongAnswerOnPhone(t, false) }
func TestQuestionLongAnswerOnPhoneDark(t *testing.T) { testQuestionLongAnswerOnPhone(t, true) }

func testQuestionLongAnswerOnPhone(t *testing.T, dark bool) {
	app, f := questionUIFixtureEnv(t, 320, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Dark: dark}, true, Object{"id": "notes", "question": "这个方案还有哪些地方需要调整？", "options": []Object{{"label": "保持现状"}, {"label": "调整交互"}}})
	const field = "id:question-input-question-0"
	answer := strings.Repeat("请在窄屏上保留完整的输入内容，换行后也能继续编辑。", 12)
	app.Press(field)
	app.Type(field, answer)
	app.WaitUntil(time.Second, func() bool { return app.Find(field).Bounds().Size.Height >= 100 })
	if nsgotest.Target() == "android" || nsgotest.Target() == "ios_simulator" {
		app.WaitUntil(3*time.Second, func() bool {
			bar := globalBounds(app.Find("id:question-response-question"))
			list := globalBounds(app.Find("id:chat-message-list"))
			gap := list.Origin.Y + list.Size.Height - bar.Origin.Y - bar.Size.Height
			return gap >= 0 && gap <= 16
		})
	}
	editor := globalBounds(app.Find(field))
	send := globalBounds(app.Find("id:question-submit-question"))
	bar := globalBounds(app.Find("id:question-response-question"))
	if editor.Size.Height > 111 || editor.Origin.X+editor.Size.Width > bar.Origin.X+bar.Size.Width || send.Origin.Y < editor.Origin.Y+editor.Size.Height || send.Origin.Y+send.Size.Height > bar.Origin.Y+bar.Size.Height {
		t.Fatalf("long answer escaped response area: editor=%v send=%v bar=%v", editor, send, bar)
	}
	app.Screenshot(fmt.Sprintf("phone-question-long-%t", dark))
	activateTestControl(app, "question-submit-question")
	write := awaitQuestion(t, f)
	if got := object(object(object(write.request["decision"])["answers"])["notes"])["answers"].([]string)[0]; got != answer {
		t.Fatal("long answer truncated on submit")
	}
	write.result <- nil
}

// Start with the answer above the middle of a long transcript. A reveal
// that merely keeps the editor on screen leaves later replies above the IME.
func TestPhoneQuestionAboveLaterMessagesMeetsKeyboard(t *testing.T) {
	testPhoneQuestionAtKeyboard(t, strings.Repeat("先确认一下项目范围。\n\n", 9), false)
}

func TestPhoneQuestionNearHistoryStartMeetsKeyboard(t *testing.T) {
	testPhoneQuestionAtKeyboard(t, "先确认一下项目范围。", true)
}

func testPhoneQuestionAtKeyboard(t *testing.T, preceding string, screenshot bool) {
	switch nsgotest.Target() {
	case "", "android", "ios_simulator", "ios":
	default:
		t.Skip("requires a phone software keyboard")
	}
	const draft = "稍后再发的消息"
	items := []Object{
		{"id": "before", "role": "assistant", "text": preceding},
		{"id": "ask", "role": "assistant", "type": "agentMessage"},
		{"id": "after", "role": "assistant", "text": strings.Repeat("Later message.\n\n", 26)},
	}
	page := Object{"turns": []Object{{"id": "turn", "status": "completed", "items": items}}}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.width.Set(390)
		s.target, s.selected = "demo-device", Object{"id": "demo-chat", "providerId": "codex-app", "title": "消息"}
		s.devices = []Object{{"id": s.target, "connected": true}}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.draft.Set(draft)
		s.setTranscript(page)
		s.setApprovals([]Object{{"id": "inline", "sessionId": str(s.selected, "id"), "turnId": "turn", "allowSkip": true, "params": Object{"itemId": "ask"}, "questions": []Object{{"id": "q", "question": "还有哪些地方需要调整？"}}}})
		return core.View{Style: fill.Merge(core.Style{PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea}}), Children: []core.Node{s.conversation(cx, true)}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	const bar = "id:question-response-inline"
	const field = "id:question-input-inline-0"
	app.WaitFor(bar, 3*time.Second)
	app.Settle()
	b := globalBounds(app.Find(field))
	// Keep the editor below the floating header and the phone's safe area.
	offset := app.Find("id:chat-message-list").Offset.Y + b.Origin.Y - 180
	app.Post(func() { s.timeline.list.ScrollTo(core.Point{Y: max(0, offset)}, false) })
	app.WaitUntil(3*time.Second, func() bool {
		y := globalBounds(app.Find(field)).Origin.Y
		return y >= 110 && y <= s.cx.Env().Window().Height/2
	})
	app.Settle()
	app.Press(field)
	app.WaitUntil(2*time.Second, func() bool { return app.Find(field).Focused })
	if nsgotest.Target() == "" {
		app.SetEnvironment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, KeyboardHeight: 300})
	}
	app.WaitUntil(3*time.Second, func() bool {
		b := globalBounds(app.Find(bar))
		gap := s.cx.Env().Window().Height - s.cx.Env().KeyboardHeight() - b.Origin.Y - b.Size.Height
		return s.cx.Env().KeyboardHeight() > 0 && gap >= 0 && gap <= 16
	})
	app.Type(field, "补充回答")
	if app.Exists("id:jump-to-latest") {
		t.Fatal("jump-to-latest covers answer actions")
	}
	if screenshot {
		app.Screenshot("phone-inline-answer-at-keyboard")
	}
	app.Post(s.cx.DismissKeyboard)
	if nsgotest.Target() == "" {
		app.SetEnvironment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone})
	}
	app.WaitUntil(3*time.Second, func() bool {
		return s.cx.Env().KeyboardHeight() == 0 && app.Find("id:composer-card").Bounds().Size.Height > 30
	})
	if app.Find("id:chat-input").Text != draft || app.Find(field).Text != "补充回答" {
		t.Fatal("closing the keyboard lost a draft")
	}
}

func TestQuestionSkipAndSessionNavigation(t *testing.T) {
	app, f := questionUIFixture(t, 1100, false, true)
	app.Type("id:question-input-question-0", "custom draft")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:question-input-question-0").Text == "custom draft" })
	activateTestControl(app, sessionRowID("all", Object{"deviceId": "demo-device", "providerId": "pi", "id": "demo-pi"}))
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
	activateTestControl(app, sessionRowID("all", Object{"deviceId": "demo-device", "providerId": "codex-app", "id": "demo-chat"}))
	app.WaitFor("id:question-input-question-0", 3*time.Second)
	if app.Find("id:question-input-question-0").Text != "custom draft" {
		t.Fatalf("navigation lost answer draft: %q", app.Find("id:question-input-question-0").Text)
	}
	activateTestControl(app, "question-skip-question")
	app.WaitFor("id:question-input-question-1", time.Second)
	activateTestControl(app, "question-skip-question")
	write := awaitQuestion(t, f)
	if str(object(write.request["decision"]), "decision") != "skip" || len(object(object(write.request["decision"])["answers"])) != 0 {
		t.Fatal("skip sent an answer")
	}
	write.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
}

func TestQuestionOptionConfirmsImmediatelyAndCanRetryRejection(t *testing.T) {
	app, f := questionUIFixture(t, 1100, false, false, Object{"id": "choice", "question": "选择范围", "options": []Object{{"label": "当前设备"}, {"label": "所有设备"}}})
	activateTestControl(app, "question-option-question-0-1")
	write := awaitQuestion(t, f)
	answers := object(object(write.request["decision"])["answers"])
	if object(answers["choice"])["answers"].([]string)[0] != "所有设备" {
		t.Fatalf("wrong option submitted: %v", answers)
	}
	app.WaitFor("id:question-option-loading-question", time.Second)
	if !app.Find("id:question-submit-question").Props.Disabled || app.Exists("id:question-submit-question-loading") {
		t.Fatal("option submission used the custom Send control")
	}
	app.PressAt("id:question-option-question-0-1", core.Point{X: 8, Y: 8})
	if len(f.writes) != 0 {
		t.Fatal("duplicate option submission")
	}
	write.result <- errors.New("Fixture: rejected before submission")
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:question-option-question-0-1").Props.Disabled })
	if !app.Find("id:question-option-question-0-1").Props.Checked {
		t.Fatal("rejection lost chosen answer")
	}
	activateTestControl(app, "question-option-question-0-1")
	retry := awaitQuestion(t, f)
	retry.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
}

func TestQuestionCustomTextMatchingOptionStillRequiresSend(t *testing.T) {
	app, f := questionUIFixture(t, 1100, false, false, Object{"id": "choice", "question": "选择范围", "options": []Object{{"label": "当前设备"}}})
	app.Type("id:question-input-question-0", "当前设备")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:question-input-question-0").Text == "当前设备" })
	if len(f.writes) != 0 || app.Find("id:question-option-question-0-0").Props.Checked {
		t.Fatal("custom text was treated as an option click")
	}
	activateTestControl(app, "question-submit-question")
	write := awaitQuestion(t, f)
	answers := object(object(write.request["decision"])["answers"])
	if object(answers["choice"])["answers"].([]string)[0] != "当前设备" {
		t.Fatalf("custom answer lost: %v", answers)
	}
	write.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
}

func TestQuestionCompactResponseAndDismissal(t *testing.T) {
	for _, width := range []core.Points{320, 1100} {
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%g-dark-%t", width, dark), func(t *testing.T) {
				app, f := questionUIFixture(t, width, dark, true, Object{"id": "status", "question": "切换到其他会话再切回来，消息会恢复到最新吗？", "options": []Object{
					{"label": "仍然停在旧消息"}, {"label": "切回来就恢复了"}, {"label": "还没试过"},
				}})
				if app.Exists("text:1 / 1") || app.Exists("id:question-back-question") {
					t.Fatal("single question has redundant step navigation")
				}
				app.Focus("id:question-input-question-0")
				app.Settle()
				option := globalBounds(app.Find("id:question-option-icon-question-0-0"))
				for _, id := range []string{"question-heading-icon-question", "question-input-icon-question"} {
					b := globalBounds(app.Find("id:" + id))
					if dx := b.Origin.X + b.Size.Width/2 - option.Origin.X - option.Size.Width/2; dx < -.5 || dx > .5 {
						t.Fatalf("leading icon columns differ: %s delta %g", id, dx)
					}
				}
				bar := globalBounds(app.Find("id:question-response-question"))
				for _, id := range []string{"question-input-question-0", "question-skip-question", "question-submit-question"} {
					b := globalBounds(app.Find("id:" + id))
					if b.Origin.X < bar.Origin.X || b.Origin.X+b.Size.Width > bar.Origin.X+bar.Size.Width+1 || b.Origin.Y < bar.Origin.Y || b.Origin.Y+b.Size.Height > bar.Origin.Y+bar.Size.Height+1 {
						t.Fatalf("response control escaped its shared row: %s %+v in %+v", id, b, bar)
					}
					if delta := b.Origin.Y + b.Size.Height/2 - bar.Origin.Y - bar.Size.Height/2; delta < -1 || delta > 1 {
						t.Fatalf("response control is not vertically centered: %s %g", id, delta)
					}
				}
				app.Screenshot(fmt.Sprintf("question-compact-%g-dark-%t", width, dark))
				app.Type("id:question-input-question-0", "暂存的自定义回答")
				activateTestControl(app, "question-dismiss-question")
				write := awaitQuestion(t, f)
				if decision := object(write.request["decision"]); str(decision, "decision") != "skip" || len(object(decision["answers"])) != 0 {
					t.Fatal("dismissal submitted the draft")
				}
				write.result <- nil
				app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-question") })
			})
		}
	}
}

func TestQuestionKeepsSourcePositionAcrossSyncAndSkip(t *testing.T) {
	page := Object{"turns": []Object{{"id": "turn", "status": "completed", "items": []Object{
		{"id": "u", "role": "user", "text": "Start"}, {"id": "ask", "role": "assistant", "type": "agentMessage"}, {"id": "final", "role": "assistant", "text": "Finished"},
	}}}}
	form := Object{"id": "optional", "sessionId": "demo-chat", "turnId": "turn", "allowSkip": true, "params": Object{"itemId": "ask"}, "questions": []Object{{"id": "q", "question": "Which device?"}}}
	f := &questionAPI{demoAPI: newDemoAPI(), writes: make(chan questionSubmission, 1)}
	app, s := conversationFixture(t, f, 390, page, true)
	app.Post(func() { s.setApprovals([]Object{form}); s.changed() })
	const card = "id:question-card-optional"
	app.WaitFor(card, time.Second)
	q := app.Find(card).Bounds()
	u, final := app.Find("id:message-turn|u").Bounds(), app.Find("id:message-turn|final").Bounds()
	if q.Origin.Y < u.Origin.Y+u.Size.Height-1 || q.Origin.Y+q.Size.Height > final.Origin.Y+1 {
		t.Fatal("question lost its place between prompt and final reply", u, q, final)
	}
	app.Press("id:question-skip-optional")
	write := awaitQuestion(t, f)
	write.result <- nil
	app.WaitUntil(2*time.Second, func() bool { return !app.Exists(card) })
	app.Post(func() { s.setTranscript(page); s.changed() })
	app.Settle()
	if app.Exists(card) || !app.Exists("id:message-turn|final") {
		t.Fatal("history refresh changed the skipped state or the final reply")
	}
}

type delayedQuestionPoll struct {
	*questionAPI
	reads chan chan []Object
}

func (f *delayedQuestionPoll) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.call" || str(r, "method") != "approvals" {
		return f.questionAPI.Call(ctx, method, p, target, r)
	}
	result := make(chan []Object, 1)
	select {
	case f.reads <- result:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case pending := <-result:
		return pending, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestQuestionSkipDiscardsEarlierPoll(t *testing.T) {
	f := &delayedQuestionPoll{questionAPI: &questionAPI{demoAPI: newDemoAPI(), writes: make(chan questionSubmission, 1)}, reads: make(chan chan []Object, 1)}
	app, s := conversationFixture(t, f, 390, Object{}, true)
	form := Object{"id": "q", "sessionId": "demo-chat", "allowSkip": true, "questions": []Object{{"id": "a", "question": "Pick a device"}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	nextRead := make(chan struct{}, 1)
	app.Post(func() {
		w := &sessionStream{s: s, ctx: ctx, key: s.key(), session: "demo-chat", target: s.target, provider: "codex-app", approvals: nextRead}
		s.stream = w
		s.setApprovals([]Object{form})
		s.changed()
		go w.pollApprovals()
	})
	receive := func() chan []Object {
		t.Helper()
		select {
		case answer := <-f.reads:
			return answer
		case <-time.After(3 * time.Second):
			t.Fatal("pending approval read did not start")
			return nil
		}
	}
	app.Settle()
	old := receive()
	app.Press("id:question-skip-q")
	write := awaitQuestion(t, f.questionAPI)
	write.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:question-card-q") })
	old <- []Object{form}
	nextRead <- struct{}{}
	fresh := receive()
	app.Settle()
	if app.Exists("id:question-card-q") {
		t.Fatal("late approval response reopened a skipped question")
	}
	newForm := copyObject(form)
	newForm["id"] = "next"
	fresh <- []Object{newForm}
	app.WaitFor("id:question-card-next", time.Second)
}
