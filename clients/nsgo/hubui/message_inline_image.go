package hubui

import (
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

var linkedImageSlots = make(chan struct{}, 3)

// A streamed item or cached reply can have the complete Markdown but no
// exports. Ask the owning provider about this exact message, never read a
// path supplied by Markdown directly. Each visible photo owns its request.
func (p *messagePictures) linkedTile(cx *core.Scope, s *State, im textview.Image, message func() Message) core.Node {
	m := core.Untracked(cx, message)
	item, ok := strings.CutPrefix(m.ID, m.Turn+"|")
	path, location := filelink.Path(im.Src)
	if m.Role != "assistant" || !ok || item == "" || m.Turn == "" || location || !filelink.IsRasterImage(path) {
		return label(cx, choose(im.Alt != "", im.Alt, locales.For(cx).LinkedImageUnavailable()), 13, true)
	}
	target, provider, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	key := historyRowID{turn: m.ID, item: im.Src}
	photo := s.linkLookup.files[key]
	p.track(cx, &photo)
	live := core.NewMemo(cx, func() bool { return message().Live })
	retry := core.NewSignal(cx, 0)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		retry.Get()
		pending := core.NewSignal(cx, photo == nil)
		if photo == nil && !live.Get() {
			owner := s.sessionGeneration
			ctx := cx.Context()
			go func() {
				var a Object
				select {
				case linkedImageSlots <- struct{}{}:
					a, _ = resolveAttachment(ctx, s.api, target, provider, session, m.Turn, item, im.Src)
					<-linkedImageSlots
				case <-ctx.Done():
				}
				cx.Post(func() {
					if ctx.Err() != nil || s.sessionGeneration != owner || s.target != target || str(s.selected, "id") != session || str(s.selected, "providerId") != provider {
						return
					}
					if str(a, "source") == im.Src && str(a, "id") != "" && str(a, "kind") == "image" && attachmentUnavailable(a) == "" {
						s.linkLookup.remember(key, a)
						photo = a
					}
					pending.Set(false)
				})
			}()
		}
		return core.Dynamic(func(cx *core.Scope) core.Node {
			loading := pending.Get()
			if photo != nil {
				return s.imageTile(cx, message, func() Object { return photo })
			}
			return imageLoadCard(cx, im.Alt, loading, func() { retry.Update(func(n int) int { return n + 1 }) })
		})
	})
}

func imageLoadCard(cx *core.Scope, alt string, loading bool, retry func()) core.Node {
	l := locales.For(cx)
	card := messageAttachmentCard(cx, "pending-image", glyph(cx, lucide.RotateCcw, 18))
	card.Style.Width, card.Style.AspectRatio = core.Pt(88), 1
	card.Style.AlignItems, card.Style.JustifyContent = core.AlignCenter, core.JustifyCenter
	if loading {
		card.Children = []core.Node{actionSpinner(cx, "loading-linked-image", l.ResolvingImage(), false, 16)}
	} else {
		card.TestID, card.Role, card.Label = "retry-linked-image", core.RoleButton, strings.TrimSpace(l.PreviewRetry()+" "+alt)
		card.OnPress = func(core.PressEvent) { retry() }
		card.Tooltip = tooltipCard(cx, label(cx, l.LinkedImageUnavailable(), 12, false))
	}
	return card
}
