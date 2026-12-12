//go:build js && wasm

package hubui

import (
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A recycled row can move between NSGo layout snapshots. Activate the
// rendered browser control by its session identity after catalogue updates.
func pressDemoSession(app *nsgotest.App, provider, session string) {
	id := sessionRowID("all", Object{"deviceId": "demo-device", "providerId": provider, "id": session})
	app.WaitFor("id:"+id, 3*time.Second)
	node := js.Global().Get("document").Call("querySelector", "[data-testid='"+id+"']")
	node.Call("focus")
	app.Key("enter")
}

type browserNavigationAPI struct{ *demoAPI }

func (*browserNavigationAPI) CanHost() bool { return false }

func startBrowserNavigation(t *testing.T, width, height core.Points) *nsgotest.App {
	t.Helper()
	return startRenderedView(t, func(cx *core.Scope) core.Node {
		return RootWithAPI(cx, &browserNavigationAPI{newDemoAPI()}, true)
	}, nsgotest.Size(width, height))
}

// Exercise real browser history, not App.Back (which bypasses popstate).
func pressWorkspaceBack(t *testing.T, app *nsgotest.App) {
	t.Helper()
	// App.Back is Escape on Web, which intentionally stays in a focused editor.
	pressBrowserBack(t, app)
}

func pressBrowserBack(t *testing.T, app *nsgotest.App) {
	t.Helper()
	win := js.Global().Get("window")
	popped := false
	listener := js.FuncOf(func(js.Value, []js.Value) any { popped = true; return nil })
	win.Call("addEventListener", "popstate", listener)
	defer func() { win.Call("removeEventListener", "popstate", listener); listener.Release() }()
	win.Get("history").Call("back")
	app.WaitUntil(3*time.Second, func() bool { return popped })
	app.Settle()
}

func testBrowserBackStaysInCompactWorkspace(t *testing.T) {
	app := startBrowserNavigation(t, 390, 844)
	win := js.Global().Get("window")
	url := win.Get("location").Get("href").String()

	openDemoChat(t, app)
	app.Type("id:chat-input", "返回后保留的草稿")
	showSessionDirectory(t, app)
	pressDemoSession(app, "pi", "demo-pi")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "" })
	pressBrowserBack(t, app)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "返回后保留的草稿" })
	length := win.Get("history").Get("length").Int()
	input := app.Find("id:chat-input").ID
	showSessionDirectory(t, app)
	app.Press("id:remote-devices")
	app.Press("id:connect-device")
	app.WaitFor("id:dialog-connect", time.Second)
	pressBrowserBack(t, app)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:dialog-connect") })
	app.Find("id:dialog-devices")
	pressBrowserBack(t, app)
	app.Find("id:session-sidebar")
	pressBrowserBack(t, app)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:mobile-sidebar") })
	if app.Find("id:chat-input").ID != input || app.Find("id:chat-input").Text != "返回后保留的草稿" {
		t.Fatal("drawer Back changed the conversation or its draft")
	}
	if win.Get("location").Get("href").String() != url || win.Get("history").Get("length").Int() != length {
		t.Fatal("drawer navigation left the workspace or added browser history")
	}
	win.Get("history").Call("forward")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "" })
	pressBrowserBack(t, app)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "返回后保留的草稿" })
}

func testBrowserBackStaysInWideWorkspace(t *testing.T) {
	app := startBrowserNavigation(t, 1320, 880)
	openDemoChat(t, app)
	app.Type("id:chat-input", "桌面草稿")
	pressBrowserBack(t, app)
	app.Find("id:session-sidebar")
	if app.Exists("id:chat-input") {
		t.Fatal("wide Back did not close the selected conversation")
	}
	app.Press("id:navigate-forward")
	app.WaitFor("id:chat-input", time.Second)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "桌面草稿" })
	pressDemoSession(app, "pi", "demo-pi")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "" })
	app.Press("id:navigate-back")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "桌面草稿" })
	pressDemoSession(app, "claude-code", "demo-claude")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:navigate-forward").Props.Disabled })
	pressBrowserBack(t, app)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "桌面草稿" })
	pressBrowserBack(t, app)
	app.WaitFor("id:home-input", time.Second)
	pressBrowserBack(t, app)
	app.Find("id:home-input")
	pressDemoSession(app, "pi", "demo-pi")
	app.WaitFor("id:chat-input", time.Second)
	app.Press("id:brand-home")
	app.WaitFor("id:home-input", time.Second)
	pressBrowserBack(t, app)
	app.WaitFor("id:chat-input", time.Second)
}
