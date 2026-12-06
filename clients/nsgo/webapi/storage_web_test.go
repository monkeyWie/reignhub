//go:build js && wasm

package webapi

import (
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"github.com/monkeyWie/reignhub/pkg/persistence/testsupport"
	"syscall/js"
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
		if err := s.transaction(ctx, []any{"download_sizes"}, "readwrite", func(tx js.Value) func() {
			tx.Call("objectStore", "download_sizes").Call("put", map[string]any{"env": env, "key": key, "size": 1, "touched": float64(time.Now().Add(-age).UnixMilli())}, []any{env, key})
			return nil
		}); err != nil {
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
