package hubui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const fixturePatch = "@@ -18,5 +18,8 @@ func updateStatus()\n func updateStatus() {\n-    status = \"connecting\"\n+    status = \"online\"\n+    if connection.Latency() > reconnectThreshold {\n+        scheduleReconnect()\n+    }\n     refresh()\n }\n \n"

func diffFixtureTurn() Object {
	return Object{"id": "edit", "status": "completed", "items": []Object{
		{"role": "user", "type": "userMessage", "id": "u", "text": "连接恢复后，更新状态并刷新列表。"},
		{"role": "tool", "type": "fileChange", "id": "f", "status": "completed", "fileChanges": []Object{{"path": "internal/network/status.go", "hunks": fixturePatch, "added": 4, "deleted": 1}}},
		{"role": "assistant", "type": "agentMessage", "id": "a", "text": "连接恢复后会更新状态，延迟过高时会再尝试连接。"},
	}}
}

func TestTurnChangeReplacementAndPaging(t *testing.T) {
	edit := diffFixtureTurn()
	source := Object{"turns": []Object{edit}}
	event := Object{"kind": "item", "turnId": "edit", "itemId": "summary", "item": Object{"role": "system", "type": "turnDiff", "id": "summary", "fileChanges": []Object{{"path": "status.go", "added": 1}}}}
	for range 2 {
		source, _ = applyEvents(source, []Object{event})
	}
	if n, a, d, ok := changesForTurn(objects(source["turns"])[0]).counts(); n != 1 || a != 1 || d != 0 || !ok {
		t.Fatal(n, a, d, ok)
	}
	delete(object(event["item"]), "fileChanges")
	source, _ = applyEvents(source, []Object{event})
	if len(changesForTurn(objects(source["turns"])[0]).files) != 0 {
		t.Fatal("reverted change still shown")
	}
	page, _ := displayRecords(Object{"turns": []Object{edit}})
	rows := messagesWithQuestions(page, nil)
	if rows[len(rows)-1].Role != "assistant" {
		t.Fatal("historical changes inserted a list row")
	}
}

func TestTurnCodeReviewLight(t *testing.T) { testTurnCodeReview(t, false) }
func TestTurnCodeReviewDark(t *testing.T)  { testTurnCodeReview(t, true) }
func testTurnCodeReview(t *testing.T, dark bool) {
	var s *State
	width, height := core.Points(360), core.Points(640)
	if nsgotest.Target() == "macos" {
		width, height = 860, 660
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, newDemoAPI())
		s.applyColors()
		s.selected = Object{"id": "demo", "title": "网络状态", "provider": "codex", "cwd": "/project"}
		s.transcript = Object{"session": s.selected, "turns": []Object{diffFixtureTurn()}}
		s.rebuildMessages()
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.conversation(cx, true), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(width, height), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN", Dark: dark}))
	chip := "id:turn-changes-edit"
	app.WaitFor(chip, 2*time.Second)
	app.Screenshot(fmt.Sprintf("turn-changes-%t", dark))
	app.Press(chip)
	id := "id:diff-file-internal/network/status.go"
	app.WaitFor(id, 3*time.Second)
	app.WaitUntil(2*time.Second, func() bool { return app.Find("id:code-diff").Bounds().Size.Height > 200 })
	app.Screenshot(fmt.Sprintf("turn-review-%t", dark))
	if nsgotest.Target() == "" {
		line := "text:func updateStatus() {"
		app.SelectTextRange("id:diff-rows", line, 5, line, 17)
		app.Key("mod+c")
		if app.Clipboard != "updateStatus" {
			t.Fatalf("diff copied %q, keys %v", app.Clipboard, app.KeyCommands())
		}
	}
	if nsgotest.Target() == "android" {
		line := "id:diff-rows >> text:func updateStatus() {"
		app.LongPressAt(line, core.Point{X: 64, Y: 8})
		app.Key("ctrl+c")
		got := make(chan string, 1)
		app.Post(func() { s.cx.ReadClipboard(func(text string) { got <- text }) })
		app.Settle()
		select {
		case value := <-got:
			if value != "updateStatus" {
				t.Fatalf("long-press copy returned %q", value)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("clipboard did not answer")
		}
	}
	pressFile := func() {
		if nsgotest.Target() == "macos" {
			app.Focus(id)
			app.Key("space")
		} else {
			app.Press(id)
		}
	}
	pressFile()
	app.WaitUntil(time.Second, func() bool { return !app.Find(id).Props.Expanded })
	pressFile()
	app.WaitUntil(time.Second, func() bool { return app.Find(id).Props.Expanded })

	selector := "id:diff-select-internal/network/status.go"
	if nsgotest.Target() == "macos" {
		app.Focus(selector)
		app.Key("space")
	} else {
		app.Press(selector)
	}
	app.WaitFor("id:diff-source-code", time.Second)
	app.Screenshot(fmt.Sprintf("turn-review-source-%t", dark))
	if nsgotest.Target() == "" {
		line := "text:func updateStatus() {"
		app.SelectTextRange("id:diff-source-code", line, 5, line, 32)
		app.Key("mod+c")
		if app.Clipboard != "updateStatus() {\n    status" {
			t.Fatalf("source copied %q", app.Clipboard)
		}
		app.Press("id:diff-before")
		if strings.Contains(app.Find("id:diff-source-code >> text:func updateStatus").Text, "online") {
			t.Fatal("source retained the added line in the old version")
		}
		app.Press("id:diff-back")
		app.WaitFor(id, time.Second)
	}
}

func TestDiffExcerptsPreserveSource(t *testing.T) {
	hunks := "@@ -3,2 +3,3 @@\n-\told\n+\tnew line\n+\n context\n@@ -80 +81 @@\n-previous\n\\ No newline at end of file\n+final\n\\ No newline at end of file\n"
	for _, tc := range []struct {
		after       bool
		first, last string
	}{{false, "\told\ncontext\n", "previous"}, {true, "\tnew line\n\ncontext\n", "final"}} {
		got := diffExcerpts(hunks, tc.after)
		want := []sourceExcerpt{{"@@ -3,2 +3,3 @@", tc.first}, {"@@ -80 +81 @@", tc.last}}
		if !slices.Equal(got, want) {
			t.Fatalf("excerpts = %#v", got)
		}
	}
}

func TestChangesFloatAndClearOnNextTurn(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.selected = Object{"id": "demo", "providerId": "codex-app"}
		s.transcript = Object{"session": s.selected, "turns": []Object{diffFixtureTurn()}}
		s.rebuildMessages()
		return s.conversation(cx, true)
	}, nsgotest.Size(390, 844))
	const chip = "id:turn-changes-edit"
	app.WaitFor(chip, time.Second)
	list := globalBounds(app.Find("id:timeline"))
	composer := globalBounds(app.Find("id:composer-card"))
	pill := globalBounds(app.Find(chip))
	if pill.Origin.Y < list.Origin.Y || pill.Origin.Y+pill.Size.Height > list.Origin.Y+list.Size.Height {
		t.Fatal("review outside the list", pill, list)
	}
	app.Post(func() { s.queueOutgoing("next question", nil, ""); s.changed() })
	app.WaitUntil(time.Second, func() bool { return !app.Exists(chip) })
	if globalBounds(app.Find("id:timeline")) != list || globalBounds(app.Find("id:composer-card")) != composer {
		t.Fatal("hiding the floating review moved the list or composer")
	}
	app.Post(func() {
		delete(s.outgoing, s.key())
		s.selected["activeTurnId"] = "next"
		s.changed()
	})
	app.Settle()
	if app.Exists(chip) {
		t.Fatal("late previous turn restored the review")
	}
	app.Post(func() {
		s.transcript["turns"] = []Object{diffFixtureTurn(), {"id": "next", "items": []Object{}}}
		s.rebuildMessages()
		s.changed()
	})
	app.Settle()
	if app.Exists(chip) {
		t.Fatal("previous turn acquired a historical review row")
	}
}
