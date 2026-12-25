package hubui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) delegationBadge(cx *core.Scope, c delegationCard) core.Node {
	icon := lucide.Activity
	switch c.state {
	case "completed":
		icon = lucide.Check
	case "failed", "needsApproval", "unconfirmed", "reconnecting", "unsent":
		icon = lucide.CircleAlert
	case "cancelled", "interrupted", "stopping":
		icon = lucide.Square
	case "queued":
		icon = lucide.Clock
	case "blocked":
		icon = lucide.Ban
	case "submitted", "inProgress", "running", "preparing", "waiting":
		if !c.parent {
			return s.loadingRing("task-loading-"+c.id, c.status, 14)
		}
	}
	if c.parent {
		icon = lucide.CornerUpLeft
	}
	return core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
		color := palette(cx).mutedText
		if !c.parent {
			switch c.state {
			case "completed":
				color = palette(cx).brand
			case "failed", "unsent":
				color = ui.ColorsOf(cx).Now().Danger
			case "needsApproval", "unconfirmed":
				color = cx.Palette().Warning
			}
		}
		return core.Style{Color: color}
	}}
}

type workflowStatus struct {
	progress, count string
	badge           delegationCard
}

// Bring actionable events to the front even when a sibling is still running.
func workflowSummary(cx *core.Scope, cards []delegationCard) workflowStatus {
	count := map[string]int{}
	for _, c := range cards {
		state := c.state
		switch state {
		case "inProgress", "submitted", "waiting", "preparing":
			state = "running"
		case "interrupted":
			state = "cancelled"
		}
		count[state]++
	}
	l := locales.For(cx)
	progress := l.WorkflowProgress(strconv.Itoa(count["completed"]), strconv.Itoa(len(cards)))
	badge := delegationCard{id: "summary-" + cards[0].workflow, state: "completed"}
	for _, state := range []string{"needsApproval", "failed", "unsent", "unconfirmed", "reconnecting", "running", "stopping", "blocked", "cancelled", "queued", "unknown"} {
		if n := count[state]; n > 0 {
			badge.state = state
			badge.status = taskCaption(cx, state)
			if n > 1 && badge.status != "" {
				badge.status += " ×" + strconv.Itoa(n)
			}
			break
		}
	}
	return workflowStatus{progress, strconv.Itoa(count["completed"]) + "/" + strconv.Itoa(len(cards)), badge}
}

func workflowAgents(cards []delegationCard) []string {
	nodes := make([]workflowNode, len(cards))
	for i, c := range cards {
		nodes[i] = c.workflowNode
	}
	layers, _, _ := workflowStages(nodes)
	var agents []string
	add := func(agent string) {
		if agent != "" && !slices.Contains(agents, agent) {
			agents = append(agents, agent)
		}
	}
	for _, layer := range layers {
		for _, i := range layer {
			add(cards[i].agent)
		}
	}
	if len(layers) == 0 {
		for _, c := range cards {
			add(c.agent)
		}
	}
	return agents
}

func workflowIcons(cx *core.Scope, agents []string) core.Node {
	stack := core.View{TestID: "workflow-agents", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}}
	for i, agent := range agents {
		if i == 4 {
			stack.Children = append(stack.Children, label(cx, " +"+strconv.Itoa(len(agents)-4), 11, true))
			break
		}
		stack.Children = append(stack.Children, core.View{Style: core.Style{Margin: core.Edges{Left: choose[core.Points](i > 0, -3, 0)}, Padding: core.All(1), CornerRadius: 9}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).elevated} }, Children: []core.Node{agentGlyph(cx, agent, 16)}})
	}
	return stack
}

func (s *State) workflowPanel(cx *core.Scope, get func() workflowGroup) core.Node {
	id := core.Untracked(cx, get).cards[0].workflow
	key := sessionIdentity(s.selected) + "\x00" + id
	open := core.NewSignal(cx, s.workflowOpen[key])
	title := locales.For(cx).Workflow()
	summary := core.NewMemo(cx, func() workflowStatus { return workflowSummary(cx, get().cards) })
	agents := core.NewMemoFunc(cx, func() []string { return workflowAgents(get().cards) }, slices.Equal[[]string])
	heading := activityTitle(
		singleLine(cx, func() string { return title }, 13, false),
		core.Dynamic(func(cx *core.Scope) core.Node { return workflowIcons(cx, agents.Get()) }),
	)
	toggle := core.View{TestID: "delegation-toggle-" + id, Expanded: open.Get,
		LabelFunc: func() string {
			status := summary.Get()
			out := title + " · " + status.progress
			if status.badge.status != "" {
				out += " · " + status.badge.status
			}
			return out
		},
		OnPress: func(core.PressEvent) {
			if s.workflowOpen == nil {
				s.workflowOpen = map[string]bool{}
			}
			if open.GetUntracked() {
				delete(s.workflowOpen, key)
			} else {
				s.workflowOpen[key] = true
			}
			open.Set(s.workflowOpen[key])
		},
		Children: []core.Node{
			glyph(cx, lucide.Workflow, activityIconSize),
			heading,
			core.Dynamic(func(cx *core.Scope) core.Node {
				badge := summary.Get().badge
				return core.View{TestID: "workflow-result", Tooltip: tooltipCard(cx, label(cx, strings.TrimSpace(summary.Get().progress+" "+badge.status), 12, false)), Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}, Children: []core.Node{label(cx, summary.Get().count, 12, true), s.delegationBadge(cx, badge)}}
			}),
		},
	}
	panelWidth := func() core.Length { return choose(open.Get(), core.Pct(100), core.Pt(268)) }
	return activityPanel(cx, "delegation-group-"+id, panelWidth, toggle, func(cx *core.Scope) core.Node {
		messageOverflow.Provide(cx, true)
		width := core.NewSignal(cx, core.Points(0))
		// The scroll viewport and its offset survive status changes.
		nodes := core.NewMemoFunc(cx, func() []workflowNode {
			cards := get().cards
			out := make([]workflowNode, len(cards))
			for i, c := range cards {
				out[i] = c.workflowNode
			}
			return out
		}, slices.Equal[[]workflowNode])
		body := core.Dynamic(func(cx *core.Scope) core.Node {
			plan, w := nodes.Get(), width.Get()
			if w <= 0 {
				return nil
			}
			layout := layoutWorkflow(plan, w)
			if len(layout.positions) == 0 {
				return core.View{Style: core.Style{Padding: core.Edges{Left: 4, Right: 4, Bottom: 11}, Gap: 6}, Children: []core.Node{label(cx, locales.For(cx).WorkflowInvalid(), 12, true),
					core.Each(func() []delegationCard { return get().cards }, func(c delegationCard) string { return c.id }, func(cx *core.Scope, item func() delegationCard, _ func() int) core.Node {
						return core.Dynamic(func(cx *core.Scope) core.Node { return s.singleDelegation(cx, item()) })
					})}}
			}
			return s.workflowGraph(cx, id, layout, w, get)
		})
		// The graph already includes four points around its nodes.
		return core.View{Style: core.Style{Margin: core.Edges{Top: 7, Left: 7, Right: 7}},
			OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{body}}
	})
}

func (s *State) workflowGraph(cx *core.Scope, id string, g workflowLayout, w core.Points, get func() workflowGroup) core.Node {
	size := core.Style{Width: core.Pt(g.size.Width), Height: core.Pt(g.size.Height)}
	links := core.Canvas{TestID: "workflow-edges-" + id, Style: size.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0)}),
		Draw: func(d *core.Drawing, _ core.Size) {
			c := palette(cx)
			for _, e := range g.edges {
				// Knock out a narrow gap at unrelated crossings. Directed
				// segments and arrowheads share the same connector track.
				for _, halo := range []bool{true, false} {
					color, weight := c.mutedText, float32(1.35)
					if halo {
						color, weight = c.elevated, 4.5
					}
					d.BeginPath().SetLineWidth(weight).SetStrokeColor(color)
					for i, p := range e.points {
						x, y := float32(p.X), float32(p.Y)
						if i == 0 {
							d.MoveTo(x, y)
						} else {
							d.LineTo(x, y)
						}
					}
					d.Stroke()
				}
				end := e.points[len(e.points)-1]
				x, y := float32(end.X), float32(end.Y)
				if g.vertical {
					d.BeginPath().MoveTo(x-3, y-4).LineTo(x, y).LineTo(x+3, y-4).Stroke()
				} else {
					d.BeginPath().MoveTo(x-4, y-3).LineTo(x, y).LineTo(x-4, y+3).Stroke()
				}
			}
		}}
	box := core.View{Style: size, Children: []core.Node{links}}
	for i, p := range g.positions {
		region := core.Style{Position: core.Absolute, Left: core.Pt(p.X), Top: core.Pt(p.Y), Width: core.Pt(g.card.Width), Height: core.Pt(g.card.Height)}
		card := core.NewMemo(cx, func() delegationCard {
			cards := get().cards
			if i >= len(cards) {
				return delegationCard{}
			}
			return cards[i]
		})
		box.Children = append(box.Children, core.View{Style: region, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			return s.workflowCard(cx, card.Get(), core.Untracked(cx, get).cards)
		})}})
	}
	// In a wide fan-out on a phone, the first node is centered over its
	// children. Start there so the entry to the graph is always visible.
	var offset core.Point
	if w > g.size.Width {
		box.Style.Margin.Left = (w - g.size.Width) / 2
	} else if g.vertical {
		left := g.size.Width
		for _, p := range g.positions {
			if p.Y == 4 {
				left = min(left, p.X)
			}
		}
		offset.X = max(0, min(g.size.Width-w, left+(g.card.Width-w)/2))
	}
	return core.Scroll{TestID: "workflow-graph-" + id, ContentOffset: offset, Horizontal: true, Style: core.Style{Width: core.Pct(100), Height: core.Pt(g.size.Height + 8), FlexShrink: core.NoShrink}, Children: []core.Node{box}}
}

func (s *State) workflowCard(cx *core.Scope, c delegationCard, cards []delegationCard) core.Node {
	heading := func(v delegationCard) string {
		title := v.title
		if v.profile != "" && strings.HasPrefix(title, v.profile) {
			if rest := strings.TrimLeft(strings.TrimPrefix(title, v.profile), " ·:：-—"); rest != "" {
				title = rest
			}
		}
		return cmp.Or(title, v.node, v.name)
	}
	name := heading(c)
	detail := []string{}
	if c.profile != "" && c.profile != name {
		detail = append(detail, c.profile)
	}
	detail = append(detail, c.device)
	if c.model != "" {
		detail = append(detail, c.model)
	}
	if c.effort != "" {
		detail = append(detail, c.effort)
	}
	line := strings.Join(detail, " · ")
	prereqs := []string{}
	for _, node := range cards {
		if slices.Contains(c.deps[:], node.node) {
			prereqs = append(prereqs, heading(node))
		}
	}
	description := strings.Join([]string{name, c.name, line, c.status}, " · ")
	if len(prereqs) > 0 {
		description += "\n" + locales.For(cx).WorkflowInput(strings.Join(prereqs, ", "))
	}
	title := singleLine(cx, func() string { return name }, 13, false)
	title.Style.FontWeight = core.FontWeightMedium
	body := activityTitle(title, s.assignmentName(cx, c, true))
	if c.model != "" || c.effort != "" {
		body.Children = append(body.Children, assignmentModel(cx, c))
	}
	view := core.View{TestID: "delegation-" + c.id, Role: core.RoleGroup, Label: description,
		Tooltip: tooltipCard(cx, label(cx, description, 12, false)),
		Style:   core.Style{Width: core.Pct(100), Height: core.Pct(100), Direction: core.Row, Padding: core.Symmetric(5, 8), AlignItems: core.AlignCenter, Gap: 6, CornerRadius: 11, BorderWidth: 1},
		StyleFunc: func() core.Style {
			p := palette(cx)
			var st core.Style
			if c.session != "" {
				st = pressStyle(cx)
				st.FocusVisible.OutlineOffset = -st.FocusVisible.OutlineWidth
			}
			st.Background, st.BorderColor = p.elevated, p.border
			switch c.state {
			case "needsApproval":
				st.BorderColor = cx.Palette().Warning.Faded(.65)
			case "failed", "unsent":
				st.BorderColor = ui.ColorsOf(cx).Now().Danger.Faded(.6)
			}
			return st
		},
		Children: []core.Node{
			agentGlyph(cx, c.agent, 18), body, s.delegationBadge(cx, c),
		}}
	if c.session != "" {
		view.Role = core.RoleButton
		view.OnPress = func(core.PressEvent) { s.openDelegation(c) }
	}
	return view
}
