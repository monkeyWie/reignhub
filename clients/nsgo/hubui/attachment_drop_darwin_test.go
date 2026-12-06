//go:build darwin && !ios

package hubui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type dragProbePoint struct{ X, Y float64 }

// AppKit asks its innermost registered view to perform the drop. A synthetic
// NSGo DropFiles event bypasses this NSTextView and can't catch path insertion.
var dragProbe struct {
	path          string
	file          bool
	board, window objc.ID
	point         dragProbePoint
}

var dragProbeClass = sync.OnceValue(func() objc.Class {
	sel := objc.RegisterName
	c, err := objc.RegisterClass("ReignHubTestDraggingInfo", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("deliver:"), Fn: deliverComposerDrag},
		{Cmd: sel("draggingPasteboard"), Fn: func(objc.ID, objc.SEL) objc.ID { return dragProbe.board }},
		{Cmd: sel("draggingLocation"), Fn: func(objc.ID, objc.SEL) dragProbePoint { return dragProbe.point }},
		{Cmd: sel("draggingDestinationWindow"), Fn: func(objc.ID, objc.SEL) objc.ID { return dragProbe.window }},
		{Cmd: sel("draggingSourceOperationMask"), Fn: func(objc.ID, objc.SEL) uint { return 1 }},
		{Cmd: sel("draggingSource"), Fn: func(objc.ID, objc.SEL) objc.ID { return 0 }},
	})
	if err != nil {
		panic(err)
	}
	return c
})

func deliverComposerDrag(info objc.ID, _ objc.SEL, _ objc.ID) {
	sel := objc.RegisterName
	ns := func(v string) objc.ID {
		return objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), v)
	}
	app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
	windows := app.Send(sel("windows"))
	for i := range objc.Send[uint](windows, sel("count")) {
		w := windows.Send(sel("objectAtIndex:"), i)
		v := w.Send(sel("firstResponder"))
		if !objc.Send[bool](v, sel("isKindOfClass:"), objc.GetClass("NSTextView")) {
			continue
		}
		pb := objc.ID(objc.GetClass("NSPasteboard")).Send(sel("pasteboardWithUniqueName"))
		defer pb.Send(sel("releaseGlobally"))
		item := objc.ID(objc.GetClass("NSPasteboardItem")).Send(sel("new"))
		defer item.Send(sel("release"))
		item.Send(sel("setString:forType:"), ns(dragProbe.path), ns("public.utf8-plain-text"))
		if dragProbe.file {
			url := objc.ID(objc.GetClass("NSURL")).Send(sel("fileURLWithPath:"), ns(dragProbe.path))
			item.Send(sel("setString:forType:"), url.Send(sel("fileReferenceURL")).Send(sel("absoluteString")), ns("public.file-url"))
		}
		pb.Send(sel("writeObjects:"), objc.ID(objc.GetClass("NSArray")).Send(sel("arrayWithObject:"), item))
		dragProbe.board, dragProbe.window = pb, w
		dragProbe.point = objc.Send[dragProbePoint](v, sel("convertPoint:toView:"), dragProbePoint{18, 10}, objc.ID(0))
		if objc.Send[uint](v, sel("draggingEntered:"), info) != 0 && objc.Send[bool](v, sel("prepareForDragOperation:"), info) {
			v.Send(sel("performDragOperation:"), info)
		}
		return
	}
}

func TestMacFileDropAtTextCaret(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires an AppKit text view")
	}
	var s *State
	f := &attachmentFixture{demoAPI: newDemoAPI(), store: assets.New(t.TempDir())}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "pi"}
		s.devices = []Object{{"id": "fixture", "connected": true}}
		s.draft.Set("Original")
		return s.conversation(cx, false)
	}, nsgotest.Size(820, 680))
	app.Focus("id:chat-input")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Focused })
	dragProbe.path = filepath.Join(t.TempDir(), "说明 #1.md")
	if err := os.WriteFile(dragProbe.path, []byte("# Example"), 0600); err != nil {
		t.Fatal(err)
	}
	info := objc.ID(dragProbeClass()).Send(objc.RegisterName("new"))
	defer info.Send(objc.RegisterName("release"))
	drag := func(file bool) {
		dragProbe.file = file
		info.Send(objc.RegisterName("performSelectorOnMainThread:withObject:waitUntilDone:"), objc.RegisterName("deliver:"), objc.ID(0), true)
	}
	drag(true)
	app.WaitUntil(3*time.Second, func() bool { return len(s.uploads) == 1 && s.uploads[0].Status == "ready" })
	if s.draft.GetUntracked() != "Original" || s.uploads[0].Name != "说明 #1.md" || string(s.uploads[0].Data) != "# Example" {
		t.Fatal("dragging the file must attach its contents and preserve the draft")
	}
	drag(false)
	app.WaitUntil(2*time.Second, func() bool { return strings.Contains(s.draft.GetUntracked(), dragProbe.path) })
	if len(s.uploads) != 1 {
		t.Fatalf("dragging plain text created %d attachments", len(s.uploads))
	}
}
