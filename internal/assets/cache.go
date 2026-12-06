package assets

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Downloaded bodies are immutable private files. A transaction publishes their
// filenames. Idle previews and interrupted transfer ranges expire separately.
type Cache struct {
	Root, Database string
	lastSweep      time.Time
	mu             sync.Mutex
}

func (c *Cache) open() (*appdb.Handle, error) {
	path := c.Database
	if path == "" {
		path = appdb.Path(c.Root)
	}
	return appdb.Open(path)
}
func (c *Cache) Get(env, key string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	db, err := c.open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	now := time.Now()
	if err := c.sweep(db, now); err != nil {
		return nil, err
	}
	var file string
	err = db.QueryRow("UPDATE download_cache SET touched=? WHERE env=? AND key=? AND touched>? RETURNING file", now.UnixNano(), env, key, now.Add(-attachmentcache.Retention(key)).UnixNano()).Scan(&file)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(c.Root, filepath.Base(file)))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}
func (c *Cache) Put(env, key string, b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if int64(len(b)) > MaxFileSize {
		return fmt.Errorf("附件超过缓存容量")
	}
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	if err := c.sweep(db, time.Now()); err != nil {
		return err
	}
	err = c.put(db, env, key, b)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		if reclaim := c.evictOldest(db, int64(len(b))); reclaim == nil {
			err = c.put(db, env, key, b)
		}
	}
	return err
}

func (c *Cache) evictOldest(db *appdb.Handle, need int64) error {
	for need > 0 {
		var file string
		var size int64
		err := db.QueryRow("DELETE FROM download_cache WHERE (env,key)=(SELECT env,key FROM download_cache WHERE instr(key,?)!=1 ORDER BY touched LIMIT 1) RETURNING file,size", attachmentcache.CheckpointPrefix).Scan(&file, &size)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := c.remove([]string{file}); err != nil {
			return err
		}
		need -= size
	}
	return nil
}

func (c *Cache) sweep(db *appdb.Handle, now time.Time) error {
	if now.Sub(c.lastSweep) < attachmentcache.SweepInterval {
		return nil
	}
	rows, err := db.Query("DELETE FROM download_cache WHERE touched<=? OR (touched<=? AND instr(key,?)=1) RETURNING file", now.Add(-attachmentcache.PreviewIdle).UnixNano(), now.Add(-attachmentcache.CheckpointIdle).UnixNano(), attachmentcache.CheckpointPrefix)
	if err != nil {
		return err
	}
	if err = c.removeRows(rows); err == nil {
		c.lastSweep = now
	}
	return err
}

func (c *Cache) put(db *appdb.Handle, env, key string, b []byte) error {
	if err := os.MkdirAll(c.Root, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(c.Root, "download-*")
	if err != nil {
		return err
	}
	file := f.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(file)
		}
	}()
	_, err = f.Write(b)
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var garbage []string
	var replaced string
	err = tx.QueryRow("SELECT file FROM download_cache WHERE env=? AND key=?", env, key).Scan(&replaced)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if replaced != "" {
		garbage = append(garbage, replaced)
	}
	_, err = tx.Exec("INSERT INTO download_cache VALUES(?,?,?,?,?) ON CONFLICT(env,key) DO UPDATE SET file=excluded.file,size=excluded.size,touched=excluded.touched", env, key, filepath.Base(file), len(b), time.Now().UnixNano())
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	return c.remove(garbage)
}
func (c *Cache) remove(files []string) error {
	for _, file := range files {
		err := os.Remove(filepath.Join(c.Root, filepath.Base(file)))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func (c *Cache) Clear(env string) error {
	return c.clear(env, "")
}

// RemovePrefix discards checkpoint entries for one attachment on one device.
func (c *Cache) RemovePrefix(env, prefix string) error {
	if prefix == "" || env == "" {
		return fmt.Errorf("missing cache scope")
	}
	return c.clear(env, prefix)
}

func (c *Cache) clear(env, prefix string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query("DELETE FROM download_cache WHERE (?='' OR env=?) AND instr(key,?)=1 RETURNING file", env, env, prefix)
	if err != nil {
		return err
	}
	return c.removeRows(rows)
}

func (c *Cache) removeRows(rows *sql.Rows) error {
	var err error
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	return c.remove(names)
}
func Hash(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
