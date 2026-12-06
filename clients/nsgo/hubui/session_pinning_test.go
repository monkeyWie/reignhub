package hubui

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestPinnedSessionsLeaveEveryProjectGrouping(t *testing.T) {
	startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		for _, grouping := range []string{groupProject, groupDevice, groupAgent} {
			s.grouping = grouping
			for _, ss := range s.sessions {
				s.pinned[sessionIdentity(ss)] = 1
			}
			pinned, empty := 0, 0
			for _, row := range s.directoryRows().browse {
				if row.Kind == "device" || row.Kind == "agent" || row.Kind == "project" {
					t.Fatal("pinning left an empty project subtree", grouping, row.Kind)
				}
				if row.Kind == "empty" {
					empty++

				}
				if !row.Header {
					if row.Section != "pinned" {
						t.Fatal("pin duplicated outside Pinned", grouping, row.Section)
					}
					pinned++
				}
			}
			if pinned != 2 || empty != 0 {
				t.Fatalf("pinned=%d empty=%d", pinned, empty)
			}
			delete(s.pinned, sessionIdentity(s.sessions[0]))
			projects := 0
			for _, row := range s.directoryRows().browse {
				if row.Header {
					continue
				}
				if row.Section == "all" {
					projects++
				}

			}
			if projects != 0 || len(s.directoryRows().working) != 1 {
				t.Fatal("unpin misplaced running work", grouping)
			}
		}
		return core.View{}
	})
}

func TestPinMovesSessionWithoutLosingDraftLight(t *testing.T) {
	testPinMovesSessionWithoutLosingDraft(t, false)
}
func TestPinMovesSessionWithoutLosingDraftDark(t *testing.T) {
	testPinMovesSessionWithoutLosingDraft(t, true)
}

func testPinMovesSessionWithoutLosingDraft(t *testing.T, dark bool) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem("session-sidebar", `{"collapsed":{"section:pinned":true}}`); err != nil {
			t.Fatal(err)
		}
		s = workspaceLayoutFixture(cx)
		s.setAppearance(choose(dark, "dark", "light"))
		return s.workspaceView(cx)
	}, nsgotest.Size(1100, 960), nsgotest.Environment(core.Environment{Locale: "zh-CN", Idiom: core.IdiomDesktop, OS: core.OSMacOS}))
	build, design := s.sessions[0], s.sessions[2]
	pinnedBuild := "id:" + sessionRowID("pinned", build)
	pinnedDesign := "id:" + sessionRowID("pinned", design)
	workingBuild := "id:" + sessionRowID("working", build)
	projectBuild := "id:" + sessionRowID("all", build)
	app.Find(pinnedDesign) // A saved collapsed section must start expanded.
	app.Type("id:chat-input", "保留当前草稿")
	input := app.Find("id:chat-input").ID
	checkDraft := func() {
		t.Helper()
		if app.Find("id:chat-input").ID != input || app.Find("id:chat-input").Text != "保留当前草稿" || str(s.selected, "id") != "design" {
			t.Fatal("moving a sidebar entry changed the open conversation or draft")
		}
	}
	app.RightClick(workingBuild)
	app.Press("id:session-pin-action")
	app.WaitFor("id:pinned-mark-"+sessionRowID("working", build), time.Second)
	if app.Exists(pinnedBuild) {
		t.Fatal("duplicated working pin")
	}
	app.Find(pinnedDesign)
	if !app.Exists(workingBuild) || app.Exists(projectBuild) {
		t.Fatal("pin changed working membership or appeared in Projects")
	}
	checkDraft()
	app.Screenshot(fmt.Sprintf("pinned-exclusive-dark-%t", dark))
	app.RightClick(workingBuild)
	app.Press("id:session-pin-action")
	app.WaitUntil(time.Second, func() bool { return !app.Exists(pinnedBuild) })
	app.Find(workingBuild)
	checkDraft()
	app.RightClick(pinnedDesign)
	app.Press("id:session-pin-action")
	app.WaitFor("id:"+sessionRowID("all", design), time.Second)
	if app.Exists("id:section:pinned") {
		t.Fatal("empty Pinned heading remained")
	}
	checkDraft()
}
