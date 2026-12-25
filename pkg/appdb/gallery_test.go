//go:build !js

package appdb

import (
	"context"
	"testing"
)

func TestGalleryShortcutsPersistIndependently(t *testing.T) {
	path := Path(t.TempDir())
	ctx := context.Background()
	for _, step := range []struct{ want, press GalleryShortcut }{{0, GalleryArrows}, {GalleryArrows, GalleryEscape}, {GalleryEscape | GalleryArrows, GalleryEscape}} {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := db.GalleryShortcuts(ctx); err != nil || got != step.want {
			t.Fatalf("after reopening: got %v, want %v, error %v", got, step.want, err)
		}
		if err := db.RememberGalleryShortcut(ctx, step.press); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
