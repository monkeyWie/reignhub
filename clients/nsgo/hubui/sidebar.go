package hubui

import (
	"encoding/base64"
	"fmt"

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

// Center a 30-point row action on the 40-point sidebar action column.
const sidebarRowActionRight = sidebarActionInset + (40-30)/2 - 8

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
	return core.Show{When: func() bool { return !s.inlineSidebarHeading(cx) }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Symmetric(4, sidebarActionInset)}, Children: []core.Node{row(s.brand(cx, 18, true), spacer(), core.Show{When: func() bool {
			s.read()
			return !s.api.CanHost() && s.narrowLayout() && s.selected == nil && len(s.accountDevices) > 0
		}, Then: func(cx *core.Scope) core.Node {
			return row(s.compactHistoryButtons(cx), s.restorePreviewButton(cx), s.downloadButton(cx))
		}}, core.Show{When: func() bool { return !s.mobileClient && s.narrowLayout() }, Then: func(cx *core.Scope) core.Node {
			v := labelledIconButton(cx, "close-mobile-sidebar", locales.For(cx).HideSidebar(), lucide.PanelLeftClose, s.closeMobileSidebar).(core.View)
			v.Style.Width, v.Style.Height, v.Style.MinHeight = core.Pt(44), core.Pt(44), core.Pt(44)
			return v
		}})}}
	}}
}
func (s *State) directory(cx *core.Scope) core.Node {
	stamp := core.NewMemo(cx, func() uint64 { s.read(); return s.catalogueVersion })
	rows := core.NewMemoFunc(cx, func() sidebarRows { stamp.Get(); i18n.Language(cx); return core.Untracked(cx, s.directoryRows) }, nil)

	return core.Func(func(cx *core.Scope) core.Node {
		useSidebarTheme(cx)
		return core.View{TestID: "session-sidebar", Style: fill, StyleFunc: func() core.Style { c := palette(cx); return core.Style{Background: c.sidebar, Color: c.foreground} }, Children: []core.Node{
			s.sidebarHeading(cx),
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: sidebarActionGap, Padding: core.Edges{Left: sessionRowInset, Right: sidebarActionInset, Top: 4, Bottom: 4}}, Children: []core.Node{
				searchField{iconInset: sessionRowContentInset, editorInput: editorInput{
					TestID: "session-search", Label: locales.For(cx).SearchSessions(),
					Value: func() string { s.read(); return s.sessionSearch }, OnChange: func(text string) { s.sessionSearch = text; s.filtersChanged() },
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
					return core.Group{s.emptyCatalogue(cx), s.directoryList(cx, "session-list", func() []directoryRow { return rows.Get().browse })}
				}},
				s.workingSection(cx, func() []directoryRow { return rows.Get().working }),
			}},
			core.View{TestID: "sidebar-footer", Style: core.Style{Padding: core.Symmetric(8, 12)}, Children: []core.Node{row(
				s.sidebarMenu(cx), spacer(),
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

func (s *State) directoryList(cx *core.Scope, id string, rows func() []directoryRow) core.Node {
	brake := &listTouchBrake{enabled: !isWeb() && cx.Env().OS() == core.OSAndroid}
	ref := &core.Ref{}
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
			if data.Header {
				row = s.treeHeader(cx, item, brake)
			} else {
				row = s.sessionRow(cx, item, brake)
			}
			if data.Section == "working" {
				return core.View{Style: core.Style{Height: core.Pt(workingRowHeight), JustifyContent: core.JustifyCenter}, Children: []core.Node{row}}
			}
			return core.View{StyleFunc: func() core.Style {
				return core.Style{Padding: core.Edges{Top: choose(item().AfterPins, core.Points(8), 0)}}
			}, Children: []core.Node{row}}
		})
	}}
	return core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), Overflow: core.Hidden}), Children: []core.Node{
		brake.wrap(list), sidebarListEdge(cx, id+"-fade-top", true, top.Get), sidebarListEdge(cx, id+"-fade-bottom", false, bottom.Get),
	}}
}

const workingPreviewCount = 1
const workingRowHeight core.Points = 80

func (s *State) workingSection(cx *core.Scope, rows func() []directoryRow) core.Node {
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
			Style:   core.Style{Height: core.Pt(headingHeight), FlexShrink: 0, Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Left: 14, Right: sessionRowInset + sessionAgentInset(cx)}, Gap: 6, CornerRadius: 7},
			StyleFunc: func() core.Style {
				st := pressStyle(cx)
				st.Hover = nil
				return st
			},
			Children: []core.Node{label(cx, title, 13, true), spacer(), dynamicText(cx, func() string { return fmt.Sprint(count.Get()) }, 12, true),
				core.Icon{TestID: "working-disclosure", SVGFunc: func() *core.SVG {
					if s.workingExpanded.Get() {
						return lucide.ChevronRight()
					}
					return lucide.ChevronDown()
				}, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
			}}
		return core.View{TestID: "working-section", Style: core.Style{MaxHeight: core.Pct(100), MinHeight: core.Pt(0), FlexShrink: 0, Overflow: core.Hidden}, StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(headingHeight + core.Points(len(visible()))*workingRowHeight)}
		}, Children: []core.Node{header, s.directoryList(cx, "working-list", visible)}}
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
	menuOpen, tipOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	actionsHover := core.NewSignal(cx, false)
	tip := tooltipCard(cx, s.groupInfo(cx, item, true))
	tip.Placement = core.PlaceRight
	tip.Open = func() bool {
		s.read()
		return tipOpen.Get() && !menuOpen.Get() && !actionsHover.Get() && s.pinDrag == nil
	}
	tip.OnOpenChange = func(open bool, _ base.Reason) {
		tipOpen.Set(open && !menuOpen.GetUntracked() && !actionsHover.GetUntracked())
	}
	trigger := core.View{TestID: data.ID, Role: core.RoleButton,
		Expanded:  func() bool { s.read(); return !s.collapsed[key] },
		LabelFunc: func() string { return headerLabel() + " · " + locales.For(cx).FilterMatches(fmt.Sprint(item().Count)) },
		OnPress: func(core.PressEvent) {
			brake.action(func() { s.collapsed[key] = !s.collapsed[key]; s.saveSidebarPreferences() })()
		},
		Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexGrow: 1, FlexShrink: 1, Gap: 7, Padding: core.Edges{Top: 7, Bottom: 7, Left: sessionRowContentInset, Right: 36}, MinHeight: core.Pt(34), MinWidth: core.Pt(0), CornerRadius: 7},
		StyleFunc: func() core.Style { return pressStyle(cx) }, Tooltip: tip, Children: []core.Node{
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
			}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: 0}, StyleFunc: func() core.Style {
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
	var row core.Node = trigger
	menu := []core.Node{s.groupInfo(cx, item, false)}
	if data.Kind == "project" {
		children := []core.Node{trigger, status}
		create := func() { project := item(); s.openSessionCreation(&project) }
		menu = append(menu, ui.MenuItem{TestID: "project-create-action", Text: locales.For(cx).NewSession(), Icon: lucide.SquarePen, OnSelect: create})
		children = append(children, core.Show{When: func() bool { return cx.Env().Desktop() }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "actions-" + data.ID, Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(sidebarRowActionRight), JustifyContent: core.JustifyCenter},
				OnMouseEnter: func(core.MouseEvent) { actionsHover.Set(true); tipOpen.Set(false) }, OnMouseLeave: func(core.MouseEvent) { actionsHover.Set(false) },
				StyleFunc: func() core.Style { return contextualAffordance(cx, "directory-group", false) },
				Children:  []core.Node{contextualIconButton(cx, "create-"+data.ID, locales.For(cx).NewSession(), lucide.SquarePen, create)}}
		}})
		row = core.View{Style: core.Style{Group: "directory-group", Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: 7, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
			return core.Style{Hover: &core.Style{Background: palette(cx).muted}}
		}, Children: children}
	} else {
		trigger.Children = append(trigger.Children, status)
		row = trigger
	}
	return core.View{Style: core.Style{Padding: core.Edges{Top: 2, Left: sessionRowInset + core.Points(data.Depth*14), Right: sessionRowInset}}, Children: []core.Node{
		ui.ContextMenu{TestID: "menu-" + data.ID, Open: menuOpen.Get, OnOpenChange: func(open bool, _ base.Reason) {
			menuOpen.Set(open)
			if open {
				tipOpen.Set(false)
			}
		}, Trigger: row, Children: menu},
	}}

}
func (s *State) deviceAgentLine(cx *core.Scope, id, target, agent string, caption core.Text) core.View {
	host := s.hostGlyph(cx, target, 12)
	host.TestID = "platform-" + id
	caption.Style.FlexGrow, caption.Style.FlexShrink, caption.Style.MinWidth = 1, 1, core.Pt(0)
	children := []core.Node{host, caption}
	if agent != "" {
		children = append(children, agentGlyph(cx, agent, 12))
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinWidth: core.Pt(0)}, Children: children}
}

func (s *State) sessionRow(cx *core.Scope, item func() directoryRow, brake *listTouchBrake) core.Node {
	// Construction reads must not subscribe the keyed row boundary to metadata.
	data := core.Untracked(cx, item)
	ss := data.Session
	id := sessionRowID(data.Section, ss)
	ref := &core.Ref{}
	var pan func(core.PanEvent)
	if data.Section == "pinned" {
		pan = s.pinnedPan(cx, ss, ref)
	}
	pin := core.NewMemo(cx, func() bool { s.read(); return s.pinned[sessionIdentity(item().Session)] != 0 })
	selected := func() bool {
		s.read()
		return s.target == str(item().Session, "deviceId") && str(s.selected, "providerId") == str(item().Session, "providerId") && str(s.selected, "id") == str(item().Session, "id")
	}
	menuOpen := core.NewSignal(cx, false)
	actionsHover := core.NewSignal(cx, false)
	tipOpen := core.NewSignal(cx, false)
	tip := s.sessionTooltip(cx, item)
	tip.Open = func() bool {
		s.read()
		return tipOpen.Get() && !menuOpen.Get() && !actionsHover.Get() && s.pinDrag == nil
	}
	tip.OnOpenChange = func(open bool, _ base.Reason) { tipOpen.Set(open && !menuOpen.GetUntracked()) }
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
			return core.Icon{TestID: "pinned-mark-" + id, SVG: lucide.Pin(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), FlexShrink: 0}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
		}}, title,
	}}
	projectName := func() string { return projectDirectory(item().Session).Title }
	projectLine := core.Show{When: showProject, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "project-" + id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5}, StyleFunc: trailingSpace, Children: []core.Node{
			core.Icon{SVG: lucide.FolderClosed(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), FlexShrink: 0}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
			singleLine(cx, projectName, 11, true),
		}}
	}}
	agent := core.NewMemo(cx, func() string { s.read(); return s.sessionAgent(item().Session) })
	metadata := core.Dynamic(func(cx *core.Scope) core.Node {
		theme := *cx.Theme()
		theme.Light.Text = theme.Light.TextMuted
		theme.Dark.Text = theme.Dark.TextMuted
		cx.SetTheme(&theme)
		m := s.deviceAgentLine(cx, id, target, agent.Get(), singleLine(cx, deviceLabel, 11, true))
		m.Style.Padding.Right = sessionAgentInset(cx)
		return m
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
		return name + " · " + deviceLabel() + " · " + s.providerName(target, s.sessionAgent(v.Session)) + " · " + status.Get()
	}, OnPress: func(core.PressEvent) { brake.action(func() { s.selectSession(item().Session) })() }, Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Padding: core.Edges{Top: 9, Bottom: 9, Left: sessionRowContentInset}, Gap: 5, CornerRadius: 9}, StyleFunc: func() core.Style {
		st := pressStyle(cx)
		if data.Section == "pinned" && cx.Env().Desktop() {
			s.read()
			if s.pinDrag != nil && s.pinDrag.source == sessionIdentity(ss) {
				st.Opacity = core.Alpha(.55)
			}
		}
		return st
	}, Tooltip: tip, Children: []core.Node{projectLine, titleLine, metadata}}
	return ui.ContextMenu{TestID: "menu-" + id, Open: menuOpen.Get, OnOpenChange: func(open bool, _ base.Reason) {
		menuOpen.Set(open)
		if open {
			tipOpen.Set(false)
		}
	}, Children: []core.Node{s.pinOrderMenu(cx, item), core.Dynamic(func(cx *core.Scope) core.Node {
		pinned := pin.Get()
		return ui.MenuItem{TestID: "session-pin-action", Text: choose(pinned, locales.For(cx).UnpinSession(), locales.For(cx).PinSession()), Icon: choose(pinned, lucide.PinOff, lucide.Pin), OnSelect: func() { s.togglePinned(item().Session) }}
	}), ui.MenuItem{TestID: "session-remove-action", Text: locales.For(cx).RemoveSession(), Icon: lucide.Archive, Variant: ui.MenuItemDanger, OnSelect: func() { s.requestSessionRemoval(item().Session) }}}, Trigger: core.View{Style: core.Style{Group: "session-row", Direction: core.Row, AlignItems: core.AlignCenter, Margin: core.Symmetric(2, sessionRowInset), CornerRadius: 9, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
		st := core.Style{Padding: core.Edges{Left: core.Points(item().Depth * 14)}, Hover: &core.Style{Background: palette(cx).muted}, FocusWithin: &core.Style{Background: palette(cx).muted}}
		if selected() {
			st.Background = palette(cx).selected
		}
		return st
	}, Children: []core.Node{
		body,
		s.pinnedDropMarker(cx, sessionIdentity(ss)),
		core.Show{When: func() bool { return cx.Env().Desktop() }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "actions-" + id, Style: core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(sidebarRowActionRight), Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: 7},
				OnMouseEnter: func(core.MouseEvent) { actionsHover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { actionsHover.Set(false) },
				StyleFunc: func() core.Style {
					return contextualAffordance(cx, "session-row", false)
				},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						pinned := pin.Get()
						return contextualIconButton(cx, "pin-"+id, choose(pinned, locales.For(cx).UnpinSession(), locales.For(cx).PinSession()), choose(pinned, lucide.PinOff, lucide.Pin), func() { s.togglePinned(item().Session) })
					}),
					contextualIconButton(cx, "remove-"+id, locales.For(cx).RemoveSession(), lucide.Archive, func() { s.requestSessionRemoval(item().Session) }),
				}}
		}},
		s.sessionStatusIndicator(cx, id, item, status.Get, statusRight),
	}}}

}

func sessionRowID(section string, session Object) string {
	return "session-" + section + "-" + base64.RawURLEncoding.EncodeToString([]byte(sessionIdentity(session)))
}
