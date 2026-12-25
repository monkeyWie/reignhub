//go:build js && wasm

package webapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
)

func (s *Store) Download(ctx context.Context, method, env string, p Object) (any, error) {
	db := appdb.OpenBrowser()
	key := str(p, "key")
	if method == "client.assetCache.clear" {
		_, err := db.ExecContext(ctx, "DELETE FROM download_cache WHERE ?='' OR env=?", env, env)
		return nil, err
	}
	if method == "client.assetCache.stats" {
		if err := s.trimDownloads(ctx, time.Now(), 0); err != nil {
			return nil, err
		}
		rows, err := db.QueryContext(ctx, "SELECT env, COUNT(*), COALESCE(SUM(size), 0) FROM download_cache WHERE (?='' OR env=?) GROUP BY env", env, env)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var totalBytes int64
		var totalFiles int
		byEnv := map[string]int64{}
		for rows.Next() {
			var scope string
			var count int
			var bytes int64
			if err := rows.Scan(&scope, &count, &bytes); err != nil {
				return nil, err
			}
			totalFiles += count
			totalBytes += bytes
			if bytes > 0 {
				byEnv[scope] = bytes
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return Object{"totalBytes": totalBytes, "totalFiles": totalFiles, "byEnv": byEnv}, nil
	}
	if env == "" || key == "" {
		return nil, errors.New("missing cache scope")
	}
	if method == "client.assetCache.removePrefix" {
		_, err := db.ExecContext(ctx, "DELETE FROM download_cache WHERE env=? AND substr(key,1,length(?))=?", env, key, key)
		return nil, err
	}
	now := time.Now()
	s.mu.Lock()
	sweep := now.Sub(s.downloadSweep) >= attachmentcache.SweepInterval
	if sweep {
		s.downloadSweep = now
	}
	s.mu.Unlock()
	if sweep {
		if err := s.trimDownloads(ctx, now, 0); err != nil {
			return nil, err
		}
	}
	switch method {
	case "client.assetCache.put":
		data, err := base64.StdEncoding.DecodeString(str(p, "data"))
		if err != nil || len(data) > 50<<20 {
			return nil, errors.New(locales.Current().WebCacheLimitOrFormat())
		}
		write := func() error {
			_, err := db.ExecContext(ctx, "INSERT OR REPLACE INTO download_cache(env,key,file,size,touched) VALUES(?,?,?,?,?)", env, key, data, len(data), now.UnixMilli())
			return err
		}
		err = write()
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "quota") {
			if e := s.trimDownloads(ctx, now, len(data)); e != nil {
				return nil, e
			}
			err = write()
			if err != nil {
				return nil, errors.New(locales.Current().WebBrowserStorageFull())
			}
		}
		return nil, err
	case "client.assetCache.get":
		var data []byte
		err := db.QueryRowContext(ctx, "UPDATE download_cache SET touched=? WHERE env=? AND key=? AND touched>? RETURNING file", now.UnixMilli(), env, key, now.Add(-attachmentcache.Retention(key)).UnixMilli()).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return Object{"data": base64.StdEncoding.EncodeToString(data)}, nil
	}
	return nil, errors.New("unknown cache operation")
}
func (s *Store) trimDownloads(ctx context.Context, now time.Time, reclaim int) error {
	db := appdb.OpenBrowser()
	pattern := attachmentcache.CheckpointPrefix + "*"
	_, err := db.ExecContext(ctx, "DELETE FROM download_cache WHERE touched<=CASE WHEN key GLOB ? THEN ? ELSE ? END", pattern, now.Add(-attachmentcache.CheckpointIdle).UnixMilli(), now.Add(-attachmentcache.PreviewIdle).UnixMilli())
	if err != nil || reclaim <= 0 {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM download_cache WHERE (env,key) IN (
 SELECT env,key FROM (SELECT env,key,size,SUM(size) OVER(ORDER BY touched,env,key) AS total FROM download_cache WHERE key NOT GLOB ?)
 WHERE total-size<?)`, pattern, reclaim)
	return err
}
