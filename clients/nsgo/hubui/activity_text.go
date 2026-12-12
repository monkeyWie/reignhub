package hubui

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type activityAppearance struct {
	label string
	icon  func() *core.SVG
}

var activityTypes = map[string]activityAppearance{
	"read":        {"读取文件", lucide.FileText},
	"list":        {"列出目录", lucide.FolderOpen},
	"search":      {"搜索", lucide.Search},
	"command":     {"运行命令", lucide.SquareTerminal},
	"execute":     {"运行命令", lucide.SquareTerminal},
	"edit":        {"编辑文件", lucide.FilePenLine},
	"delete":      {"删除文件", lucide.FileMinus},
	"move":        {"移动文件", lucide.FileSymlink},
	"web":         {"浏览网页", lucide.Globe},
	"fetch":       {"获取内容", lucide.Globe},
	"agent":       {"子 Agent", lucide.UsersRound},
	"image":       {"图片", lucide.Image},
	"plan":        {"更新计划", lucide.ListChecks},
	"think":       {"思考", lucide.Brain},
	"switch_mode": {"切换模式", lucide.Settings2},
	"tool":        {"调用工具", lucide.Wrench},
	"group":       {"活动", lucide.FolderClosed},
}

func activityType(kind string) activityAppearance {
	if info, ok := activityTypes[kind]; ok {
		return info
	}
	return activityAppearance{"活动", lucide.Wrench}
}

// Keep one stationary, accessible label. Only the decorative copy is clipped
// by a moving mask, with both translations driven by the same native clock.
func activityText(cx *core.Scope, title func() string, size core.Points, color func() core.Color, running func() bool) core.Node {
	base := singleLine(cx, title, size, true)
	base.StyleFunc = func() core.Style { return core.Style{Color: color()} }
	width := core.NewSignal(cx, core.Points(0))
	base.OnLayout = func(b core.Bounds) { width.Set(b.Size.Width) }
	return core.View{Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Overflow: core.Hidden}, Children: []core.Node{
		base, core.Show{When: func() bool { return running() && !cx.Env().ReduceMotion() && width.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
			phase := core.NewAnimatedValue(cx, 0)
			cx.StartAnimation(core.Loop(core.Timing(phase, 1, core.TimingConfig{Duration: 2 * time.Second, Easing: core.BezierEasing(core.Linear)}), 0), nil)
			return core.Dynamic(func(cx *core.Scope) core.Node {
				w := width.Get()
				half := min(4*size, w/2)
				x := ui.Lerp(phase, float64(-3*half), float64(w+half))
				// Sample a cosine lobe from transparent edges to a soft center.
				mask := core.LinearGradient(90, core.RGBA(0xffffff, 0), core.RGBA(0xffffff, .15), core.RGBA(0xffffff, .5), core.RGBA(0xffffff, .85), core.RGB(0xffffff), core.RGBA(0xffffff, .85), core.RGBA(0xffffff, .5), core.RGBA(0xffffff, .15), core.RGBA(0xffffff, 0))
				ink := base
				ink.OnLayout = nil
				ink.Style = ink.Style.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Width: core.Pt(w), Animated: &core.AnimatedStyle{TranslateX: core.Mul(x, core.Constant(-1))}})
				ink.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).foreground} }
				return core.View{TestID: "activity-sweep", PointerEvents: core.PointerEventsNone, ImportantForAccessibility: core.ImportantNoHideDescendants,
					Style:    core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0), Width: core.Pt(2 * half), Mask: &mask, Overflow: core.Hidden, Animated: &core.AnimatedStyle{TranslateX: x}},
					Children: []core.Node{ink}}
			})
		}},
	}}
}
