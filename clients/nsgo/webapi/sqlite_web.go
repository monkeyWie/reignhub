//go:build js && wasm

package webapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/composerdraft"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"sync"
	"time"
)

type Store struct {
	mu            sync.Mutex
	downloadSweep time.Time
}

func (s *Store) Get(key string) (any, error) {
	var raw []byte
	err := appdb.OpenBrowser().QueryRow("SELECT v FROM settings WHERE k=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v any
	err = json.Unmarshal(raw, &v)
	return v, err
}
func (s *Store) Put(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = appdb.OpenBrowser().Exec("INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v", key, raw)
	return err
}
func (s *Store) Delete(key string) error {
	_, err := appdb.OpenBrowser().Exec("DELETE FROM settings WHERE k=?", key)
	return err
}
func (s *Store) Keys() ([]string, error) {
	rows, err := appdb.OpenBrowser().Query("SELECT k FROM settings ORDER BY k")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}
func (s *Store) Environments() ([]Object, error) {
	rows, err := appdb.OpenBrowser().Query("SELECT value FROM environments ORDER BY env")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []Object
	for rows.Next() {
		var raw []byte
		var v Object
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}
func (s *Store) SaveEnvironment(ctx context.Context, v Object) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return appdb.OpenBrowser().SaveEnvironment(str(v, "id"), v)
}
func (s *Store) Route(ctx context.Context, peer string) (string, error) {
	return appdb.OpenBrowser().Route(ctx, peer)
}
func (s *Store) LoadIdentity(ctx context.Context, service string) (Object, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var v Object
	err := appdb.OpenBrowser().LoadIdentity(service, "controller", &v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return v, err
}
func (s *Store) SaveIdentity(ctx context.Context, service string, v Object) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return appdb.OpenBrowser().SaveIdentity(service, "controller", v)
}
func (s *Store) ReadPage(ctx context.Context, k persistence.Session, q persistence.PageQuery) (persistence.HistoryPage, error) {
	return appdb.OpenBrowser().ReadPage(ctx, k, q)
}
func (s *Store) RememberCreatedSession(ctx context.Context, k persistence.DirectoryKey, row Object) error {
	return appdb.OpenBrowser().RememberCreatedSession(ctx, k, row)
}
func (s *Store) DirectoryPosition(ctx context.Context, k persistence.DirectoryKey) (persistence.DirectoryHead, error) {
	return appdb.OpenBrowser().DirectoryPosition(ctx, k)
}
func (s *Store) WriteDirectory(ctx context.Context, k persistence.DirectoryKey, old persistence.DirectoryHead, b persistence.DirectoryBatch) error {
	return appdb.OpenBrowser().WriteDirectory(ctx, k, old, b)
}
func (s *Store) ListSessions(ctx context.Context, k persistence.DirectoryKey) ([]Object, error) {
	return appdb.OpenBrowser().ListSessions(ctx, k)
}
func (s *Store) ReadDraft(ctx context.Context, k persistence.Session) (composerdraft.Draft, error) {
	return appdb.OpenBrowser().ReadDraft(ctx, k)
}
func (s *Store) SaveDraft(ctx context.Context, k persistence.Session, d composerdraft.Draft) error {
	return appdb.OpenBrowser().SaveDraft(ctx, k, d)
}
func (s *Store) SaveList(ctx context.Context, k persistence.Session, kind persistence.ReadKind, list []Object) error {
	return appdb.OpenBrowser().SaveList(ctx, k, kind, list)
}
func (s *Store) LoadList(ctx context.Context, k persistence.Session, kind persistence.ReadKind) ([]Object, error) {
	return appdb.OpenBrowser().LoadList(ctx, k, kind)
}
func (s *Store) ApplyHistory(ctx context.Context, k persistence.Session, p persistence.HistoryPatch) error {
	return appdb.OpenBrowser().ApplyHistory(ctx, k, p)
}
func (s *Store) ForgetHistory(ctx context.Context, target string) error {
	return appdb.OpenBrowser().ForgetHistory(ctx, target)
}
func (s *Store) IndexPrompts(ctx context.Context, k persistence.Session, ids []string) error {
	return appdb.OpenBrowser().IndexPrompts(ctx, k, ids)
}

func (s *Store) SearchPrompts(ctx context.Context, q persistence.PromptQuery) ([]persistence.PromptHit, error) {
	return appdb.OpenBrowser().SearchPrompts(ctx, q)
}
func (s *Store) Navigation(ctx context.Context, k persistence.Session) ([]persistence.Landmark, error) {
	return appdb.OpenBrowser().Navigation(ctx, k)
}

func (a *API) GalleryShortcuts(ctx context.Context) (appdb.GalleryShortcut, error) {
	return appdb.OpenBrowser().GalleryShortcuts(ctx)
}

func (a *API) RememberGalleryShortcut(ctx context.Context, key appdb.GalleryShortcut) error {
	return appdb.OpenBrowser().RememberGalleryShortcut(ctx, key)
}
