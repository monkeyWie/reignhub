package hubui

import (
	"cmp"
	"strconv"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (r composerReference) icon(cx *core.Scope, s *State, size core.Points) core.Node {
	icon := lucide.File
	switch r.Kind {
	case "retry":
		icon = lucide.RotateCcw
	case "folder":
		icon = lucide.Folder
	case "agent":
		return agentGlyph(cx, r.Target.Agent, size)
	case "profile":
		icon = lucide.UsersRound
	case "profile-create":
		icon = lucide.Plus
	case "profile-manage":
		icon = lucide.SlidersHorizontal
	case "device":
		if r.Target != nil {
			return s.hostGlyph(cx, r.Target.Device, size)
		}
		icon = lucide.Monitor
	case "skill":
		icon = lucide.Sparkles
	case "mcp":
		icon = lucide.Plug
	case "tool":
		icon = lucide.Wrench
	}
	return glyph(cx, icon, size)
}

func (e *referenceEditor) chip(cx *core.Scope, t base.InlineToken, selected bool) core.Node {
	r := referenceFromToken(t)
	return r.chipView(cx, e.s, "reference-chip-"+r.Kind, selected)
}
func (r composerReference) chipView(cx *core.Scope, s *State, id string, selected bool) core.Node {
	title := singleLine(cx, func() string { return r.Label }, 13, false)
	return core.View{TestID: id, Label: r.Label, Tooltip: tooltipCard(cx, label(cx, cmp.Or(r.Path, r.Label), 12, false)),
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Padding: core.Symmetric(1, 6), CornerRadius: 6, Height: core.Pt(21), MaxWidth: core.Pt(min(248, cx.Env().Window().Width-72))},
		StyleFunc: func() core.Style {
			p := palette(cx)
			return core.Style{Background: choose(selected, p.foreground.Faded(.22), p.foreground.Faded(.09))}
		}, Children: []core.Node{r.icon(cx, s, 13), title}}
}

func (e *referenceEditor) list(cx *core.Scope, rows []referenceOption) core.Node {
	l := locales.For(cx)
	title := map[string]string{"@": l.ReferenceFiles(), "#": l.ReferenceTargets(), "$": l.ReferenceResources()}[e.suggest.Trigger()]
	items := make([]base.SuggestItem, len(rows))
	for i, r := range rows {
		items[i] = r.SuggestItem
		if r.Detail != "" {
			items[i].Label += " · " + r.Detail
		}
	}
	return base.SuggestList{
		Suggest: e.suggest, TestID: "reference-list", Label: title,
		Placement: core.PlaceTop, Align: core.AlignStart, Offset: 6, Margin: 10,
		PopupStyleFunc: func() core.Style {
			st := contextMenuSurface(cx)
			st.Width = core.Pt(min(364, cx.Env().Window().Width-20))
			st.MaxHeight = core.Pt(min(260, max(86, (cx.Env().Window().Height-cx.Env().KeyboardHeight())*.43)))
			return st
		},
		Items: func(string) []base.SuggestItem { return items },
		OnAccept: func(_ base.SuggestItem, i int) string {
			e.pending = rows[i].ref
			return ""
		},
		ItemStyle: core.Style{Padding: core.Symmetric(4, 9), MinHeight: core.Pt(choose(isMobile(cx), core.Points(44), 36)), CornerRadius: 7, JustifyContent: core.JustifyCenter},
		ItemStyleFunc: func() core.Style {
			highlight := core.Style{Background: palette(cx).readingText.Faded(.10)}
			return core.Style{Focus: &highlight, Hover: &highlight}
		},
		RenderItem: func(_ base.SuggestItem, i int) core.Node {
			r := rows[i]
			if r.ref.Kind == "" {
				msg := label(cx, r.Label, 13, true)
				msg.TestID = "reference-status"
				return msg
			}
			id := "reference-option-" + strconv.Itoa(i)
			switch r.ref.Kind {
			case "retry", "profile-create", "profile-manage":
				id = "reference-" + r.ref.Kind
			}
			name := singleLine(cx, func() string { return r.Label }, 14, r.Disabled)
			row := core.View{TestID: id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, MinWidth: core.Pt(0)}}
			if r.ref.Kind == "profile" {
				info := singleLine(cx, func() string { return r.Detail }, 12, true)
				column := core.View{Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Gap: 2}, Children: []core.Node{name, info}}
				row.Children = []core.Node{r.ref.icon(cx, e.s, 16), column}
				return row
			}
			name.Style.FlexGrow = 1
			children := []core.Node{r.ref.icon(cx, e.s, 16), name}
			if r.Detail != "" {
				detail := singleLine(cx, func() string { return r.Detail }, 12, true)
				detail.Style.MaxWidth = core.Pct(47)
				children = append(children, detail)
			}
			row.Children = children
			return row
		},
	}
}

// Anchor the narrow popup above the entire card. A touch keyboard can open
// while a menu command is moving the caret or expanding the compact editor.
func (e *referenceEditor) alignPicker() {
	if e.suggest.Open() && e.s.narrowLayout() {
		if bounds, ok := e.card.Bounds(); ok {
			e.suggest.SetAnchor(bounds)
		}
	}
}

func (e *referenceEditor) workspaceHint(cx *core.Scope) core.Node {
	return core.Show{When: func() bool {
		_ = e.field.Value()
		files, remote := false, false
		for _, r := range e.s.references(e.home) {
			files = files || r.Path != ""
			remote = remote || r.Target != nil && r.Target.Device != control.LocalTarget
		}
		return files && remote
	}, Then: func(cx *core.Scope) core.Node {
		hint := label(cx, locales.For(cx).ReferenceProjectOnly(), 12, true)
		hint.TestID = "reference-workspace-hint"
		return hint
	}}
}
