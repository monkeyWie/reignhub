package hubui

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func markdownSelectionFixture(t *testing.T, transcript Object) (*nsgotest.App, *State) {
	t.Helper()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setTranscript(transcript)
		return s.conversation(cx, !cx.Env().Desktop())
	}, nsgotest.Size(620, 850), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	return app, s
}

func TestMessageMarkdownSelection(t *testing.T) {
	target := nsgotest.Target()
	if target != "" && target != "android" && target != "macos" {
		t.Skip("uses Android long press or macOS mouse drag and the copy shortcut")
	}
	const source = `## Heading

Paragraph first

1. Ordered entry
2. Second entry
   - Nested entry

- Bullet entry
- [x] Task entry

> Quoted entry

| Header | Right |
| --- | --- |
| Cell | Other |

~~~text
Sample code
~~~`
	app, s := markdownSelectionFixture(t, outgoingTranscript(Object{"id": "sample", "role": "assistant", "text": source}))
	const body = "id:message-body-turn|sample"
	for _, sample := range []string{"Paragraph first", "Ordered entry", "Second entry", "Nested entry", "Bullet entry", "Task entry", "Quoted entry", "Heading", "Header", "Cell", "Sample code"} {
		line := body + " >> text:" + sample
		word := strings.Fields(sample)[0]
		app.ScrollIntoView(line)
		node := app.Find(line)
		switch target {
		case "android":
			app.LongPressAt(line, core.Point{X: 14, Y: node.Frame.Size.Height / 2})
			app.Key("mod+c")
		case "macos":
			app.Key("escape")
			inset := choose(sample == "Header" || sample == "Cell", core.Points(12), 0)
			app.DragAt(line, core.Point{X: inset + 8, Y: node.Frame.Size.Height / 2}, core.Point{X: 10}, core.Point{X: min(72, node.Frame.Size.Width-inset-10)})
			word = sample
			app.Key("mod+c")
		case "":
			app.Focus("id:copy-message-turn|sample")
			app.SelectTextRange(body, "text:"+sample, 0, "text:"+sample, len(word))
			app.Key("mod+c")
			if app.Clipboard != word {
				t.Errorf("selection in %s copied %q, want %q", sample, app.Clipboard, word)
			}
			continue
		}
		got := make(chan string, 1)
		app.Post(func() { s.cx.ReadClipboard(func(value string) { got <- value }) })
		app.Settle()
		select {
		case value := <-got:
			if target == "macos" && len(value) >= 2 && strings.Contains(sample, value) {
				continue
			}
			if value != word {
				t.Errorf("selection in %s returned %d characters, want %q", sample, len([]rune(value)), word)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("clipboard unavailable")
		}
	}
}

func TestMessageMarkdownSelectionDuringUpdate(t *testing.T) {
	target := nsgotest.Target()
	if target != "" && target != "android" && target != "ios_simulator" {
		t.Skip("requires a touch target or headless range replay")
	}
	for _, tc := range []struct{ name, source, appendRow string }{
		{"list", "1. Stable selection\n2. Next entry", "\n3. New entry"},
		{"table", "| Column |\n| --- |\n| Stable selection |", "\n| New entry |"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := func(source string) Object {
				return outgoingTranscript(Object{"id": "sample", "role": "assistant", "text": source})
			}
			app, s := markdownSelectionFixture(t, msg(tc.source))
			const body, line = "id:message-body-turn|sample", "text:Stable selection"
			app.ScrollIntoView(line)
			if target == "" {
				app.Focus("id:copy-message-turn|sample")
				app.SelectTextRange(body, line, 0, line, 6)
			} else {
				app.LongPressAt(line, core.Point{X: 15, Y: app.Find(line).Frame.Size.Height / 2})
			}
			original := app.Find(line).ID
			app.Post(func() { s.setTranscript(msg(tc.source + tc.appendRow)) })
			app.Settle()
			if app.Find(line).ID != original || app.Exists("text:New entry") {
				t.Fatal("appending a row replaced the selected Markdown")
			}
			if target == "" {
				app.Key("mod+c")
				if app.Clipboard != "Stable" {
					t.Fatal("copy lost the selected range after the update")
				}
				app.SelectText(body, core.Bounds{})
			} else {
				app.Press("id:chat-input")
			}
			app.WaitFor("text:New entry", 2*time.Second)
		})
	}
}
