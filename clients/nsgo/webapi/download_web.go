//go:build js && wasm

package webapi

import (
	"context"
	"encoding/base64"
	"errors"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"sort"
	"strings"
	"syscall/js"
	"time"
)

var errDownloadQuota = errors.New("浏览器存储空间不足")

// Binary content is separate from the eviction index, so evicting a large
// entry does not copy it into the WASM heap. Both stores change atomically.
func (s *Store) Download(ctx context.Context, method, env string, p Object) (any, error) {
	key := []any{env, str(p, "key")}
	tables := []any{"download_cache", "download_sizes"}
	var req js.Value
	if method == "client.assetCache.removePrefix" {
		prefix := str(p, "key")
		if env == "" || prefix == "" {
			return nil, errors.New("missing cache scope")
		}
		// Checkpoint keys have an ASCII suffix containing block/chunk offsets.
		span := js.Global().Get("IDBKeyRange").Call("bound", key, []any{env, prefix + "\uffff"})
		return nil, s.transaction(ctx, tables, "readwrite", func(tx js.Value) func() {
			for _, table := range tables {
				tx.Call("objectStore", table).Call("delete", span)
			}
			return nil
		})
	}
	if method == "client.assetCache.clear" {
		err := s.transaction(ctx, tables, "readwrite", func(tx js.Value) func() {
			for _, t := range tables {
				st := tx.Call("objectStore", t)
				if env == "" {
					st.Call("clear")
				} else {
					st.Call("delete", prefixRange([]any{env}))
				}
			}
			return nil
		})
		return nil, err
	}
	var data []byte
	var err error
	if method == "client.assetCache.put" {
		data, err = base64.StdEncoding.DecodeString(str(p, "data"))
		if err != nil || len(data) > 50<<20 {
			return nil, errors.New("附件超过缓存上限或格式无效")
		}
	}
	now := time.Now()
	s.mu.Lock()
	sweep := now.Sub(s.downloadSweep) >= attachmentcache.SweepInterval
	if sweep {
		s.downloadSweep = now
	}
	s.mu.Unlock()
	if sweep {
		_ = s.trimDownloads(ctx, now, 0)
	}

	write := func() error {
		return s.envWrite(ctx, env, tables, func(tx js.Value) func() {
			blobs := tx.Call("objectStore", "download_cache")
			index := tx.Call("objectStore", "download_sizes")
			entry := map[string]any{"env": env, "key": key[1], "touched": float64(now.UnixMilli())}
			if method == "client.assetCache.get" {
				meta := index.Call("get", key)
				cb := js.FuncOf(func(js.Value, []js.Value) any {
					v := meta.Get("result")
					if !v.Truthy() {
						return nil
					}
					cutoff := now.Add(-attachmentcache.Retention(str(p, "key"))).UnixMilli()
					if v.Get("touched").Float() <= float64(cutoff) {
						blobs.Call("delete", key)
						index.Call("delete", key)
						return nil
					}
					req = blobs.Call("get", key)
					entry["size"] = v.Get("size")
					index.Call("put", entry, key)
					return nil
				})
				meta.Set("onsuccess", cb)
				return cb.Release
			}
			bytes := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(bytes, data)
			blobs.Call("put", bytes, key)
			entry["size"] = len(data)
			index.Call("put", entry, key)
			return nil
		})
	}
	err = write()
	if method == "client.assetCache.put" && errors.Is(err, errDownloadQuota) {
		if e := s.trimDownloads(ctx, now, len(data)); e == nil {
			err = write()
		}
	}
	if err != nil || method != "client.assetCache.get" {
		return nil, err
	}
	if !req.Truthy() {
		return nil, nil
	}
	v := req.Get("result")
	if !v.Truthy() {
		return nil, nil
	}
	data = make([]byte, v.Length())
	js.CopyBytesToGo(data, v)
	return Object{"data": base64.StdEncoding.EncodeToString(data)}, nil
}

// Inspect only metadata. Ordinary reads and writes address a single entry.
func (s *Store) trimDownloads(ctx context.Context, now time.Time, reclaim int) error {
	return s.transaction(ctx, []any{"download_sizes", "download_cache"}, "readwrite", func(tx js.Value) func() {
		index := tx.Call("objectStore", "download_sizes")
		blobs := tx.Call("objectStore", "download_cache")
		type candidate struct {
			key     []any
			touched float64
			size    int
		}
		var candidates []candidate
		r := index.Call("openCursor")
		cb := js.FuncOf(func(js.Value, []js.Value) any {
			cursor := r.Get("result")
			if cursor.Truthy() {
				v := cursor.Get("value")
				key := v.Get("key").String()
				touched := v.Get("touched").Float()
				if touched <= float64(now.Add(-attachmentcache.Retention(key)).UnixMilli()) {
					cursor.Call("delete")
					blobs.Call("delete", cursor.Get("primaryKey"))
					reclaim -= v.Get("size").Int()
				} else if reclaim > 0 && !strings.HasPrefix(key, attachmentcache.CheckpointPrefix) {
					candidates = append(candidates, candidate{[]any{v.Get("env").String(), key}, touched, v.Get("size").Int()})
				}
				cursor.Call("continue")
				return nil
			}
			if reclaim > 0 {
				sort.Slice(candidates, func(i, j int) bool { return candidates[i].touched < candidates[j].touched })
				for _, v := range candidates {
					index.Call("delete", v.key)
					blobs.Call("delete", v.key)
					reclaim -= v.size
					if reclaim <= 0 {
						break
					}
				}
			}
			return nil
		})
		r.Set("onsuccess", cb)
		return cb.Release
	})
}
