package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

const (
	// A discovered list stays current this long. Afterwards it is still shown
	// at once while the next reader refreshes it.
	draftModelTTL = 2 * time.Minute
	// A refresh that fails keeps the previous list and waits before trying again.
	draftModelRetry = 30 * time.Second
	// Destinations kept in memory and lists kept in the app storage.
	draftModelLimit = 32
	draftModelBytes = 256 << 10
)

// The home composer, Agent previews and project drafts all address a workspace.
// Never use a session's model choices, a user's selection or a permission here.
type draftModelCache struct {
	mu      sync.Mutex
	life    context.Context
	store   *core.Storage
	updated func()
	// persist hands a discovered list to the controller's goroutine, because
	// storage notifies reactive readers when it is written.
	persist func(composerDestination, []Object)
	entries map[composerDestination]*draftCatalogue
}

// A catalogue is reused across discoveries so a stale list stays readable.
// Its fields are read under the cache lock; a result is copied before use.
type draftCatalogue struct {
	done   chan struct{} // open while discovery runs
	next   time.Time     // earliest time a cached list refreshes again
	models []Object
	err    error
}

const draftModelsPrefix = "draft-models/"

func draftModelsKey(k composerDestination) string {
	return draftModelsPrefix + url.QueryEscape(k.host) + "/" + url.QueryEscape(k.agent) + "/" + url.QueryEscape(k.path)
}

// Each field is escaped, so the separators split them again.
func parseDraftModelsKey(key string) (composerDestination, bool) {
	parts := strings.Split(strings.TrimPrefix(key, draftModelsPrefix), "/")
	if len(parts) != 3 {
		return composerDestination{}, false
	}
	fields := make([]string, len(parts))
	for i, part := range parts {
		value, err := url.QueryUnescape(part)
		if err != nil {
			return composerDestination{}, false
		}
		fields[i] = value
	}
	return composerDestination{host: fields[0], agent: fields[1], path: fields[2]}, true
}

// open shows lists that an earlier launch discovered at once. They start
// stale, so the first reader refreshes them instead of waiting for them.
// It runs on the controller's goroutine, which also owns storage writes.
func (c *draftModelCache) open(cx *core.Scope, life context.Context, updated func(), persist func(composerDestination, []Object)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.life, c.updated, c.persist, c.entries = life, updated, persist, nil
	// Saving a list later must not re-run the owner that opened the cache.
	core.Untracked(cx, func() bool {
		store := cx.Storage()
		c.store = &store
		type saved struct {
			key    composerDestination
			models []Object
			at     int64
		}
		var lists []saved
		for _, key := range store.Keys() {
			if !strings.HasPrefix(key, draftModelsPrefix) {
				continue
			}
			var record struct {
				At     int64    `json:"at"`
				Models []Object `json:"models"`
			}
			dest, parsed := parseDraftModelsKey(key)
			raw, exists := store.GetItem(key)
			if !parsed || !exists || json.Unmarshal([]byte(raw), &record) != nil || len(record.Models) == 0 {
				store.RemoveItem(key)
				continue
			}
			lists = append(lists, saved{dest, record.Models, record.At})
		}
		slices.SortFunc(lists, func(a, b saved) int { return cmp.Compare(b.at, a.at) })
		c.entries = make(map[composerDestination]*draftCatalogue)
		for i, list := range lists {
			if i >= draftModelLimit {
				store.RemoveItem(draftModelsKey(list.key))
				continue
			}
			c.entries[list.key] = &draftCatalogue{models: list.models}
		}
		return true
	})
}

// openDraftModels lets a list refreshed in the background reach the composers
// that show it, and keeps discovered lists for the next launch.
func (s *State) openDraftModels(cx *core.Scope) {
	s.draftModels.open(cx, s.ctx, func() {
		s.cx.Post(func() {
			if s.ctx.Err() == nil {
				s.modelCatalogueRevision++
				s.changed()
			}
		})
	}, func(k composerDestination, models []Object) {
		s.cx.Post(func() {
			if s.ctx.Err() == nil {
				s.draftModels.save(k, models)
			}
		})
	})
}

// forget invalidates a device after a disconnection or a local backend
// restart. Discovery already running may predate the change, so it is
// detached: only readers already waiting for it see its result.
func (c *draftModelCache) forget(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.entries, func(k composerDestination, e *draftCatalogue) bool {
		if k.host != host {
			return false
		}
		e.next = time.Time{}
		return e.done != nil
	})
}

// forgetStored drops what a removed device left in the app storage. It runs
// on the controller's goroutine, like every other storage write.
func (c *draftModelCache) forgetStored(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.entries, func(k composerDestination, _ *draftCatalogue) bool { return k.host == host })
	if c.store == nil {
		return
	}
	prefix := draftModelsPrefix + url.QueryEscape(host) + "/"
	for _, key := range c.store.Keys() {
		if strings.HasPrefix(key, prefix) {
			c.store.RemoveItem(key)
		}
	}
}

// lookup serves a cached list without waiting. A stale one is returned as it
// was last discovered while a refresh runs on its own.
func (c *draftModelCache) lookup(api API, k composerDestination) ([]Object, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[k]
	if e == nil || len(e.models) == 0 {
		return nil, false
	}
	c.refresh(api, k, e)
	return e.models, true
}

// read returns a cached list at once. Only a first discovery and a manual
// refresh wait for the device; they share a discovery that is already running.
func (c *draftModelCache) read(ctx context.Context, api API, k composerDestination, refresh bool) ([]Object, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		e := c.entries[k]
		if e != nil && !refresh && len(e.models) > 0 {
			c.refresh(api, k, e)
			c.mu.Unlock()
			return e.models, nil
		}
		if e != nil && e.done != nil {
			done := e.done
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
			}
			// A later discovery may already be writing this catalogue again.
			c.mu.Lock()
			models, failure := e.models, e.err
			c.mu.Unlock()
			// A reader's discovery ends with its reader. Another reader starts one.
			if errors.Is(failure, context.Canceled) && ctx.Err() == nil {
				continue
			}
			return models, failure
		}
		if e == nil {
			e = c.insert(k)
		}
		e.done = make(chan struct{})
		c.mu.Unlock()
		return c.discover(ctx, api, k, e, false)
	}
}

// refresh starts discovery for a stale list. It outlives the reader that
// found it and reports through updated.
func (c *draftModelCache) refresh(api API, k composerDestination, e *draftCatalogue) {
	if e.done != nil || time.Now().Before(e.next) {
		return
	}
	e.done = make(chan struct{})
	life := c.life
	if life == nil {
		life = context.Background()
	}
	go func() {
		_, _ = c.discover(life, api, k, e, true)
	}()
}

// discover records one result for its reader and for later ones. A refresh
// that fails never replaces the previous list with an error.
func (c *draftModelCache) discover(ctx context.Context, api API, k composerDestination, e *draftCatalogue, background bool) ([]Object, error) {
	v, err := rpc(ctx, api, k.host, k.agent, "", "models", Object{"fresh": true, "options": Object{"cwd": k.path}})
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	models := objects(v)
	c.mu.Lock()
	previous := e.models
	e.err = err
	close(e.done)
	e.done = nil
	current := c.entries[k] == e
	switch {
	case errors.Is(err, context.Canceled):
		// Its reader left before anything was learned.
	case err != nil || len(models) == 0:
		if len(previous) == 0 {
			if current {
				delete(c.entries, k)
			}
		} else {
			e.next = time.Now().Add(draftModelRetry)
		}
	default:
		e.models, e.next = models, time.Now().Add(draftModelTTL)
	}
	// Copy the result: a later discovery of this catalogue writes these again.
	result, keep := e.models, current && err == nil && len(models) > 0 && c.persist != nil
	notify := background && current && err == nil && !reflect.DeepEqual(previous, models) && c.updated != nil
	c.mu.Unlock()
	if keep {
		c.persist(k, models)
	}
	if notify {
		c.updated()
	}
	return result, err
}

// save keeps a discovered list for the next launch. Storage notifies its
// reactive readers, so it must be written on the controller's goroutine.
func (c *draftModelCache) save(k composerDestination, models []Object) {
	if c.store == nil {
		return
	}
	record, err := json.Marshal(struct {
		At     int64    `json:"at"`
		Models []Object `json:"models"`
	}{time.Now().UnixMilli(), models})
	if err != nil || len(record) > draftModelBytes {
		return
	}
	_ = c.store.SetItem(draftModelsKey(k), string(record))
}

func (c *draftModelCache) insert(k composerDestination) *draftCatalogue {
	if c.entries == nil {
		c.entries = make(map[composerDestination]*draftCatalogue)
	}
	if c.entries[k] == nil && len(c.entries) >= draftModelLimit {
		// Drop the list that has gone unrefreshed the longest.
		var oldest composerDestination
		var stale *draftCatalogue
		for key, e := range c.entries {
			if e.done == nil && (stale == nil || e.next.Before(stale.next)) {
				oldest, stale = key, e
			}
		}
		delete(c.entries, oldest)
	}
	e := &draftCatalogue{}
	c.entries[k] = e
	return e
}
