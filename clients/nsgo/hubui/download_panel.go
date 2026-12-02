package hubui

import (
	"fmt"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) downloadTarget(cx *core.Scope) *core.Ref {
	ref := new(core.Ref)
	s.downloads.target = ref
	cx.Cleanup(func() {
		if s.downloads.target == ref {
			s.downloads.target = nil
		}
	})
	return ref
}

func (s *State) downloadButton(cx *core.Scope) core.Node {
	ref := s.downloadTarget(cx)
	const inset core.Points = 13 // Popup padding and border on each side.
	width := func() core.Points { return min(350, cx.Env().Window().Width-20) }
	trigger := base.Popover{TestID: "downloads", Label: "下载列表", Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 6, Margin: 8,
		Style: core.Style{MinWidth: core.Pt(32), Height: core.Pt(32), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 7}, StyleFunc: func() core.Style { return contextualIconStyle(cx) },
		Tooltip: tooltipCard(cx, label(cx, "下载列表", 12, false)),
		Trigger: row(core.Icon{SVG: lucide.Download(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: 0}}, core.Show{When: func() bool { return s.downloads.count.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return fmt.Sprint(s.downloads.count.Get()) }, Style: core.Style{FontSize: 11, LineHeight: 16.5}}
		}}),
		PopupStyle: core.Style{Padding: core.All(12), CornerRadius: 12, BorderWidth: 1, Gap: 8},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.elevated, BorderColor: c.border, Width: core.Pt(width())}
		},
		Children: []core.Node{label(cx, "下载", 14, false), s.downloadList(cx, func() core.Length { return core.Pt(width() - 2*inset) })},
	}
	return core.View{Ref: ref, Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, Style: core.Style{FlexShrink: 0}, Children: []core.Node{trigger}}
}

func (s *State) downloadList(cx *core.Scope, width func() core.Length) core.Node {
	return core.Group{core.Show{When: func() bool { return len(s.downloads.tasks.Get()) == 0 }, Then: func(cx *core.Scope) core.Node { return label(cx, "暂无下载记录", 13, true) }},
		core.Scroll{StyleFunc: func() core.Style {
			return core.Style{Width: width(), MaxHeight: core.Pt(min(340, cx.Env().Window().Height*.55))}
		}, Children: []core.Node{
			core.Each(s.downloads.tasks.Get, func(t *attachmentDownload) *attachmentDownload { return t }, func(cx *core.Scope, get func() *attachmentDownload, _ func() int) core.Node {
				return s.downloadRow(cx, get())
			}),
		}},
	}
}

func (s *State) downloadRow(cx *core.Scope, task *attachmentDownload) core.Node {
	name := func() string {
		if saved := task.status.Get().saved.name; saved != "" {
			return saved
		}
		return task.name
	}
	text := func(cx *core.Scope, completed bool) core.View {
		detail := dynamicText(cx, func() string { return task.status.Get().label() }, 12, true)
		detail.MaxLines = choose(completed, 1, 3)
		return core.View{Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(5, 4), CornerRadius: 6}), Children: []core.Node{
			glyph(cx, lucide.File, 16), core.View{Style: fill, Children: []core.Node{singleLine(cx, name, 13, false), detail}},
		}}
	}
	body := core.Show{When: func() bool { return task.status.Get().saved.path != "" }, Then: func(cx *core.Scope) core.Node {
		saved := task.status.GetUntracked().saved
		info := text(cx, true)
		if saved.folderLabel != "" {
			info.Tooltip = tooltipCard(cx, label(cx, saved.path, 12, true))
		}
		open := contextualIconButton(cx, "open-download", "打开文件", lucide.ExternalLink, func() { s.openDownload(saved, false) })
		open.Label += " " + saved.name
		if cx.Env().OS() == core.OSIOS {
			return row(info, open)
		}
		reveal := contextualIconButton(cx, "reveal-download", "打开所在文件夹", lucide.FolderOpen, func() { s.openDownload(saved, true) })
		reveal.Label += " " + saved.name
		return row(info, open, reveal)
	}, Else: func(cx *core.Scope) core.Node {
		return row(text(cx, false), core.Show{When: func() bool {
			p := task.status.Get().phase
			return p == "queued" || p == "downloading"
		}, Then: func(cx *core.Scope) core.Node {
			return contextualIconButton(cx, "cancel-download", "取消下载", lucide.X, func() { s.cancelDownload(task) })
		}}, core.Show{When: func() bool { return task.status.Get().phase == "error" && task.run != nil }, Then: func(cx *core.Scope) core.Node {
			return contextualIconButton(cx, "resume-download", "继续下载", lucide.RotateCw, func() {
				if task.status.GetUntracked().phase == "error" {
					s.queueDownload(task)
				}
			})
		}})
	}}
	return core.View{TestID: "download-row", Style: core.Style{Width: core.Pct(100), Gap: 4}, Children: []core.Node{
		body,
		core.Show{When: func() bool { return task.status.Get().phase == "downloading" }, Then: func(cx *core.Scope) core.Node {
			return ui.Progress{Label: "下载进度", Value: func() float32 { p := task.status.Get(); return float32(p.received) * 100 / float32(max(1, p.total)) }, Indeterminate: func() bool { return task.status.Get().total <= 0 }}
		}},
	}}
}

func (s *State) openDownload(file savedDownload, folder bool) {
	openSavedDownload(s.cx, file, folder, func(err error) {
		if err != nil {
			s.showNotice(choose(folder, "无法打开所在文件夹：", "无法打开文件：") + err.Error())
		}
	})
}

type downloadFlight struct {
	name     string
	from, to core.Point
}

func downloadOrigin(ref *core.Ref) *core.Point {
	if ref == nil {
		return nil
	}
	b, ok := ref.Bounds()
	if !ok || b.Size.Width <= 0 || b.Size.Height <= 0 {
		return nil
	}
	return &core.Point{X: b.Origin.X + b.Size.Width/2, Y: b.Origin.Y + b.Size.Height/2}
}

func (s *State) animateDownload(name string, origin *core.Point) {
	if isWeb() || origin == nil || s.cx.Env().ReduceMotion() {
		return
	}
	dest := downloadOrigin(s.downloads.target)
	if dest == nil {
		return
	}
	f := &downloadFlight{name: name, from: *origin, to: *dest}
	s.downloads.flights.Update(func(list []*downloadFlight) []*downloadFlight { return append(slices.Clone(list), f) })
}

func (s *State) downloadFlights(cx *core.Scope) core.Node {
	return core.Each(s.downloads.flights.Get, func(f *downloadFlight) *downloadFlight { return f }, func(cx *core.Scope, get func() *downloadFlight, _ func() int) core.Node {
		f := get()
		value := core.NewAnimatedValue(cx, 0)
		interp := func(mid, end float64) core.AnimatedNode {
			return core.Interpolate(value, core.Interpolation{Input: []float64{0, .55, 1}, Output: []float64{0, mid, end}})
		}
		dx, dy := float64(f.to.X-f.from.X), float64(f.to.Y-f.from.Y)
		anim := core.AnimatedStyle{TranslateX: interp(dx*.34, dx), TranslateY: interp(dy*.76, dy),
			Scale:   core.Interpolate(value, core.Interpolation{Input: []float64{0, .45, 1}, Output: []float64{1, .86, .14}}),
			Opacity: core.Interpolate(value, core.Interpolation{Input: []float64{0, .78, 1}, Output: []float64{1, 1, 0}})}
		cx.StartAnimation(core.Timing(value, 1, core.TimingConfig{Duration: 460 * time.Millisecond, Easing: core.BezierEasing(core.EaseInOut)}), func(bool) {
			s.downloads.flights.Update(func(list []*downloadFlight) []*downloadFlight {
				return slices.DeleteFunc(slices.Clone(list), func(it *downloadFlight) bool { return it == f })
			})
		})
		c := palette(cx)
		return core.View{TestID: "download-flight", PointerEvents: core.PointerEventsNone, Style: core.Style{Animated: &anim, Position: core.Absolute, Left: core.Pt(f.from.X - 74), Top: core.Pt(f.from.Y - 17), Width: core.Pt(148), Height: core.Pt(34), Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, Padding: core.Symmetric(4, 9), CornerRadius: 9, Background: c.elevated, BorderColor: c.border, BorderWidth: 1, ZIndex: 100}, Children: []core.Node{glyph(cx, lucide.File, 16), singleLine(cx, func() string { return f.name }, 12, false)}}
	})
}
