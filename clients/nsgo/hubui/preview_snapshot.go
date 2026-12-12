package hubui

import (
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (s *State) previewSnapshotButton(cx *core.Scope, id string, ref *core.Ref, prototype bool, unavailable func() bool) core.Node {
	if isWeb() {
		return nil
	}
	l := locales.For(cx)
	busy := core.NewSignal(cx, false)
	failed := core.NewSignal(cx, false)
	var reset func() bool
	disabled := func() bool { return busy.Get() || unavailable != nil && unavailable() }
	start := func() {
		if disabled() {
			return
		}
		if reset != nil {
			reset()
		}
		failed.Set(false)
		busy.Set(true)
		finish := func(problem bool) {
			busy.Set(false)
			if problem {
				failed.Set(true)
				reset = cx.AfterFunc(3*time.Second, func() { failed.Set(false) })
				s.showNotice(l.PreviewSnapshotFailed())
			}
		}
		expired := false
		stop := cx.AfterFunc(12*time.Second, func() { expired = true; finish(true) })
		captured := func(png []byte, err error) {
			if expired {
				return
			}
			stop()
			if err != nil || len(png) == 0 {
				finish(true)
				return
			}
			name := "ReignHub-" + time.Now().Format("20060102-150405") + ".png"
			cx.SaveFile(core.SaveOptions{Name: name, MIME: "image/png", Data: png}, func(_ bool, _ string, err error) { finish(err != nil) })
		}
		capturePreview(cx, ref, prototype, captured)
	}
	b := visualAction(cx, id, l.PreviewSnapshot(), lucide.Camera, start)
	b.Disabled, b.Busy = disabled, busy.Get
	icon := b.Children
	b.Children = []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		if busy.Get() {
			return actionSpinner(cx, id+"-busy", l.PreviewSnapshot(), true, 16)
		}
		if failed.Get() {
			return glyph(cx, lucide.CircleAlert, 16)
		}
		return core.Group(icon)
	})}
	return b
}

func capturePreview(cx *core.Scope, ref *core.Ref, prototype bool, captured func([]byte, error)) {
	if prototype {
		// Keep the untrusted document sandboxed. The toolbar can capture the
		// mounted preview without granting that capability to the document.
		cx.Capture(ref, captured)
		return
	}
	ref.Snapshot(core.WebSnapshot{}, captured)
}
