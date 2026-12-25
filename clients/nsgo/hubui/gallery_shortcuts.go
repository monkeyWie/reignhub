package hubui

import (
	"context"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/nsgo-dev/nsgo/core"
)

type galleryShortcutStore interface {
	GalleryShortcuts(context.Context) (appdb.GalleryShortcut, error)
	RememberGalleryShortcut(context.Context, appdb.GalleryShortcut) error
}

type galleryPreferences struct {
	store   galleryShortcutStore
	used    *core.Signal[appdb.GalleryShortcut]
	ready   *core.Signal[bool]
	loading bool
}

func (s *State) loadGalleryPreferences() {
	p := &s.gallery
	if p.loading || p.ready.GetUntracked() {
		return
	}
	p.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		defer cancel()
		used, err := p.store.GalleryShortcuts(ctx)
		s.cx.Post(func() {
			p.loading = false
			if err == nil {
				p.used.Set(p.used.GetUntracked() | used)
				p.ready.Set(true)
			}
		})
	}()
}

func (s *State) learnGalleryShortcut(key appdb.GalleryShortcut) {
	p := &s.gallery
	used := p.used.GetUntracked()
	if used&key != 0 {
		return
	}
	p.used.Set(used | key)
	if p.store == nil {
		return
	}
	// The write belongs to the app, so closing the gallery does not cancel it.
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		defer cancel()
		if err := p.store.RememberGalleryShortcut(ctx, key); err != nil {
			s.cx.Post(func() { p.used.Set(p.used.GetUntracked() &^ key) })
		}
	}()
}

func (s *State) galleryHint(cx *core.Scope, full func() bool, multiple bool) core.Node {
	msg := locales.For(cx)
	keycap := func(key string) core.Node {
		return core.View{Style: core.Style{Background: core.RGB(0xffffff).Faded(.14), BorderWidth: 1, BorderColor: core.RGB(0xffffff).Faded(.32), CornerRadius: 5, Padding: core.Symmetric(2, 6)}, Children: []core.Node{core.Text{Content: key, Style: core.Style{Color: core.RGB(0xffffff), FontSize: 12, LineHeight: 17, FontWeight: core.FontWeightMedium}}}}
	}
	caption := func(text string) core.Node {
		return core.Text{Content: text, Style: core.Style{Color: core.RGB(0xffffff), FontSize: 13, LineHeight: 19}}
	}
	return core.Show{When: full, Then: func(cx *core.Scope) core.Node {
		active := core.NewSignal(cx, true)
		cx.AfterFunc(3*time.Second, func() { active.Set(false) })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if !active.Get() || !s.gallery.ready.Get() {
				return nil
			}
			used := s.gallery.used.Get()
			var items []core.Node
			if multiple && used&appdb.GalleryArrows == 0 {
				items = append(items, core.View{TestID: "preview-hint-arrows", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5}, Children: []core.Node{keycap(cx.KeyLabel(s.shortcutKey(keyImageLeft))), keycap(cx.KeyLabel(s.shortcutKey(keyImageRight))), caption(msg.GallerySwitch())}})
			}
			if used&appdb.GalleryEscape == 0 {
				items = append(items, core.View{TestID: "preview-hint-escape", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{keycap("Esc"), caption(msg.GalleryRestore())}})
			}
			if len(items) == 0 {
				return nil
			}
			return core.View{TestID: "preview-shortcuts", Role: core.RoleStatus, PointerEvents: core.PointerEventsNone, Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(26), AlignItems: core.AlignCenter, ZIndex: 3}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 18, Padding: core.Symmetric(10, 15), CornerRadius: 13, Background: core.RGB(0x141519).Faded(.89)}, Children: items},
			}}
		})
	}}
}
