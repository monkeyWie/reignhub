package hubui

import (
	"strconv"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) deviceDialog(cx *core.Scope, id string, d ui.Dialog, close func()) core.Node {
	msgs := locales.For(cx)
	name := func() string { s.read(); return s.environmentName(id) }
	title := core.Text{ContentFunc: name, Role: core.RoleHeader, MaxLines: 2, Style: ui.TypeTitle}
	status := dynamicText(cx, func() string {
		s.read()
		switch {
		case s.connectionReady(id):
			path := connectivity.PathLabel(str(s.networkDevice(id), "path"))
			if path != "" {
				return msgs.DeviceConnected() + " · " + path
			}
			return msgs.DeviceConnected()
		case s.deviceOffline(id):
			return msgs.DeviceOffline()
		case s.connectionRecovering(id):
			return msgs.AgentConnecting()
		default:
			return msgs.DeviceDisconnected()
		}
	}, 12, true)
	status.TestID = "device-summary-status"
	icon := core.View{Style: core.Style{Width: core.Pt(42), Height: core.Pt(42), FlexShrink: core.Shrink(0), CornerRadius: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{s.hostGlyph(cx, id, 22)}}
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12}, Children: []core.Node{
		icon, core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{title, status}},
	}}
	if !ui.Touch(cx) {
		header.Children = append(header.Children, dialogCloseButton(cx, d.TestID+"-close", close))
	}

	row := func(v core.View) core.View {
		v.Style.JustifyContent = core.JustifyStart
		v.Style.Gap, v.Style.MinHeight = 12, core.Pt(44)
		return v
	}
	details := row(button(cx, "device-details", msgs.DeviceConnectionDetails(), lucide.Activity, "ghost", func() {
		s.connectionDetailTarget = id
		s.dialog.Set("connection-status")
	}).(core.View))
	details.Children = append(details.Children, spacer(), glyph(cx, lucide.ChevronRight, 15))
	key := "disconnect:" + id
	disconnecting := func() bool { return s.actionPending(key) }
	connected := core.NewMemo(cx, func() bool { s.read(); return s.connectionReady(id) })
	action := core.Show{When: connected.Get, Then: func(cx *core.Scope) core.Node {
		return row(busyButton(cx, "disconnect-device", msgs.DisconnectDevice(), lucide.Unplug, "ghost", disconnecting, func() {
			s.call(key, "client.disconnect", Object{"id": id}, func(any) { s.cancelTargetCatalogue(id); close() })
		}).(core.View))
	}, Else: func(cx *core.Scope) core.Node {
		v := row(button(cx, "reconnect-device", msgs.ConnectDevice(), lucide.Plug, "ghost", func() {
			s.connectSavedDevice(id)
			close()
		}).(core.View))
		v.Disabled = func() bool { s.read(); return s.connection(id).reconnecting || s.deviceOffline(id) || disconnecting() }
		return v
	}}
	remove := row(button(cx, "forget-device", msgs.RemoveDevice(), lucide.Trash, "ghost", func() { s.dialog.Set("forget") }).(core.View))
	remove.Disabled = disconnecting
	remove.StyleFunc = func() core.Style { return pressStyle(cx).Merge(core.Style{Color: ui.ColorsOf(cx).Now().Danger}) }
	line := core.View{Style: core.Style{Height: core.Pt(1), Margin: core.Symmetric(4, 12)}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} }}
	relay := s.routeModeSwitch(cx, id, nil)
	d.LabelFunc = name
	d.Style.Width = core.Pt(368)
	d.Children = []core.Node{core.View{Style: core.Style{Gap: 2}, Children: []core.Node{details, s.defaultHostButton(cx, id), core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{label(cx, relay.Label, 13, false), spacer(), relay}}, action, row(s.deviceCacheButton(cx, id)), line, remove}}}
	return modalWithHeader(cx, d, header)
}

func (s *State) deviceCacheButton(cx *core.Scope, id string) core.View {
	return button(cx, "device-manage-cache", locales.ManageCache(cx), lucide.HardDrive, "ghost", func() {
		s.dialog.Set("clear-cache:" + id)
	}).(core.View)
}

// Device actions can also be reached from the workspace overview.
func (s *State) openDeviceAction(kind string) {
	if s.dialog.GetUntracked() == "devices" {
		s.dialogReturn = "devices"
	}
	s.dialog.Set(kind)
}

func (s *State) devicesDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	l := locales.For(cx)
	d.Label = l.RemoteAccess()
	d.Style.Width = core.Pt(620)
	var headerActions []core.Node
	var sections []core.Node
	if s.api.CanHost() {
		sections = append(sections, s.devicePairingSection(cx), sectionDivider(cx))
	}

	login := core.Show{When: func() bool { s.read(); return !flag(s.accountStatus, "linked") }, Then: func(cx *core.Scope) core.Node {
		return devicePanelAction(cx, "devices-login", l.SignInForDevices(), lucide.UserRound, func() { s.openDeviceAction("account") })
	}}
	actions := []core.Node{devicePanelAction(cx, "connect-device", l.ConnectWithPairingCode(), lucide.Plus, func() { s.scanned = nil; s.openDeviceAction("connect") })}
	if isMobile(cx) {
		actions = append(actions, devicePanelAction(cx, "scan-qr", l.ScanToConnect(), lucide.ScanLine, func() { s.scanned = nil; s.openDeviceAction("scan") }))
	}
	actionRow := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2}, Children: append(actions, login)}
	var listHeader []core.Node
	phoneList := ui.Touch(cx) && !s.api.CanHost()
	if phoneList {
		headerActions = []core.Node{actionRow}
	} else {
		listHeader = []core.Node{row(label(cx, l.ControlList(), 16, false), spacer(), actionRow)}
	}
	header := dialogHeader(cx, "dialog-devices-close", d.Label, close, headerActions...)
	remotes := core.NewMemoFunc(cx, func() []Object {
		s.read()
		var devices []Object
		for _, d := range s.devices {
			if str(d, "id") != control.LocalTarget && !flag(d, "local") {
				devices = append(devices, d)
			}
		}
		return s.preferredFirst(devices)
	}, nil)
	list := core.View{TestID: "device-control-list", Style: core.Style{Gap: 2, MinWidth: core.Pt(0)}, Children: append(listHeader,
		core.Show{When: func() bool { return len(remotes.Get()) == 0 }, Then: devicePanelEmpty},
		core.Each(remotes.Get, func(d Object) string { return str(d, "id") }, func(cx *core.Scope, d func() Object, _ func() int) core.Node {
			id := str(d(), "id")
			name := func() string { return deviceName(d()) }
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: sidebarActionGap}, Children: []core.Node{
				core.View{TestID: "device-" + id, Role: core.RoleButton, LabelFunc: name, OnPress: func(core.PressEvent) { s.manageDevice(id) }, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinHeight: core.Pt(44), Padding: core.Symmetric(8, 8), CornerRadius: 8}, StyleFunc: func() core.Style { return pressStyle(cx) }, Children: []core.Node{
					s.hostGlyph(cx, id, 16), singleLine(cx, name, 13, false), s.defaultHostBadge(cx, id), spacer(), dynamicText(cx, func() string {
						s.read()
						if flag(d(), "connected") || s.connectionRecovering(id) {
							return ""
						}
						return s.deviceListStatus(d())
					}, 11, true),
				}}, s.connectionIndicator(cx, func() string { return id }, "sidebar-"),
			}}
		}),
	)}
	if phoneList {
		list.StyleFunc = func() core.Style {
			s.read()
			if len(s.retiredDevices) > 0 {
				return core.Style{}
			}
			return core.Style{MinHeight: core.Pt(min(120, cx.Env().Window().Height*.18))}
		}
	}
	sections = append(sections, list, s.retiredDeviceSection(cx))
	body := core.View{Style: core.Style{Gap: 16, MinWidth: core.Pt(0)}, Children: sections}
	d.Children = []core.Node{body}
	if !ui.Touch(cx) {
		d.Children = []core.Node{core.Scroll{TestID: "device-panel-list", StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(max(44, min(620, cx.Env().Window().Height-128)))}
		}, Children: []core.Node{body}}}
	}
	return modalWithHeader(cx, d, header)
}

func (s *State) retiredDeviceSection(cx *core.Scope) core.Node {
	l := locales.For(cx)
	devices := func() []Object { s.read(); return s.retiredDevices }
	return core.Show{When: func() bool { return len(devices()) > 0 }, Then: func(cx *core.Scope) core.Node {
		open := core.NewSignal(cx, false)
		title := func() string { return l.RetiredDevices(strconv.Itoa(len(devices()))) }
		toggle := core.View{
			TestID: "retired-devices", Role: core.RoleButton, LabelFunc: title, Expanded: open.Get, ShowsExpanded: true,
			OnPress:   func(core.PressEvent) { open.Set(!open.GetUntracked()) },
			Style:     core.Style{Direction: core.Row, MinHeight: core.Pt(44), AlignItems: core.AlignCenter, Padding: core.Symmetric(0, 8), CornerRadius: 8},
			StyleFunc: func() core.Style { return pressStyle(cx) },
			Children: []core.Node{singleLine(cx, title, 13, true), spacer(), core.Dynamic(func(cx *core.Scope) core.Node {
				return glyph(cx, choose(open.Get(), lucide.ChevronDown, lucide.ChevronRight), 15)
			})},
		}
		rows := core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
			return core.Each(devices, func(d Object) string { return str(d, "id") }, s.retiredDeviceRow)
		}}
		return core.View{Children: []core.Node{sectionDivider(cx), toggle, rows}}
	}}
}

func (s *State) retiredDeviceRow(cx *core.Scope, get func() Object, _ func() int) core.Node {
	l := locales.For(cx)
	id := str(get(), "id")
	name := func() string { return deviceName(get()) }
	code := func() string { return l.RetiredCode(str(get(), "connectionId")) }
	clearRecord := devicePanelAction(cx, "clear-retired-"+id, l.ClearDeviceRecord(), lucide.Trash, func() {
		s.deviceMenuTarget = id
		s.openDeviceAction("forget-retired")
	})
	clearRecord.Label = ""
	clearRecord.LabelFunc = func() string { return l.ClearRetiredDevice(name()) + " · " + code() }
	clearRecord.Disabled = func() bool { return s.actionPending("confirm-forget:" + id) }
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(52), Gap: 8, Padding: core.Edges{Left: 8}}, Children: []core.Node{
		identityGlyph(cx, platformIconKey(str(get(), "platform")), 16),
		core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
			singleLine(cx, name, 13, false), singleLine(cx, code, 12, true),
		}}, clearRecord,
	}}
}

func devicePanelAction(cx *core.Scope, id, title string, icon func() *core.SVG, run func()) core.View {
	v := sidebarIconButton(cx, id, title, icon, run)
	if ui.Touch(cx) {
		v.Style.Width, v.Style.Height, v.Style.MinHeight = core.Pt(44), core.Pt(44), core.Pt(44)
	}
	return v
}

func devicePanelEmpty(cx *core.Scope) core.Node {
	hint := label(cx, locales.For(cx).DeviceListEmptyHint(), 13, true)
	hint.Style.TextAlign = core.TextAlignCenter
	return core.View{TestID: "device-list-empty", Style: core.Style{FlexGrow: 1, JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter, Padding: core.Symmetric(18, 8)}, Children: []core.Node{hint}}
}

func (s *State) devicePairingSection(cx *core.Scope) core.Node {
	l := locales.For(cx)
	name := func() string { return s.localDeviceName(cx) }
	identity := core.View{TestID: "device-local", Role: core.RoleButton, LabelFunc: func() string { return name() + " · " + l.LocalManagement() }, OnPress: func(core.PressEvent) { s.manageDevice(control.LocalTarget) },
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, AlignSelf: core.AlignStart, Gap: 8, MinHeight: core.Pt(36), MaxWidth: core.Pct(100), CornerRadius: 6}, StyleFunc: func() core.Style { return pressStyle(cx) },
		Children: []core.Node{s.hostGlyph(cx, control.LocalTarget, 20), singleLine(cx, name, 17, false), s.defaultHostBadge(cx, control.LocalTarget), glyph(cx, lucide.ChevronRight, 14)}}
	info := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4}, Children: []core.Node{
		label(cx, l.LocalDevice(), 12, true), identity,
		core.View{Style: core.Style{Margin: core.Edges{Top: 12}}, Children: []core.Node{label(cx, l.ConnectionCode(), 12, true)}},
		row(s.localDeviceCode(cx, "panel-device-code", 30), s.copyButton(cx, "panel-copy-device-code", "", "ghost", func() string { return str(s.host, "connectionId") }, func() bool { s.read(); return str(s.host, "connectionId") == "" })),
	}}
	qr := core.View{TestID: "sidebar-show-qr", Role: core.RoleButton, Label: l.EnlargeQR(), Disabled: s.deviceQRUnavailable,
		OnPress: func(core.PressEvent) { s.openDeviceAction("qr") }, Style: core.Style{AlignSelf: core.AlignCenter, FlexShrink: core.Shrink(0)},
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus}}
		},
		Children: []core.Node{pairingQRImage(cx, s.pairingPayload(cx), 168)}}
	return core.View{TestID: "device-pairing-section", Style: core.Style{Gap: 16, MinWidth: core.Pt(0), Padding: core.Symmetric(6, 0)}, StyleFunc: func() core.Style {
		if cx.Env().Window().Width < 460 {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
		}
		return core.Style{Direction: core.Row, AlignItems: core.AlignCenter}
	}, Children: []core.Node{info, qr}}
}
