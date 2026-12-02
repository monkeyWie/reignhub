//go:build js && wasm

package hubui

import (
	"math"
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Capture the rendered bounds before each paint, including the frames that
// precede WaitFor's settled view.
func TestSwitchKeepsLastReplyAtBottomDuringPaint(t *testing.T) {
	if nsgotest.Target() != "web" {
		t.Skip("requires browser frame timing")
	}
	app, s, source, destination := startReplySwitchFixture(t)
	win := js.Global()
	doc := win.Get("document")
	var frame js.Func
	var handle, samples int
	var maxGap float64
	frame = js.FuncOf(func(js.Value, []js.Value) any {
		list := doc.Call("querySelector", `[data-testid="chat-message-list"]`)
		if list.Truthy() {
			row := list.Call("querySelector", `[data-testid="message-23|a"]`)
			if row.Truthy() {
				rect := row.Call("getBoundingClientRect")
				if rect.Get("height").Float() > 0 {
					samples++
					gap := list.Call("getBoundingClientRect").Get("bottom").Float() - rect.Get("bottom").Float()
					maxGap = math.Max(maxGap, gap)
				}
			}
		}
		handle = win.Call("requestAnimationFrame", frame).Int()
		return nil
	})
	handle = win.Call("requestAnimationFrame", frame).Int()
	defer func() { win.Call("cancelAnimationFrame", handle); frame.Release() }()
	for range 3 {
		before := samples
		app.Post(func() { s.selectSession(destination) })
		app.WaitUntil(3*time.Second, func() bool { return samples >= before+2 })
		app.Post(func() { s.selectSession(source) })
		app.WaitUntil(time.Second, func() bool { return str(s.selected, "id") == str(source, "id") })
	}
	if maxGap > 1 {
		t.Fatalf("largest bottom gap across %d paint samples was %.1f points", samples, maxGap)
	}
}
