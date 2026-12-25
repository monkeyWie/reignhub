package hubui

import (
	"math"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const (
	touchDraftImageSize   core.Points = 88
	touchDraftImageRadius core.Points = 14
	uploadBadgeInset      core.Points = 7
	uploadRingSpace       core.Points = 4
)

func uploadBadge(icon func() *core.SVG, background core.Color) core.Node {
	return core.View{
		Style:    core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 12, Background: background, Color: ui.White(1), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		Children: []core.Node{core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}}},
	}
}

func touchRemoveImage(cx *core.Scope, name string, remove func()) core.Node {
	v := contextualIconButton(cx, "remove-upload-"+name, locales.For(cx).RemoveAttachment(), lucide.X, remove)
	v.Style = core.Style{Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0), Width: core.Pt(40), Height: core.Pt(40), Padding: core.Edges{Top: uploadBadgeInset, Right: uploadBadgeInset}, AlignItems: core.AlignEnd}
	v.HitSlop = core.Edges{Top: 4, Right: 4}
	v.Children = []core.Node{uploadBadge(lucide.X, ui.Black(.68))}
	return v
}

const uploadGlintDuration = 260 * time.Millisecond

func uploadBorder(cx *core.Scope, name string, value func() float32, failed bool) core.Canvas {
	const strokeWidth = 2.0
	border := core.Canvas{TestID: "upload-border-" + name, Style: fill}
	const outset = strokeWidth / 2
	const inset = float32(uploadRingSpace - outset)
	const side = float32(touchDraftImageSize + 2*outset)
	const radius = float32(touchDraftImageRadius + outset)
	const perimeter = 4*(side-2*radius) + 2*math.Pi*radius
	var angle, offset core.AnimatedNode
	if !failed && !cx.Env().ReduceMotion() {
		// A single progress value drives the persistent trail and its soft tip.
		fraction := func() float64 { return float64(value()) / 100 }
		progress := core.NewAnimatedValue(cx, core.Untracked(cx, fraction))
		angle = core.Mul(progress, core.Constant(2*math.Pi))
		offset = ui.Lerp(progress, float64(perimeter), 0)
		cx.Effect(func() {
			cx.StartAnimation(core.Timing(progress, fraction(), core.TimingConfig{
				Duration: uploadGlintDuration, Easing: core.BezierEasing(core.EaseOut),
			}), nil)
		})
	}
	border.Draw = func(d *core.Drawing, _ core.Size) {
		color := palette(cx).brand
		if failed {
			color = ui.ColorsOf(cx).Now().Danger
		}
		// Specify the start and direction explicitly across canvas backends.
		const end, near, far = inset + side, inset + radius, inset + side - radius
		d.BeginPath().MoveTo(near, inset).LineTo(far, inset).
			Arc(far, near, radius, -math.Pi/2, 0, false).LineTo(end, far).
			Arc(far, far, radius, 0, math.Pi/2, false).LineTo(near, end).
			Arc(near, far, radius, math.Pi/2, math.Pi, false).LineTo(inset, near).
			Arc(near, near, radius, math.Pi, 3*math.Pi/2, false).SetLineCap(core.CapRound)
		if offset == nil {
			// Leave a short error mark even if the first write failed.
			length := perimeter * value() / 100
			if failed {
				length = max(length, 12)
			}
			d.SetLineDash(length, perimeter).SetLineWidth(strokeWidth).SetStrokeColor(color).Stroke()
			return
		}
		d.SetLineDash(perimeter, 2*perimeter).SetLineDashOffset(0).Bind(core.ArgW, offset)
		d.SetLineWidth(strokeWidth).SetStrokeColor(color.Faded(.78)).Stroke()
		const center = inset + side/2
		const peak = .83
		glint := core.CanvasConic(-3*math.Pi/4-peak*2*math.Pi, 0, 0,
			core.GradientStop{Offset: .60, Color: color.Faded(0)},
			core.GradientStop{Offset: peak, Color: color},
			core.GradientStop{Offset: .91, Color: color.Faded(0)})
		d.Save().BeginPath().
			RoundRect(inset-outset, inset-outset, side+strokeWidth, side+strokeWidth, radius+outset).
			RoundRect(inset+outset, inset+outset, side-strokeWidth, side-strokeWidth, radius-outset).ClipEvenOdd()
		d.Translate(center, center).Rotate(0).Bind(core.ArgA, angle)
		const extent = center * math.Sqrt2
		d.SetFillGradient(glint).FillRect(-extent, -extent, 2*extent, 2*extent).Restore()
	}
	return border
}

// Only the status layer changes during a transfer. Keep the image mounted and
// let taps through to the preview except on the remove button.
func (s *State) touchUploadStatus(cx *core.Scope, u *Upload) core.Node {
	// Let the last acknowledgement finish the lap before removing it.
	// Restored ready images never flash a progress indicator.
	phase := core.NewMemo(cx, func() string {
		s.read()
		if u.Status == "verifying" || (u.Status == "queued" || u.Status == "preparing") && u.Sent > 0 {
			return "uploading"
		}
		return u.Status
	})
	status := core.NewSignal(cx, phase.GetUntracked())
	cx.Effect(func() {
		state := phase.Get()
		if state == "ready" && status.GetUntracked() == "uploading" && !cx.Env().ReduceMotion() {
			cx.AfterFunc(uploadGlintDuration+60*time.Millisecond, func() { status.Set("ready") })
			return
		}
		status.Set(state)
	})
	value := core.NewMemo(cx, func() float32 { s.read(); return u.progressPercent() })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		state := status.Get()
		if state == "ready" {
			return nil
		}
		l := locales.For(cx)
		layer := core.View{TestID: "upload-status-" + u.Name, PointerEvents: core.PointerEventsBoxNone,
			Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Width: core.Pct(100), Height: core.Pct(100)}}
		const side = touchDraftImageSize + 2*uploadRingSpace
		outer := core.Style{Position: core.Absolute, Top: core.Pt(-uploadRingSpace), Left: core.Pt(-uploadRingSpace), Width: core.Pt(side), Height: core.Pt(side)}
		border := uploadBorder(cx, u.Name, value.Get, state == "failed")
		if state != "failed" {
			layer.PointerEvents = core.PointerEventsNone
			layer.Role, layer.Label = core.RoleStatus, choose(state == "queued", l.UploadQueued(), l.Upload())
			layer.Children = []core.Node{base.Progress{TestID: "upload-progress-" + u.Name, Label: l.Upload(), Value: value.Get,
				TrackStyle: core.Style{Display: core.DisplayNone}, Style: outer, Children: []core.Node{border}}}
			return layer
		}
		layer.PointerEvents = core.PointerEventsNone
		layer.Children = []core.Node{core.View{TestID: "upload-failed-" + u.Name, Role: core.RoleStatus,
			Label: l.UploadFailed(u.Error), Style: outer, Children: []core.Node{border}}}
		return layer
	})
}
