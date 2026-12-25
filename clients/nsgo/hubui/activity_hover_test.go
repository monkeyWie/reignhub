package hubui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestActivityHoverLight(t *testing.T) { testActivityHover(t, false) }
func TestActivityHoverDark(t *testing.T)  { testActivityHover(t, true) }

func TestActivitySummaryFollowsRunningTool(t *testing.T) {
	zh := locales.In("zh-Hans")
	command := Object{"status": "inProgress", "activities": []Object{{"kind": "command"}}}
	m := Message{Live: true, Tools: []Object{{"status": "completed", "activities": []Object{{"kind": "read"}}}, command}}
	if got := summarizeActivityFor(zh, m); got != (activitySummary{"正在运行命令", "command", true}) {
		t.Fatal(got)
	}
	command["status"] = "completed"
	if got := summarizeActivityFor(zh, m); got != (activitySummary{"读取文件 1 · 运行命令 1", "group", false}) {
		t.Fatal(got)
	}
	m.Tools = m.Tools[:1]
	if got := summarizeActivityFor(zh, m); got != (activitySummary{"读取文件 1", "read", false}) {
		t.Fatal(got)
	}
}

func TestCommandContentOnlyAppearsInsideExpandedActivity(t *testing.T) {
	script := "python3 - <<'PY'\n" + strings.Repeat("print('fixture')\n", 20) + "PY"
	tool := Object{"id": "cmd", "role": "tool", "status": "inProgress", "activities": []Object{
		{"kind": "command", "title": "运行 " + script, "detail": script},
	}}
	var appendCommentary func()
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.devices, s.target = []Object{{"id": "fixture", "connected": true}}, "fixture"
		later := core.NewSignal(cx, false)
		appendCommentary = func() { later.Set(true) }
		return s.activity(cx, func() Message {
			items := []Object{tool}
			if later.Get() {
				items = append(items, Object{"role": "assistant", "phase": "commentary", "text": "progress"})
			}
			return messages(Object{"turns": []Object{{"id": "t", "status": "inProgress", "items": items}}})[0]
		})
	}, nsgotest.Size(390, 640), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	if !app.Exists("text:正在运行命令") {
		t.Fatal("missing compact running label")
	}
	app.WaitFor("id:activity-sweep", time.Second)
	if nsgotest.Target() == "" {
		start := app.Find("id:activity-sweep").Animated.TranslateX
		app.Advance(500 * time.Millisecond)
		if app.Find("id:activity-sweep").Animated.TranslateX <= start {
			t.Fatal("running highlight did not move across the label")
		}
		app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN", ReduceMotion: true})
		app.WaitUntil(time.Second, func() bool { return !app.Exists("id:activity-sweep") })
		app.Find("text:正在运行命令")
		app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"})
		app.WaitFor("id:activity-sweep", time.Second)
	}
	if app.Exists("text:"+script) || app.Exists("text:正在运行 "+script) {
		t.Fatal("collapsed command exposed its script")
	}
	app.Press("id:tool-group-toggle")
	app.Find("text:" + script)
	app.Press("id:tool-group-toggle")
	app.Post(appendCommentary)
	app.Settle()
	app.Find("text:运行命令 1")
	if app.Exists("text:"+script) || app.Exists("text:正在运行命令") || app.Exists("id:activity-sweep") {
		t.Fatal("historical command retained details or active status")
	}
}

func testActivityHover(t *testing.T, dark bool) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s := newState(cx, newDemoAPI())
		s.applyColors()
		s.devices, s.target = []Object{{"id": "fixture", "connected": true}}, "fixture"
		m := Message{Role: "activity", Live: true, Tools: []Object{{"id": "tool", "role": "tool", "status": "inProgress", "activities": []Object{{"kind": "read", "title": "读取文件", "detail": "fixture.go"}}}}}
		return core.View{Style: fill.Merge(core.Style{Padding: core.All(24)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.activity(cx, func() Message { return m })}}
	}, nsgotest.Size(600, 300), nsgotest.Environment(core.Environment{Dark: dark, Locale: "zh-CN"}))
	before := app.Query("text:正在读取文件")[0]
	color, id := before.TextStyle.Color, before.ID
	background := app.Find("id:tool-group-toggle").Style.Background
	app.Screenshot(fmt.Sprintf("activity-idle-dark-%t", dark))
	app.Hover("id:tool-group-toggle")
	after := app.Query("text:正在读取文件")[0]
	if after.TextStyle.Color == color || after.ID != id {
		t.Fatal("hover must illuminate the existing shimmer text")
	}
	if app.Find("id:tool-group-toggle").Style.Background != background {
		t.Fatal("hover introduced a row background")
	}
	app.Screenshot(fmt.Sprintf("activity-hover-dark-%t", dark))
	app.Press("id:tool-group-toggle")
	app.Find("text:fixture.go")
}

func TestActivityCountAtLiveTail(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark-%t", dark), func(t *testing.T) {
			var update func(string)
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				cx.SetTheme(core.DefaultTheme())
				s := newState(cx, newDemoAPI())
				s.applyColors()
				s.target = "fixture"
				phase := core.NewSignal(cx, "running")
				update = func(next string) {
					phase.Set(next)
					s.devices = []Object{{"id": s.target, "connected": next != "offline"}}
					s.approvals = nil
					if next == "approval" {
						s.approvals = []Object{{"id": "waiting"}}
					}
					s.changed()
				}
				update("running")
				row := s.activity(cx, func() Message {
					items := make([]Object, 5)
					for i := range items {
						items[i] = Object{"id": fmt.Sprint(i), "role": "tool", "status": "completed", "activities": []Object{{"kind": "command"}}}
					}
					switch phase.Get() {
					case "running":
						items[4]["status"] = "inProgress"
					case "reply":
						items = append(items, Object{"role": "assistant", "text": "测试通过"})
					}
					return messages(Object{"turns": []Object{{"id": "turn", "status": "inProgress", "items": items}}})[0]
				})
				return core.View{Style: fill.Merge(core.Style{Padding: core.All(16)}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{row}}
			}, nsgotest.Size(320, 140), nsgotest.Environment(core.Environment{Dark: dark, Locale: "zh-CN"}))
			set := func(next string) { app.Post(func() { update(next) }); app.Settle() }
			app.WaitFor("id:activity-sweep", time.Second)
			set("count")
			app.WaitFor("text:运行命令 5 >> nth=0", time.Second)
			app.WaitFor("id:activity-sweep", time.Second)
			start := app.Find("id:activity-sweep").Animated.TranslateX
			for i := 0; i < 3; i++ {
				app.Advance(410 * time.Millisecond)
				if nsgotest.Target() == "" && app.Find("id:activity-sweep").Animated.TranslateX <= start {
					t.Fatal("no movement across the live command count")
				}
				app.Screenshot(fmt.Sprintf("activity-count-dark-%t-%d", dark, i))
			}
			for _, phase := range []string{"approval", "offline", "reply"} {
				set(phase)
				app.Find("text:运行命令 5")
				if app.Exists("id:activity-sweep") {
					t.Fatal("unexpected sweep during", phase)
				}
				set("count")
				app.WaitFor("id:activity-sweep", time.Second)
			}
		})
	}
}
