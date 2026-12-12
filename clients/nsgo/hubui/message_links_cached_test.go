//go:build !js

package hubui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/codex"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type linkHost struct {
	*demoAPI
	host *control.Dispatcher
}

func (f *linkHost) Call(ctx context.Context, method string, params Object, target string, request Object) (any, error) {
	if method != "client.call" {
		return f.demoAPI.Call(ctx, method, params, target, request)
	}
	if target != "remote" {
		return nil, errors.New("wrong execution device")
	}
	var r control.Request
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	reply := f.host.HandleRemote(ctx, r)
	if reply.Error != "" {
		return nil, errors.New(reply.Error)
	}
	var result any
	err = json.Unmarshal(reply.Result, &result)
	return result, err
}

func TestPhoneScreenshotLinksFromReopenedOlderPage(t *testing.T) {
	const agent, session, turn, item = "codex-app", "chat", "earlier", "answer"
	root := t.TempDir()
	store := assets.New(t.TempDir())
	host := &control.Dispatcher{Providers: map[string]provider.Provider{agent: codex.New(config.Config{}, "", nil, store)}, Assets: store}
	api := &linkHost{demoAPI: newDemoAPI(), host: host}
	names := []string{"task-list.png", "task-detail.png"}
	labels := []string{"查看列表截图", "查看详情截图"}
	var body string
	var originals [][]byte
	ctx := context.Background()
	for i, name := range names {
		path := filepath.Join(root, name)
		src := filepath.ToSlash(path)
		data := gridPhotoPNG(t, 240+40*i, 150)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		ref := turn + "/" + item + "/link/" + src
		if a := store.SnapshotRasterFile(ctx, assets.Scope(agent, session), ref, path, root, false); a.State != "ready" {
			t.Fatal("fixture export failed", a.State)
		}
		originals = append(originals, data)
		body += fmt.Sprintf("- **[%s](<%s>)**\n", labels[i], src)
	}
	dbPath := appdb.Path(t.TempDir())
	db, err := appdb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	route := persistence.Session{Env: "remote", Provider: agent, ID: session}
	turns := []Object{{"id": turn, "status": "completed", "items": []Object{{"id": item, "role": "assistant", "text": body}}}}
	for i := 0; i < 4; i++ {
		var items []Object
		for j := 0; j < 17; j++ {
			items = append(items, Object{"id": fmt.Sprint(j), "role": "assistant", "text": "later"})
		}
		turns = append(turns, Object{"id": fmt.Sprint(i), "status": "completed", "items": items})
	}
	err = db.ApplyHistory(ctx, route, persistence.Diff("", nil, Object{"turns": turns}))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err = appdb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tail, err := db.ReadPage(ctx, route, persistence.PageQuery{})
	if err != nil || tail.Before == nil {
		t.Fatal("expected the older reply to be outside the latest page", err)
	}
	older, err := db.ReadPage(ctx, route, persistence.PageQuery{Before: tail.Before})
	if err != nil {
		t.Fatal(err)
	}
	rows := messages(older.Transcript)
	if len(rows) == 0 || rows[0].Turn != turn || len(rows[0].Attachments) != 0 {
		t.Fatal("fixture did not reopen a cached link without attachment metadata")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, api)
		s.target, s.selected = route.Env, Object{"id": session, "providerId": agent}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return rows[0] }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Measure())
	for i, label := range labels {
		app.PressAt("text:"+label, core.Point{X: 12, Y: 9})
		app.WaitFor("id:preview-image", 3*time.Second)
		app.WaitUntil(3*time.Second, func() bool { return len(app.Find("id:preview-image").Image.Source.Data) > 0 })
		img := app.Find("id:preview-image")
		if img.Props.Label != names[i] || !bytes.Equal(img.Image.Source.Data, originals[i]) {
			t.Fatal("selected link did not display its archived original", label)
		}
		app.Press("id:preview-close")
	}
}
