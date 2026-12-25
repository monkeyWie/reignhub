//go:build js && wasm

package webapi

import (
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/monkeyWie/reignhub/pkg/persistence/testsupport"
	"testing"
	"time"
)

func browserStorage(t *testing.T) {
	testsupport.CheckHistory(t, &Store{})
	testsupport.CheckCompetingWriters(t, &Store{}, &Store{})
	testDraftStorage(t, &Store{})
	key := fmt.Sprintf("fixture-%d", time.Now().UnixNano())
	s := &Store{}
	if e := s.Put(key, Object{"text": "离线缓存🙂", "cursor": 4}); e != nil {
		t.Fatal(e)
	}
	s2 := &Store{}
	v, e := s2.Get(key)
	if e != nil || str(obj(v), "text") != "离线缓存🙂" || num(obj(v), "cursor") != 4 {
		t.Fatal(v, e)
	}
	if e = s2.Delete(key); e != nil {
		t.Fatal(e)
	}
	v, e = s.Get(key)
	if e != nil || v != nil {
		t.Fatal("delete was not durable", v, e)
	}
}

func TestBrowserSQLitePromptSearch(t *testing.T) {
	s := &Store{}
	k := persistence.Session{Env: persistence.Revision(), Provider: "fixture", ID: "search"}
	ctx := t.Context()
	defer s.ForgetHistory(ctx, k.Env)
	history := persistence.Object{"turns": []persistence.Object{{"id": "a", "items": []persistence.Object{
		{"id": "one", "role": "user", "text": "远程终端 CF Worker"},
		{"id": "two", "role": "assistant", "text": "不要索引"},
	}}}}
	if err := s.ApplyHistory(ctx, k, persistence.Diff("", nil, history)); err != nil {
		t.Fatal(err)
	}
	if hits, err := s.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: "终端", Limit: 10}); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	if err := s.IndexPrompts(ctx, k, []string{"a|one", "a|two"}); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"端": 1, "终端": 1, "远程终端 cf worker": 1, "不要索引": 0} {
		result, err := s.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: query, Limit: 10})
		if err != nil || len(result) != want {
			t.Fatalf("%q: %d hits, %v", query, len(result), err)
		}
	}
}

func TestBrowserPreviewIdleExpiry(t *testing.T) {
	ctx := t.Context()
	s := &Store{}
	env := fmt.Sprintf("preview-expiry-%d", time.Now().UnixNano())
	defer s.Download(ctx, "client.assetCache.clear", env, nil)
	checkpoint := attachmentcache.CheckpointPrefix + "part"
	for key, age := range map[string]time.Duration{"recent": 48 * time.Hour, "cold": 8 * 24 * time.Hour, checkpoint: 25 * time.Hour} {
		if _, err := s.Download(ctx, "client.assetCache.put", env, Object{"key": key, "data": "YQ=="}); err != nil {
			t.Fatal(err)
		}
		if _, err := appdb.OpenBrowser().ExecContext(ctx, "UPDATE download_cache SET touched=? WHERE env=? AND key=?", time.Now().Add(-age).UnixMilli(), env, key); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{checkpoint, "cold", "recent"} {
		v, err := s.Download(ctx, "client.assetCache.get", env, Object{"key": key})
		if err != nil || (v != nil) != (key == "recent") {
			t.Fatal("wrong cache lifetime", key, err)
		}
	}
	// At the next sweep even the old preview's initial access would be stale.
	if err := s.trimDownloads(ctx, time.Now().Add(6*24*time.Hour), 0); err != nil {
		t.Fatal(err)
	}
	v, err := s.Download(ctx, "client.assetCache.get", env, Object{"key": "recent"})
	if err != nil || v == nil {
		t.Fatal("read did not extend retention", err)
	}
}
