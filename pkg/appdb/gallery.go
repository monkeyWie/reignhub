package appdb

import "context"

// GalleryShortcut flags are local to the controller, across all accounts.
// Separate rows let concurrent windows learn different shortcuts without
// losing the other window's preference.
type GalleryShortcut uint8

const (
	GalleryEscape GalleryShortcut = 1 << iota
	GalleryArrows
)

const escapeKey = "gallery.learned.escape"
const arrowsKey = "gallery.learned.arrows"

func (h *Handle) GalleryShortcuts(ctx context.Context) (GalleryShortcut, error) {
	var escape, arrows bool
	err := h.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings WHERE k=?), EXISTS(SELECT 1 FROM settings WHERE k=?)", escapeKey, arrowsKey).Scan(&escape, &arrows)
	var used GalleryShortcut
	if escape {
		used |= GalleryEscape
	}
	if arrows {
		used |= GalleryArrows
	}
	return used, err
}

func (h *Handle) RememberGalleryShortcut(ctx context.Context, key GalleryShortcut) error {
	name := escapeKey
	if key == GalleryArrows {
		name = arrowsKey
	}
	_, err := h.ExecContext(ctx, "INSERT OR IGNORE INTO settings(k,v) VALUES(?,?)", name, []byte("true"))
	return err
}
