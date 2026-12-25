package hubui

import (
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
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
	title := locales.For(cx).Downloads()
	count := s.downloads.count.Get
	content := countedToolbarIcon(cx, "downloads", core.Icon{SVG: lucide.Download(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}}, count)
	if ui.Touch(cx) {
		v := button(cx, "downloads", "", nil, "ghost", func() { s.dialog.Set("downloads") }).(core.View)
		v.Ref, v.LabelFunc, v.Children = ref, countedLabel(title, count), []core.Node{content}
		v.Style.MinWidth, v.Style.MinHeight, v.Style.Padding = core.Pt(44), core.Pt(44), core.All(6)
		return v
	}
	const inset core.Points = 13 // Popup padding and border on each side.
	width := func() core.Points { return min(350, cx.Env().Window().Width-20) }
	trigger := base.Popover{TestID: "downloads", LabelFunc: countedLabel(title, count), Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 6, Margin: 8,
		Style: core.Style{MinWidth: core.Pt(32), Height: core.Pt(32), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 7}, StyleFunc: func() core.Style { return contextualIconStyle(cx) },
		Tooltip:    tooltipCard(cx, label(cx, title, 12, false)),
		Trigger:    content,
		PopupStyle: core.Style{Padding: core.All(12), CornerRadius: 12, BorderWidth: 1, Gap: 8},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.elevated, BorderColor: c.border, Width: core.Pt(width())}
		},
		Children: []core.Node{label(cx, title, 14, false), s.downloadList(cx, func() core.Length { return core.Pt(width() - 2*inset) })},
	}
	return core.View{Ref: ref, Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, Style: core.Style{FlexShrink: core.Shrink(0)}, Children: []core.Node{trigger}}
}

func (s *State) downloadSheet(cx *core.Scope, close func()) core.Node {
	title := label(cx, locales.For(cx).Downloads(), 17, false)
	title.Role, title.Style.FontWeight = core.RoleHeader, core.FontWeightSemibold
	open := core.NewSignal(cx, true)
	return bottomSheet(cx, base.Sheet{TestID: "dialog-downloads", Label: title.Content, Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) }, OnClose: close,
		Children: []core.Node{title, s.downloadList(cx, func() core.Length { return core.Pct(100) })},
	})
}

func (s *State) downloadList(cx *core.Scope, width func() core.Length) core.Node {
	return core.Show{When: func() bool { return len(s.downloads.tasks.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{StyleFunc: func() core.Style {
			return core.Style{Width: width(), MaxHeight: core.Pt(min(480, cx.Env().Window().Height*.55))}
		}, Children: []core.Node{
			core.Each(s.downloads.tasks.Get, func(t *attachmentDownload) *attachmentDownload { return t }, func(cx *core.Scope, get func() *attachmentDownload, _ func() int) core.Node {
				return s.downloadRow(cx, get())
			}),
		}}
	}, Else: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Symmetric(16, 0), AlignItems: core.AlignCenter}, Children: []core.Node{label(cx, locales.For(cx).DownloadsEmpty(), 13, true)}}
	}}
}

func (s *State) downloadRow(cx *core.Scope, task *attachmentDownload) core.Node {
	l := locales.For(cx)
	touch := ui.Touch(cx)
	name := func() string {
		if saved := task.status.Get().saved.name; saved != "" {
			return saved
		}
		return task.name
	}
	title := singleLine(cx, name, 14, false)
	title.MaxLines, title.Style.FontWeight, title.Style.WhiteSpace = 2, core.FontWeightMedium, core.WhiteSpaceNormal
	detail := singleLine(cx, func() string {
		status := task.status.Get()
		if status.total < 0 {
			return status.label(l)
		}
		return formatFileSize(status.total) + " · " + status.label(l)
	}, 12, true)
	detail.StyleFunc = func() core.Style {
		if p := task.status.Get(); p.phase == "error" || p.actionError != "" {
			return core.Style{Color: ui.ColorsOf(cx).Now().Danger}
		}
		return core.Style{Color: palette(cx).mutedText}
	}
	info := core.View{Style: fill.Merge(core.Style{Gap: 2}), Children: []core.Node{
		title, detail,
		core.Show{When: func() bool { return task.status.Get().phase == "downloading" }, Then: func(cx *core.Scope) core.Node {
			return ui.Progress{Label: l.DownloadProgressLabel(), Value: func() float32 { p := task.status.Get(); return float32(p.received) * 100 / float32(max(1, p.total)) }, Indeterminate: func() bool { return task.status.Get().total <= 0 }}
		}},
	}}
	if !touch {
		info.Tooltip = tooltipCard(cx, dynamicText(cx, func() string {
			if p := task.status.Get().saved; p.folderLabel != "" {
				return p.path
			}
			return name()
		}, 12, false))
	}
	action := func(id, title string, icon func() *core.SVG, f func()) core.View {
		v := contextualIconButton(cx, id, title, icon, f)
		v.Label += " " + task.name
		if touch {
			v.Style.Width, v.Style.Height, v.Style.MinHeight, v.Style.Padding = core.Pt(44), core.Pt(44), core.Pt(44), core.All(14)
		}
		return v
	}
	selectDirectory := core.Show{When: func() bool { return task.status.Get().phase == "error" && task.run != nil && task.directory == "" }, Then: func(cx *core.Scope) core.Node {
		return action("choose-download-directory", l.ChooseDownloadDir(), lucide.FolderOpen, func() { s.chooseDownloadDirectory(task) })
	}}
	open := core.Show{When: func() bool { return task.status.Get().saved.path != "" }, Then: func(cx *core.Scope) core.Node {
		saved := task.status.GetUntracked().saved
		buttons := core.Group{action("open-download", l.OpenDownloadedFile(), lucide.ExternalLink, func() { s.openDownload(task, saved, false) })}
		if cx.Env().OS() != core.OSIOS {
			buttons = append(buttons, action("reveal-download", openInFileManagerLabel(cx), lucide.FolderOpen, func() { s.openDownload(task, saved, true) }))
		}
		return buttons
	}}
	remove := action("remove-download", l.RemoveDownloadRecord(), lucide.Trash, func() { s.removeDownload(task) })
	// A file already handed to the system writer must finish before its record can be removed.
	remove.Disabled = func() bool { return task.status.Get().phase == "saving" }
	removeStyle := remove.StyleFunc
	remove.StyleFunc = func() core.Style { st := removeStyle(); st.Disabled = &core.Style{Opacity: core.Alpha(.35)}; return st }
	return core.View{TestID: "download-row", Style: core.Style{Width: core.Pct(100), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinHeight: core.Pt(58), Padding: core.Symmetric(7, 0)},
		Children: []core.Node{attachmentFileIcon(cx, task.name, 20), info,
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.Shrink(0)}, Children: []core.Node{selectDirectory, open, remove}},
		}}
}

func (s *State) openDownload(task *attachmentDownload, file savedDownload, folder bool) {
	openSavedDownload(s.cx, file, folder, func(err error) {
		p := task.status.GetUntracked()
		if p.phase != "complete" {
			return
		}
		p.actionError = ""
		if err != nil {
			l := s.messages()
			p.actionError = choose(folder, l.CannotOpenFolder(), l.CannotOpenFile())
		}
		task.status.Set(p)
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
		cx.StartAnimation(core.Timing(value, 1, core.TimingConfig{Duration: 640 * time.Millisecond, Easing: core.BezierEasing(core.EaseInOut)}), func(bool) {
			s.downloads.flights.Update(func(list []*downloadFlight) []*downloadFlight {
				return slices.DeleteFunc(slices.Clone(list), func(it *downloadFlight) bool { return it == f })
			})
		})
		c := palette(cx)
		return core.View{TestID: "download-flight", PointerEvents: core.PointerEventsNone, Style: core.Style{Animated: &anim, Position: core.Absolute, Left: core.Pt(f.from.X - 74), Top: core.Pt(f.from.Y - 17), Width: core.Pt(148), Height: core.Pt(34), Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, Padding: core.Symmetric(4, 9), CornerRadius: 9, Background: c.elevated, BorderColor: c.border, BorderWidth: 1, ZIndex: 100}, Children: []core.Node{glyph(cx, lucide.File, 16), singleLine(cx, func() string { return f.name }, 12, false)}}
	})
}
