//go:build js && wasm

package hubui

import "syscall/js"

const workspaceHistoryKey = "reignhubWorkspace"

func browserPosition(state js.Value) (int, bool) {
	if state.Type() == js.TypeObject && state.Truthy() {
		if value := state.Get(workspaceHistoryKey); value.Type() == js.TypeNumber {
			return value.Int(), true
		}
	}
	return 0, false
}

// NSGo leaves history to the host when mounted in the web console. Browser
// entries hold only positions; session identities and titles stay in memory.
func (s *State) installWorkspaceNavigation() {
	win := js.Global().Get("window")
	if !win.Get("top").Equal(win) {
		s.cx.OnBackPress(s.workspaceBack)
		return
	}
	history := win.Get("history")
	marker := func(pos int) map[string]any { return map[string]any{workspaceHistoryKey: pos} }
	origin, reused := browserPosition(history.Get("state"))
	if !reused {
		history.Call("replaceState", marker(-1), "")
		history.Call("pushState", marker(0), "")
	}
	h := &s.navigation
	h.pushBrowser = func(index int) { history.Call("pushState", marker(origin+index), "") }
	h.moveBrowser = func(index int) {
		if pos, ok := browserPosition(history.Get("state")); ok && pos != origin+index {
			history.Call("go", origin+index-pos)
		}
	}

	// A pop already moved the browser cursor. Give Back to NSGo's normal
	// overlay stack first. If a popup consumes it, return to the same browser
	// entry, preserving the forward branch and the mounted conversation.
	var poppedBack func()
	s.cx.OnBackPress(func() bool {
		if poppedBack == nil {
			return s.workspaceBack()
		}
		if !s.dismissWorkspaceLayer() {
			poppedBack()
		}
		return true
	})
	pop := js.FuncOf(func(_ js.Value, args []js.Value) any {
		pos, ok := browserPosition(args[0].Get("state"))
		if !ok {
			return nil
		}
		s.cx.Post(func() {
			if actual, _ := browserPosition(history.Get("state")); actual != pos {
				return // a newer traversal has already landed
			}
			index := pos - origin
			if index == h.current {
				return
			}
			visit := func() {
				dest := h.destination(index)
				if dest != h.current {
					s.visitHistory(dest)
				}
			}
			if index > h.current {
				visit()
				h.moveBrowser(h.current)
				return
			}
			poppedBack = visit
			event := win.Get("KeyboardEvent").New("keydown", map[string]any{"key": "BrowserBack", "bubbles": true, "cancelable": true})
			win.Get("document").Call("dispatchEvent", event)
			s.cx.Post(func() {
				poppedBack = nil
				if actual, _ := browserPosition(history.Get("state")); actual == pos {
					h.moveBrowser(h.current)
				}
			})
		})
		return nil
	})
	win.Call("addEventListener", "popstate", pop)
	s.cx.Cleanup(func() {
		win.Call("removeEventListener", "popstate", pop)
		pop.Release()
	})
}

func openWebsite() { js.Global().Get("location").Call("assign", "/") }
