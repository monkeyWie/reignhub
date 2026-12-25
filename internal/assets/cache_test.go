package assets

import (
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
)

func TestCacheStatsTracksScopesSweepsAndClear(t *testing.T) {
	c := &Cache{Root: t.TempDir()}

	stats, err := c.Stats("")
	if err != nil {
		t.Fatalf("empty Stats failed: %v", err)
	}
	if stats.TotalBytes != 0 || stats.TotalFiles != 0 || len(stats.ByEnv) != 0 {
		t.Fatalf("expected empty stats, got %+v", stats)
	}

	if err := c.Put("local", "preview:a", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := c.Put("local", "preview:b", []byte("world!")); err != nil {
		t.Fatal(err)
	}
	if err := c.Put("remote-1", "preview:c", []byte("0123456789")); err != nil {
		t.Fatal(err)
	}

	stats, err = c.Stats("")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 3 || stats.TotalBytes != 21 || stats.ByEnv["local"] != 11 || stats.ByEnv["remote-1"] != 10 {
		t.Fatalf("unexpected global stats: %+v", stats)
	}

	scoped, err := c.Stats("remote-1")
	if err != nil {
		t.Fatal(err)
	}
	if scoped.TotalFiles != 1 || scoped.TotalBytes != 10 || scoped.ByEnv["remote-1"] != 10 || len(scoped.ByEnv) != 1 {
		t.Fatalf("unexpected scoped stats: %+v", scoped)
	}

	// Replacing an existing entry updates byte total without inflating count.
	if err := c.Put("local", "preview:a", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	stats, err = c.Stats("local")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 2 || stats.TotalBytes != 8 {
		t.Fatalf("stats after replace = %+v, want 2 files / 8 bytes", stats)
	}

	// Expired entries are swept before Stats reports totals.
	db, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-attachmentcache.PreviewIdle - time.Hour).UnixNano()
	if _, err := db.Exec("UPDATE download_cache SET touched=? WHERE env=? AND key=?", expired, "local", "preview:b"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	c.lastSweep = time.Time{}

	stats, err = c.Stats("")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 2 || stats.TotalBytes != 12 || stats.ByEnv["local"] != 2 || stats.ByEnv["remote-1"] != 10 {
		t.Fatalf("stats after sweep = %+v, want 2 files / 12 bytes", stats)
	}

	if err := c.Clear("remote-1"); err != nil {
		t.Fatal(err)
	}
	stats, err = c.Stats("")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 1 || stats.TotalBytes != 2 || stats.ByEnv["local"] != 2 {
		t.Fatalf("stats after partial clear = %+v", stats)
	}

	if err := c.Clear(""); err != nil {
		t.Fatal(err)
	}
	stats, err = c.Stats("")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 0 || stats.TotalBytes != 0 || len(stats.ByEnv) != 0 {
		t.Fatalf("stats after full clear = %+v", stats)
	}
}
