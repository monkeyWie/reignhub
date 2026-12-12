package hubui

import (
	"fmt"
	"slices"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// Reuse the shared menu's focus, keyboard navigation and sheet behavior.
func sessionFilterMenuRow(cx *core.Scope) core.Style {
	return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10,
		MinHeight: core.Pt(choose(base.OnSheet(cx), core.Points(44), core.Points(34))),
		Padding:   core.Symmetric(6, 10), CornerRadius: 8, MinWidth: core.Pt(0)}
}

func sessionFilterChoice(cx *core.Scope, id string, title func() string, leading core.Node, checked func() bool, selectOption func(), detail ...func() string) base.MenuItem {
	text := singleLine(cx, title, 13, false)
	text.Style.FlexGrow = 1
	var caption core.Node = text
	accessibleTitle := title
	if len(detail) > 0 {
		description := detail[0]
		caption = core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{text, core.Show{When: func() bool { return description() != "" }, Then: func(cx *core.Scope) core.Node { return singleLine(cx, description, 12, true) }}}}
		accessibleTitle = func() string {
			if d := description(); d != "" {
				return title() + " · " + d
			}
			return title()
		}
	}
	children := []core.Node{}
	if leading != nil {
		children = append(children, leading)
	}
	return base.MenuItem{TestID: id, LabelFunc: accessibleTitle, Checked: checked, OnSelect: selectOption, NoCloseOnSelect: true,
		Style: sessionFilterMenuRow(cx), StyleFunc: func() core.Style { return pressStyle(cx) },
		Children: append(children, caption, core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
			return core.Style{Color: palette(cx).accent, Opacity: core.Alpha(choose(checked(), float32(1), float32(0)))}
		}})}
}

func sessionFilterSubmenu(cx *core.Scope, id, title string, icon func() *core.SVG, selection func() int, children []core.Node) core.Node {
	text := singleLine(cx, func() string { return title }, 13, false)
	text.Style.FlexGrow = 1
	back := row(glyph(cx, lucide.ChevronLeft, 14), label(cx, locales.For(cx).SessionFilters(), 13, false)).(core.View)
	back.TestID = "back-" + id
	return base.Submenu{TestID: id, Label: title, Style: sessionFilterMenuRow(cx), StyleFunc: func() core.Style { return pressStyle(cx) },
		Trigger: core.Group{glyph(cx, icon, 16), text,
			dynamicText(cx, func() string {
				if selection != nil && selection() > 0 {
					return fmt.Sprint(selection())
				}
				return ""
			}, 12, true), glyph(cx, lucide.ChevronRight, 14)},
		BackStyle: sessionFilterMenuRow(cx), Back: back,
		Children: children}
}

type filterMenuModel struct {
	*sessionFilters
	read, changed func()
	options       func(string) []sessionFilterOption
}

func (model filterMenuModel) toggle(selection *map[string]bool, key string) {
	if (*selection)[key] {
		delete(*selection, key)
	} else {
		if *selection == nil {
			*selection = map[string]bool{}
		}
		(*selection)[key] = true
	}
	model.changed()
}

func (s *State) sessionFilterGroup(cx *core.Scope, model filterMenuModel, dimension, title string, icon func() *core.SVG, selection *map[string]bool) core.Node {
	options := core.NewMemoFunc(cx, func() []sessionFilterOption {
		s.read()
		return model.options(dimension)
	}, slices.Equal[[]sessionFilterOption])
	return sessionFilterSubmenu(cx, "filter-menu-"+dimension, title, icon, func() int { model.read(); return len(*selection) }, []core.Node{
		sessionFilterChoice(cx, "filter-"+dimension+"-all", func() string { return locales.For(cx).FilterAll() }, nil,
			func() bool { model.read(); return len(*selection) == 0 }, func() { *selection = nil; model.changed() }),
		ui.MenuSeparator{},
		core.Each(options.Get, func(o sessionFilterOption) string { return o.Key }, func(cx *core.Scope, option func() sessionFilterOption, _ func() int) core.Node {
			key := option().Key
			var leading core.Node
			if dimension == "device" {
				leading = s.hostGlyph(cx, key, 15)
			} else {
				leading = agentGlyph(cx, key, 15)
			}
			return sessionFilterChoice(cx, sessionFilterID(dimension, key), func() string { return option().Title }, leading, func() bool { model.read(); return (*selection)[key] }, func() {
				model.toggle(selection, key)
			})
		}),
	})
}

func sessionFiltersButtonID(section string) string {
	if section == "all" {
		return "session-filters"
	}
	return section + "-filters"
}

func (s *State) sessionFiltersButton(cx *core.Scope) core.Node {
	model := filterMenuModel{&s.filters, s.read, s.filtersChanged, s.sessionFilterOptions}
	return s.filterMenu(cx, "all", model, core.NewSignal(cx, false))
}

func (s *State) filterMenu(cx *core.Scope, section string, f filterMenuModel, open *core.Signal[bool]) core.Node {
	// Narrow windows use the same drill-in sheet as touch, keeping cascades
	// from covering their parents or running beyond the viewport.
	sheet := core.NewMemo(cx, func() bool { return !cx.Env().Desktop() || cx.Env().Window().Width < 650 })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		onSheet := sheet.Get()
		tipOpen := core.NewSignal(cx, false)
		action := sidebarIconButton(cx, sessionFiltersButtonID(section), locales.For(cx).SessionFilters(), lucide.Funnel, nil)
		tip := action.Tooltip.(base.Tooltip)
		tip.Open = func() bool { return tipOpen.Get() && !open.Get() }
		tip.OnOpenChange = func(value bool, _ base.Reason) { tipOpen.Set(value && !open.GetUntracked()) }
		return base.Menu{TestID: action.TestID, Label: action.Label, Open: open.Get,
			Presentation: choose(onSheet, base.PresentSheet, base.PresentPopup),
			OnOpenChange: func(value bool, _ base.Reason) {
				open.Set(value)
				if value {
					tipOpen.Set(false)
				}
			},
			Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
			Style: action.Style, StyleFunc: action.StyleFunc, Tooltip: tip,
			Trigger: core.View{Children: []core.Node{
				action.Children[0],
				core.Show{When: func() bool { f.read(); return f.count() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(-4), Right: core.Pt(-5), Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).accent} }}
				}},
			}},
			BackdropStyle: choose(onSheet, sheetBackdrop, core.Style{Background: core.RGB(0).Faded(.35)}),
			PopupStyleFunc: func() core.Style {
				c := palette(cx)
				st := ui.FinOf(cx).Menu().Over(core.Style{Width: core.Pt(240), Padding: core.All(5), CornerRadius: 12, BorderWidth: 1, Color: c.foreground})
				if onSheet {
					st = bottomSheetStyle(cx)
					st.Color = c.foreground
				}
				return st
			},
			Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
				l := locales.For(cx)
				children := []core.Node{
					s.sessionFilterGroup(cx, f, "device", l.FilterDevices(), lucide.Monitor, &f.Devices),
					s.sessionFilterGroup(cx, f, "agent", l.FilterAgents(), lucide.Bot, &f.Agents),
				}
				if section == "all" {
					groups := []core.Node{}
					for _, o := range []sessionFilterOption{{Key: groupFlat, Title: l.FlatView()}, {Key: groupProject, Title: l.GroupByProject()}, {Key: groupDevice, Title: l.GroupByDevice()}, {Key: groupAgent, Title: l.GroupByAgent()}} {
						choice := sessionFilterChoice(cx, "group-"+o.Key, func() string { return o.Title }, nil, func() bool { s.read(); return s.grouping == o.Key }, func() { s.setGrouping(o.Key) })
						choice.Role, choice.NoCloseOnSelect = core.RoleMenuItemRadio, false
						groups = append(groups, choice)
					}
					children = append(children, ui.MenuSeparator{}, sessionFilterSubmenu(cx, "session-grouping", l.SessionListView(), lucide.List, nil, groups))
					children = append(children, sessionFilterChoice(cx, "compact-sessions", l.CompactSessions, nil, func() bool { s.read(); return s.compactSessions }, func() { s.compactSessions = !s.compactSessions; s.saveSidebarPreferences() }))
					var orders []core.Node
					for _, o := range []struct {
						key   projectSortOrder
						title string
					}{
						{sortByActivity, l.SortActivity()}, {sortNewestCreated, l.SortNewestCreated()}, {sortOldestCreated, l.SortOldestCreated()},
					} {
						choice := sessionFilterChoice(cx, "sort-"+string(o.key), func() string { return o.title }, nil,
							func() bool { s.read(); return s.projectSort == o.key },
							func() { s.projectSort = o.key; s.saveSidebarPreferences() })
						choice.Role, choice.NoCloseOnSelect = core.RoleMenuItemRadio, false
						orders = append(orders, choice)
					}
					children = append(children, sessionFilterSubmenu(cx, "session-sorting", l.SessionSort(), lucide.ArrowUpDown, nil, orders))
				}
				children = append(children, core.Show{When: func() bool { f.read(); return f.count() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.Group{ui.MenuSeparator{}, base.MenuItem{TestID: "reset-session-filters", Label: l.ClearFilters(), NoCloseOnSelect: true,
						Style: sessionFilterMenuRow(cx), StyleFunc: func() core.Style { return pressStyle(cx) },
						OnSelect: func() { *f.sessionFilters = sessionFilters{}; f.changed() }, Children: []core.Node{glyph(cx, lucide.RotateCcw, 16), label(cx, l.ClearFilters(), 13, false)}}}
				}})
				if onSheet {
					// The project picker owns its results scroll. Nesting its editor in
					// another scroller intercepts taps when Android shows the keyboard.
					children = []core.Node{core.Scroll{TestID: "session-filter-scroll", StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .7)} }, Children: children}}
				}
				if section == "all" {
					children = append([]core.Node{s.projectFilterMenu(cx, f)}, children...)
				}
				if onSheet {
					// Menu sheets own their submenu Back stack, so dismiss a downward
					// drag from the handle without consuming scrolling in the choices.
					grip := sheetSwipeHandle(cx, "filter-sheet-handle", func() { open.Set(false) })
					children = append([]core.Node{grip}, children...)
				}
				return core.View{TestID: "session-filter-panel", Style: core.Style{MinWidth: core.Pt(0)}, Children: children}
			})},
		}
	})
}
