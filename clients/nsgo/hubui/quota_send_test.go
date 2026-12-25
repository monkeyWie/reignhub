package hubui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type quotaComposerAPI struct {
	agent string
	*demoAPI
	usage, cached   provider.Usage
	hold            chan struct{}
	reads, cancels  atomic.Int32
	sent, scheduled chan Object
	sendErr         error
}

func (f *quotaComposerAPI) Call(ctx context.Context, method string, params Object, target string, r Object) (any, error) {
	if method == "client.call" {
		switch str(r, "method") {
		case "usage":
			if flag(object(r["params"]), "cachedOnly") {
				return f.cached, nil
			}
			if !flag(r, "fresh") || !flag(object(r["params"]), "forSend") || target != "studio" || str(r, "provider") != f.agent {
				return nil, errors.New("wrong usage request")
			}
			f.reads.Add(1)
			if f.hold != nil {
				select {
				case <-f.hold:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return f.usage, nil
		case "quota.list":
			return []Object{}, nil
		case "quota.schedule":
			f.scheduled <- r
			p := object(r["params"])
			return Object{"id": p["id"], "status": "waiting", "resetsAt": p["resetsAt"], "text": r["text"]}, nil
		case "quota.cancel":
			f.cancels.Add(1)
			return nil, nil
		case "send":
			f.sent <- r
			return nil, f.sendErr
		}
	}
	return f.demoAPI.Call(ctx, method, params, target, r)
}

func TestServiceRejectionInConversationPhone(t *testing.T) {
	testServiceRejection(t, provider.PlanExpired, true)
}

func TestServiceRejectionInConversationDesktop(t *testing.T) {
	testServiceRejection(t, provider.InsufficientBalance, false)
}

func TestServiceRejectionInConversationQuota(t *testing.T) {
	testServiceRejection(t, provider.UsageLimitExceeded, true)
}

func testServiceRejection(t *testing.T, code string, phone bool) {
	t.Helper()
	f := &quotaComposerAPI{sendErr: &control.ResponseError{Code: code, Message: "PRIVATE_FIXTURE"}}
	app, s := startQuotaComposer(t, f, phone, false)
	app.Type("id:chat-input", "检查项目状态")
	app.Press("id:send-message")
	text := turnFailureText(locales.In("zh-CN"), code, "codex-app")
	app.WaitFor("text:"+text, 2*time.Second)
	if app.Exists("text:PRIVATE_FIXTURE") || len(f.sent) != 1 || len(f.scheduled) != 0 {
		t.Fatal("unsafe diagnostic or automatic resubmission")
	}
	if previewValue(app, s.quotaLimited) != (code == provider.UsageLimitExceeded) {
		t.Fatal("wrong recovery action after immediate refusal")
	}
	app.Screenshot("service-rejection-" + code)
}

func TestServiceFailureOverridesOldUsage(t *testing.T) {
	app, s := startQuotaComposer(t, &quotaComposerAPI{}, true, true)
	for _, code := range []string{provider.PlanExpired, provider.BillingIssue, provider.SpendLimitExceeded,
		provider.ModelNotIncluded, provider.RateLimitExceeded, provider.AccountRestricted, provider.ServerOverloaded,
		provider.SessionBudgetExceeded, provider.AgentLoginExpired, provider.InsufficientBalance} {
		for _, lang := range []string{"en", "zh-Hans"} {
			l := locales.In(lang)
			if text := turnFailureText(l, code, "fixture"); text == "" || text == l.TurnFailed() {
				t.Fatalf("missing %s feedback for %s", lang, code)
			}
		}
		if previewValue(app, func() bool {
			s.usageSnapshots = map[usageRoute]provider.Usage{{s.target, "codex-app"}: quotaSample(100, time.Now().Unix()+3600)}
			objects(s.transcript["turns"])[0]["failureCode"] = code
			return s.quotaLimited()
		}) {
			t.Fatalf("offered a scheduled send for %s", code)
		}
	}
}

func quotaSample(used float64, at int64) provider.Usage {
	return provider.Usage{ObservedAt: time.Now().UnixMilli(), AccountKey: strings.Repeat("a", 64), Windows: []provider.UsageWindow{{UsedPercent: used, Minutes: 300, ResetsAt: at}}}
}

func startQuotaComposer(t *testing.T, f *quotaComposerAPI, phone, failed bool) (*nsgotest.App, *State) {
	t.Helper()
	if f.agent == "" {
		f.agent = "codex-app"
	}
	f.demoAPI = newDemoAPI()
	f.sent, f.scheduled = make(chan Object, 4), make(chan Object, 4)
	var s *State
	width := choose(phone, core.Points(320), 860)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		s.setAppearance(choose(phone, "dark", "light"))
		s.width.Set(width)
		s.target = "studio"
		s.devices = []Object{{"id": s.target, "name": "Studio", "connected": true}}
		s.selected = Object{"providerId": f.agent, "id": "quota-fixture", "model": "gpt-test", "title": "测试会话", "cwd": "/work"}
		s.model = "gpt-test"
		s.providers = []Object{{"id": f.agent, "state": "ready", "capabilities": Object{"usage": true, "send": true}}}
		s.applyCataloguePage(f.agent, []Object{s.selected}, false)
		tr := outgoingTranscript(Object{"id": "first", "role": "user", "text": "上一次请求"})
		if failed {
			turn := objects(tr["turns"])[0]
			turn["status"], turn["failureCode"] = "failed", provider.UsageLimitExceeded
		}
		s.setTranscript(tr)
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			s.conversation(cx, true), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN", Dark: phone}), nsgotest.Measure())
	app.WaitFor("id:chat-input", time.Second)
	return app, s
}

func TestQuotaScheduleFromComposer(t *testing.T)      { testQuotaSchedule(t, false) }
func TestQuotaScheduleFromComposerPhone(t *testing.T) { testQuotaSchedule(t, true) }
func testQuotaSchedule(t *testing.T, phone bool) {
	t.Helper()
	reset := time.Now().Add(5 * time.Hour).Unix()
	f := &quotaComposerAPI{usage: quotaSample(100, reset)}
	app, s := startQuotaComposer(t, f, phone, true)
	app.WaitFor("id:quota-send-icon", time.Second)
	app.Type("id:chat-input", "review")
	app.Press("id:send-message")
	app.WaitFor("id:quota-send-time", time.Second)
	if !strings.Contains(app.Find("id:quota-send-time").Text, previewValue(app, func() string { return s.quotaTimeText(reset) })) {
		t.Fatal("missing reset time")
	}
	app.Screenshot("quota-confirm-" + choose(phone, "phone", "desktop"))
	app.Press("id:quota-send-dismiss")
	app.WaitForGone("id:quota-send-dialog", time.Second)
	if len(f.sent)+len(f.scheduled) != 0 || previewValue(app, s.draft.GetUntracked) != "review" {
		t.Fatal("dismissal edited or sent the draft")
	}
	app.Press("id:send-message")
	app.WaitFor("id:quota-send-confirm", time.Second)
	app.Press("id:quota-send-confirm")
	app.WaitFor("id:quota-sends", time.Second)
	if f.reads.Load() != 1 || len(f.scheduled) != 1 || len(f.sent) != 0 || previewValue(app, s.draft.GetUntracked) != "" {
		t.Fatal("unexpected submission")
	}
	r := <-f.scheduled
	p := object(r["params"])
	if str(r, "text") != "review" || str(r, "session") != "quota-fixture" || str(r, "model") != "gpt-test" || number(p, "resetsAt") != reset || str(p, "accountKey") != f.usage.AccountKey {
		t.Fatal("wrong schedule")
	}
	app.Screenshot("quota-waiting-" + choose(phone, "phone", "desktop"))
	app.Press("id:quota-cancel-" + str(p, "id"))
	app.WaitForGone("id:quota-sends", time.Second)
	if f.cancels.Load() != 1 || len(f.sent) != 0 {
		t.Fatal("cancel dispatched input")
	}
}

func TestQuotaRecheckAfterResetSendsImmediately(t *testing.T) { checkQuotaRecovery(t, false) }
func TestQuotaRecheckAfterResetPhone(t *testing.T)            { checkQuotaRecovery(t, true) }
func checkQuotaRecovery(t *testing.T, phone bool) {
	f := &quotaComposerAPI{usage: quotaSample(1, time.Now().Add(time.Hour).Unix())}
	f.cached = quotaSample(100, time.Now().Add(-time.Hour).Unix())
	f.cached.ObservedAt = time.Now().Add(-6 * time.Hour).UnixMilli()
	app, _ := startQuotaComposer(t, f, phone, false)
	app.WaitFor("id:quota-send-icon", time.Second)
	app.Type("id:chat-input", "continue")
	if phone {
		app.Press("id:send-message")
	} else {
		app.Key("enter")
	}
	app.WaitUntil(time.Second, func() bool { return len(f.sent) > 0 })
	if f.reads.Load() != 1 || len(f.sent) != 1 || len(f.scheduled) != 0 || app.Exists("id:quota-send-dialog") || str(<-f.sent, "text") != "continue" {
		t.Fatal("recovered quota did not send once")
	}
	app.WaitForGone("id:quota-send-icon", time.Second)
}

func TestQuotaRecheckKeepsEditedDraft(t *testing.T) {
	f := &quotaComposerAPI{usage: quotaSample(20, time.Now().Add(time.Hour).Unix()), hold: make(chan struct{})}
	app, s := startQuotaComposer(t, f, true, true)
	app.Type("id:chat-input", "first")
	app.Press("id:send-message")
	app.WaitFor("id:send-loading", time.Second)
	app.Type("id:chat-input", " second")
	close(f.hold)
	app.WaitForGone("id:send-loading", time.Second)
	if len(f.sent)+len(f.scheduled) != 0 || previewValue(app, s.draft.GetUntracked) != "first second" {
		t.Fatal("delayed response consumed a new draft")
	}
}

func TestAntigravityQuotaSwitchPhone(t *testing.T)   { checkAgyQuotaSwitch(t, true, 25) }
func TestAntigravityQuotaSwitchDesktop(t *testing.T) { checkAgyQuotaSwitch(t, false, 25) }
func TestAntigravityQuotaBothExhausted(t *testing.T) { checkAgyQuotaSwitch(t, true, 100) }

func checkAgyQuotaSwitch(t *testing.T, phone bool, geminiUsed float64) {
	t.Helper()
	reset := time.Now().Unix() + 3600
	u := quotaSample(100, reset)
	u.Windows[0].Name = "Claude / GPT"
	geminiReset := reset + 1200
	u.Windows = append(u.Windows, provider.UsageWindow{Name: "Gemini", Minutes: 300, UsedPercent: geminiUsed, ResetsAt: geminiReset})
	f := &quotaComposerAPI{agent: "antigravity", usage: u}
	app, s := startQuotaComposer(t, f, phone, false)
	app.Post(func() {
		s.model = "claude-opus-5-5"
		id := str(objects(s.transcript["turns"])[0], "id")
		s.transcript, _ = applyEvents(s.transcript, []Object{{"kind": "turn", "turnId": id, "status": "failed", "failureCode": provider.UsageLimitExceeded, "quotaGroup": provider.QuotaGroupThirdParty}})
		s.rebuildMessages()
		s.changed()
	})
	notice := "text:" + locales.In("zh-CN").TurnUsageLimit()
	app.WaitFor(notice, time.Second)
	app.WaitFor("id:quota-send-icon", time.Second)
	app.Type("id:chat-input", "继续")
	if geminiUsed != 100 {
		app.Screenshot("agy-quota-" + choose(phone, "phone", "desktop"))
	}
	app.Press("id:send-message")
	app.WaitFor("id:quota-send-time", time.Second)
	if previewValue(app, s.quotaResetAt) != reset {
		t.Fatal("wrong quota group reset")
	}
	app.Press("id:quota-send-dismiss")
	app.WaitForGone("id:quota-send-dialog", time.Second)
	app.Post(func() { s.model = "gemini-4-hydrogen"; s.changed() })
	if geminiUsed == 100 {
		app.WaitFor("id:quota-send-icon", time.Second)
		app.Press("id:send-message")
		app.WaitFor("id:quota-send-time", time.Second)
		if previewValue(app, s.quotaResetAt) != geminiReset || f.reads.Load() != 1 || len(f.sent)+len(f.scheduled) != 0 {
			t.Fatal("Gemini must prompt with its own reset time before sending")
		}
		app.Press("id:quota-send-dismiss")
		app.WaitForGone("id:quota-send-dialog", time.Second)
		app.WaitFor(notice, time.Second)
		app.Screenshot("agy-quota-both-exhausted")
		return
	}
	app.WaitForGone("id:quota-send-icon", time.Second)
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.sent) == 1 })
	if sent := <-f.sent; str(sent, "model") != "gemini-4-hydrogen" || f.reads.Load() != 1 || len(f.scheduled) != 0 {
		t.Fatal("Gemini inherited the third-party limit")
	}
}

func TestQuotaScheduledFromPersistedLimitedUsage(t *testing.T) {
	f := &quotaComposerAPI{}
	app, s := startQuotaComposer(t, f, true, true)
	reset := time.Now().Add(2 * time.Hour).Unix()
	app.Post(func() {
		u := quotaSample(100, reset-3600)
		u.ObservedAt = time.Now().Add(-30 * time.Minute).UnixMilli()
		u.Windows = append(u.Windows, provider.UsageWindow{Shared: true, UsedPercent: 100, ResetsAt: reset})
		r := usageRoute{s.target, f.agent}
		s.observeUsage(r, u)
		s.observeUsage(r, provider.Usage{AccountKey: u.AccountKey, Issue: provider.UsageLimited, RetryAt: time.Now().Add(time.Minute).UnixMilli()})
		s.loadUsageSnapshots()
	})
	app.Type("id:chat-input", "review")
	app.Press("id:send-message")
	app.WaitFor("id:quota-send-time", time.Second)
	if previewValue(app, s.quotaResetAt) != reset || f.reads.Load() != 0 || len(f.scheduled) != 0 {
		t.Fatal("expected cached latest reset and explicit confirmation")
	}
	app.Press("id:quota-send-confirm")
	app.WaitFor("id:quota-sends", time.Second)
	if len(f.sent) != 0 || len(f.scheduled) != 1 || f.reads.Load() != 0 {
		t.Fatal("cached confirmation should only reserve")
	}
}
