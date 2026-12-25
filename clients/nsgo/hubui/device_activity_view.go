package hubui

import (
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) deviceLinkPanel(cx *core.Scope, get func() deviceLinkCard) core.Node {
	card := core.Untracked(cx, get)
	key := card.key
	id := str(card.operations[0], "id")
	open := core.NewSignal(cx, s.deviceCardOpen[key])
	first := func() Object { return get().operations[0] }
	device := func() string { name, _ := s.operationDevice(cx, first()); return name }
	platform := core.NewMemo(cx, func() string { _, system := s.operationDevice(cx, first()); return platformIconKey(system) })
	summary := func() string { return operationSummary(locales.For(cx), get().operations) }
	status := func() (string, string) { return operationStatus(locales.For(cx), get().operations) }
	state := core.NewMemo(cx, func() string { value, _ := status(); return value })
	title := singleLine(cx, device, 13, false)
	subtitle := singleLine(cx, summary, 11, true)
	subtitle.EllipsizeMode = core.EllipsizeMiddle
	toggle := core.View{TestID: "device-link-toggle-" + id, Expanded: open.Get,
		LabelFunc: func() string {
			_, caption := status()
			return locales.For(cx).DirectControl() + " · " + device() + " · " + summary() + " · " + caption
		},
		OnPress: func(core.PressEvent) {
			if s.deviceCardOpen == nil {
				s.deviceCardOpen = make(map[deviceCardKey]bool)
			}
			if open.GetUntracked() {
				delete(s.deviceCardOpen, key)
			} else {
				s.deviceCardOpen[key] = true
			}
			open.Set(s.deviceCardOpen[key])
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node { return identityGlyph(cx, platform.Get(), activityIconSize) }),
			activityTitle(title, subtitle),
			core.Dynamic(func(cx *core.Scope) core.Node {
				// Only a state transition replaces the badge. Progress updates just change its caption.
				value := state.Get()
				badge := delegationCard{id: "device-" + id, state: value, status: taskCaption(cx, value)}
				view := s.activityStatus(cx, badge, func() string { _, caption := status(); return caption })
				view.TestID = "device-status-" + id
				return view
			}),
		},
	}
	width := func() core.Length { return choose(s.narrowLayout(), core.Pct(100), core.Pt(324)) }
	return activityPanel(cx, "device-link-"+id, width, toggle, func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Edges{Left: 11, Right: 11, Bottom: 4}}, Children: []core.Node{
			core.Each(func() []Object { return get().operations }, func(op Object) string { return str(op, "id") }, func(cx *core.Scope, op func() Object, _ func() int) core.Node {
				return s.deviceOperationRow(cx, op)
			}),
		}}
	})
}

func (s *State) deviceOperationRow(cx *core.Scope, get func() Object) core.Node {
	initial := core.Untracked(cx, get)
	id, kind := str(initial, "id"), str(initial, "kind")
	icon := lucide.SquareTerminal
	switch kind {
	case "push":
		icon = lucide.ArrowUpFromLine
	case "pull":
		icon = lucide.ArrowDownToLine
	}
	name := singleLine(cx, func() string { return operationName(get()) }, 13, false)
	name.EllipsizeMode = core.EllipsizeMiddle
	detail := dynamicText(cx, func() string { return operationDetail(locales.For(cx), get()) }, 11, true)
	state := core.NewMemo(cx, func() string { return str(get(), "state") })
	progress := core.Show{When: func() bool { return state.Get() == "running" && number(get(), "size") > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.Progress{TestID: "device-progress-" + id, LabelFunc: func() string { return operationTitle(locales.For(cx), get()) }, Value: func() float32 { return operationPercent(get()) }}
	}}
	reveal := core.Show{When: func() bool {
		op := get()
		return kind == "pull" && state.Get() == "completed" && str(op, "parentTarget") == control.LocalTarget && str(op, "path") != "" && s.api.CanHost() && cx.Env().Desktop() && !s.mobileClient
	}, Then: func(cx *core.Scope) core.Node {
		return contextualIconButton(cx, "device-reveal-"+id, openInFileManagerLabel(cx), lucide.FolderOpen, func() { s.revealFile(str(get(), "path")) })
	}}
	content := core.View{Style: fill, Children: []core.Node{name, detail, progress}}
	if kind != "exec" && cx.Env().Desktop() && !s.mobileClient {
		fullName := dynamicText(cx, func() string { return str(get(), "name") }, 12, false)
		fullName.StyleFunc = func() core.Style {
			return core.Style{MaxWidth: core.Pt(tooltipMaxWidth(cx) - 2*tooltipInset), Color: palette(cx).foreground}
		}
		content.Tooltip = tooltipCard(cx, fullName)
	}
	return core.View{TestID: "device-operation-" + id, Role: core.RoleGroup, LabelFunc: func() string {
		op := get()
		l := locales.For(cx)
		return operationTitle(l, op) + " · " + operationName(op) + " · " + operationDetail(l, op)
	}, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, Padding: core.Symmetric(6, 0)}, Children: []core.Node{
		glyph(cx, icon, 16),
		content,
		reveal,
		operationDot(cx, id, state.Get),
	}}
}

func operationDot(cx *core.Scope, id string, state func() string) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		value := state()
		var animation *core.AnimatedStyle
		if value == "running" && !ui.ReduceMotion(cx) {
			opacity := core.NewAnimatedValue(cx, 1)
			cx.StartAnimation(core.ValueKeyframes(opacity, core.KeyframeTiming{
				Duration: 1600 * time.Millisecond, Easing: core.BezierEasing(core.EaseInOut), Iterations: core.Forever,
			}, core.Stops(1, .35, 1)...), nil)
			animation = &core.AnimatedStyle{Opacity: opacity}
		}
		return core.View{TestID: "device-dot-" + id + "-" + value,
			Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, FlexShrink: core.NoShrink, Margin: core.Symmetric(0, 4)},
			StyleFunc: func() core.Style {
				color := palette(cx).brand
				switch value {
				case "running", "completed":
				case "failed":
					color = ui.ColorsOf(cx).Now().Danger
				case "cancelled":
					color = palette(cx).mutedText
				default:
					color = cx.Palette().Warning
				}
				return core.Style{Background: color, Animated: animation}
			},
		}
	})
}
