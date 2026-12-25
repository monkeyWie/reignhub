//go:build !js

package hubui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type gatedPromptAPI struct {
	*searchFixtureAPI
	gate chan struct{}
}

func (a *gatedPromptAPI) SearchPrompts(ctx context.Context, q persistence.PromptQuery) ([]persistence.PromptHit, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.gate:
	}
	return a.Handle.SearchPrompts(ctx, q)
}

type searchFixtureAPI struct {
	*staticWorkspaceAPI
	*appdb.Handle
}

func (*searchFixtureAPI) Close() {}

func TestSidebarPromptSearch(t *testing.T) {
	db, err := appdb.Open(appdb.Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sessions := []Object{
		{"id": "one", "deviceId": "local", "providerId": "pi", "title": "设置页面设计", "cwd": "/work/design"},
		{"id": "two", "deviceId": "remote", "providerId": "codex-app", "title": "优化桌面交互", "cwd": "/work/app", "project": Object{"name": "ReignHub"}, "model": "gpt-5"},
	}
	for i, ss := range sessions {
		key := promptSession(ss)
		if i == 0 {
			key.Env = "@managed"
		}
		value := Object{"turns": []Object{{"id": "a", "status": "completed", "items": []Object{
			{"id": "sent", "role": "user", "text": []string{"把快捷键放在设置里面吧", "能不能自定义快捷键？最好也支持一键恢复默认值，这样我就不用逐个改回来了。"}[i]},
			{"id": "answer", "role": "assistant", "text": "独有回复"},
		}}}}
		if i == 1 {
			value["turns"] = append(objects(value["turns"]), Object{"id": "b", "status": "completed", "items": []Object{
				{"id": "more", "role": "user", "text": "再加一个快捷键冲突提醒。"},
			}})
		}
		if err := db.ApplyHistory(context.Background(), key, persistence.Diff("", nil, value)); err != nil {
			t.Fatal(err)
		}
	}
	for i, ss := range sessions {
		ids := []string{"a|sent", "b|more"}
		if i == 0 {
			ids = []string{"id:a|sent"}
		}
		if err := db.IndexPrompts(t.Context(), promptSession(ss), ids); err != nil {
			t.Fatal(err)
		}
	}
	var s *State
	gate := make(chan struct{})
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, &gatedPromptAPI{&searchFixtureAPI{&staticWorkspaceAPI{newDemoAPI()}, db}, gate})
		s.loadAppearance()
		s.setAppearance("light")
		s.ready = true
		s.devices = []Object{{"id": "local", "local": true}, {"id": "remote", "name": "Studio Mac", "platform": "darwin"}}
		s.sessions = sessions
		s.workspaces = map[string]workspaceCache{"local": {sessions: sessions[:1]}, "remote": {sessions: sessions[1:]}}
		s.installWorkspaceNavigation()
		return s.workspaceView(cx)
	}, nsgotest.Size(1040, 730), nsgotest.Environment(core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	const field = "id:session-search"
	app.Type(field, "快捷键")
	app.WaitFor(field+"-loading", 2*time.Second)
	if app.Exists("id:prompt:loading") || app.Exists("id:search-empty") || app.Exists(field+"-icon") {
		t.Fatal("loading replaced results with a message or duplicate icon")
	}
	app.Screenshot("sidebar-prompt-loading")
	close(gate)
	app.WaitFor("id:prompt:header", 3*time.Second)
	app.Find(field + "-icon")
	if len(s.promptSearch.hits) != 2 || app.Exists("id:search-empty") {
		t.Fatalf("unexpected results %+v", s.promptSearch)
	}
	localID := "prompt:" + sessionIdentity(sessions[0]) + ":id:"
	remotePrefix := "prompt:" + sessionIdentity(sessions[1]) + ":"
	remoteID := remotePrefix + "b|more"
	older := remotePrefix + "a|sent"
	for _, id := range []string{localID + "a|sent", remoteID} {
		app.Find("id:project-" + id)
		app.Find("id:platform-" + id)
		app.Find("id:excerpt-" + id)
	}
	remote := app.Find("id:" + remoteID)
	for _, want := range []string{"ReignHub", "优化桌面交互", "再加一个快捷键", "Studio Mac", "Codex"} {
		if !strings.Contains(remote.Props.Label, want) {
			t.Fatalf("missing %q in %q", want, remote.Props.Label)
		}
	}
	app.Screenshot("sidebar-prompt-search")
	app.Post(func() { s.setAppearance("dark") })
	app.Settle()
	app.Screenshot("sidebar-prompt-search-dark")
	if app.Exists("id:"+older) || app.Exists("id:matches-"+localID+"a|sent") || app.Find("id:matches-"+remoteID).Props.Expanded {
		t.Fatal("extra row while collapsed")
	}
	before := globalBounds(app.Find("id:excerpt-" + remoteID))
	app.Press("id:matches-" + remoteID)
	app.WaitFor("id:"+older, 2*time.Second)
	if app.Exists("id:project-"+older) || app.Exists("id:platform-"+remoteID) {
		t.Fatal("duplicate metadata after expand")
	}
	app.Find("id:platform-" + older)
	if !app.Find("id:matches-" + remoteID).Props.Expanded {
		t.Fatal("the disclosure did not report its expanded state")
	}
	app.Settle()
	app.Screenshot("sidebar-prompt-expanded")
	if nsgotest.Target() != "macos" {
		ink := func() core.Color { return app.Find("id:excerpt-" + older).TextStyle.Color }
		beforeHover := ink()
		app.HoverAt("id:match-"+older, core.Point{X: 12, Y: 10})
		app.Advance(500 * time.Millisecond)
		if app.Exists("id:session-hover-card") {
			t.Fatal("an excerpt opened the session details")
		}
		if ink() == beforeHover {
			t.Fatal("hover did not brighten the excerpt")
		}
		app.Screenshot("sidebar-prompt-match-hover")
		app.HoverOut()
		app.WaitUntil(time.Second, func() bool { return ink() == beforeHover })
	}
	if after := globalBounds(app.Find("id:excerpt-" + remoteID)); before.Origin != after.Origin {
		t.Fatal("first match moved", before, after)
	}
	app.Press("id:matches-" + remoteID)
	app.WaitUntil(2*time.Second, func() bool { return !app.Exists("id:" + older) })

	if nsgotest.Target() == "macos" {
		app.Focus("id:" + remoteID)
	} else {
		app.HoverAt("id:"+remoteID, core.Point{X: 38, Y: 32})
	}
	app.Advance(450 * time.Millisecond)
	app.WaitFor("id:session-hover-card", 2*time.Second)
	app.Find("id:session-info-agent >> text:Codex")
	if path := app.Find("id:session-info-path").Children[1].Text; path != "/work/app" {
		t.Fatal(path)
	}
	app.Advance(300 * time.Millisecond)
	app.Screenshot("sidebar-prompt-hover")
	app.Focus(field)
	app.HoverOut()
	app.Advance(400 * time.Millisecond)
	app.WaitUntil(2*time.Second, func() bool { return !app.Exists("id:session-hover-card") })
	app.Post(func() { s.filters.Devices = map[string]bool{"remote": true}; s.filtersChanged() })
	app.WaitUntil(2*time.Second, func() bool { return len(s.promptSearch.hits) == 1 })
	hit := s.promptSearch.hits[0]
	if hit.Matches != 2 || hit.Env != "remote" || !strings.Contains(hit.Preview, "快捷键") {
		t.Fatal(hit)
	}
	app.Press("id:matches-" + remoteID)
	app.WaitFor("id:"+older, 2*time.Second)
	app.Press("id:" + older)
	app.WaitFor("id:message-a|sent", 3*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		return s.timeline != nil && s.timeline.highlight != nil && s.timeline.highlight.GetUntracked() == "a|sent"
	})
	app.Press("id:" + remotePrefix + "b|more")
	app.WaitUntil(2*time.Second, func() bool { return s.timeline.highlight.GetUntracked() == "b|more" })
	if app.Find("id:"+remoteID).Props.Selected || app.Find("id:"+older).Props.Selected {
		t.Fatal("a search result retained selection")
	}
	app.Press(field + "-clear")
	app.Type(field, "独有回复")
	app.WaitFor("id:search-empty", 2*time.Second)
	if app.Exists("id:prompt:header") {
		t.Fatal("assistant reply matched")
	}
	app.Press(field + "-clear")
	app.WaitFor("id:session-list", time.Second)
}

func TestNarrowPromptCard(t *testing.T) {
	var result string
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := sidebarInteractionFixture(cx)
		s.sessionSearch = "实时"
		s.grouping = groupProject
		ss := s.sessions[1]
		ss["title"] = strings.Repeat("调整设备列表和操作按钮的间距", 3)
		ss["project"] = Object{"name": strings.Repeat("协同开发项目", 6)}
		hit := persistence.PromptHit{Session: promptSession(ss), Matches: 3, Landmark: persistence.Landmark{ID: "b|more", Preview: "目录路径应该跟随输入实时刷新，" + strings.Repeat("不要挤掉设备和模型图标。", 6)}}
		s.promptSearch.hits = []persistence.PromptHit{hit}
		result = "prompt:" + sessionIdentity(ss) + ":b|more"
		return s.directory(cx)
	}, nsgotest.Size(320, 620), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}))
	app.WaitFor("id:"+result, time.Second)
	project := globalBounds(app.Find("id:project-" + result))
	excerpt := globalBounds(app.Find("id:excerpt-" + result))
	device := globalBounds(app.Find("id:platform-" + result))
	if project.Origin.X != excerpt.Origin.X || excerpt.Origin.X != device.Origin.X || excerpt.Origin.Y+excerpt.Size.Height > device.Origin.Y || excerpt.Origin.X+excerpt.Size.Width > 320 || excerpt.Size.Height > 38 {
		t.Fatal(project, excerpt, device)
	}
	toggle := globalBounds(app.Find("id:matches-" + result))
	if toggle.Origin.X+toggle.Size.Width > 320 || toggle.Size.Width < 44 || toggle.Size.Height < 44 {
		t.Fatal(toggle)
	}
	app.Screenshot("sidebar-prompt-narrow")
}

// A complete history can already exist on this machine (including @managed).
// Only the pages the controller opens should become searchable.
func TestPromptIndexFollowsOpenedPages(t *testing.T) {
	db, err := appdb.Open(appdb.Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	api := &searchFixtureAPI{&staticWorkspaceAPI{newDemoAPI()}, db}
	w := newSnapshotWriter(ctx, api)
	key := persistence.Session{Env: "remote", Provider: "fixture", ID: "history"}
	s := &State{snapshots: w, target: key.Env, selected: Object{"id": key.ID, "providerId": key.Provider}}
	turn := func(id, body string) Object {
		return Object{"id": id, "items": []Object{{"id": "user", "role": "user", "text": body}, {"id": "reply", "role": "assistant", "text": "隐藏回复"}}}
	}
	all := Object{"turns": []Object{turn("a", "历史上的文字"), turn("b", "最近的文字")}}
	if err := db.ApplyHistory(ctx, key, persistence.Diff("", nil, all)); err != nil {
		t.Fatal(err)
	}
	expect := func(q string, want int) {
		t.Helper()
		until := time.Now().Add(3 * time.Second)
		for {
			hits, err := db.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{key}, Text: q, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) == want {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("got %d hits for %s, want %d", len(hits), q, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	expect("文字", 0)
	page, err := db.ReadPage(ctx, key, persistence.PageQuery{Limit: 2})
	if err != nil || page.Before == nil {
		t.Fatal(err, page.Before)
	}
	s.reading = page.Transcript
	s.rebuildMessages()
	expect("最近", 1)
	expect("历史", 0)
	page, err = db.ReadPage(ctx, key, persistence.PageQuery{Before: page.Before})
	if err != nil {
		t.Fatal(err)
	}
	s.reading = page.Transcript
	s.rebuildMessages()
	expect("历史", 1)
	expect("文字", 2)
	expect("隐藏回复", 0)
	// The UI can render a new prompt before the controller commits it.
	live := persistence.Session{Env: "remote", Provider: key.Provider, ID: "live"}
	s.selected["id"] = live.ID
	s.reading = Object{"turns": []Object{turn("new", "新增输入")}}
	s.rebuildMessages()
	if _, err = w.save(ctx, live, nil, snapshotWrite{target: live.Env, provider: live.Provider, session: live.ID, transcript: s.reading}); err != nil {
		t.Fatal(err)
	}
	key = live
	expect("新增输入", 1)
}
