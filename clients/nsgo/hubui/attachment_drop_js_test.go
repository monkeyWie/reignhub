//go:build js && wasm

package hubui

import (
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestBrowserFileDropOnComposer(t *testing.T) {
	if nsgotest.Target() != "web" {
		t.Skip("requires browser file drag events")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": projectDraftProvider}
		s.devices = []Object{{"id": "fixture", "connected": true}}
		s.draft.Set("已有草稿")
		return s.conversation(cx, false)
	}, nsgotest.Size(820, 680))
	app.WaitFor("id:chat-input", time.Second)
	win := js.Global()
	input := win.Get("document").Call("querySelector", "textarea")
	data := win.Get("DataTransfer").New()
	file := win.Get("File").New([]any{"# Example"}, "说明 #1.md", map[string]any{"type": "text/markdown"})
	data.Get("items").Call("add", file)
	data.Call("setData", "text/plain", "说明 #1.md")
	for _, name := range []string{"dragenter", "dragover", "drop"} {
		ev := win.Get("DragEvent").New(name, map[string]any{"dataTransfer": data, "bubbles": true, "cancelable": true})
		input.Call("dispatchEvent", ev)
		if !ev.Get("defaultPrevented").Bool() {
			t.Fatalf("the browser still handles %s on the composer", name)
		}
	}
	app.WaitUntil(3*time.Second, func() bool { return len(s.uploads) == 1 && s.uploads[0].Status == "ready" })
	if u := s.uploads[0]; u.Name != "说明 #1.md" || u.MIME != "text/markdown" || string(u.Data) != "# Example" || input.Get("value").String() != "已有草稿" {
		t.Fatal("the drop must preserve the file and original draft")
	}
}
