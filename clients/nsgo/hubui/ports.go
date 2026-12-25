package hubui

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const (
	portSourceMessage  = "message"
	portSourceDevice   = "device"
	portSourceTerminal = "terminal"
	portSourceManual   = "manual"

	portOverflowBreakpoint core.Points = 420
)

type portEntry struct {
	portMapping
	shared bool
}

func portEntryKey(e portEntry) string { return e.device + "\x00" + e.origin }

func portDisplayHost(origin string) string { return strings.TrimPrefix(origin, "http://") }

func portLocalNumber(m *webpreview.Mapping) string {
	if m == nil {
		return ""
	}
	u, err := url.Parse(m.Origin)
	if err != nil {
		return ""
	}
	return u.Port()
}

func portSourceMeta(source string, l locales.Messages) (func() *core.SVG, string) {
	switch source {
	case portSourceMessage, l.PortFromMessage():
		return lucide.MessageSquare, l.PortFromMessage()
	case portSourceDevice, l.PortFromDevice():
		return lucide.Share2, l.PortFromDevice()
	case portSourceTerminal, l.Terminal():
		return lucide.Terminal, l.Terminal()
	case portSourceManual, l.ManualPort():
		return lucide.Cable, l.ManualPort()
	default:
		if source == "" {
			return lucide.Globe, l.PortsLabel()
		}
		return lucide.Globe, source
	}
}

func (s *State) portsDialog(cx *core.Scope) core.Node {
	target := s.target
	l := locales.For(cx)
	local := target == control.LocalTarget
	touch := ui.Touch(cx) || !cx.Env().Desktop() || s.mobileClient || isMobile(cx)
	loading := core.NewSignal(cx, target != "")
	shared := core.NewSignalFunc[[]string](cx, nil, nil)
	// Capture the selected history once when opening the panel. Rendering a
	// streaming message never starts a network request or allocates a mapping.
	var detected []string
	for _, m := range s.messageRows {
		for _, span := range serviceInlines(m.Text) {
			if link, ok := span.(textview.Link); ok {
				u, err := webpreview.Parse(link.URL)
				if err == nil && !slices.Contains(detected, webpreview.Origin(u)) {
					detected = append(detected, webpreview.Origin(u))
				}
			}
			if len(detected) == 32 {
				break
			}
		}
		if len(detected) == 32 {
			break
		}
	}
	loadError := core.NewSignal(cx, "")
	panelCtx, dispose := context.WithCancel(s.ctx)
	cx.Cleanup(dispose)
	refresh := func() {
		if target == "" || panelCtx.Err() != nil {
			return
		}
		loading.Set(true)
		go func() {
			v, err := rpc(panelCtx, s.api, target, "", "", "preview.list", nil)
			s.cx.Post(func() {
				if panelCtx.Err() != nil {
					return
				}
				loading.Set(false)
				if err != nil {
					loadError.Set(s.messages().PortListFailed())
					return
				}
				loadError.Set("")
				var origins []string
				if entries, ok := v.([]any); ok {
					for _, entry := range entries {
						if raw, ok := entry.(string); ok {
							origins = append(origins, raw)
						}
					}
				}
				shared.Set(origins)
			})
		}()
	}
	refresh()
	// A mapped origin takes precedence over shared and detected entries.
	entries := core.NewMemoFunc(cx, func() []portEntry {
		s.read()
		var result []portEntry
		seen := map[string]bool{}
		for _, m := range s.portMappings {
			if m.device == target {
				seen[m.origin] = true
				result = append(result, portEntry{portMapping: m})
			}
		}
		include := func(origins []string, isShared bool, source string) {
			for _, raw := range origins {
				u, err := webpreview.Parse(raw)
				if err != nil {
					continue
				}
				origin := webpreview.Origin(u)
				if !seen[origin] {
					seen[origin] = true
					result = append(result, portEntry{portMapping: portMapping{device: target, origin: origin, source: source}, shared: isShared})
				}
			}
		}
		include(shared.Get(), true, portSourceDevice)
		include(detected, false, portSourceMessage)
		return result
	}, slices.Equal[[]portEntry])
	filterRows := func(active bool) *core.Memo[[]portEntry] {
		return core.NewMemoFunc(cx, func() []portEntry {
			var items []portEntry
			for _, e := range entries.Get() {
				if (e.mapping != nil) == active {
					items = append(items, e)
				}
			}
			return items
		}, slices.Equal[[]portEntry])
	}
	activeRows, availableRows := filterRows(true), filterRows(false)
	unshare := func(origin string) {
		s.call("unshare-port:"+origin, "host.preview.unshare", Object{"url": origin}, func(any) {
			if panelCtx.Err() == nil {
				refresh()
			}
		})
	}
	list := core.View{Style: core.Style{Gap: 12, Padding: core.Symmetric(4, 0)}, Children: []core.Node{
		s.portGroup(cx, l.PortsActive(), activeRows.Get, touch, unshare),
		core.Show{When: func() bool { return len(activeRows.Get()) > 0 && len(availableRows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			if touch {
				return sectionDivider(cx)
			}
			return core.View{Style: core.Style{Padding: core.Symmetric(0, 8)}, Children: []core.Node{sectionDivider(cx)}}
		}},
		s.portGroup(cx, l.PortsAvailable(), availableRows.Get, touch, unshare),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if loading.Get() {
				if len(entries.Get()) > 0 {
					return nil
				}
				return core.View{Style: portPlaceholder, Children: []core.Node{actionSpinner(cx, "ports-loading", l.Ports(), false, 18)}}
			}
			if warning := loadError.Get(); warning != "" {
				return core.View{Style: portPlaceholder, Children: []core.Node{previewFailure(cx, warning, refresh)}}
			}
			if len(entries.Get()) > 0 {
				return nil
			}
			return core.View{Style: portPlaceholder, Children: []core.Node{glyph(cx, lucide.Cable, 22), label(cx, choose(target == "", l.SelectServiceDevice(), l.NoPorts()), 13, true)}}
		}),
	}}
	device := singleLine(cx, func() string { return choose(local, l.LocalDevice(), deviceName(s.device())) }, 12, true)
	deviceInfo := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{s.hostGlyph(cx, target, 14), device}}
	heading := label(cx, l.Ports(), 17, false)
	heading.Style.FontWeight, heading.Style.FlexShrink, heading.Role = core.FontWeightSemibold, core.NoShrink, core.RoleHeader
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.NoShrink}, Children: []core.Node{heading, spacer(), deviceInfo}}
	dialog := ui.Dialog{TestID: "ports-panel", Label: l.Ports(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			s.closeDialog()
		}
	}, Children: []core.Node{list}}
	if touch {
		return modalWithHeader(cx, dialog, header)
	}
	addOpen := core.NewSignal(cx, false)
	var headerActions []core.Node
	if !isWeb() && target != "" {
		addBtn := contextualIconButton(cx, "toggle-add-port", l.AddServicePort(), lucide.Plus, func() { addOpen.Set(!addOpen.GetUntracked()) })
		addBtn.Expanded = addOpen.Get
		addBtn.StyleFunc = func() core.Style {
			st := contextualIconStyle(cx)
			if addOpen.Get() {
				c := palette(cx)
				st.Background, st.Color = c.muted, c.foreground
			}
			return st
		}
		headerActions = append(headerActions, addBtn)
	}
	closeBtn := contextualIconButton(cx, "close-ports", l.CloseDialog(), lucide.X, s.closeDialog)
	headerActions = append(headerActions, closeBtn)
	header.Children = append(header.Children, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, Margin: core.Edges{Right: -6}, FlexShrink: core.NoShrink}, Children: headerActions})
	body := core.Scroll{Style: core.Style{MaxHeight: core.Pt(360), Margin: core.Symmetric(0, -8), FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{list}}
	children := []core.Node{header}
	if !isWeb() && target != "" {
		children = append(children, core.Show{When: addOpen.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 12, FlexShrink: core.NoShrink}, Children: []core.Node{
				s.portForm(cx, panelCtx, target, refresh, func() { addOpen.Set(false) }),
				sectionDivider(cx),
			}}
		}})
	}
	children = append(children, body)
	return base.Dialog{TestID: dialog.TestID, Label: dialog.Label, Open: dialog.Open, OnOpenChange: dialog.OnOpenChange, BackdropStyle: sheetBackdrop,
		PopupStyle:     core.Style{Width: core.Pt(480), MaxWidth: core.Pct(96), MaxHeight: core.Pct(90), Padding: core.All(18), Gap: 12, CornerRadius: 18},
		PopupStyleFunc: func() core.Style { return core.Style{Background: palette(cx).elevated} }, Children: children}
}

var portPlaceholder = core.Style{Height: core.Pt(120), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10}

func (s *State) portGroup(cx *core.Scope, title string, rows func() []portEntry, touch bool, unshare func(string)) core.Node {
	return core.Show{When: func() bool { return len(rows()) > 0 }, Then: func(cx *core.Scope) core.Node {
		caption := label(cx, title, 12, true)
		caption.Style.FontWeight = ui.Medium
		if !touch {
			caption.Style.Padding = core.Edges{Left: 8}
		}
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{caption,
			core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
				core.Each(rows, portEntryKey, func(cx *core.Scope, get func() portEntry, _ func() int) core.Node {
					return s.portRow(cx, get, unshare)
				}),
			}},
		}}
	}}
}

func portMenuSurface(cx *core.Scope) core.Style {
	c := palette(cx)
	border := c.readingText.Faded(.16)
	if cx.Env().IncreaseContrast() {
		border = c.mutedText
	}
	return core.Style{
		UserSelect: core.UserSelectNone, Cursor: core.CursorDefault,
		MinWidth: core.Pt(min(188, cx.Env().Window().Width-16)), MaxWidth: core.Pt(cx.Env().Window().Width - 16),
		Padding: core.All(5), CornerRadius: 12,
		Background: c.elevated, Color: c.foreground,
		BorderWidth: 1, BorderColor: border,
		Shadows: []core.BoxShadow{ui.Shadow(0, 6, 20, 0, ui.Black(choose(cx.Dark(), float32(.45), .16)))},
	}
}

func (s *State) portRow(cx *core.Scope, get func() portEntry, unshare func(string)) core.Node {
	l := locales.For(cx)
	initial := core.Untracked(cx, get)
	touch := ui.Touch(cx) || !cx.Env().Desktop() || s.mobileClient || isMobile(cx)
	overflow := core.NewMemo(cx, func() bool { return touch || cx.Env().Window().Width < portOverflowBreakpoint })
	active := core.NewMemo(cx, func() bool { return get().mapping != nil })
	canUnshare := core.NewMemo(cx, func() bool { e := get(); return e.mapping == nil && e.shared && e.device == control.LocalTarget })
	hasMore := core.NewMemo(cx, func() bool { return active.Get() || canUnshare.Get() })
	opening := core.NewMemo(cx, func() bool { e := get(); return s.actionPending("port:" + e.device + "/" + e.origin) })
	unsharing := core.NewMemo(cx, func() bool { return s.actionPending("unshare-port:" + get().origin) })
	copied := core.NewMemo(cx, func() bool {
		s.read()
		m := get().mapping
		return m != nil && s.copiedValue == m.Origin
	})

	open := func() {
		e := get()
		if u, err := webpreview.Parse(e.origin); err == nil {
			s.openService(e.device, u, "", e.source)
		}
	}
	copyOrigin := func() {
		if m := get().mapping; m != nil {
			s.copy(m.Origin)
		}
	}
	stop := func() {
		m := get().mapping
		if m == nil {
			return
		}
		s.releasePreviewMapping(m)
		m.Close()
		s.portMappings = slices.DeleteFunc(s.portMappings, func(it portMapping) bool { return it.mapping == m })
		s.changed()
	}

	actionSize := core.Points(choose(touch, 44, 30))
	iconButton := func(id string, title func() string, svg func() *core.SVG, action func()) core.View {
		b := contextualIconButtonWithLabel(cx, id, dynamicText(cx, title, 12, false), svg, action)
		if touch {
			b.Tooltip = base.Tooltip{}
			b.Style.Width, b.Style.Height, b.Style.MinHeight, b.Style.Padding = core.Pt(44), core.Pt(44), core.Pt(44), core.All(13)
		}
		return b
	}

	leading := core.Icon{
		SVGFunc: func() *core.SVG {
			return choose(active.Get(), lucide.ArrowRightLeft, lucide.Globe)()
		},
		Style: core.Style{Width: core.Pt(17), Height: core.Pt(17), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			c := palette(cx)
			if active.Get() {
				return core.Style{Color: c.brand}
			}
			return core.Style{Color: c.mutedText}
		},
	}
	host := singleLine(cx, func() string { return portDisplayHost(get().origin) }, 14, false)
	host.Style.FontWeight = ui.Medium
	localPort := core.Show{When: func() bool { return portLocalNumber(get().mapping) != "" }, Then: func(cx *core.Scope) core.Node {
		portNum := singleLine(cx, func() string { return ":" + portLocalNumber(get().mapping) }, 12, true)
		portNum.Style.FlexShrink = core.NoShrink
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 3, FlexShrink: core.NoShrink}, Children: []core.Node{
			core.Icon{SVG: lucide.ArrowRight(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
				return core.Style{Color: palette(cx).mutedText}
			}},
			portNum,
			core.Show{When: func() bool { return overflow.Get() && copied.Get() }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "port-copied", Role: core.RoleStatus, Label: l.CopiedLabel(), Style: core.Style{Margin: core.Edges{Left: 3}, FlexShrink: core.NoShrink}, Children: []core.Node{
					core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13)}, StyleFunc: func() core.Style {
						return core.Style{Color: palette(cx).brand}
					}},
				}}
			}},
		}}
	}}

	rowLabel := func() string {
		e := get()
		_, sourceLabel := portSourceMeta(e.source, l)
		text := portDisplayHost(e.origin) + " · " + sourceLabel
		if port := portLocalNumber(e.mapping); port != "" {
			text += " · " + l.PortLocalLabel() + " " + port
		}
		return text
	}
	main := core.View{
		TestID: "port-row-" + portDisplayHost(initial.origin), Role: core.RoleButton, LabelFunc: rowLabel, Disabled: opening.Get,
		OnPress: func(core.PressEvent) { open() },
		Style:   fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: choose(touch, core.Points(8), 10), MinHeight: core.Pt(choose(touch, core.Points(44), 38)), Padding: core.Edges{Left: choose(touch, core.Points(0), 8), Right: 6, Top: 4, Bottom: 4}, CornerRadius: 9}),
		StyleFunc: func() core.Style {
			if touch {
				return pressStyle(cx)
			}
			return core.Style{Active: &core.Style{Opacity: core.Alpha(.72)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus}}
		},
		Children: []core.Node{leading, host, localPort},
	}
	if !touch {
		main.Tooltip = tooltipCard(cx,
			infoRow(cx, "", func() *core.SVG { svg, _ := portSourceMeta(get().source, l); return svg() }, func() string { _, name := portSourceMeta(get().source, l); return name }, false),
			core.Show{When: active.Get, Then: func(cx *core.Scope) core.Node {
				return infoRow(cx, "", lucide.Link, func() string {
					if m := get().mapping; m != nil {
						return m.Origin
					}
					return ""
				}, false)
			}},
		)
	}

	openID := choose(initial.mapping != nil, "open-port", choose(initial.shared, "open-shared-port", "open-detected-port"))
	openTitle := func() string {
		e := get()
		return choose(e.mapping != nil || e.shared, l.OpenWebService(), l.OpenMessageService())
	}
	openBtn := iconButton(openID, openTitle, lucide.ExternalLink, open)
	openBtn.Disabled, openBtn.Busy = opening.Get, opening.Get
	openGlyph := openBtn.Children[0]
	openBtn.Children = []core.Node{core.Show{When: opening.Get, Then: func(cx *core.Scope) core.Node {
		return s.loadingRing(openID+"-loading", openTitle(), 15)
	}, Else: func(*core.Scope) core.Node { return openGlyph }}}

	secondary := core.Dynamic(func(cx *core.Scope) core.Node {
		if !hasMore.Get() {
			return nil
		}
		if overflow.Get() {
			var items []core.Node
			if active.Get() {
				items = []core.Node{
					contextMenuItem{TestID: "copy-port", Text: l.CopyPreviewOrigin(), Icon: lucide.Copy, OnSelect: copyOrigin},
					ui.MenuSeparator{},
					contextMenuItem{TestID: "stop-port", Text: l.StopForwarding(), Icon: lucide.Power, OnSelect: stop},
				}
			} else if canUnshare.Get() {
				items = []core.Node{
					contextMenuItem{TestID: "unshare-port", Text: l.UnsharePort(), Icon: lucide.X, Disabled: unsharing.Get, OnSelect: func() { unshare(get().origin) }},
				}
			}
			menu := base.Menu{
				TestID:    "port-more",
				LabelFunc: func() string { return portDisplayHost(get().origin) + " · " + l.SwarmMore() },
				Trigger:   glyph(cx, lucide.Ellipsis, 17),
				Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
				Style:          core.Style{Width: core.Pt(actionSize), Height: core.Pt(actionSize), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 8, FlexShrink: core.NoShrink},
				StyleFunc:      func() core.Style { return contextualIconStyle(cx) },
				PopupStyleFunc: func() core.Style { return portMenuSurface(cx) },
				Children:       items,
			}
			if !touch {
				menu.Tooltip = tooltipCard(cx, label(cx, l.SwarmMore(), 12, false))
			}
			return menu
		}
		if active.Get() {
			copyTitle := func() string { return choose(copied.Get(), l.CopiedLabel(), l.CopyPreviewOrigin()) }
			copyBtn := iconButton("copy-port", copyTitle, lucide.Copy, copyOrigin)
			copyBtn.Children = []core.Node{core.Icon{
				SVGFunc: func() *core.SVG { return choose(copied.Get(), lucide.Check, lucide.Copy)() },
				Style:   core.Style{Width: core.Pt(16), Height: core.Pt(16)},
			}}
			copyBtn.StyleFunc = func() core.Style {
				st := contextualIconStyle(cx)
				if copied.Get() {
					st.Color = palette(cx).brand
				}
				return st
			}
			stopBtn := iconButton("stop-port", func() string { return l.StopForwarding() }, lucide.Power, stop)
			return core.Group{copyBtn, stopBtn}
		}
		if canUnshare.Get() {
			unshareBtn := iconButton("unshare-port", func() string { return l.UnsharePort() }, lucide.X, func() { unshare(get().origin) })
			unshareBtn.Disabled, unshareBtn.Busy = unsharing.Get, unsharing.Get
			unshareGlyph := unshareBtn.Children[0]
			unshareBtn.Children = []core.Node{core.Show{When: unsharing.Get, Then: func(cx *core.Scope) core.Node {
				return s.loadingRing("unshare-port-loading", l.UnsharePort(), 15)
			}, Else: func(*core.Scope) core.Node { return unshareGlyph }}}
			return unshareBtn
		}
		return nil
	})

	actions := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: choose(touch, core.Points(0), 2), FlexShrink: core.NoShrink}, Children: []core.Node{openBtn, secondary}}
	rowView := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: choose(touch, core.Points(0), 2), Padding: core.Edges{Right: choose(touch, core.Points(0), 2)}, CornerRadius: 10},
		Children: []core.Node{main, actions},
	}
	if !touch {
		rowView.StyleFunc = func() core.Style {
			highlight := &core.Style{Background: palette(cx).muted}
			return core.Style{Hover: highlight, FocusWithin: highlight}
		}
	}
	return rowView
}

func (s *State) portForm(cx *core.Scope, panelCtx context.Context, target string, refresh, close func()) core.Node {
	l := locales.For(cx)
	local := target == control.LocalTarget
	port, localPort := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	problem := core.NewSignal(cx, "")
	submitting := core.NewSignal(cx, false)
	pending := func() bool {
		if local {
			return s.actionPending("share-port")
		}
		return submitting.Get()
	}
	add := func() {
		if pending() {
			return
		}
		problem.Set("")
		u, err := portInput(port.Get())
		if err != nil {
			problem.Set(err.Error())
			return
		}
		if local {
			s.call("share-port", "host.preview.share", Object{"url": u.String()}, func(any) {
				if panelCtx.Err() == nil {
					port.Set("")
					close()
					refresh()
				}
			})
			return
		}
		submitting.Set(true)
		s.forwardService(target, u, strings.TrimSpace(localPort.Get()), portSourceManual, func(err error) {
			if panelCtx.Err() != nil {
				return
			}
			submitting.Set(false)
			if err != nil {
				problem.Set(err.Error())
				return
			}
			port.Set("")
			localPort.Set("")
			close()
		})
	}
	entry := func(id, title string, val *core.Signal[string], focus bool) core.Node {
		return formInput{TestID: id, Label: title, Placeholder: title, AutoFocus: focus, Disabled: pending, Value: val.Get, OnChange: func(v string) { problem.Set(""); val.Set(v) }, OnSubmit: func(string) { add() }, Style: core.Style{Height: core.Pt(36)}}
	}
	sourcePlaceholder := choose(local, l.LocalPortSharePlaceholder(), l.RemotePortPlaceholder())
	fields := []core.Node{core.View{Style: fill, Children: []core.Node{entry("service-port", sourcePlaceholder, port, true)}}}
	if !local {
		fields = append(fields,
			core.Icon{SVG: lucide.ArrowRight(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
				return core.Style{Color: palette(cx).mutedText}
			}},
			core.View{Style: fill, Children: []core.Node{entry("local-port", l.PortOnController(), localPort, false)}},
		)
	}
	submit := busyButton(cx, "add-port", choose(local, l.SharePort(), l.ForwardPort()), nil, "primary", pending, add)
	actions := row(spacer(), button(cx, "dismiss-add-port", l.CancelRemoval(), nil, "ghost", close), submit)
	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		row(fields...),
		core.Show{When: func() bool { return problem.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			text := dynamicText(cx, problem.Get, 12, false)
			text.TestID, text.Role = "port-form-error", core.RoleStatus
			text.StyleFunc = func() core.Style { return core.Style{Color: ui.ColorsOf(cx).Now().Danger} }
			return text
		}},
		actions,
	}}
}
