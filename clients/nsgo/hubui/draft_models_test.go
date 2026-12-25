package hubui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

var draftModelFixture = []Object{{"id": "gemini-test", "name": "Gemini Test", "effort": Object{"id": "effort", "kind": "effort", "choices": []Object{{"id": "low"}, {"id": "high"}}}}}

// draftCatalogueAPI answers workspace model discovery. Queued lists are
// returned in order; afterwards the default list repeats.
type draftCatalogueAPI struct {
	API
	calls     atomic.Int32
	fail      atomic.Bool
	hold      chan struct{}
	mu        sync.Mutex
	lists     [][]Object
	workspace string
}

func (a *draftCatalogueAPI) reply(lists ...[]Object) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lists = lists
}

func (a *draftCatalogueAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "directory.workspace" && a.workspace != "" {
		return Object{"path": a.workspace}, nil
	}
	if method != "client.call" || str(r, "method") != "models" || str(r, "session") != "" {
		return a.API.Call(ctx, method, p, target, r)
	}
	a.calls.Add(1)
	if a.hold != nil {
		select {
		case <-a.hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if a.fail.Load() {
		return nil, errors.New("private backend error")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.lists) == 0 {
		return draftModelFixture, nil
	}
	list := a.lists[0]
	a.lists = a.lists[1:]
	return list, nil
}

// await waits until the device has received the given number of discoveries.
func (a *draftCatalogueAPI) await(t *testing.T, calls int32) {
	t.Helper()
	for start := time.Now(); a.calls.Load() < calls; time.Sleep(time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			t.Fatal("discovery did not reach the device", a.calls.Load())
		}
	}
}

// idle reports whether every discovery in the cache has finished.
func (c *draftModelCache) idle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.done != nil {
			return false
		}
	}
	return true
}

// finished reports whether this catalogue's running discovery has ended,
// including after the cache detached it.
func (e *draftCatalogue) finished(c *draftModelCache) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return e.done == nil
}

// waitFor polls a condition on the test goroutine.
func waitFor(t *testing.T, condition func() bool, what string, detail ...any) {
	t.Helper()
	for start := time.Now(); !condition(); time.Sleep(time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			t.Fatal(what, detail)
		}
	}
}

// expire makes a cached list stale.
func (c *draftModelCache) expire(k composerDestination) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[k].next = time.Now().Add(-time.Second)
}

func (c *draftModelCache) entry(k composerDestination) *draftCatalogue {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.entries[k]
}

func TestDraftModelCacheScopes(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	api := &draftCatalogueAPI{}
	k := composerDestination{"local", "antigravity", "/work"}
	for _, key := range []composerDestination{k, k, {"remote", k.agent, k.path}, {k.host, k.agent, "/other"}, {k.host, "pi", k.path}} {
		if v, err := c.read(t.Context(), api, key, false); err != nil || len(v) != 1 {
			t.Fatal(v, err)
		}
	}
	if api.calls.Load() != 4 {
		t.Fatal("wrong scope", api.calls.Load())
	}
	// Invalidation keeps a list usable and refreshes it on the next read.
	c.forget("remote")
	c.forget("local")
	if v, ok := c.lookup(api, k); !ok || len(v) != 1 {
		t.Fatal("invalidation discarded a usable list", v, ok)
	}
	waitFor(t, c.idle, "an invalidated list did not refresh", api.calls.Load())
	if api.calls.Load() != 5 {
		t.Fatal("an invalidated list did not refresh", api.calls.Load())
	}
	api.fail.Store(true)
	if v, err := c.read(t.Context(), api, k, true); err == nil || len(v) != 1 {
		t.Fatal("manual refresh used the cache or lost the list", v, err)
	}
	api.fail.Store(false)
	if v, err := c.read(t.Context(), api, k, false); err != nil || len(v) != 1 || api.calls.Load() != 6 {
		t.Fatal("a failed refresh discarded the list", v, err, api.calls.Load())
	}
}

func TestDraftModelCacheFirstFailureIsNotCached(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	api := &draftCatalogueAPI{}
	api.fail.Store(true)
	k := composerDestination{"local", "antigravity", "/work"}
	if v, err := c.read(t.Context(), api, k, false); err == nil || len(v) != 0 {
		t.Fatal("a failed first discovery returned a list", v, err)
	}
	if _, ok := c.lookup(api, k); ok {
		t.Fatal("a failed first discovery was cached")
	}
	api.fail.Store(false)
	if v, err := c.read(t.Context(), api, k, false); err != nil || len(v) != 1 || api.calls.Load() != 2 {
		t.Fatal("a reader did not discover again", v, err, api.calls.Load())
	}
}

func TestDraftModelCacheCancellation(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	api := &draftCatalogueAPI{hold: make(chan struct{})}
	k := composerDestination{"local", "antigravity", "/work"}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 2)
	go func() { _, err := c.read(ctx, api, k, false); done <- err }()
	api.await(t, 1)
	waiter, stop := context.WithTimeout(ctx, 15*time.Millisecond)
	defer stop()
	if _, err := c.read(waiter, api, k, false); err != context.DeadlineExceeded || api.calls.Load() != 1 {
		t.Fatal("duplicate discovery or blocked cancellation", err)
	}
	close(api.hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(ctx, api, k, false); err != nil || api.calls.Load() != 1 {
		t.Fatal("lost successful result", err)
	}
}

func TestDraftModelCacheRefreshesInBackground(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	var updates atomic.Int32
	c.updated = func() { updates.Add(1) }
	api := &draftCatalogueAPI{}
	k := composerDestination{"local", "antigravity", "/work"}
	next := []Object{{"id": "gemini-next", "name": "Gemini Next"}}
	if _, err := c.read(t.Context(), api, k, false); err != nil {
		t.Fatal(err)
	}
	api.hold = make(chan struct{})
	api.reply(next)
	c.expire(k)
	// A stale list never waits for the device.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	v, err := c.read(ctx, api, k, false)
	cancel()
	if err != nil || len(v) != 1 || str(v[0], "id") != "gemini-test" {
		t.Fatal("a stale list waited for discovery", v, err)
	}
	api.await(t, 2)
	if v, ok := c.lookup(api, k); !ok || str(v[0], "id") != "gemini-test" || api.calls.Load() != 2 {
		t.Fatal("reading a refreshing list started another discovery", v, api.calls.Load())
	}
	if updates.Load() != 0 {
		t.Fatal("reported a refresh before it finished")
	}
	close(api.hold)
	waitFor(t, c.idle, "background refresh did not finish")
	if e := c.entry(k); updates.Load() != 1 || len(e.models) != 1 || str(e.models[0], "id") != "gemini-next" {
		t.Fatal("background refresh did not replace the list", e.models, updates.Load())
	}
	// A current list is reused without discovery.
	if _, err := c.read(t.Context(), api, k, false); err != nil || api.calls.Load() != 2 {
		t.Fatal("a current list refreshed again", err, api.calls.Load())
	}
	// While a manual refresh is running, other readers neither wait for it
	// nor start another discovery.
	api.hold = make(chan struct{})
	api.reply(next)
	ctx, cancel = context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	refreshed := make(chan error, 1)
	go func() { _, err := c.read(ctx, api, k, true); refreshed <- err }()
	api.await(t, 3)
	c.expire(k)
	quick, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if v, err := c.read(quick, api, k, false); err != nil || str(v[0], "id") != "gemini-next" || api.calls.Load() != 3 {
		t.Fatal("a reader waited for a running manual refresh or started another discovery", v, err, api.calls.Load())
	}
	close(api.hold)
	if err := <-refreshed; err != nil || api.calls.Load() != 3 {
		t.Fatal("manual refresh did not finish", err, api.calls.Load())
	}
	// An unchanged list leaves the composers alone.
	api.hold = nil
	api.reply(next)
	c.expire(k)
	c.lookup(api, k)
	waitFor(t, c.idle, "background refresh did not finish")
	if updates.Load() != 1 || api.calls.Load() != 4 {
		t.Fatal("an unchanged refresh was reported", updates.Load(), api.calls.Load())
	}
}

func TestDraftModelCacheKeepsListAfterFailedRefresh(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	var updates atomic.Int32
	c.updated = func() { updates.Add(1) }
	api := &draftCatalogueAPI{}
	k := composerDestination{"local", "antigravity", "/work"}
	if _, err := c.read(t.Context(), api, k, false); err != nil {
		t.Fatal(err)
	}
	api.hold = make(chan struct{})
	api.fail.Store(true)
	c.expire(k)
	if v, ok := c.lookup(api, k); !ok || len(v) != 1 {
		t.Fatal("a failing refresh hid the list", v, ok)
	}
	api.await(t, 2)
	close(api.hold)
	waitFor(t, c.idle, "background refresh did not finish")
	if v, ok := c.lookup(api, k); !ok || len(v) != 1 || api.calls.Load() != 2 || updates.Load() != 0 {
		t.Fatal("a failed refresh retried at once, discarded the list or was reported", v, ok, api.calls.Load(), updates.Load())
	}
	// A manual refresh is how a reader learns about the failure.
	if v, err := c.read(t.Context(), api, k, true); err == nil || len(v) != 1 || api.calls.Load() != 3 {
		t.Fatal("manual refresh hid the failure or the list", v, err, api.calls.Load())
	}
	api.fail.Store(false)
	if v, err := c.read(t.Context(), api, k, true); err != nil || len(v) != 1 || api.calls.Load() != 4 {
		t.Fatal("manual refresh did not recover", v, err, api.calls.Load())
	}
}

func TestDraftModelCacheForgetDuringDiscovery(t *testing.T) {
	var c draftModelCache
	c.life = t.Context()
	var updates atomic.Int32
	c.updated = func() { updates.Add(1) }
	api := &draftCatalogueAPI{}
	k := composerDestination{"local", "antigravity", "/work"}
	if _, err := c.read(t.Context(), api, k, false); err != nil {
		t.Fatal(err)
	}
	running := c.entry(k)
	api.hold = make(chan struct{})
	api.reply([]Object{{"id": "gemini-outdated", "name": "Gemini Outdated"}})
	c.expire(k)
	c.lookup(api, k)
	api.await(t, 2)
	// The Agent changed while its list was being fetched.
	c.forget("local")
	close(api.hold)
	waitFor(t, func() bool { return running.finished(&c) }, "the detached discovery did not finish")
	if e := c.entry(k); e != nil || updates.Load() != 0 {
		t.Fatal("kept a discovery that may predate the change", e, updates.Load())
	}
	if v, err := c.read(t.Context(), api, k, false); err != nil || len(v) != 1 || str(v[0], "id") != "gemini-test" || api.calls.Load() != 3 {
		t.Fatal("a reader did not discover again", v, err, api.calls.Load())
	}
}

// Storage notifies reactive readers, so the app writes it on the graph's
// goroutine. The cache hands a discovered list to that goroutine.
func storeDraftModels(cx *core.Scope, c *draftModelCache) func(composerDestination, []Object) {
	return func(k composerDestination, models []Object) {
		cx.Post(func() { c.save(k, models) })
	}
}

func TestDraftModelCachePersistence(t *testing.T) {
	var cx *core.Scope
	app := startRenderedView(t, func(scope *core.Scope) core.Node {
		cx = scope
		return core.View{}
	}, nsgotest.Size(320, 240))
	api := &draftCatalogueAPI{}
	k := composerDestination{"local", "antigravity", "/work/a & b"}
	first := &draftModelCache{}
	app.Post(func() {
		cx.Storage().SetItem(draftModelsPrefix+"broken", "{")
		first.open(cx, t.Context(), nil, storeDraftModels(cx, first))
		if _, err := first.read(t.Context(), api, k, false); err != nil {
			t.Error(err)
		}
	})
	app.Settle()
	if kept := previewValue(app, func() bool { _, ok := cx.Storage().GetItem(draftModelsKey(k)); return ok }); !kept {
		t.Fatal("a discovered list was not kept")
	}
	// A later launch shows the list at once and refreshes it as stale.
	second := &draftModelCache{}
	shown, served, cleaned := []Object(nil), false, false
	app.Post(func() {
		second.open(cx, t.Context(), nil, storeDraftModels(cx, second))
		_, broken := cx.Storage().GetItem(draftModelsPrefix + "broken")
		cleaned = !broken
		shown, served = second.lookup(api, k)
	})
	app.Settle()
	waitFor(t, second.idle, "background refresh did not finish")
	if !cleaned || !served || len(shown) != 1 || api.calls.Load() != 2 {
		t.Fatal("a kept list was not shown at once with a refresh, or an unreadable one survived", cleaned, served, shown, api.calls.Load())
	}
	app.Post(func() { second.forgetStored("local") })
	app.Settle()
	if remaining := previewValue(app, func() int {
		n := 0
		for _, key := range cx.Storage().Keys() {
			if strings.HasPrefix(key, draftModelsPrefix) {
				n++
			}
		}
		return n
	}); remaining != 0 {
		t.Fatal("a removed device left lists in the app storage", remaining)
	}
}

func TestDraftModelRecoveryPhone(t *testing.T)   { testDraftModelRecovery(t, true) }
func TestDraftModelRecoveryDesktop(t *testing.T) { testDraftModelRecovery(t, false) }
func testDraftModelRecovery(t *testing.T, phone bool) {
	t.Helper()
	var s *State
	api := &draftCatalogueAPI{}
	api.fail.Store(true)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		api.API = s.api
		s.api = api
		w := s.workspaces["local"]
		w.providers = append(w.providers, Object{"id": "antigravity", "name": "Antigravity", "enabled": true, "state": "ready", "capabilities": Object{"create": true, "send": true, "composerSettings": true}})
		s.workspaces["local"] = w
		if phone {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(350), 1024), 760), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "local", Provider: "antigravity", Path: "/work/design"}))
	})
	app.WaitUntil(time.Second, func() bool { d := s.projectDraft(s.selected); return d != nil && d.modelsFailed })
	app.Post(func() { s.draft.Set("keep draft") })
	app.WaitFor("id:model-selector", time.Second)
	app.Press("id:model-selector")
	app.WaitFor("id:model-search-empty >> text:模型加载失败，请检查网络和登录状态后刷新。", time.Second)
	app.Screenshot("draft-models-error-" + choose(phone, "phone-dark", "desktop-light"))
	api.fail.Store(false)
	app.Press("id:refresh-models")
	app.WaitFor("role:button Gemini Test", time.Second)
	app.Press("role:button Gemini Test")
	app.WaitFor("id:effort-stop-high", time.Second)
	app.Screenshot("draft-models-recovered-" + choose(phone, "phone-dark", "desktop-light"))
	if d := s.projectDraft(s.selected); d.Model != "gemini-test" || d.Effort != "" || d.modelsFailed || api.calls.Load() != 2 {
		t.Fatal("lost selection or invented effort", api.calls.Load())
	}
}

func TestDraftModelCachedListPhone(t *testing.T)   { testDraftModelCachedList(t, true) }
func TestDraftModelCachedListDesktop(t *testing.T) { testDraftModelCachedList(t, false) }

// A list that was discovered before is never loaded again: a stale one is
// shown at once while the device is busy, and the refresh replaces it in place.
func testDraftModelCachedList(t *testing.T, phone bool) {
	t.Helper()
	var s *State
	api := &draftCatalogueAPI{}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		api.API = s.api
		s.api = api
		s.openDraftModels(cx)
		w := s.workspaces["local"]
		w.providers = append(w.providers, Object{"id": "antigravity", "name": "Antigravity", "enabled": true, "state": "ready", "capabilities": Object{"create": true, "send": true, "composerSettings": true}})
		s.workspaces["local"] = w
		if phone {
			s.setAppearance("dark")
		}
		return s.workspaceView(cx)
	}, nsgotest.Size(choose(phone, core.Points(350), 1024), 760), nsgotest.Environment(core.Environment{OS: choose(phone, core.OSAndroid, core.OSMacOS), Idiom: choose(phone, core.IdiomPhone, core.IdiomDesktop), Locale: "zh-CN"}))
	key := composerDestination{"local", "antigravity", "/work/design"}
	api.reply([]Object{{"id": "gemini-a", "name": "Gemini A", "default": true}, {"id": "gemini-b", "name": "Gemini B"}})
	if v, err := s.draftModels.read(t.Context(), api, key, false); err != nil || len(v) != 2 {
		t.Fatal("first discovery", v, err)
	}
	api.hold = make(chan struct{})
	api.reply([]Object{{"id": "gemini-a", "name": "Gemini A", "default": true}, {"id": "gemini-b", "name": "Gemini B"}, {"id": "gemini-c", "name": "Gemini C"}})
	s.draftModels.expire(key)
	// State belongs to the graph's goroutine; read it there as well.
	draft := func() *projectDraft {
		return previewValue(app, func() *projectDraft { return s.projectDraft(s.selected) })
	}
	models := func() []Object { return previewValue(app, func() []Object { return s.models }) }
	model := func() string { return previewValue(app, func() string { return s.model }) }
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "local", Provider: "antigravity", Path: "/work/design"}))
	})
	app.Settle()
	api.await(t, 2)
	if d := draft(); d == nil || d.modelsLoading || d.modelsFailed || len(models()) != 2 {
		t.Fatal("a stale list was loaded again instead of refreshed", d)
	}
	app.Post(func() { s.draft.Set("send without waiting") })
	app.WaitFor("id:send-message", time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:send-message").Props.Disabled })
	app.Press("id:model-selector")
	app.WaitFor("role:button Gemini B", time.Second)
	if app.Exists("id:loading-agent-models") || app.Exists("id:models-refreshing") {
		t.Fatal("a cached list showed a loading indicator")
	}
	app.Screenshot("draft-models-cached-" + choose(phone, "phone-dark", "desktop-light"))
	app.Press("role:button Gemini B")
	app.WaitUntil(time.Second, func() bool { return model() == "gemini-b" })
	close(api.hold)
	app.WaitFor("role:button Gemini C", time.Second)
	if d := draft(); d == nil || d.Model != "gemini-b" || model() != "gemini-b" || d.modelsLoading {
		t.Fatal("the refresh disturbed the selection or left loading state", d)
	}
	if !app.Find("role:button Gemini B").Props.Selected || app.Exists("id:models-refreshing") {
		t.Fatal("the selection or the idle refresh control did not survive")
	}
	app.Screenshot("draft-models-refreshed-" + choose(phone, "phone-dark", "desktop-light"))
}

func TestHomeModelCachedList(t *testing.T) {
	var s *State
	api := &draftCatalogueAPI{workspace: "/host/home/project"}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		api.API = s.api
		s.api = api
		s.openDraftModels(cx)
		s.showHome()
		w := s.workspaces["local"]
		w.providers = append(w.providers, Object{"id": "antigravity", "name": "Antigravity", "enabled": true, "state": "ready", "capabilities": Object{"create": true, "send": true, "composerSettings": true}})
		s.workspaces["local"] = w
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	// State belongs to the graph's goroutine; read it there as well.
	home := func() *modelBrowse {
		return previewValue(app, func() *modelBrowse { return s.homeModels.GetUntracked() })
	}
	app.WaitUntil(3*time.Second, func() bool {
		pick := home()
		return pick != nil && !pick.loading && pick.err == "" && len(pick.models) == 1
	})
	// The home composer picks the first Agent that can create a session.
	first := home()
	key := composerDestination{first.source, first.agent, first.workspace}
	if first.workspace != "/host/home/project" || api.calls.Load() != 1 {
		t.Fatal("first discovery", first, api.calls.Load())
	}
	app.Type("id:home-input", "send without waiting")
	// Coming back after the list went stale must not load it again.
	api.hold = make(chan struct{})
	api.reply([]Object{{"id": "gemini-next", "name": "Gemini Next"}})
	s.draftModels.expire(key)
	app.Post(func() { s.localRuntimeRevision++; s.changed() })
	app.Settle()
	api.await(t, 2)
	if pick := home(); pick == nil || pick.loading || pick.err != "" || len(pick.models) != 1 || str(pick.models[0], "id") != "gemini-test" || pick.workspace != "/host/home/project" {
		t.Fatal("a stale home list was loaded again", pick)
	}
	if app.Find("id:home-send").Props.Disabled {
		t.Fatal("a background refresh blocked sending")
	}
	app.Press("id:model-selector")
	app.WaitFor("role:button Gemini Test", time.Second)
	if app.Exists("id:loading-agent-models") || app.Exists("id:models-refreshing") {
		t.Fatal("a cached home list showed a loading indicator")
	}
	app.Screenshot("home-models-cached-desktop-light")
	close(api.hold)
	app.WaitFor("role:button Gemini Next", time.Second)
	if pick := home(); pick.loading || pick.err != "" || len(pick.models) != 1 || str(pick.models[0], "id") != "gemini-next" || pick.workspace != "/host/home/project" {
		t.Fatal("the refresh did not reach the home composer", pick)
	}
	if app.Exists("role:button Gemini Test") || app.Find("id:home-send").Props.Disabled {
		t.Fatal("the refreshed home composer kept a stale row or blocked sending")
	}
}
