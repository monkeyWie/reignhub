package hubui

import (
	"bytes"
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestBrowserAttachmentDownloadHandsOffVerifiedBlob(t *testing.T) {
	if nsgotest.Target() != "web" {
		t.Skip("uses browser Blob and anchor download")
	}
	f := &downloadFixture{demoAPI: newDemoAPI(), data: []byte("attachment fixture")}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx), s.fileTile(cx, f.attachment), s.downloadFlights(cx)}}
	}, nsgotest.Size(820, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	document := js.Global().Get("document")
	var href, name string
	listener := js.FuncOf(func(_ js.Value, args []js.Value) any {
		ev := args[0]
		target := ev.Get("target")
		if target.Get("tagName").String() == "A" && target.Get("download").String() != "" {
			href, name = target.Get("href").String(), target.Get("download").String()
			ev.Call("preventDefault")
		}
		return nil
	})
	document.Call("addEventListener", "click", listener, true)
	defer func() { document.Call("removeEventListener", "click", listener, true); listener.Release() }()
	app.Hover("id:attachment-apk")
	app.Press("id:download-apk")
	app.WaitUntil(2*time.Second, func() bool { return href != "" })
	result := make(chan []byte, 1)
	read := js.FuncOf(func(_ js.Value, args []js.Value) any { return args[0].Call("arrayBuffer") })
	copyBytes := js.FuncOf(func(_ js.Value, args []js.Value) any {
		array := js.Global().Get("Uint8Array").New(args[0])
		b := make([]byte, array.Length())
		js.CopyBytesToGo(b, array)
		result <- b
		return nil
	})
	defer read.Release()
	defer copyBytes.Release()
	js.Global().Call("fetch", href).Call("then", read).Call("then", copyBytes)
	select {
	case b := <-result:
		if name != "ReignHub.apk" || !bytes.Equal(b, f.data) {
			t.Fatal("wrong browser download", name, b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Blob unreadable")
	}
	app.Press("id:downloads")
	app.WaitFor("text:已交给浏览器", time.Second)
	if len(s.downloads.flights.GetUntracked()) != 0 {
		t.Fatal("browser flew a download")
	}
}

func downloadTestCache(t *testing.T) func() API {
	return func() API { return platformAPI(nil) }
}
