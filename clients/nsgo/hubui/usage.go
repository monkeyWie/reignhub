package hubui

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type usageSource struct {
	target, id, name string
	revision         int64
}
type usageEntry struct {
	usageSource
	provider.Usage
	failed  bool
	loading bool
}
type usageView struct {
	entries []usageEntry
	pending int
}

func (s *State) usageSources() []usageSource {
	var sources []usageSource
	for _, device := range s.devices {
		target := str(device, "id")
		if !s.connectionReady(target) {
			continue
		}
		agents := s.workspace(target).providers
		if target == "local" && len(s.localProviders) > 0 {
			agents = s.localProviders
		}
		for _, p := range agents {
			if agentAvailable(p) && flag(object(p["capabilities"]), "usage") {
				id := str(p, "id")
				name := cmp.Or(str(p, "name"), s.providerName(target, id))
				sources = append(sources, usageSource{target, id, name, number(p, "usageRevision")})
			}
		}
	}
	return sources
}

func (v usageView) plans() ([]usageEntry, bool) {
	var plans []usageEntry
	byAccount := map[string]int{}
	failed := false
	for _, entry := range v.entries {
		// Only a missing plan needs panel-level recovery. Cached cards own
		// their refresh warning, including transport failures.
		failed = failed || entry.failed && entry.empty()
		if entry.AccountKey != "" {
			account := entry.id + "|" + entry.AccountKey
			if i, ok := byAccount[account]; ok {
				prev := plans[i]
				if prev.empty() || len(entry.Windows) > 0 && (len(prev.Windows) == 0 || entry.ObservedAt > prev.ObservedAt) {
					plans[i] = entry
				}
				if entry.ObservedAt == prev.ObservedAt {
					plans[i].failed = prev.failed || entry.failed
				}
				plans[i].loading = prev.loading || entry.loading
				continue
			}
			byAccount[account] = len(plans)
		}
		plans = append(plans, entry)
	}
	return slices.DeleteFunc(plans, usageEntry.empty), failed
}

// displayPlans keeps available Agents visible immediately while their quota is
// still loading, collapsing multi-device entries for one provider into a single
// skeleton card until distinct accounts resolve.
func (v usageView) displayPlans() ([]usageEntry, bool) {
	resolved, failed := v.plans()
	byProvider := map[string][]usageEntry{}
	for _, plan := range resolved {
		byProvider[plan.id] = append(byProvider[plan.id], plan)
	}
	pendingProvider := map[string]bool{}
	var order []usageSource
	seen := map[string]bool{}
	for _, entry := range v.entries {
		if entry.loading {
			pendingProvider[entry.id] = true
		}
		if !seen[entry.id] {
			seen[entry.id] = true
			order = append(order, entry.usageSource)
		}
	}
	var items []usageEntry
	for _, src := range order {
		plans := byProvider[src.id]
		if len(plans) > 0 {
			items = append(items, plans...)
			continue
		}
		if pendingProvider[src.id] {
			items = append(items, usageEntry{usageSource: src, loading: true})
		}
	}
	return items, failed
}

func (e usageEntry) empty() bool {
	return len(e.Windows) == 0 && e.Plan == "" && e.Issue == ""
}

func (s *State) usageButton(cx *core.Scope) core.Node {
	m := locales.For(cx)
	open := core.NewSignal(cx, false)
	state := core.NewSignal(cx, &usageView{})
	var stop context.CancelFunc
	cancel := func() {
		if stop != nil {
			stop()
			stop = nil
		}
	}
	cx.Cleanup(cancel)
	var active []usageSource
	refresh := func(manual bool) {
		cancel()
		ctx, c := context.WithCancel(s.ctx)
		stop = c
		sources := s.usageSources()
		active = sources
		v := &usageView{}
		now := time.Now()
		for _, source := range sources {
			r := usageRoute{source.target, source.id}
			item := usageEntry{usageSource: source, Usage: s.usageSnapshots[r], loading: s.usageNeedsRead(source, manual, now)}
			if item.loading {
				v.pending++
			}
			v.entries = append(v.entries, item)
		}
		state.Set(v)
		if v.pending == 0 {
			return
		}
		go readUsage(ctx, s.api, v.entries, manual, func(i int, u provider.Usage, ok bool) {
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				next := *state.GetUntracked()
				next.entries = slices.Clone(next.entries)
				item := &next.entries[i]
				if item.loading {
					next.pending--
				}
				item.loading = false
				item.failed = !ok
				if !s.connectionReady(item.target) {
					item.Usage = provider.Usage{}
				} else if !ok {
					item.Usage = s.usageSnapshots[usageRoute{item.target, item.id}]
				} else {
					route := usageRoute{item.target, item.id}
					if u.ObservedAt == 0 && u.AccountKey == "" && u.Issue == "" && u.Plan == "" && len(u.Windows) == 0 && !u.NeedsRead {
						s.forgetUsage(item.target, item.id)
						item.Usage = provider.Usage{}
						s.changed()
					} else {
						s.observeUsage(route, u)
						item.Usage = s.usageSnapshots[route]
					}
				}
				state.Set(&next)
			})
		})
	}
	manualRefresh := func() { refresh(true) }
	// Pairing and Provider readiness may change while the panel is visible.
	cx.Effect(func() {
		if !open.Get() {
			return
		}
		s.read()
		if state.Get().pending == 0 && !slices.Equal(active, s.usageSources()) {
			refresh(false)
		}
	})
	busy := func() bool { return state.Get().pending > 0 }
	setOpen := func(v bool, _ base.Reason) {
		open.Set(v)
		if v {
			refresh(false)
		} else {
			cancel()
			state.Set(&usageView{})
		}
	}
	headerAction := func(cx *core.Scope, id, title string, icon func() *core.SVG, size core.Points, disabled func() bool, onPress func()) core.View {
		btn := labelledIconButton(cx, id, title, icon, onPress).(core.View)
		btn.Disabled = disabled
		btn.Style.Width, btn.Style.Height, btn.Style.MinHeight = core.Pt(size), core.Pt(size), core.Pt(size)
		btn.Style.Padding, btn.Style.CornerRadius = core.All(0), 8
		btn.StyleFunc = func() core.Style {
			c := palette(cx)
			return core.Style{
				Color:        c.mutedText,
				Hover:        &core.Style{Background: c.muted, Color: c.foreground},
				Active:       &core.Style{Background: c.selected, Color: c.foreground},
				Disabled:     &core.Style{Color: c.mutedText, Opacity: core.Alpha(.34)},
				FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: c.focus},
			}
		}
		btn.Children = []core.Node{glyph(cx, icon, 15)}
		return btn
	}
	body := func(cx *core.Scope, phone bool) core.Node {
		pad := core.Edges{Top: 12, Bottom: 14, Left: 14, Right: 14}
		if phone {
			pad = core.Edges{Top: 4, Bottom: 8}
		}
		return core.Dynamic(func(cx *core.Scope) core.Node {
			items, failed := state.Get().displayPlans()
			if len(items) == 0 {
				return s.usageEmptyState(cx, failed, manualRefresh)
			}
			rows := make([]core.Node, 0, len(items)+1)
			for i, plan := range items {
				rows = append(rows, s.planView(cx, plan, i))
			}
			if failed && !busy() {
				warn := ui.Icon(lucide.TriangleAlert, 13, func() core.Color { return cx.Palette().Warning })
				note := label(cx, m.UsageStale(), 12, true)
				rows = append(rows, core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 6, Padding: core.Edges{Top: 4, Bottom: 2}},
					Children: []core.Node{warn, note},
				})
			}
			return core.View{Style: core.Style{Padding: pad, Gap: 10}, Children: rows}
		})
	}
	trigger := sidebarIconButton(cx, "usage", m.UsageTitle(), lucide.ChartNoAxesColumn, func() { setOpen(true, base.ReasonTriggerPress) })
	// Keep pointer events in the panel even when its contents resize.
	return core.Group{trigger, core.Dynamic(func(cx *core.Scope) core.Node {
		win := cx.Env().Window()
		phone := win.Width < 430
		btnSize := choose(phone, core.Points(40), 30)
		heading := label(cx, m.UsageTitle(), 15, false)
		heading.Role, heading.Style.FontWeight = core.RoleHeader, core.FontWeightSemibold
		refreshButton := headerAction(cx, "usage-refresh", m.UsageRefresh(), lucide.RefreshCw, btnSize, busy, manualRefresh)
		closeButton := headerAction(cx, "usage-close", m.CloseDialog(), lucide.X, btnSize, nil, func() { setOpen(false, base.ReasonCancel) })
		divider := core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
			return core.Style{Background: palette(cx).border.Faded(.7)}
		}}
		if phone {
			header := core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Padding: core.Edges{Top: 0, Bottom: 2}, FlexShrink: core.Shrink(0)},
				Children: []core.Node{heading, spacer(), refreshButton, closeButton},
			}
			scroll := core.Scroll{
				TestID:   "usage-plans",
				Style:    core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), MaxHeight: core.Pt(min(520, win.Height*.68))},
				Children: []core.Node{body(cx, true)},
			}
			return bottomSheet(cx, base.Sheet{
				TestID:       "usage-dialog",
				Label:        m.UsageTitle(),
				Open:         open.Get,
				OnOpenChange: setOpen,
				Children:     []core.Node{header, divider, scroll},
			})
		}
		panelWidth := min(388, win.Width-24)
		header := core.View{
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Padding: core.Edges{Top: 14, Bottom: 12, Left: 18, Right: 14}, FlexShrink: core.Shrink(0)},
			Children: []core.Node{heading, spacer(), refreshButton, closeButton},
		}
		scroll := core.Scroll{
			TestID: "usage-plans",
			StyleFunc: func() core.Style {
				w := min(388, cx.Env().Window().Width-24)
				return core.Style{Width: core.Pt(w - 2), MaxHeight: core.Pt(min(540, cx.Env().Window().Height*.66))}
			},
			Children: []core.Node{body(cx, false)},
		}
		panelStyle := func() core.Style {
			c := palette(cx)
			w := min(388, cx.Env().Window().Width-24)
			shadowAlpha := choose(cx.Dark(), float32(.44), .12)
			ambientAlpha := choose(cx.Dark(), float32(.26), .05)
			return core.Style{
				Width:       core.Pt(w),
				Background:  c.elevated,
				BorderColor: c.border,
				Shadows: []core.BoxShadow{
					{Offset: core.Point{Y: 12}, Blur: 32, Color: core.RGB(0).Faded(shadowAlpha)},
					{Offset: core.Point{Y: 2}, Blur: 8, Color: core.RGB(0).Faded(ambientAlpha)},
				},
			}
		}
		layer := core.Style{
			AlignItems:     core.AlignStart,
			JustifyContent: core.JustifyEnd,
			Padding:        core.Edges{Left: max(12, min(s.sessionWidth.Get()-256, win.Width-panelWidth-12)), Bottom: 56},
		}
		return base.Dialog{
			TestID: "usage-dialog", Label: m.UsageTitle(), Open: open.Get, OnOpenChange: setOpen,
			LayerStyle: layer, BackdropStyle: core.Style{Background: core.RGB(0).Faded(.08)},
			PopupStyle:     core.Style{CornerRadius: 16, BorderWidth: 1, Overflow: core.Hidden},
			PopupStyleFunc: panelStyle,
			Children:       []core.Node{header, divider, scroll},
		}
	})}
}

func (s *State) usageEmptyState(cx *core.Scope, failed bool, retry func()) core.Node {
	m := locales.For(cx)
	iconFn := lucide.ChartNoAxesColumn
	text := m.UsageEmpty()
	if failed {
		iconFn = lucide.CircleAlert
		text = m.UsageFailed()
	}
	badge := core.View{
		Style: core.Style{Width: core.Pt(40), Height: core.Pt(40), CornerRadius: 999, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			return core.Style{Background: palette(cx).muted}
		},
		Children: []core.Node{ui.Icon(iconFn, 18, func() core.Color { return palette(cx).mutedText })},
	}
	message := label(cx, text, 13, true)
	message.Style.TextAlign = core.TextAlignCenter
	children := []core.Node{badge, message}
	if failed {
		children = append(children, button(cx, "usage-retry", m.RetryChat(), nil, "outline", retry))
	}
	return core.View{
		Style:    core.Style{MinHeight: core.Pt(164), Padding: core.Symmetric(24, 20), JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter, Gap: 10},
		Children: children,
	}
}

func usageSkeletonBlock(cx *core.Scope, width, height core.Length, radius core.Points, index int) core.Node {
	s := core.Style{Width: width, Height: height, CornerRadius: radius}
	if !ui.ReduceMotion(cx) {
		s.Animation = core.KeyframeAnimation{Keyframes: core.KeyframesPulse, Delay: time.Duration(index) * 90 * time.Millisecond}
	}
	return core.View{
		Style: s,
		StyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.foreground.Faded(choose(cx.Dark(), float32(.14), .095))}
		},
	}
}

func usageSkeletonMeters(cx *core.Scope, providerID, label string, baseIndex int) core.Node {
	meter := func(titleW, resetW, figureW core.Points, idx int) core.Node {
		meta := core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
			Children: []core.Node{
				usageSkeletonBlock(cx, core.Pt(titleW), core.Pt(11), 4, idx),
				usageSkeletonBlock(cx, core.Pt(resetW), core.Pt(10), 4, idx+1),
				spacer(),
				usageSkeletonBlock(cx, core.Pt(figureW), core.Pt(11), 4, idx+2),
			},
		}
		bar := usageSkeletonBlock(cx, core.Pct(100), core.Pt(6), 999, idx+3)
		return core.View{Style: core.Style{Gap: 7}, Children: []core.Node{meta, bar}}
	}
	return core.View{
		TestID:     "usage-skeleton-" + providerID,
		Accessible: true,
		Label:      label,
		Style:      core.Style{Gap: 12},
		Children: []core.Node{
			meter(46, 74, 52, baseIndex),
			meter(36, 86, 48, baseIndex+2),
		},
	}
}

func (s *State) planView(cx *core.Scope, p usageEntry, order int) core.Node {
	m := locales.For(cx)
	skeleton := p.loading && p.empty()
	name := singleLine(cx, func() string { return p.name }, 13.5, false)
	name.Style.FontWeight = core.FontWeightSemibold
	caption := []core.Node{name}
	if p.Account != "" {
		caption = append(caption, singleLine(cx, func() string { return p.Account }, 11.5, true))
	} else if skeleton {
		caption = append(caption, usageSkeletonBlock(cx, core.Pt(104), core.Pt(10), 4, order*3))
	}
	iconWell := core.View{
		Style: core.Style{Width: core.Pt(34), Height: core.Pt(34), CornerRadius: 10, BorderWidth: 1, FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			c := palette(cx)
			bg := c.background
			if cx.Dark() {
				bg = c.foreground.Faded(.055)
			}
			return core.Style{Background: bg, BorderColor: c.border.Faded(.6)}
		},
		Children: []core.Node{agentGlyph(cx, p.id, 18)},
	}
	header := []core.Node{iconWell, core.View{Style: fill.Merge(core.Style{Gap: 2}), Children: caption}}
	if p.Plan != "" {
		tier := singleLine(cx, func() string { return p.Plan }, 11, false)
		tier.Style.FontWeight = core.FontWeightMedium
		tier.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).readingText} }
		header = append(header, core.View{
			Style: core.Style{CornerRadius: 999, BorderWidth: 1, Padding: core.Symmetric(2.5, 9), MaxWidth: core.Pct(44), FlexShrink: core.Shrink(0)},
			StyleFunc: func() core.Style {
				c := palette(cx)
				bg := c.background
				if cx.Dark() {
					bg = c.foreground.Faded(.075)
				}
				return core.Style{Background: bg, BorderColor: c.border.Faded(.75)}
			},
			Children: []core.Node{tier},
		})
	} else if skeleton {
		header = append(header, usageSkeletonBlock(cx, core.Pt(42), core.Pt(20), 999, order*3+1))
	}
	if p.ObservedAt == 0 && !p.loading && (p.failed || p.Issue != "") {
		header = append(header, s.usageWarning(cx, p))
	}

	rows := []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: header}}
	if skeleton {
		rows = append(rows, usageSkeletonMeters(cx, p.id, m.UsageRefresh(), order*3+2))
	} else {
		rows = append(rows, s.usageWindowGroups(cx, p)...)
		if status := s.usagePlanNotice(cx, p); status != nil {
			rows = append(rows, status)
		}
	}
	return core.View{
		TestID: "usage-plan-" + p.id,
		Style:  core.Style{CornerRadius: 13, Padding: core.Edges{Top: 13, Bottom: 14, Left: 14, Right: 14}, Gap: 12},
		StyleFunc: func() core.Style {
			c := palette(cx)
			surface := ui.Mix(c.elevated, c.muted, choose(cx.Dark(), float32(.48), .68))
			return core.Style{Background: surface}
		},
		Children: rows,
	}
}

func (s *State) usageWindowGroups(cx *core.Scope, p usageEntry) []core.Node {
	if len(p.Windows) == 0 {
		return nil
	}
	type windowGroup struct {
		title   string
		windows []provider.UsageWindow
	}
	var groups []windowGroup
	for _, w := range p.Windows {
		title := ""
		if p.id == "antigravity" && w.Name != "" {
			title = w.Name
			w.Name = ""
		}
		if len(groups) == 0 || groups[len(groups)-1].title != title {
			groups = append(groups, windowGroup{title: title})
		}
		last := &groups[len(groups)-1]
		last.windows = append(last.windows, w)
	}
	var out []core.Node
	for i, g := range groups {
		var children []core.Node
		if g.title != "" {
			if i > 0 {
				children = append(children, core.View{
					Style: core.Style{Height: core.Pt(1), Margin: core.Edges{Bottom: 2}},
					StyleFunc: func() core.Style {
						return core.Style{Background: palette(cx).border.Faded(.6)}
					},
				})
			}
			title := g.title
			eyebrow := singleLine(cx, func() string { return title }, 11, true)
			eyebrow.Style.FontWeight = core.FontWeightSemibold
			eyebrow.Style.LetterSpacing = 0.3
			children = append(children, eyebrow)
		}
		for _, w := range g.windows {
			children = append(children, s.usageMeter(cx, w))
		}
		out = append(out, core.View{Style: core.Style{Gap: 9}, Children: children})
	}
	return out
}

// Status stays in the same quiet footer as the last successful reading.
func (s *State) usagePlanNotice(cx *core.Scope, p usageEntry) core.Node {
	m := locales.For(cx)
	var parts []core.Node
	if p.ObservedAt > 0 {
		at := s.localTime(time.UnixMilli(p.ObservedAt))
		stamp := at.Format("01/02 15:04:05")
		now := s.localTime(time.Now())
		if at.Year() != now.Year() {
			stamp = at.Format("2006/01/02 15:04")
		} else if at.YearDay() == now.YearDay() {
			stamp = at.Format("15:04:05")
		}
		updated := ui.Tabular(label(cx, m.UsageUpdated(stamp), 11, true))
		updated.TestID = "usage-updated-" + p.id
		parts = append(parts, updated)
	}
	var message string
	switch {
	case p.loading:
		parts = append(parts, actionSpinner(cx, "usage-refreshing-"+p.id, m.UsageRefresh(), false, 12))
	case p.failed || p.Issue != "":
		if p.ObservedAt > 0 {
			parts = append(parts, s.usageWarning(cx, p))
		}
	case len(p.Windows) == 0:
		message = m.UsageWaiting()
	}
	if message != "" {
		text := label(cx, message, 11, true)
		text.Style.FlexShrink, text.Style.MinWidth = core.Shrink(1), core.Pt(0)
		parts = append(parts, core.View{TestID: "usage-status-" + p.id, Role: core.RoleStatus, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, MaxWidth: core.Pct(100)}, Children: []core.Node{ui.Icon(lucide.Clock, 12, func() core.Color { return palette(cx).mutedText }), text}})
	}
	if len(parts) == 0 {
		return nil
	}
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 6}, Children: parts}
}

func (s *State) usageWarning(cx *core.Scope, p usageEntry) core.Node {
	m := locales.For(cx)
	reason := m.UsageFailed()
	switch p.Issue {
	case provider.UsageLimited:
		if p.RetryAt > 0 {
			reason = m.UsageLimited(s.localTime(time.UnixMilli(p.RetryAt)).Format("01/02 15:04:05"))
		}
	case provider.UsageDenied:
		reason = m.UsageDenied()
	case provider.UsageUnsupported:
		reason = m.UsageUnsupported()
	}
	tip := tooltipCard(cx, label(cx, reason, 12, false))
	open := core.NewSignal(cx, false)
	tipOpen, change := tip.Open, tip.OnOpenChange
	tip.Open = func() bool { return !open.Get() && tipOpen() }
	tip.OnOpenChange = func(show bool, why base.Reason) { change(show && !open.GetUntracked(), why) }
	details := label(cx, reason, 12, false)
	details.TestID = "usage-reason-" + p.id
	size := choose(ui.Touch(cx), core.Points(40), 22)
	return base.Popover{
		TestID: "usage-status-" + p.id, Label: reason, Open: open.Get, Tooltip: tip,
		OnOpenChange: func(show bool, why base.Reason) {
			change(false, why)
			open.Set(show)
		},
		Placement: tip.Placement, Offset: tip.Offset, Margin: tip.Margin,
		PopupStyle: tip.PopupStyle, PopupStyleFunc: tip.PopupStyleFunc,
		Style: core.Style{
			Width: core.Pt(size), Height: core.Pt(size), Margin: core.Symmetric((16-size)/2, (16-size)/2),
			AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: size / 2, FlexShrink: core.Shrink(0),
		},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		Trigger:   ui.Icon(lucide.CircleAlert, 14, func() core.Color { return cx.Palette().Warning }),
		Children:  []core.Node{details},
	}
}

func (s *State) usageMeter(cx *core.Scope, w provider.UsageWindow) core.Node {
	m := locales.For(cx)
	name := m.UsageLimit()
	switch {
	case w.Monthly:
		name = m.UsageMonthly()
	case w.Minutes == 7*24*60:
		name = m.UsageWeekly()
	case w.Minutes > 0 && w.Minutes%60 == 0:
		name = m.UsageHours(strconv.FormatInt(w.Minutes/60, 10))
	case w.Minutes > 0:
		name = fmt.Sprintf("%d min", w.Minutes)
	}
	if w.Name != "" {
		name = strings.TrimSpace(w.Name + " · " + name)
	}
	percent := max(0, min(100, 100-w.UsedPercent))
	value := m.UsageRemaining(strconv.FormatFloat(math.Round(percent*10)/10, 'f', -1, 64))
	title := singleLine(cx, func() string { return name }, 12.5, false)
	title.Style.FontWeight = core.FontWeightMedium
	title.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).readingText} }
	meta := []core.Node{title}
	if w.ResetsAt > 0 {
		reset := s.localTime(time.Unix(w.ResetsAt, 0))
		stamp := reset.Format("01/02 15:04")
		if reset.Format("2006-01-02") == s.localTime(time.Now()).Format("2006-01-02") {
			stamp = reset.Format("15:04")
		}
		resetText := ui.Tabular(singleLine(cx, func() string { return m.UsageReset(stamp) }, 11.5, true))
		meta = append(meta, resetText)
	}
	left := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: meta,
	}
	barColor := func() core.Color {
		switch {
		case percent <= 5:
			return cx.Palette().Danger
		case percent <= 20:
			if !cx.Dark() {
				return ui.Mix(cx.Palette().Warning, core.RGB(0xf59e0b), .55)
			}
			return cx.Palette().Warning
		default:
			return palette(cx).brand
		}
	}
	figure := ui.Tabular(label(cx, value, 12.5, false))
	figure.Style.FontWeight = core.FontWeightSemibold
	figure.Style.FlexShrink = core.NoShrink
	figure.StyleFunc = func() core.Style {
		switch {
		case percent <= 5:
			return core.Style{Color: cx.Palette().Danger}
		case percent <= 20:
			return core.Style{Color: cx.Palette().Warning}
		default:
			return core.Style{Color: palette(cx).foreground}
		}
	}
	track := core.View{
		Style: core.Style{Height: core.Pt(6), Overflow: core.Hidden, CornerRadius: 999},
		StyleFunc: func() core.Style {
			return core.Style{Background: palette(cx).foreground.Faded(choose(cx.Dark(), float32(.10), .08))}
		},
	}
	if percent > 0 {
		fillStyle := core.Style{Height: core.Pt(6), Width: core.Pct(float32(percent)), MinWidth: core.Pt(6), CornerRadius: 999}
		track.Children = []core.Node{core.View{
			Style: fillStyle,
			StyleFunc: func() core.Style {
				col := barColor()
				return core.Style{Gradients: []core.Gradient{core.LinearGradient(90, col.Faded(.78), col)}}
			},
		}}
	}
	return core.View{
		Style:    core.Style{Gap: 6},
		Children: []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{left, figure}}, track},
	}
}
