package hubui

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const sidebarActionInset core.Points = 12
const sidebarActionGap core.Points = 4
const sidebarActionWidth core.Points = 40

// Center a 30-point row action on the 40-point sidebar action column.
const sidebarRowActionRight = sidebarActionInset + (sidebarActionWidth-30)/2 - 8

const sessionRowInset core.Points = 8
const sessionRowContentInset core.Points = 7

func sessionAgentInset(cx *core.Scope) core.Points {
	return choose(cx.Env().Desktop(), core.Points(sidebarRowActionRight+9), 14)
}

func (s *State) manageDevice(id string) {
	s.deviceMenuTarget = id
	if id == control.LocalTarget {
		s.openDeviceAction("local")
		return
	}
	s.openDeviceAction("device")
}
func (s *State) sidebarHeading(cx *core.Scope) core.Node {
	return core.Show{When: s.narrowLayout, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Symmetric(4, sidebarActionInset)}, Children: []core.Node{row(s.sidebarBrand(cx), spacer(), core.Show{When: func() bool { return !s.mobileClient && s.narrowLayout() }, Then: func(cx *core.Scope) core.Node {
			v := labelledIconButton(cx, "close-mobile-sidebar", locales.For(cx).HideSidebar(), lucide.PanelLeftClose, s.closeMobileSidebar).(core.View)
			v.Style.Width, v.Style.Height, v.Style.MinHeight = core.Pt(44), core.Pt(44), core.Pt(44)
			return v
		}})}}
	}}
}
func (s *State) directory(cx *core.Scope) core.Node {
	stamp := core.NewMemo(cx, func() uint64 { s.read(); return s.catalogueVersion })
	search := &core.Ref{}
	browse, working := new(directoryViewport), new(directoryViewport)
	lastPairing := s.devicePairingVersion
	firstID := ""
	rows := core.NewMemoFunc(cx, func() sidebarRows {
		stamp.Get()
		i18n.Language(cx)
		next := core.Untracked(cx, s.directoryRows)
		if len(next.browse) > 0 {
			// Read the position before the keyed list anchors the old first row.
			first := next.browse[0].ID
			p, mounted := browse.list.ListPosition()
			atTop := p.Index == 0 && p.Offset <= 0
			if mounted && (lastPairing != s.devicePairingVersion || first != firstID && atTop) {
				browse.list.ScrollTo(core.Point{}, false)
			}
			firstID = first
		}
		lastPairing = s.devicePairingVersion
		return next
	}, nil)
	changeSearch := func(text string) {
		searching := strings.TrimSpace(text) != ""
		if searching && strings.TrimSpace(s.sessionSearch) == "" && s.beforeSessionSearch == nil {
			r := rows.GetUntracked()
			s.beforeSessionSearch = &directorySearchPosition{
				browse: browse.position(r.browse), working: working.position(r.working),
			}
		}
		s.sessionSearch = text
		s.filtersChanged()
		if saved := s.beforeSessionSearch; !searching && saved != nil {
			// The search field survives an empty result. Restore after its next layout
			// commits the unfiltered rows and mounts any lists that had disappeared.
			search.Measure(func(_, _ core.Bounds, mounted bool) {
				if !mounted || s.beforeSessionSearch != saved || strings.TrimSpace(s.sessionSearch) != "" {
					return
				}
				r := rows.GetUntracked()
				saved.browse.restore(&browse.list, r.browse)
				saved.working.restore(&working.list, r.working)
				s.beforeSessionSearch = nil
			})
		}
	}

	s.searchDirectory = func(query string) {
		if s.narrowLayout() {
			s.openMobileSidebar()
		} else {
			s.sidebarHidden.Set(false)
		}
		if query != "" {
			changeSearch(query)
		}
		// The command palette must release modal focus before the field can take it.
		s.cx.Post(func() {
			search.Measure(func(_, _ core.Bounds, mounted bool) {
				if mounted && s.dialog.GetUntracked() == "" {
					search.Focus()
					search.SetSelection(0, len(utf16.Encode([]rune(s.sessionSearch))))
				}
			})
		})
	}

	return core.Func(func(cx *core.Scope) core.Node {
		useSidebarTheme(cx)
		return core.View{TestID: "session-sidebar", Style: fill, StyleFunc: func() core.Style { c := palette(cx); return core.Style{Background: c.sidebar, Color: c.foreground} }, Children: []core.Node{
			s.sidebarHeading(cx),
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: sidebarActionGap, Padding: core.Edges{Left: sessionRowInset, Right: sidebarActionInset, Top: 4, Bottom: 4}}, Children: []core.Node{
				searchField{iconInset: sessionRowContentInset, busy: func() bool { s.read(); return s.promptSearch.loading }, busyLabel: locales.For(cx).PromptSearching(), editorInput: editorInput{
					TestID: "session-search", Label: locales.For(cx).SearchSessions(), Ref: search,
					Value: func() string { s.read(); return s.sessionSearch }, OnChange: changeSearch,
				}},
				sidebarIconButton(cx, "new-session", locales.For(cx).NewSession(), lucide.SquarePen, func() { s.openSessionCreation(nil) }),
				s.sessionFiltersButton(cx),
			}},
			core.View{TestID: "sidebar-session-area", Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), Overflow: core.Hidden}), Children: []core.Node{
				core.Show{When: func() bool { return rows.Get().emptyID != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						result := rows.Get()
						return emptySearchResults(cx, result.emptyID, result.emptyMessage)
					})
				}, Else: func(cx *core.Scope) core.Node {
					return core.Show{When: func() bool {
						r := rows.Get()
						return len(r.browse) == 0 && len(r.working) == 0 && !s.promptSearch.loading
					}, Then: s.emptyCatalogue, Else: func(cx *core.Scope) core.Node {
						return s.directoryList(cx, "session-list", browse, func() []directoryRow { return rows.Get().browse })
					}}
				}},
				s.workingSection(cx, working, func() []directoryRow { return rows.Get().working }),
			}},
			core.View{TestID: "sidebar-footer", Style: core.Style{Padding: core.Symmetric(8, 12)}, Children: []core.Node{row(
				s.sidebarMenu(cx), spacer(), s.usageButton(cx),
				sidebarIconButton(cx, "remote-devices", locales.For(cx).RemoteAccess(), lucide.MonitorSmartphone, func() { s.dialog.Set("devices") }),
			)}},
		}}
	})
}

func sidebarListEdge(cx *core.Scope, id string, top bool, height func() core.Points) core.Node {
	style := core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0)}
	angle := float32(0)
	if top {
		style.Top = core.Pt(0)
		angle = 180
	} else {
		style.Bottom = core.Pt(0)
	}
	return core.View{TestID: id, PointerEvents: core.PointerEventsNone, Style: style, StyleFunc: func() core.Style {
		bg := palette(cx).sidebar
		return core.Style{Height: core.Pt(height()), Gradients: []core.Gradient{core.LinearGradient(angle, bg, bg.Faded(0))}}
	}}
}

type directorySearchPosition struct {
	browse, working directoryRowPosition
}

type directoryRowPosition struct {
	id string
	core.ListPosition
}

type directoryViewport struct {
	list  core.Ref
	cells map[string]*core.Ref
}

func (v *directoryViewport) position(rows []directoryRow) directoryRowPosition {
	p, ok := v.list.ListPosition()
	if !ok || p.Index >= len(rows) {
		return directoryRowPosition{}
	}
	// Anchor the next row's visible top when the first row is clipped. Its
	// predecessor may have only an estimated height when the list is rebuilt.
	if cell := v.cells[rows[p.Index].ID]; cell != nil && p.Offset > 0 && p.Index+1 < len(rows) {
		if b, ok := cell.Frame(); ok && b.Size.Height > p.Offset {
			p.Index++
			p.Offset -= b.Size.Height
		}
	}
	return directoryRowPosition{rows[p.Index].ID, p}
}

func (p directoryRowPosition) restore(ref *core.Ref, rows []directoryRow) {
	if p.id == "" || len(rows) == 0 {
		return
	}
	for i, row := range rows {
		if row.ID == p.id {
			ref.ScrollToIndexAt(i, 0, -p.Offset, false)
			return
		}
	}
	// If the original row disappeared, return to its former place in the list.
	ref.ScrollToIndex(min(p.Index, len(rows)-1), false)
}

func (s *State) directoryList(cx *core.Scope, id string, viewport *directoryViewport, rows func() []directoryRow) core.Node {
	brake := &listTouchBrake{enabled: !isWeb() && cx.Env().OS() == core.OSAndroid}
	ref := &viewport.list
	cells := make(map[string]*core.Ref)
	viewport.cells = cells
	top, bottom := core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, core.Points(0))
	cx.WatchScroll(func() *core.Ref { return ref }, func(e core.ScrollEvent) {
		limit := min(12, e.Size.Height/2)
		room := max(0, e.ContentSize.Height-e.Size.Height)
		offset := min(room, max(0, e.Offset.Y))
		top.Set(min(limit, offset))
		bottom.Set(min(limit, room-offset))
	})
	list := core.List{Ref: ref, TestID: id, Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}), Count: func() int { return len(rows()) }, Key: func(i int) any { return rows()[i].ID }, EstimatedSize: 62, Row: func(cx *core.Scope, r core.ListRow) core.Node {
		item := func() directoryRow {
			v := rows()
			i := r.Index()
			if i >= 0 && i < len(v) {
				return v[i]
			}
			return directoryRow{}
		}
		key := core.NewMemo(cx, func() string { return item().ID })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			key.Get()
			data := core.Untracked(cx, item)
			var row core.Node
			if data.Section == "prompt" && data.Prompt == nil {
				row = s.promptStatusRow(cx, item, brake)
			} else if data.Header {
				row = s.treeHeader(cx, item, brake)
			} else {
				row = s.sessionRow(cx, item, brake)
			}
			cell := core.View{Ref: &core.Ref{}, Children: []core.Node{row}}
			cells[data.ID] = cell.Ref
			cx.Cleanup(func() { delete(cells, data.ID) })
			if data.Section == "working" {
				cell.Style = core.Style{Height: core.Pt(workingRowHeight), JustifyContent: core.JustifyCenter}
			} else {
				cell.StyleFunc = func() core.Style {
					return core.Style{Padding: core.Edges{Top: choose(item().AfterPins, core.Points(8), 0)}}
				}
			}
			return cell
		})
	}}
	return core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), Overflow: core.Hidden}), Children: []core.Node{
		brake.wrap(list), sidebarListEdge(cx, id+"-fade-top", true, top.Get), sidebarListEdge(cx, id+"-fade-bottom", false, bottom.Get),
	}}
}

const workingPreviewCount = 1
const workingRowHeight core.Points = 80

func sidebarDisclosure(cx *core.Scope, id string, expanded, failed func() bool) core.Icon {
	return core.Icon{TestID: id, SVGFunc: func() *core.SVG {
		if failed != nil && failed() {
			return lucide.RotateCw()
		}
		if expanded() {
			return lucide.ChevronRight()
		}
		return lucide.ChevronDown()
	}, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
}

func (s *State) workingSection(cx *core.Scope, ref *directoryViewport, rows func() []directoryRow) core.Node {
	count := core.NewMemo(cx, func() int { return len(rows()) })
	return core.Show{When: func() bool { return count.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
		visible := func() []directoryRow {
			list := rows()
			if s.workingExpanded.Get() {
				return list
			}
			return list[:min(workingPreviewCount, len(list))]
		}
		const headingHeight core.Points = 40
		title := locales.For(cx).WorkingSessions()
		header := core.View{TestID: "section:working", LabelFunc: func() string { return fmt.Sprintf("%s · %d", title, count.Get()) },
			Role: core.RoleButton, Expanded: s.workingExpanded.Get,
			OnPress: func(core.PressEvent) { s.workingExpanded.Set(!s.workingExpanded.GetUntracked()) },
			Style:   core.Style{Height: core.Pt(headingHeight), FlexShrink: core.Shrink(0), Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Left: 14, Right: sessionRowInset + sessionAgentInset(cx)}, Gap: 6, CornerRadius: 7},
			StyleFunc: func() core.Style {
				st := pressStyle(cx)
				st.Hover = nil
				return st
			},
			Children: []core.Node{label(cx, title, 13, true), spacer(), dynamicText(cx, func() string { return fmt.Sprint(count.Get()) }, 12, true),
				sidebarDisclosure(cx, "working-disclosure", s.workingExpanded.Get, nil),
			}}
		return core.View{TestID: "working-section", Style: core.Style{MaxHeight: core.Pct(100), MinHeight: core.Pt(0), FlexShrink: core.Shrink(0), Overflow: core.Hidden}, StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(headingHeight + core.Points(len(visible()))*workingRowHeight)}
		}, Children: []core.Node{header, s.directoryList(cx, "working-list", ref, visible)}}
	}}
}

func (s *State) treeHeader(cx *core.Scope, item func() directoryRow, brake *listTouchBrake) core.Node {
	// Construction reads must not subscribe the keyed row boundary to metadata.
	data := core.Untracked(cx, item)
	key := data.Group
	unread := func() bool { s.read(); return s.collapsed[key] && item().Unread }
	headerLabel := func() string {
		title := item().Title
		if unread() {
			title += " · " + locales.For(cx).SessionCompletedUnread()
		}
		return title
	}
	unreadIndicator := func() core.Node {
		return core.Show{When: unread, Then: func(cx *core.Scope) core.Node {
			return unreadDot(cx, data.ID, locales.For(cx).SessionCompletedUnread())
		}}
	}
	menuOpen := core.NewSignal(cx, false)
	closeTip := func() {}
	actionsHover := core.NewSignal(cx, false)
	trigger := core.View{TestID: data.ID, Role: core.RoleButton,
		Expanded:  func() bool { s.read(); return !s.collapsed[key] },
		LabelFunc: func() string { return headerLabel() + " · " + locales.For(cx).FilterMatches(fmt.Sprint(item().Count)) },
		OnPress: func(core.PressEvent) {
			if menuOpen.GetUntracked() {
				return
			}
			brake.action(func() { s.collapsed[key] = !s.collapsed[key]; s.saveSidebarPreferences() })()
		},
		Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexGrow: 1, FlexShrink: core.Shrink(1), Gap: 7, Padding: core.Edges{Top: 7, Bottom: 7, Left: sessionRowContentInset, Right: 36}, MinHeight: core.Pt(34), MinWidth: core.Pt(0), CornerRadius: 7},
		StyleFunc: func() core.Style { return pressStyle(cx) }, Children: []core.Node{
			core.Icon{TestID: data.ID + "-icon", SVGFunc: func() *core.SVG {
				s.read()
				switch data.Kind {
				case "device":
					return s.hostIcon(cx, data.Target)
				case "agent":
					return agentIcon(data.Provider)
				default:
					if s.collapsed[key] {
						return lucide.FolderClosed()
					}
					return lucide.FolderOpen()
				}
			}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
				return core.Style{Color: palette(cx).foreground}
			}},
			singleLine(cx, func() string { return item().Title }, 12, true),
		}}
	status := core.View{PointerEvents: core.PointerEventsNone, Style: core.Style{Position: core.Absolute, Right: core.Pt(choose(cx.Env().Desktop(), sidebarRowActionRight, 2)), Top: core.Pt(0), Bottom: core.Pt(0), Width: core.Pt(30), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, StyleFunc: func() core.Style {
		if data.Kind == "project" && cx.Env().Desktop() {
			hidden := &core.Style{Opacity: core.Alpha(0), PointerEvents: core.PointerEventsNone}
			return core.Style{GroupStyle: &core.GroupStyle{Name: "directory-group", Hover: hidden, FocusWithin: hidden}}
		}
		return core.Style{}
	}, Children: []core.Node{unreadIndicator()}}
	var header core.Node = trigger
	var menu []core.Node
	if cx.Env().Desktop() {
		tip := detailsHoverCard(cx, trigger, s.groupInfo(cx, item))
		isOpen, change := tip.Open, tip.OnOpenChange
		closeTip = func() { change(false, base.ReasonHover) }
		tip.Open = func() bool {
			s.read()
			return isOpen() && !menuOpen.Get() && !actionsHover.Get() && s.pinDrag == nil
		}
		tip.OnOpenChange = func(open bool, reason base.Reason) {
			change(open && !menuOpen.GetUntracked() && !actionsHover.GetUntracked(), reason)
		}
		header = core.View{Style: fill, Children: []core.Node{tip}}
	}
	if !cx.Env().Desktop() || data.Kind != "project" {
		menu = append(menu, s.groupInfo(cx, item))
	}
	var row core.Node = header
	if data.Kind == "project" {
		children := []core.Node{header, status}
		create := func() { project := item(); s.openSessionCreation(&project) }
		menu = append(menu, contextMenuItem{TestID: "project-create-action", Text: locales.For(cx).NewSession(), Icon: lucide.SquarePen, OnSelect: create})
		children = append(children, core.Show{When: func() bool { return cx.Env().Desktop() }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "actions-" + data.ID, Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(sidebarRowActionRight), JustifyContent: core.JustifyCenter},
				OnMouseEnter: func(core.MouseEvent) { actionsHover.Set(true); closeTip() }, OnMouseLeave: func(core.MouseEvent) { actionsHover.Set(false) },
				StyleFunc: func() core.Style { return contextualAffordance(cx, "directory-group", false) },
				Children:  []core.Node{contextualIconButton(cx, "create-"+data.ID, locales.For(cx).NewSession(), lucide.SquarePen, create)}}
		}})
		row = core.View{Style: core.Style{Group: "directory-group", Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: 7, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
			return core.Style{Hover: &core.Style{Background: palette(cx).muted}}
		}, Children: children}
	} else {
		row = core.View{Style: core.Style{Direction: core.Row, MinWidth: core.Pt(0)}, Children: []core.Node{header, status}}
	}
	return core.View{Style: core.Style{Padding: core.Edges{Top: 2, Left: sessionRowInset + core.Points(data.Depth*14), Right: sessionRowInset}}, Children: []core.Node{
		contextMenu{TestID: "menu-" + data.ID, Open: menuOpen, OnOpen: closeTip, Trigger: row, Children: menu},
	}}

}
func (s *State) deviceAgentLine(cx *core.Scope, id, target, agent string, caption core.Text) core.View {
	host := s.hostGlyph(cx, target, 12)
	host.TestID = "platform-" + id
	caption.Style.FlexGrow, caption.Style.FlexShrink, caption.Style.MinWidth = 1, core.Shrink(1), core.Pt(0)
	children := []core.Node{host, caption}
	if agent != "" {
		children = append(children, agentGlyph(cx, agent, 12))
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinWidth: core.Pt(0)}, Children: children}
}

func projectCardHeading(cx *core.Scope, id string, projectName func() string, margins func() core.Style) core.Node {
	return core.View{TestID: "project-" + id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5}, StyleFunc: margins, Children: []core.Node{
		core.Icon{SVG: lucide.FolderClosed(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
		singleLine(cx, projectName, 11, true),
	}}
}

func (s *State) sessionRow(cx *core.Scope, item func() directoryRow, brake *listTouchBrake) core.Node {
	// Construction reads must not subscribe the keyed row boundary to metadata.
	data := core.Untracked(cx, item)
	ss := data.Session
	id := sessionRowID(data.Section, ss)
	if data.Prompt != nil {
		id = data.ID
	}
	ref := &core.Ref{}
	var pan func(core.PanEvent)
	if data.Section == "pinned" {
		pan = s.pinnedPan(cx, ss, ref)
	}
	pin := core.NewMemo(cx, func() bool { s.read(); return s.pinned[sessionIdentity(item().Session)] != 0 })
	selected := func() bool {
		if data.Prompt != nil {
			return false
		}
		s.read()
		return s.target == str(item().Session, "deviceId") && str(s.selected, "providerId") == str(item().Session, "providerId") && str(s.selected, "id") == str(item().Session, "id")
	}
	menuOpen := core.NewSignal(cx, false)
	actionsHover := core.NewSignal(cx, false)
	closeTip := func() {}
	target := str(ss, "deviceId")
	deviceLabel := func() string {
		s.read()
		return s.environmentName(target)
	}
	title := singleLine(cx, func() string {
		if v := item().Title; v != "" {
			return v
		}
		return locales.For(cx).UnnamedSession()
	}, 13, false)
	status := core.NewMemo(cx, func() string { s.read(); return s.sessionStatusLabel(item().Session) })
	statusRight := choose(cx.Env().Desktop(), sidebarRowActionRight+7, 12)
	showProject := func() bool { return item().Depth == 0 }
	trailingSpace := func() core.Style {
		st := core.Style{Margin: core.Edges{Right: 7}}
		if h := item().Prompt; h != nil && h.Matches > 1 {
			st.Margin.Right = 62
			if status.Get() != "" {
				st.Margin.Right += 22
			}
			if cx.Env().Desktop() {
				hover := &core.Style{Margin: core.Edges{Right: 126}}
				st.GroupStyle = &core.GroupStyle{Name: "session-row", Hover: hover, FocusWithin: hover}
			}
			return st
		}
		if status.Get() != "" {
			st.Margin.Right = statusRight + 20
		}
		if cx.Env().Desktop() {
			actions := &core.Style{Margin: core.Edges{Right: sidebarRowActionRight + 2*30 + 4}}
			st.GroupStyle = &core.GroupStyle{Name: "session-row", Hover: actions, FocusWithin: actions}
		}
		return st
	}
	title.Style.FlexGrow = 1
	title.StyleFunc = func() core.Style {
		return core.Style{Color: choose(selected(), palette(cx).readingText, palette(cx).foreground)}
	}
	titleLine := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
		if showProject() {
			return core.Style{Margin: core.Edges{Right: 7}}
		}
		return trailingSpace()
	}, Children: []core.Node{
		core.Show{When: pin.Get, Then: func(cx *core.Scope) core.Node {
			return core.Icon{TestID: "pinned-mark-" + id, SVG: lucide.Pin(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
		}}, title,
	}}
	projectName := func() string { return projectDirectory(item().Session).Title }
	projectLine := core.Show{When: showProject, Then: func(cx *core.Scope) core.Node {
		return projectCardHeading(cx, id, projectName, trailingSpace)
	}}
	agent := core.NewMemo(cx, func() string { s.read(); return s.sessionAgent(item().Session) })
	metadata := core.Dynamic(func(cx *core.Scope) core.Node {
		deriveTheme(cx, func(theme *core.Theme) {
			theme.Light.Text = theme.Light.TextMuted
			theme.Dark.Text = theme.Dark.TextMuted
		})
		m := s.deviceAgentLine(cx, id, target, agent.Get(), singleLine(cx, deviceLabel, 11, true))
		m.Style.Padding.Right = sessionAgentInset(cx)
		return m
	})
	multi := func() bool { h := item().Prompt; return h != nil && h.Matches > 1 }
	if data.Kind == "prompt-detail" {
		return core.View{TestID: id, Role: core.RoleButton, LabelFunc: func() string {
			if h := item().Prompt; h != nil {
				return h.Preview
			}
			return ""
		}, OnPress: func(core.PressEvent) { brake.action(func() { s.choosePrompt(item()) })() }, Style: core.Style{Padding: core.Edges{Left: sessionRowInset + sessionRowContentInset, Right: sessionRowInset, Top: 6, Bottom: 6}, Gap: 6, JustifyContent: core.JustifyCenter, MinHeight: core.Pt(choose(ui.Touch(cx), core.Points(44), 32))}, StyleFunc: func() core.Style { return core.Style{FocusVisible: pressStyle(cx).FocusVisible} }, Children: []core.Node{
			s.promptPreview(cx, id, item, nil), core.Show{When: func() bool { return item().Count == 1 }, Then: func(cx *core.Scope) core.Node { return metadata }},
		}}
	}
	lines := []core.Node{projectLine, titleLine}
	if data.Prompt != nil {
		lines = append(lines, s.promptPreview(cx, id, item, actionsHover.Set), core.Show{When: func() bool { return item().Count == 1 }, Then: func(cx *core.Scope) core.Node { return metadata }})
	} else {
		lines = append(lines, metadata)
	}
	open := brake.action(func() {
		// ContextMenu observes a hold without consuming the row's release.
		// Selecting the session here would dismiss the drawer and its menu.
		if menuOpen.GetUntracked() {
			return
		}
		row := item()
		if row.Session == nil {
			return
		}
		if row.Prompt != nil {
			s.choosePrompt(row)
		} else {
			s.selectSession(row.Session)
		}
	})
	body := core.View{TestID: id, Ref: ref, OnPan: pan, PanActivation: core.PanActivation{ActiveOffsetY: 7, FailOffsetX: 50}, Role: core.RoleButton, LabelFunc: func() string {
		v := item()
		name := v.Title
		if showProject() {
			name += " · " + projectName()
		}
		if pin.Get() {
			name += " · " + locales.For(cx).PinnedSessions()
		}
		if v.Prompt != nil {
			name += " · " + v.Prompt.Preview
		}
		return name + " · " + deviceLabel() + " · " + s.providerName(target, s.sessionAgent(v.Session)) + " · " + status.Get()
	}, OnPress: func(core.PressEvent) { open() }, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Padding: core.Edges{Top: 9, Bottom: 9, Left: sessionRowContentInset}, Gap: 5, CornerRadius: 9}, StyleFunc: func() core.Style {
		st := pressStyle(cx)
		if data.Prompt != nil {
			st.Hover = nil
			st.Active = nil
		}
		if data.Section == "pinned" && cx.Env().Desktop() {
			s.read()
			if s.pinDrag != nil && s.pinDrag.source == sessionIdentity(ss) {
				st.Opacity = core.Alpha(.55)
			}
		}
		return st
	}, Children: lines}
	var content core.Node = body
	if cx.Env().Desktop() {
		tip := detailsHoverCard(cx, body, s.sessionInfo(cx, item))
		isOpen, change := tip.Open, tip.OnOpenChange
		closeTip = func() { change(false, base.ReasonHover) }
		tip.Open = func() bool {
			s.read()
			return isOpen() && !menuOpen.Get() && !actionsHover.Get() && s.pinDrag == nil
		}
		tip.OnOpenChange = func(open bool, reason base.Reason) { change(open && !menuOpen.GetUntracked(), reason) }
		content = core.View{Style: fill, Children: []core.Node{tip}}
	}
	menu := contextMenu{TestID: "menu-" + id, Open: menuOpen, OnOpen: closeTip,
		Children: s.sessionMenuItems(cx, item, pin), Trigger: core.View{Style: core.Style{Group: "session-row", Direction: core.Row, AlignItems: core.AlignCenter, Margin: core.Symmetric(2, sessionRowInset), CornerRadius: 9, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
			st := core.Style{Padding: core.Edges{Left: core.Points(item().Depth * 14)}, Hover: &core.Style{Background: palette(cx).muted}, FocusWithin: &core.Style{Background: palette(cx).muted}}
			if data.Prompt != nil {
				st.Hover = nil
				st.FocusWithin = nil
				return st
			}
			if selected() {
				st.Background = palette(cx).selected
			}
			return st
		}, Children: []core.Node{
			content,
			s.pinnedDropMarker(cx, sessionIdentity(ss)),
			core.Show{When: func() bool { return cx.Env().Desktop() }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "actions-" + id, Style: core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(sidebarRowActionRight), Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: 7},
					OnMouseEnter: func(core.MouseEvent) { actionsHover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { actionsHover.Set(false) },
					StyleFunc: func() core.Style {
						st := contextualAffordance(cx, "session-row", false)
						if multi() {
							st.Right = core.Pt(sidebarRowActionRight + 52)
						}
						return st
					},
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							pinned := pin.Get()
							return contextualIconButton(cx, "pin-"+id, choose(pinned, locales.For(cx).UnpinSession(), locales.For(cx).PinSession()), choose(pinned, lucide.PinOff, lucide.Pin), func() { s.togglePinned(item().Session) })
						}),
						contextualIconButton(cx, "remove-"+id, locales.For(cx).RemoveSession(), lucide.Archive, func() { s.requestSessionRemoval(item().Session) }),
					}}
			}},
			core.Show{When: multi, Then: func(cx *core.Scope) core.Node { return s.promptDisclosure(cx, id, item, brake) }},
			core.Show{When: multi, Then: func(cx *core.Scope) core.Node {
				return s.sessionStatusIndicator(cx, id, item, status.Get, statusRight+52)
			}, Else: func(cx *core.Scope) core.Node { return s.sessionStatusIndicator(cx, id, item, status.Get, statusRight) }},
		}}}
	return menu
}

func sessionRowID(section string, session Object) string {
	return "session-" + section + "-" + base64.RawURLEncoding.EncodeToString([]byte(sessionIdentity(session)))
}
