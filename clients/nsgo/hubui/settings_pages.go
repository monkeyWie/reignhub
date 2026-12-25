package hubui

import (
	"context"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func settingsIndicator(cx *core.Scope, icon func() *core.SVG) core.Node {
	return core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
}

func settingsLine(leading, body, trailing core.Node) core.View {
	children := []core.Node{leading, core.View{Style: fill.Merge(core.Style{Gap: 3}), Children: []core.Node{body}}}
	if trailing != nil {
		children = append(children, trailing)
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, MinHeight: core.Pt(56), Padding: core.Symmetric(10, 8), Margin: core.Symmetric(0, -8), CornerRadius: 9},
		Children: children}
}

func settingsAction(cx *core.Scope, id, title string, icon func() *core.SVG, hint core.Node, action func()) core.View {
	body := core.Group{label(cx, title, 14, false)}
	if hint != nil {
		body = append(body, hint)
	}
	v := settingsLine(glyph(cx, icon, 18), body, settingsIndicator(cx, lucide.ChevronRight))
	v.TestID, v.Role, v.Label = id, core.RoleButton, title
	v.StyleFunc = func() core.Style { return pressStyle(cx) }
	v.OnPress = func(core.PressEvent) { action() }
	return v
}

func settingsGroupTitle(cx *core.Scope, title string) core.Text {
	t := label(cx, title, 13, true)
	t.Role, t.Style.FontWeight = core.RoleHeader, core.FontWeightMedium
	t.Style.Margin = core.Edges{Top: 16, Bottom: 5}
	return t
}

type settingsMenuOption struct {
	id, value, label, fontFamily string
}

// Visual choices share the same leading edge and label spacing as an
// ordinary settings line. Let the choice group use the full row below it.
func settingsChoices(cx *core.Scope, icon func() *core.SVG, group base.RadioGroup) core.View {
	header := settingsLine(glyph(cx, icon, 18), label(cx, group.Label, 14, false), nil)
	header.TestID = group.TestID + "-heading"
	header.Style.MinHeight = core.Pt(0)
	header.Style.Padding = core.Edges{}
	header.Style.Margin = core.Edges{}
	return core.View{Style: core.Style{Padding: core.Symmetric(10, 0), Gap: 8, AlignItems: core.AlignStretch}, Children: []core.Node{header, group}}
}

func settingsSelectMenu(cx *core.Scope, id, title string, current func() string, options func() []settingsMenuOption, onSelect func(string)) core.Node {
	open := core.NewSignal(cx, false)
	currentLabel := func() string {
		selected := current()
		for _, opt := range options() {
			if opt.value == selected {
				return opt.label
			}
		}
		return selected
	}
	value := singleLine(cx, currentLabel, 13, false)
	value.Style.FlexGrow = 1
	trigger := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0), MaxWidth: core.Pt(choose(ui.Touch(cx), core.Points(156), 200))}, Children: []core.Node{
		value,
		core.Icon{SVG: lucide.ChevronsUpDown(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
	}}
	minHeight := choose(ui.Touch(cx), core.Points(44), 34)
	return base.Menu{
		TestID: id, LabelFunc: func() string { return title + " · " + currentLabel() }, Open: open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
		Style: core.Style{MinHeight: core.Pt(minHeight), Padding: core.Symmetric(6, 10), CornerRadius: 8, BorderWidth: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			c := palette(cx)
			st := pressStyle(cx)
			st.Width = core.Pct(52)
			st.MaxWidth = core.Pt(180)
			st.AlignItems = core.AlignStretch
			if cx.Env().Window().Width < settingsSplitWidth {
				st.MaxWidth = core.Pt(156)
				st.Padding = core.Symmetric(6, 7)
				st.MinHeight = core.Pt(44)
			}
			st.Background = c.elevated
			st.BorderColor = c.border
			return st
		},
		Trigger: trigger,
		PopupStyleFunc: func() core.Style {
			st := contextMenuSurface(cx)
			st.MinWidth = core.Pt(168)
			return st
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			opts := options()
			selected := current()
			rows := make([]core.Node, 0, len(opts))
			for _, opt := range opts {
				o := opt
				checked := o.value == selected
				text := label(cx, o.label, 13, false)
				text.MaxLines = 1
				text.Style.FlexShrink = core.Shrink(1)
				text.Style.MinWidth = core.Pt(0)
				if o.fontFamily != "" {
					text.Style.FontFamily = o.fontFamily
				}
				var check core.Node = core.View{Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.Shrink(0)}}
				if checked {
					check = core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).brand} }}
				}
				rows = append(rows, base.MenuItem{
					TestID: o.id, Label: o.label, Checked: func() bool { return checked },
					OnSelect: func() { open.Set(false); onSelect(o.value) },
					Style:    contextMenuRow(cx), StyleFunc: func() core.Style { return contextMenuHighlight(cx) },
					Children: []core.Node{text, spacer(), check},
				})
			}
			return core.Group(rows)
		})},
	}
}

func settingsSwitchControl(cx *core.Scope, id, title string, checked func() bool, onChange func(bool)) core.Node {
	look := ui.NewSwitchLook(cx, checked, ui.SizeSmall)
	return base.Switch{TestID: id, Label: title, Checked: checked,
		TrackStyleFunc: look.Track, ThumbStyleFunc: look.Thumb,
		Style:     core.Style{Padding: core.All(8), Margin: core.Edges{Right: -8}, CornerRadius: 8},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		OnChange:  onChange}
}

func (s *State) settingsPage(cx *core.Scope, id string) core.Node {
	l := locales.For(cx)
	switch id {
	case "shortcuts":
		return s.shortcutSettings(cx)
	case "agents":
		if s.api.CanHost() {
			return s.agentSettings(cx)
		}
		title := label(cx, l.SettingsAgentHost(), 15, false)
		title.Style.FontWeight = core.FontWeightMedium
		hint := label(cx, l.SettingsAgentHostHint(), 13, true)
		title.Style.TextAlign, hint.Style.TextAlign = core.TextAlignCenter, core.TextAlignCenter
		return core.View{Style: core.Style{Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(48, 12)}, Children: []core.Node{glyph(cx, lucide.Monitor, 28), title, hint}}
	case "connection":
		return s.connectionSettings(cx)
	case "account":
		linked := core.NewMemo(cx, func() bool { s.read(); return flag(s.accountStatus, "linked") })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if !linked.Get() {
				return settingsAction(cx, "settings-account", l.SignInTitle(), lucide.LogIn, nil, func() { s.openSettingsDialog("account") })
			}
			logout := s.logoutButton(cx, func() {})
			logout.Style.AlignSelf = core.AlignStart
			logout.Style.MinHeight = core.Pt(44)
			return core.View{Style: core.Style{Gap: 20, Padding: core.Symmetric(12, 0)}, Children: []core.Node{s.accountIdentity(cx), sectionDivider(cx), logout}}
		})
	case "about":
		return s.aboutSettings(cx)
	default:
		return s.appearanceSettings(cx)
	}
}

func (s *State) aboutSettings(cx *core.Scope) core.Node {
	l := locales.For(cx)
	ver := appVersionLabel()
	copied := core.NewSignal(cx, false)
	var stopCopy func() bool
	cx.Cleanup(func() {
		if stopCopy != nil {
			stopCopy()
		}
	})
	copyVersion := func() {
		cx.SetClipboard(ver)
		if stopCopy != nil {
			stopCopy()
		}
		copied.Set(true)
		stopCopy = cx.AfterFunc(2*time.Second, func() {
			copied.Set(false)
			stopCopy = nil
		})
	}
	versionPill := core.View{
		TestID: "settings-version", Role: core.RoleButton,
		LabelFunc: func() string {
			return ver + " · " + choose(copied.Get(), l.SettingsVersionCopied(), l.SettingsCopyVersion())
		},
		Tooltip: tooltipCard(cx, dynamicText(cx, func() string { return choose(copied.Get(), l.SettingsVersionCopied(), l.SettingsCopyVersion()) }, 12, false)),
		OnPress: func(core.PressEvent) { copyVersion() },
		Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, Padding: core.Symmetric(3, 8), CornerRadius: 6, BorderWidth: 1, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			c := palette(cx)
			st := pressStyle(cx)
			st.Background = c.muted
			st.BorderColor = c.border
			return st
		},
		Children: []core.Node{
			label(cx, ver, 12, true),
			core.Icon{SVGFunc: func() *core.SVG { return choose(copied.Get(), lucide.Check(), lucide.Copy()) },
				Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), FlexShrink: core.Shrink(0)},
				StyleFunc: func() core.Style {
					return core.Style{Color: choose(copied.Get(), palette(cx).brand, palette(cx).mutedText)}
				}},
		},
	}
	docsURL := serviceOrigin() + "/docs"
	if strings.HasPrefix(i18n.Language(cx), "zh") {
		docsURL = serviceOrigin() + "/zh-CN/docs"
	}
	link := func(id, title, url string, icon func() *core.SVG) core.Node {
		v := settingsAction(cx, id, title, icon, nil, func() { cx.OpenURL(url, nil) })
		v.Children[2] = settingsIndicator(cx, lucide.ArrowUpRight)
		return v
	}
	heading := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
		func() core.Text {
			t := label(cx, "ReignHub", 18, false)
			t.Role = core.RoleHeader
			t.Style.FontWeight = core.FontWeightSemibold
			return t
		}(),
		versionPill,
	}}
	return core.Group{
		settingsLine(compactBrandMark(cx, 38), core.Group{heading, label(cx, l.SettingsTagline(), 13, true)}, nil),
		sectionDivider(cx),
		link("settings-docs", l.SettingsDocs(), docsURL, lucide.BookOpen),
		link("settings-source", l.SettingsSource(), "https://github.com/monkeyWie/reignhub", lucide.GitBranch),
	}
}

func (s *State) connectionSettings(cx *core.Scope) core.Node {
	l := locales.For(cx)
	_, origin := s.accountEndpoint()
	server := func() string {
		if s.api.CanHost() {
			s.read()
			_, current := s.accountEndpoint()
			return current
		}
		return origin
	}
	service := settingsAction(cx, "settings-service", l.ConfigureService(), lucide.Network, singleLine(cx, server, 13, true), func() { s.openSettingsDialog("service-settings") })
	if !s.api.CanHost() {
		nodes := core.Group{service, sectionDivider(cx), settingsAction(cx, "settings-connect", l.SettingsConnectDevice(), lucide.Plus, nil, func() { s.openSettingsDialog("connect") })}
		if !isWeb() && cx.Env().OS() == core.OSAndroid {
			nodes = append(nodes, sectionDivider(cx), settingsAction(cx, "background-settings", l.SettingsBackground(), lucide.BatteryCharging, label(cx, l.SettingsBackgroundHint(), 13, true), func() {
				cx.CallHost("ras.background-settings", nil, func(_ any, err error) {
					if err != nil {
						s.error = err.Error()
						s.changed()
					}
				})
			}))
		}
		return nodes
	}
	device := settingsGroupTitle(cx, "")
	device.ContentFunc = func() string { return s.localDeviceName(cx) }
	device.MaxLines = 1
	return core.Group{
		device,
		service,
		settingsAction(cx, "settings-password", l.SettingsPassword(), lucide.LockKeyhole, nil, func() { s.openSettingsDialog("password") }),
		s.remoteAccessSettings(cx),
	}
}

func (s *State) accentSwatches(cx *core.Scope) base.RadioGroup {
	l := locales.For(cx)
	hit := choose(ui.Touch(cx) || cx.Env().Window().Width < settingsSplitWidth, core.Points(44), 32)
	swatches := make([]core.Node, 0, len(accentPresets))
	for _, preset := range accentPresets {
		p := preset
		name := p.label(l)
		selected := core.NewMemo(cx, func() bool { s.read(); return s.accent == p.id })
		dot := core.View{
			Style: core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 10, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				fillColor := core.RGB(choose(cx.Dark(), p.darkBrand, p.lightBrand))
				textColor := core.RGB(choose(cx.Dark(), p.darkText, p.lightText))
				return core.Style{Background: fillColor, Color: textColor}
			},
			Children: []core.Node{core.Show{When: selected.Get, Then: func(*core.Scope) core.Node {
				return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11)}}
			}}},
		}
		ring := core.View{TestID: "accent-ring-" + p.id,
			Style: core.Style{Width: core.Pt(26), Height: core.Pt(26), CornerRadius: 13, BorderWidth: 2, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				if selected.Get() {
					return core.Style{BorderColor: core.RGB(choose(cx.Dark(), p.darkBrand, p.lightBrand))}
				}
				return core.Style{BorderColor: core.Transparent}
			},
			Children: []core.Node{dot},
		}
		swatches = append(swatches, base.Radio{
			TestID: "accent-" + p.id, Label: name, Checked: selected.Get,
			Tooltip:  tooltipCard(cx, label(cx, name, 12, false)),
			OnChange: func(bool) { s.setAccent(p.id) },
			Style:    core.Style{Width: core.Pt(hit), Height: core.Pt(hit), CornerRadius: hit / 2, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorPointer},
			StyleFunc: func() core.Style {
				return core.Style{FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 1, OutlineColor: palette(cx).focus}, Active: &core.Style{Opacity: core.Alpha(.75)}}
			},
			Children: []core.Node{ring},
		})
	}
	return base.RadioGroup{TestID: "settings-accent", Label: l.SettingsAccent(), Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Margin: core.Edges{Left: (26 - hit) / 2}}, Children: swatches}
}

func (s *State) cacheSettingsRow(cx *core.Scope) core.Node {
	l := locales.For(cx)
	loaded := core.NewSignal(cx, false)
	totalBytes := core.NewSignal(cx, int64(0))
	totalFiles := core.NewSignal(cx, 0)
	var stop context.CancelFunc
	cx.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	cx.Effect(func() {
		_ = s.cacheStatsVersion.Get()
		if stop != nil {
			stop()
		}
		ctx, cancel := context.WithCancel(s.ctx)
		stop = cancel
		go func() {
			v, err := s.api.Call(ctx, "client.assetCache.stats", nil, "", nil)
			cx.Post(func() {
				defer cancel()
				if ctx.Err() != nil {
					return
				}
				if err == nil && v != nil {
					stats := object(v)
					totalBytes.Set(number(stats, "totalBytes"))
					totalFiles.Set(int(number(stats, "totalFiles")))
				}
				loaded.Set(true)
			})
		}()
	})
	usageText := func() string {
		if !loaded.Get() {
			return l.SettingsCacheLoading()
		}
		bytes, files := totalBytes.Get(), totalFiles.Get()
		if bytes <= 0 && files <= 0 {
			return l.SettingsCacheEmpty()
		}
		return l.SettingsCacheUsage(formatFileSize(bytes), files)
	}
	clearBtn := button(cx, "settings-clear-cache", l.SettingsCacheClearAction(), nil, "outline", func() { s.openSettingsDialog("clear-cache-all") }).(core.View)
	clearBtn.Style.MinHeight, clearBtn.Style.Padding, clearBtn.Style.CornerRadius = core.Pt(32), core.Symmetric(6, 12), 8
	clearBtn.Disabled = func() bool {
		return loaded.Get() && totalBytes.Get() <= 0 && totalFiles.Get() <= 0
	}
	usage := dynamicText(cx, usageText, 12, true)
	usage.TestID = "settings-cache-usage"
	return settingsLine(glyph(cx, lucide.HardDrive, 18), core.Group{label(cx, l.SettingsCacheTitle(), 14, false), usage}, clearBtn)
}

func (s *State) appearanceSettings(cx *core.Scope) core.Node {
	l := locales.For(cx)
	appearanceTitle := settingsGroupTitle(cx, l.SettingsTheme())
	appearanceTitle.Style.Margin.Top = 4
	themes := base.RadioGroup{TestID: "appearance-select", Label: l.SettingsThemeMode(), Style: core.Style{Direction: core.Row}, StyleFunc: func() core.Style {
		return core.Style{Gap: choose(cx.Env().Window().Width < settingsSplitWidth, core.Points(8), 12)}
	}, Children: []core.Node{s.themeOption(cx, "dark", l.ThemeDark()), s.themeOption(cx, "light", l.ThemeLight()), s.themeOption(cx, "system", l.ThemeSystem())}}
	fontSizeRow := settingsLine(
		glyph(cx, lucide.Type, 18),
		label(cx, l.SettingsFontSize(), 14, false),
		settingsSelectMenu(cx, "settings-font-size", l.SettingsFontSize(),
			func() string { s.read(); return s.fontScale },
			func() []settingsMenuOption {
				return []settingsMenuOption{
					{id: "font-scale-0.9", value: "0.9", label: l.FontSizeSmall()},
					{id: "font-scale-default", value: "", label: l.FontSizeDefault()},
					{id: "font-scale-1.1", value: "1.1", label: l.FontSizeLarge()},
					{id: "font-scale-1.25", value: "1.25", label: l.FontSizeExtraLarge()},
				}
			}, s.setFontScale),
	)

	appearanceNodes := []core.Node{
		appearanceTitle,
		settingsChoices(cx, lucide.Moon, themes),
		settingsChoices(cx, lucide.Palette, s.accentSwatches(cx)),
		fontSizeRow,
	}
	if !s.mobileClient {
		codeFontRow := settingsLine(
			glyph(cx, lucide.Code, 18),
			label(cx, l.SettingsCodeFont(), 14, false),
			settingsSelectMenu(cx, "settings-code-font", l.SettingsCodeFont(),
				func() string { s.read(); return s.monoFont },
				func() []settingsMenuOption {
					opts := make([]settingsMenuOption, 0, len(monoFontOptions))
					for _, name := range monoFontOptions {
						if name == "" {
							opts = append(opts, settingsMenuOption{id: "mono-font-system", value: "", label: l.CodeFontSystem(), fontFamily: core.FontMonospace})
						} else {
							opts = append(opts, settingsMenuOption{id: "mono-font-" + strings.ToLower(strings.ReplaceAll(name, " ", "-")), value: name, label: name, fontFamily: codeFontStack(name)})
						}
					}
					return opts
				}, s.setMonoFont),
		)
		appearanceNodes = append(appearanceNodes, codeFontRow)
	}

	// Language
	langRow := settingsLine(
		glyph(cx, lucide.Languages, 18),
		label(cx, l.SettingsLanguage(), 14, false),
		settingsSelectMenu(cx, "settings-language", l.SettingsLanguage(),
			func() string { s.read(); return s.locale },
			func() []settingsMenuOption {
				opts := []settingsMenuOption{{id: "locale-system", value: "", label: l.LanguageSystem()}}
				for _, lang := range locales.Catalog.LanguagesFor(cx) {
					name := locales.In(lang).LanguageName()
					if name == "" {
						name = lang
					}
					opts = append(opts, settingsMenuOption{id: "locale-" + lang, value: lang, label: name})
				}
				return opts
			}, s.setLocale),
	)

	// Behavior
	hasRemoteDevices := func() bool {
		s.read()
		return len(s.devices) > 1 || (len(s.devices) == 1 && !flag(s.devices[0], "local"))
	}
	var behaviorNodes []core.Node
	behaviorNodes = append(behaviorNodes, core.Show{When: hasRemoteDevices, Then: func(cx *core.Scope) core.Node {
		return settingsLine(
			glyph(cx, lucide.Laptop, 18),
			label(cx, l.SettingsDefaultDevice(), 14, false),
			settingsSelectMenu(cx, "settings-default-device", l.SettingsDefaultDevice(),
				func() string { s.read(); return s.preferredHost },
				func() []settingsMenuOption {
					s.read()
					opts := []settingsMenuOption{{id: "default-device-auto", value: "", label: l.DefaultDeviceAuto()}}
					for _, d := range s.devices {
						id := str(d, "id")
						if id == "" {
							continue
						}
						name := deviceName(d)
						if flag(d, "local") {
							name = s.localDeviceName(cx)
						}
						opts = append(opts, settingsMenuOption{id: "default-device-" + id, value: id, label: name})
					}
					return opts
				}, s.setPreferredHost),
		)
	}})
	if !isMobile(cx) {
		mod := choose(cx.Env().AppleKeys(), "⌘", "Ctrl")
		behaviorNodes = append(behaviorNodes, settingsLine(
			glyph(cx, lucide.CornerDownLeft, 18),
			label(cx, l.SettingsSendKey(), 14, false),
			settingsSelectMenu(cx, "settings-send-key", l.SettingsSendKey(),
				func() string { s.read(); return s.sendKey },
				func() []settingsMenuOption {
					return []settingsMenuOption{
						{id: "send-key-enter", value: "enter", label: l.SendKeyEnter()},
						{id: "send-key-mod-enter", value: "mod+enter", label: l.SendKeyModEnter(mod)},
					}
				}, s.setSendKey),
		))
	}
	if customWindow(cx) {
		desktop.LaunchAtLogin(cx, func(on bool) { s.launchAtLogin.Set(on) })
		behaviorNodes = append(behaviorNodes,
			settingsLine(
				glyph(cx, lucide.Power, 18),
				label(cx, l.SettingsLaunchAtLogin(), 14, false),
				settingsSwitchControl(cx, "settings-launch-at-login", l.SettingsLaunchAtLogin(), s.launchAtLogin.Get, func(on bool) {
					s.launchAtLogin.Set(on)
					desktop.SetLaunchAtLogin(cx, on)
				}),
			),
			settingsLine(
				glyph(cx, lucide.AppWindow, 18),
				label(cx, l.SettingsCloseBehavior(), 14, false),
				settingsSelectMenu(cx, "settings-close-behavior", l.SettingsCloseBehavior(),
					func() string { s.read(); return s.closeBehavior },
					func() []settingsMenuOption {
						return []settingsMenuOption{
							{id: "close-behavior-tray", value: "tray", label: l.CloseBehaviorTray()},
							{id: "close-behavior-quit", value: "quit", label: l.CloseBehaviorQuit()},
						}
					}, s.setCloseBehavior),
			),
		)
	}
	if s.mobileClient {
		behaviorNodes = append(behaviorNodes, settingsLine(
			glyph(cx, lucide.Sun, 18),
			label(cx, l.SettingsKeepAwake(), 14, false),
			settingsSwitchControl(cx, "settings-keep-awake", l.SettingsKeepAwake(), func() bool { s.read(); return s.keepScreenAwake }, s.setKeepScreenAwake),
		))
	}

	// Storage
	storageNodes := []core.Node{
		settingsGroupTitle(cx, l.SettingsStorage()),
		s.cacheSettingsRow(cx),
	}

	children := append([]core.Node{}, appearanceNodes...)
	children = append(children, sectionDivider(cx), settingsGroupTitle(cx, l.SettingsLanguageSection()), langRow)
	hasStaticBehavior := !isMobile(cx) || customWindow(cx) || s.mobileClient
	if hasStaticBehavior {
		children = append(children, sectionDivider(cx), settingsGroupTitle(cx, l.SettingsBehavior()))
		children = append(children, behaviorNodes...)
	} else {
		children = append(children, core.Show{When: hasRemoteDevices, Then: func(cx *core.Scope) core.Node {
			return core.Group(append([]core.Node{sectionDivider(cx), settingsGroupTitle(cx, l.SettingsBehavior())}, behaviorNodes...))
		}})
	}
	children = append(children, sectionDivider(cx))
	children = append(children, storageNodes...)
	return core.View{TestID: "appearance-settings", Children: children}
}

func (s *State) hostSettingSwitch(cx *core.Scope, id, property, method, title, hint string, icon func() *core.SVG) core.Node {
	return settingsLine(glyph(cx, icon, 18), core.Group{label(cx, title, 14, false), label(cx, hint, 13, true)}, s.hostToggle(cx, id, property, method, title, hint))
}

func (s *State) hostToggle(cx *core.Scope, id, property, method, title, hint string) core.Node {
	checked := func() bool { s.read(); return flag(s.host, property) }
	pending := func() bool { return s.actionPending(id) }
	look := ui.NewSwitchLook(cx, checked, ui.SizeSmall)
	control := base.Switch{TestID: id, Label: title, Hint: hint, Checked: checked, Disabled: pending,
		TrackStyleFunc: look.Track, ThumbStyleFunc: look.Thumb,
		Style:     core.Style{Padding: core.All(8), Margin: core.Edges{Right: -8}, CornerRadius: 8},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		OnChange: func(value bool) {
			s.call(id, method, Object{"enabled": value}, func(any) { s.host = copyObject(s.host); s.host[property] = value; s.observeAgentActivity() })
		}}
	pendingIcon := core.Show{When: pending, Then: func(cx *core.Scope) core.Node { return s.loadingRing(id+"-loading", title, 14) }}
	return row(pendingIcon, control)
}
