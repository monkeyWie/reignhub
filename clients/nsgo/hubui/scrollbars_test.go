package hubui

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAndroidTranscriptScrollbarLeavesMessagesExposed(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		return RootWithAPI(cx, newDemoAPI(), true)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	openDemoChat(t, app)
	list := app.Find("id:chat-message-list")
	// Android long-press selection walks the frontmost native child even
	// when its pointer policy lets taps through. Only the rail may overlap.
	for _, sibling := range list.Parent.Children {
		if sibling.Props.Label == "垂直滚动条" {
			rail, viewport := sibling.Frame, list.Frame
			if rail.Size.Width != 8 || rail.Origin.X != viewport.Origin.X+viewport.Size.Width-rail.Size.Width || rail.Size.Height != viewport.Size.Height {
				t.Fatalf("scrollbar overlaps the reading area: rail=%v list=%v", rail, viewport)
			}
			return
		}
	}
	t.Fatal("missing edge scrollbar beside the transcript")
}

func TestScrollbarsOnlyAppearWhileScrolling(t *testing.T) {
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		installScrollbars(cx)
		return core.Scroll{TestID: "scrollbar-fixture", Style: fill.Merge(core.Style{Background: core.RGB(0xffffff)}), Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(3000)}}}}
	}, nsgotest.Size(390, 600), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	bar := func() *nsgotest.View { return app.FindMounted("label:垂直滚动条") }
	if bar().Props.PointerEvents != core.PointerEventsNone {
		t.Fatal("idle scroll bar was visible at startup")
	}
	if !app.Find("id:scrollbar-fixture").Scroll.HideIndicator || bar().Frame.Size.Width != 8 {
		t.Fatal("native scroll indicator was not replaced by the slim bar")
	}
	app.Scroll("id:scrollbar-fixture", 120)
	app.Advance(150 * time.Millisecond)
	app.Screenshot("slim-scrollbar-active")
	if bar().Props.PointerEvents != core.PointerEventsAuto {
		t.Fatal("scrolling did not reveal the bar")
	}
	app.Advance(time.Second)
	if bar().Props.PointerEvents != core.PointerEventsNone {
		t.Fatal("scroll bar did not disappear after scrolling stopped")
	}
	app.Screenshot("slim-scrollbar-idle")
}
