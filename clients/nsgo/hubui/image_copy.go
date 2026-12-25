package hubui

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (s *State) resetImageCopy() {
	if s.imageCopyCancel != nil {
		s.imageCopyCancel()
		s.imageCopyCancel = nil
	}
	if s.imageCopyError != nil {
		s.imageCopyError.Set("")
		s.imageCopyError = nil
	}
}

// The clipboard write survives menu dismissal. Surface failures on the initiating image.
func (s *State) copyImage(a Object, original []byte, copyError *core.Signal[string]) {
	s.resetImageCopy()
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	s.imageCopyCancel = cancel
	s.imageCopyError = copyError
	if len(original) == 0 {
		original, _ = a["localData"].([]byte)
	}
	if len(original) == 0 {
		original = s.images[s.imageKey(a, false)]
	}
	target, provider, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	writeClipboardImage(s.cx, ctx, func() ([]byte, error) {
		if len(original) != 0 {
			return original, nil
		}
		return s.attachmentBytes(ctx, target, provider, session, a, false)
	}, func(err error) {
		if ctx.Err() == context.Canceled {
			return
		}
		cancel()
		s.imageCopyCancel = nil
		if err != nil {
			copyError.Set(s.messages().CopyImageFailed(err.Error()))
			return
		}
		s.imageCopyError = nil
	})
}

func imageCopyErrorIndicator(cx *core.Scope, copyError *core.Signal[string]) core.Node {
	return core.Show{When: func() bool { return copyError.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "image-copy-error", Role: core.RoleStatus, LabelFunc: copyError.Get,
			Style:     core.Style{Position: core.Absolute, Left: core.Pt(5), Top: core.Pt(5), Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background.Faded(.92)} },
			Tooltip:   tooltipCard(cx, dynamicText(cx, copyError.Get, 12, false)), Children: []core.Node{glyph(cx, lucide.CircleAlert, 16)}}
	}}
}
