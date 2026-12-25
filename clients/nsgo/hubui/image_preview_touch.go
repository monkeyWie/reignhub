package hubui

import (
	"fmt"
	"math"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

type photoPose struct {
	scale  core.Points
	origin core.Point
}

// A pinch keeps the source point under the initial midpoint fixed for the
// whole gesture, even if one finger moves faster than the other.
func (p photoPose) zoomAt(anchor core.Point, scale core.Points) photoPose {
	ratio := scale / p.scale
	return photoPose{scale, core.Point{X: anchor.X + (p.origin.X-anchor.X)*ratio, Y: anchor.Y + (p.origin.Y-anchor.Y)*ratio}}
}

func centeredPhoto(area, image core.Size, scale core.Points) photoPose {
	return photoPose{scale, core.Point{X: (area.Width - image.Width*scale) / 2, Y: (area.Height - image.Height*scale) / 2}}
}

func touchPhotoView(cx *core.Scope, img core.Image, size func() core.Size, full func() bool, toggleTools func()) core.Node {
	area := core.NewSignal(cx, core.Size{})
	current := core.NewSignal(cx, photoPose{scale: 1})
	x, y, zoom := core.NewAnimatedValue(cx, 0), core.NewAnimatedValue(cx, 0), core.NewAnimatedValue(cx, 1)
	set := func(p photoPose) {
		x.Set(float64(p.origin.X))
		y.Set(float64(p.origin.Y))
		zoom.Set(float64(p.scale))
		current.Set(p)
	}

	var pendingTap func() bool
	cancelTap := func() {
		if pendingTap != nil {
			pendingTap()
			pendingTap = nil
		}
	}
	var minimum, maximum core.Points
	var pinching, dragging bool
	cx.Effect(func() {
		view, photo, screen := area.Get(), size(), full()
		if view.Width <= 0 || view.Height <= 0 || photo.Width <= 0 || photo.Height <= 0 {
			return
		}
		cancelTap()
		sx, sy := view.Width/photo.Width, view.Height/photo.Height
		scale := min(sx, sy)
		if !screen {
			scale = min(1, scale)
		}
		minimum = scale
		maximum = max(16, scale*8)
		pinching, dragging = false, false
		set(centeredPhoto(view, photo, scale))
	})

	resize := func(start photoPose, at core.Point, factor core.Points) {
		if factor > 0 && minimum > 0 {
			set(start.zoomAt(at, max(minimum, min(maximum, start.scale*factor))))
		}
	}
	translate := func(start photoPose, delta core.Point) {
		view, photo := area.GetUntracked(), size()
		limit := func(offset, room core.Points) core.Points {
			if room >= 0 {
				return room / 2
			}
			return max(room, min(0, offset))
		}
		set(photoPose{start.scale, core.Point{X: limit(start.origin.X+delta.X, view.Width-photo.Width*start.scale), Y: limit(start.origin.Y+delta.Y, view.Height-photo.Height*start.scale)}})
	}
	var start photoPose
	var focus core.Point
	pinch := func(e core.GestureEvent) {
		switch e.Phase {
		case core.GestureBegan:
			cancelTap()
			start, focus = current.GetUntracked(), e.Position
			pinching, dragging = true, false
		case core.GestureChanged:
			if pinching {
				resize(start, focus, core.Points(e.Value))
			}
		case core.GestureEnded, core.GestureCancelled:
			if pinching && e.Phase == core.GestureEnded {
				resize(start, focus, core.Points(e.Value))
			}
			if pinching && current.GetUntracked().scale == minimum {
				set(centeredPhoto(area.GetUntracked(), size(), minimum))
			}
			pinching = false
		}
	}
	pan := func(e core.PanEvent) {
		if pinching {
			return
		}
		switch e.Phase {
		case core.GestureBegan:
			cancelTap()
			start, dragging = current.GetUntracked(), true
		case core.GestureChanged, core.GestureEnded:
			if !dragging {
				return
			}
			translate(start, e.Translation)
			dragging = e.Phase != core.GestureEnded
		case core.GestureCancelled:
			dragging = false
		}
	}
	wheel := func(e core.WheelEvent) {
		if e.Phase == core.GestureCancelled || e.Phase == core.GestureEnded {
			return
		}
		modified := e.Modifiers.Control || e.Modifiers.Platform
		if !modified && (e.Touchpad || e.Delta.Y == 0) {
			translate(current.GetUntracked(), e.Delta)
			return
		}
		step := 120.0
		if e.Touchpad {
			step = 48
		}
		resize(current.GetUntracked(), e.Position, core.Points(math.Pow(1.5, float64(e.Delta.Y)/step)))
	}
	press := func(e core.PressEvent) {
		if e.Clicks == 2 && (!full() || pendingTap != nil) {
			cancelTap()
			resize(current.GetUntracked(), e.Position, choose(e.Modifiers.Shift, core.Points(.5), 2))
			return
		}
		if !full() {
			return
		}
		if pendingTap != nil {
			// A second independent tap can arrive at another location.
			cancelTap()
			toggleTools()
		}
		if e.Keyboard {
			toggleTools()
			return
		}
		// Let a double tap zoom without briefly revealing the tools.
		pendingTap = cx.AfterFunc(300*time.Millisecond, func() {
			pendingTap = nil
			if full() {
				toggleTools()
			}
		})
	}
	img.StyleFunc = func() core.Style {
		pixels := size()
		return core.Style{Width: core.Pt(max(1, pixels.Width)), Height: core.Pt(max(1, pixels.Height)), FlexShrink: core.Shrink(0)}
	}
	image := core.View{PointerEvents: core.PointerEventsNone, Style: core.Style{
		Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0),
		TransformOrigin: core.ObjectPosition{X: core.PositionStart, Y: core.PositionStart},
		Animated:        &core.AnimatedStyle{TranslateX: x, TranslateY: y, Scale: zoom},
	}, Children: []core.Node{galleryPhoto(cx, img)}}
	return core.View{TestID: "preview-zoom", Role: core.RoleGroup, LabelFunc: func() string { return fmt.Sprintf("%s · %.0f%%", img.Label, 100*current.Get().scale) },
		Style: fill.Merge(core.Style{AlignSelf: core.AlignStretch, Overflow: core.Hidden}), OnLayout: func(b core.Bounds) { area.Set(b.Size) },
		Children: []core.Node{core.View{TestID: "preview-zoom-pointer", Style: fill, Role: core.RoleButton, LabelFunc: func() string {
			if full() {
				return locales.For(cx).ToggleImageToolbar()
			}
			return img.Label
		}, OnPinch: pinch, OnPan: pan, OnPress: press, OnWheel: wheel, Children: []core.Node{image}}},
	}
}
