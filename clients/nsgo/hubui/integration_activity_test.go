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

func browserStep(id, name, title string) Object {
	return Object{"id": id, "role": "tool", "type": "mcpToolCall", "status": "completed", "activities": []Object{{"kind": "browser", "title": title, "detail": name}}}
}

func appStep(id, name, title string) Object {
	return Object{"id": id, "role": "tool", "type": "mcpToolCall", "status": "completed", "activities": []Object{{"kind": "integration", "title": title, "detail": name}}}
}

const browserDone = `::browser-complete{title="Checked browser settings"}`

func TestIntegrationActivityProjection(t *testing.T) {
	first := browserStep("one", "Safari", "打开设置")
	pending := Object{"id": "two", "role": "tool", "status": "inProgress", "activities": []Object{{"kind": "integration", "title": "查看菜单"}}}
	turn := Object{"id": "t", "status": "inProgress", "items": []Object{first, pending}}
	transcript := Object{"turns": []Object{turn}}
	rows := messages(transcript)
	if len(rows) != 1 || activityHeading(locales.In("zh-Hans"), rows[0]).title != "正在使用 Safari 集成" {
		t.Fatal(rows)
	}
	marker := Object{"id": "end", "role": "assistant", "phase": "commentary", "text": browserDone[:14]}
	turn["items"] = []Object{first, pending, marker}
	rows = messages(transcript)
	if len(rows) != 1 || rows[0].Live {
		t.Fatal("streaming control shown or animation continued", rows)
	}
	marker["text"] = browserDone
	turn["items"] = []Object{first, browserStep("two", "Safari", "查看菜单"), marker, browserStep("three", "Safari", "重新检查"), browserStep("four", "Edge", "验证"), Object{"id": "edit", "role": "tool", "activities": []Object{{"kind": "edit"}}}, Object{"id": "answer", "role": "assistant", "phase": "final_answer", "text": "完成"}}
	turn["status"] = "completed"
	for _, project := range []func(Object) Object{func(t Object) Object { return t }, func(t Object) Object { p, _ := displayRecords(t); return p }} {
		rows := messages(project(transcript))
		if len(rows) != 2 || rows[0].Role != "work" || len(rows[0].Details) != 3 || rows[1].Text != "完成" {
			t.Fatalf("lost boundaries: %+v", rows)
		}
		details := rows[0].Details
		if len(details[0].Tools) != 2 || details[0].Live || activityHeading(locales.In("en"), details[1]).title != "Used Safari and Edge integrations" || activityHeading(locales.In("en"), details[2]).kind != "edit" {
			t.Fatal(details)
		}
	}
	turn["items"] = []Object{{"id": "u", "role": "user", "text": browserDone}, first, marker}
	turn["status"] = "interrupted"
	rows = messages(transcript)
	if len(rows) != 2 || messageCopyText(rows[0]) != browserDone || rows[1].Role != "activity" || str(marker, "text") != browserDone {
		t.Fatal(rows)
	}
}

func TestIntegrationRunKeepsCallOrderAndBoundaries(t *testing.T) {
	steps := []Object{appStep("a", "", "获取窗口"), browserStep("b", "Safari", "检查网页"),
		{"role": "reasoning", "id": "hidden"}, appStep("c", "ReignHub", "检查预览"),
		browserStep("d", "Safari", "检查网页"), appStep("e", "", "")}
	steps[3]["status"] = "failed"
	turn := Object{"id": "t", "status": "inProgress", "items": steps}
	source := Object{"turns": []Object{turn}}
	rows := messages(source)
	if len(rows) != 1 || len(rows[0].Tools) != 5 || rows[0].ID != "t|tools|a" {
		t.Fatal(rows)
	}
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		if str(rows[0].Tools[i], "id") != id {
			t.Fatal("changed integration step order")
		}
	}
	if got := activityHeading(locales.In("en"), rows[0]).title; got != "Used Computer Use, Safari and ReignHub integrations" {
		t.Fatal(got)
	}
	for _, boundary := range []Object{
		{"role": "assistant", "phase": "commentary", "text": "继续"},
		{"role": "user", "text": "补充"},
		{"role": "tool", "activities": []Object{{"kind": "command"}}},
		{"type": "contextCompaction"},
	} {
		turn["items"] = []Object{steps[0], boundary, steps[1]}
		if rows := messages(source); len(rows) != 3 || rows[0].Live || !rows[2].Live {
			t.Fatal(rows)
		}
	}
}

func TestIntegrationActivityDesktop(t *testing.T) { checkIntegrationActivity(t, false) }
func TestIntegrationActivityNarrow(t *testing.T)  { checkIntegrationActivity(t, true) }

func TestIntegrationActivityLiveExpansion(t *testing.T) {
	var s *State
	first := browserStep("a", "Safari", "检查网页")
	update := func(next Object) {
		s.setTranscript(Object{"turns": []Object{{"id": "turn", "status": "inProgress", "items": []Object{first, next}}}})
		s.changed()
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.width.Set(720)
		pending := appStep("b", "", "检查预览")
		pending["status"] = "inProgress"
		update(pending)
		return s.conversation(cx, false)
	}, nsgotest.Size(720, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.WaitFor("text:正在使用 Safari 集成 >> nth=0", time.Second)
	app.Press("id:tool-group-toggle")
	app.WaitFor("text:检查预览", time.Second)
	id := app.Find("id:integration-steps").ID
	app.Post(func() { update(appStep("b", "ReignHub", "检查预览")) })
	app.WaitFor("text:已使用 Safari 和 ReignHub 集成 >> nth=0", time.Second)
	if app.Find("id:integration-steps").ID != id || len(app.Query("id:tool-group-toggle")) != 1 {
		t.Fatal("a completed step replaced or split the open integration group")
	}
}

func checkIntegrationActivity(t *testing.T, narrow bool) {
	t.Helper()
	items := []Object{{"id": "u", "role": "user", "text": "检查一下浏览器和内置预览里的按钮。"}}
	titles := []string{"查找预览窗口和浏览器标签", "查看 Safari 中的预览页", "检查当前的预览窗口", "定位 ReignHub 的内嵌预览", "检查预览按钮状态",
		"核对最新的附件卡片", "确认当前工作区", "在 Safari 打开预览页", "确认地址和加载状态", "定位预览按钮",
		"核对 Safari 对话框内容", "确认内嵌预览所在的会话", "返回会话查找预览卡片", ""}
	if narrow {
		titles[2] += "，并检查重新打开后是否还能看到这一项"
	}
	for i, title := range titles {
		if i == 1 || i >= 7 && i <= 9 {
			items = append(items, browserStep(fmt.Sprint(i), "Safari", title))
		} else {
			items = append(items, appStep(fmt.Sprint(i), choose(i < 3, "", "ReignHub"), title))
		}
	}
	items = append(items, Object{"id": "marker", "role": "assistant", "phase": "commentary", "text": browserDone}, Object{"id": "text", "role": "assistant", "phase": "commentary", "text": "我已核对设置页。接下来会检查下载计数的入口。"})
	transcript := Object{"turns": []Object{{"id": "turn", "status": "inProgress", "items": items}}}
	width := choose(narrow, core.Points(320), 720)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.width.Set(width)
		s.setAppearance(choose(narrow, "light", "dark"))
		s.setTranscript(transcript)
		return s.conversation(cx, narrow)
	}, nsgotest.Size(width, 940), nsgotest.Environment(core.Environment{OS: choose(narrow, core.OSAndroid, core.OSMacOS), Idiom: choose(narrow, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN", Dark: !narrow}))
	app.Settle()
	app.WaitFor("text:已使用 Computer Use、Safari 和 ReignHub 集成", time.Second)
	if len(app.Query("id:tool-group-toggle")) != 1 || app.Exists("id:integration-steps") || strings.Contains(app.Dump(), "browser-complete") {
		t.Fatal("unexpected raw content")
	}
	app.Press("id:tool-group-toggle")
	app.WaitFor("id:integration-steps", time.Second)
	app.Settle()
	titles[len(titles)-1] = "已运行代码"
	for _, title := range titles {
		b := globalBounds(app.Find("text:" + title))
		if b.Origin.X+b.Size.Width > width+1 {
			t.Fatal("step overflow", b)
		}
	}
	app.Screenshot(choose(narrow, "integration-narrow", "integration-desktop"))
	app.Press("id:tool-group-toggle")
	app.WaitForGone("id:integration-steps", time.Second)
}
