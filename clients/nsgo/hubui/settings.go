package hubui

import (
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const settingsSplitWidth = 760

func (s *State) openSettings(section string) {
	s.dialogReturn = ""
	if (section == "agents" || section == "swarm") && !s.api.CanHost() {
		section = "general"
	}
	if section == "general" && s.width.GetUntracked() < settingsSplitWidth {
		section = ""
	}
	s.settingsSection = section
	s.dialog.Set("settings:" + section)
}
func (s *State) openSettingsDialog(kind string) {
	if child := s.settingsChild; child != nil && child.GetUntracked() == "" {
		child.Set(kind)
	}
}

// Keep transitions such as pairing → progress → edit in their original layer.
func (s *State) replaceDialog(kind string) {
	if child := s.settingsChild; child != nil && child.GetUntracked() != "" {
		child.Set(kind)
		return
	}
	s.dialog.Set(kind)
}

func (s *State) closeDialog() {
	if child := s.settingsChild; child != nil && child.GetUntracked() != "" {
		child.Set("")
		return
	}
	next := s.dialogReturn
	s.dialogReturn = ""
	s.dialog.Set(next)
}

type settingsSection struct {
	id, title, keywords string
	icon                func() *core.SVG
}

func settingsSections(cx *core.Scope) []settingsSection {
	l := locales.For(cx)
	generalKeywords := []string{
		l.SettingsTheme(), l.ThemeDark(), l.ThemeLight(), l.ThemeSystem(),
		l.SettingsAccent(), l.SettingsFontSize(), l.SettingsCodeFont(),
		l.SettingsLanguageSection(), l.SettingsLanguage(), l.LanguageSystem(),
		l.SettingsBehavior(), l.SettingsDefaultDevice(), l.SettingsSendKey(), l.SettingsLaunchAtLogin(), l.SettingsCloseBehavior(), l.SettingsKeepAwake(),
		l.SettingsStorage(), l.SettingsCacheTitle(), l.ManageCache(),
	}
	for _, lang := range locales.Catalog.LanguagesFor(cx) {
		if name := locales.In(lang).LanguageName(); name != "" {
			generalKeywords = append(generalKeywords, name)
		}
	}
	items := []settingsSection{
		{"general", l.SettingsGeneral(), strings.Join(generalKeywords, " "), lucide.SlidersHorizontal},
		{"agents", l.SettingsAgentManagement(), strings.Join([]string{l.LocalAgents(), l.SettingsAddAgent(), "provider ACP"}, " "), lucide.Bot},
		{"swarm", l.AgentDelegation(), strings.Join([]string{l.SwarmProfiles(), l.SwarmRole(), l.SwarmModel(), l.ThinkingEffort()}, " "), lucide.Workflow},
		{"connection", l.SettingsConnection(), strings.Join([]string{l.ConfigureService(), l.SettingsConnectDevice(), l.DirectControl(), l.RemoteTerminal(), l.AutoForwardPorts(), l.SettingsPassword()}, " "), lucide.Network},
		{"account", l.AccountTitle(), strings.Join([]string{l.ConfirmLogin(), l.SignInTitle()}, " "), lucide.User},
	}
	if cx.Env().Desktop() || isWeb() {
		items = append(items, settingsSection{"shortcuts", l.ShortcutSettings(), l.ShortcutPalette(), lucide.Keyboard})
	}
	return append(items, settingsSection{"about", l.SettingsAbout(), strings.Join([]string{l.SettingsDocs(), l.SettingsSource(), appVersionLabel(), "ReignHub"}, " "), lucide.Info})
}

func (s *State) preferences(cx *core.Scope, initial string) core.Node {
	if initial == "settings" {
		initial = "general"
	}
	if s.settingsSection != "" {
		initial = s.settingsSection
	}
	if (initial == "agents" || initial == "swarm") && !s.api.CanHost() {
		initial = "general"
	}
	section := core.NewSignal(cx, initial)
	child := core.NewSignal(cx, "")
	s.settingsChild = child
	cx.Cleanup(func() {
		if s.settingsChild == child {
			s.settingsChild = nil
		}
	})
	selectPage := func(next string) {
		s.settingsSection = next
		section.Set(next)
	}
	search := core.NewSignal(cx, "")
	narrow := core.NewMemo(cx, func() bool { return s.width.Get() < settingsSplitWidth })
	close := func() {
		if child.GetUntracked() == "" {
			s.dialogReturn = ""
			s.settingsSection = ""
			s.dialog.Set("")
		}
	}
	l := locales.For(cx)
	items := settingsSections(cx)
	if !s.api.CanHost() {
		filtered := make([]settingsSection, 0, len(items))
		for _, item := range items {
			if item.id != "agents" && item.id != "swarm" {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	sidebar := func(cx *core.Scope) core.Node {
		compact := narrow.Get()
		matches := core.NewMemoFunc(cx, func() []settingsSection {
			q := strings.ToLower(strings.TrimSpace(search.Get()))
			var result []settingsSection
			for _, item := range items {
				if strings.Contains(strings.ToLower(item.title+" "+item.keywords+" "+item.id), q) {
					result = append(result, item)
				}
			}
			return result
		}, nil)
		results := core.Show{When: func() bool { return len(matches.Get()) != 0 }, Then: func(cx *core.Scope) core.Node {
			return core.Scroll{Style: fill, Behavior: core.ScrollBehavior{KeyboardShouldPersistTaps: core.KeyboardTapsHandled}, Children: []core.Node{core.View{Style: core.Style{Gap: 3, Padding: core.All(3)}, Children: []core.Node{
				core.Each(matches.Get, func(item settingsSection) string { return item.id }, func(cx *core.Scope, get func() settingsSection, _ func() int) core.Node {
					item := get()
					selected := func() bool {
						return !compact && (section.Get() == item.id || section.Get() == "" && item.id == "general")
					}
					children := []core.Node{core.Icon{SVG: item.icon(), Style: core.Style{Width: core.Pt(17), Height: core.Pt(17)}}, label(cx, item.title, 14, false)}
					if compact {
						children = append(children, spacer(), settingsIndicator(cx, lucide.ChevronRight))
					}
					return core.View{TestID: "settings-nav-" + item.id, Role: core.RoleButton, Label: item.title, Selected: selected,
						OnPress: func(core.PressEvent) { selectPage(item.id) },
						Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 11, Padding: core.Symmetric(6, 11), MinHeight: core.Pt(choose(compact, core.Points(48), 38)), CornerRadius: 8},
						StyleFunc: func() core.Style {
							c := palette(cx)
							st := pressStyle(cx)
							st.Color = c.mutedText
							if selected() {
								st.Background = ui.Mix(c.sidebar, c.foreground, .075)
								st.Color = c.foreground
								st.Hover = &core.Style{Background: st.Background}
							}
							return st
						}, Children: children}
				}),
			}}}}
		}, Else: func(cx *core.Scope) core.Node {
			return emptySearchResults(cx, "settings-search-empty", l.NoSettingsMatches())
		}}
		header := []core.Node{settingsTitle(cx, l.CommandSettings())}
		if compact {
			header = append(header, dialogCloseButton(cx, "settings-close", close))
		}
		style := core.Style{Width: core.Pt(212), Padding: core.Symmetric(0, 10), MinHeight: core.Pt(0)}
		if compact {
			style = fill.Merge(core.Style{Padding: core.Symmetric(0, 10)})
		}
		return core.View{TestID: "settings-navigation", Style: style, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).sidebar} }, Children: []core.Node{
			core.View{Style: settingsHeaderStyle(14, 6), Children: header},
			core.View{Style: core.Style{Margin: core.Edges{Left: 4, Right: 4, Bottom: 9}, Direction: core.Row, CornerRadius: 9, BorderWidth: 1, FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
				c := palette(cx)
				return core.Style{Background: c.background, BorderColor: c.border, FocusWithin: &core.Style{BorderColor: c.focus}}
			}, Children: []core.Node{searchField{iconInset: 10, editorInput: editorInput{TestID: "settings-search", Label: l.SearchSettings(), Value: search.Get, OnChange: search.Set}}}},
			core.View{TestID: "settings-results", Style: fill, Children: []core.Node{results}},
		}}
	}
	content := func(cx *core.Scope) core.Node {
		compact := narrow.Get()
		id := section.Get()
		title := l.SettingsGeneral()
		for _, item := range items {
			if item.id == id {
				title = item.title
				break
			}
		}
		inset := choose(compact, core.Points(18), 28)
		head := settingsHeaderStyle(inset, inset-10)
		var header []core.Node
		if compact {
			head.Padding.Left = 4
			header = append(header, sidebarIconButton(cx, "settings-back", l.BackToProjects(), lucide.ArrowLeft, func() { selectPage("") }))
		}
		header = append(header, settingsTitle(cx, title))
		if id == "swarm" && s.api.CanHost() {
			header = append(header, swarmHelp(cx), s.hostToggle(cx, "delegation-enabled", "delegationEnabled", "host.delegation.enabled", l.AgentDelegation(), l.AgentDelegationHint()))
		}
		if id == "agents" && s.api.CanHost() {
			action, caption, kind := "add-agent", l.SettingsAddAgent(), "agent-config"
			add := func() { s.openSettingsDialog(kind) }
			if compact {
				header = append(header, sidebarIconButton(cx, action, caption, lucide.Plus, add))
			} else {
				b := button(cx, action, caption, lucide.Plus, "outline", add).(core.View)
				b.Style.MinHeight, b.Style.Padding, b.Style.CornerRadius = core.Pt(32), core.Symmetric(6, 10), 8
				header = append(header, b)
			}
		}
		if id == "account" {
			header = append(header, core.Show{When: func() bool { s.read(); return flag(s.accountStatus, "linked") }, Then: func(cx *core.Scope) core.Node { return s.accountRefreshButton(cx) }})
		}
		header = append(header, dialogCloseButton(cx, "settings-close", close))
		scroll := core.Scroll{TestID: "settings-scroll", Style: fill}
		padding := core.Edges{Left: inset, Right: inset, Top: 6, Bottom: 24}
		var page core.Node
		if id == "swarm" {
			height := core.NewSignal(cx, core.Points(0))
			scroll.OnLayout = func(b core.Bounds) { height.Set(max(0, b.Size.Height-padding.Top-padding.Bottom)) }
			page = s.profileSettings(cx, height.Get)
		} else {
			page = s.settingsPage(cx, id)
		}
		scroll.Children = []core.Node{core.View{Style: core.Style{Padding: padding}, Children: []core.Node{page}}}
		return core.View{TestID: "settings-content", Style: fill, Children: []core.Node{
			core.View{Style: head, Children: header},
			sectionDivider(cx),
			scroll,
		}}
	}
	return base.Dialog{TestID: "dialog-settings", Label: l.CommandSettings(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	},
		BackdropStyle: core.Style{Background: core.RGB(0x000000).Faded(.26), BackdropFilters: []core.Filter{core.Blur(8)}},
		PopupStyle:    core.Style{CornerRadius: 18, BorderWidth: 1, Overflow: core.Hidden, Shadows: []core.BoxShadow{ui.Shadow(0, 16, 60, 0, ui.Black(.22))}},
		PopupStyleFunc: func() core.Style {
			w, c := cx.Env().Window(), palette(cx)
			horizontal, vertical := core.Points(32), core.Points(32)
			if narrow.Get() {
				horizontal, vertical = 8, 12
			}
			insets := cx.Env().SafeArea()
			top, bottom := max(vertical, insets.Top), max(vertical, insets.Bottom, cx.Env().KeyboardHeight())
			return core.Style{Width: core.Pt(min(900, max(0, w.Width-2*horizontal))),
				Height: core.Pt(min(640, max(0, w.Height-top-bottom))), Margin: core.Edges{Top: top, Bottom: bottom},
				Background: c.background, BorderColor: c.border}
		}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if narrow.Get() {
				if section.Get() == "" {
					return sidebar(cx)
				}
				return content(cx)
			}
			return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{sidebar(cx), divider(cx), core.Dynamic(content)}}
		}), core.Dynamic(func(cx *core.Scope) core.Node {
			kind := child.Get()
			if strings.HasPrefix(kind, "profile-") {
				return s.profileSettingsDialog(cx, kind)
			}
			if id, ok := strings.CutPrefix(kind, "restart-agent:"); ok {
				return s.restartAgentDialog(cx, id, func() { child.Set("") })
			}
			return s.dialogView(cx, kind)
		})}}
}

func settingsTitle(cx *core.Scope, title string) core.Text {
	t := label(cx, title, 18, false)
	t.Role = core.RoleHeader
	t.Style = t.Style.Merge(fill)
	t.Style.FontWeight = core.FontWeightSemibold
	t.MaxLines = 1
	return t
}

func settingsHeaderStyle(left, right core.Points) core.Style {
	return core.Style{Height: core.Pt(64), Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Left: left, Right: right}, Gap: 8, FlexShrink: core.Shrink(0)}
}
