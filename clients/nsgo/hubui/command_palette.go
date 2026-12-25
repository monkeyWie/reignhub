package hubui

import (
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) workspaceKeys(cx *core.Scope) {
	if !cx.Env().Desktop() && !isWeb() {
		return
	}
	s.bindShortcut(cx, keyCommands, func() {
		switch s.dialog.GetUntracked() {
		case "":
			s.dialog.Set("commands")
		case "commands":
			s.dialog.Set("")
		}
	})
	s.bindShortcut(cx, keySearch, func() {
		if s.dialog.GetUntracked() == "" {
			s.searchDirectory("")
		}
	})
	s.bindShortcut(cx, keyNew, func() {
		if s.dialog.GetUntracked() == "" {
			s.openSessionCreation(nil)
		}
	})
	for _, dir := range []int{-1, 1} {
		s.bindShortcut(cx, choose(dir < 0, keyPrevious, keyNext), func() {
			if s.dialog.GetUntracked() != "" {
				return
			}
			r := s.catalogueRows()
			var list []Object
			index := -1
			for _, rows := range [][]directoryRow{r.browse, r.working} {
				for _, row := range rows {
					if row.Header || row.Session == nil || row.More {
						continue
					}
					ss := row.Session
					if str(ss, "deviceId") == s.target && str(ss, "providerId") == str(s.selected, "providerId") && str(ss, "id") == str(s.selected, "id") {
						index = len(list)
					}
					list = append(list, ss)
				}
			}
			if len(list) == 0 {
				return
			}
			if index < 0 && dir < 0 {
				index = 0
			}
			s.selectSession(list[(index+dir+len(list))%len(list)])
		})
	}
}

func (s *State) commandPalette(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	l := locales.For(cx)
	d.Label = l.CommandSearch()
	d.Style.Width = core.Pt(min(540, cx.Env().Window().Width-32))
	d.Style.Padding = core.All(0)
	query := core.NewSignal(cx, "")
	type action struct {
		base.CommandItem
		run func()
	}
	actions := core.NewMemoFunc(cx, func() []action {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		s.read()
		var results []action
		for _, cmd := range []action{
			{base.CommandItem{ID: "new", Label: l.NewSession(), Shortcut: s.shortcutKey(keyNew), Icon: lucide.SquarePen()}, func() { s.openSessionCreation(nil) }},
			{base.CommandItem{ID: "devices", Label: l.RemoteAccess(), Icon: lucide.MonitorSmartphone()}, func() { s.dialog.Set("devices") }},
			{base.CommandItem{ID: "settings", Label: l.CommandSettings(), Icon: lucide.Settings()}, func() { s.openSettings("general") }},
			{base.CommandItem{ID: "shortcuts", Label: l.ShortcutSettings(), Icon: lucide.Keyboard()}, func() { s.openSettings("shortcuts") }},
		} {
			if strings.Contains(strings.ToLower(cmd.Label), q) {
				results = append(results, cmd)
			}
		}
		text := strings.TrimSpace(query.Get())
		search := action{base.CommandItem{ID: "search", Label: l.SearchMyMessages(), Description: text, Icon: lucide.Search(), Shortcut: s.shortcutKey(keySearch)}, func() { s.searchDirectory(text) }}
		if text == "" {
			results = append(results, search)
		}
		for _, ss := range s.matchCatalogue(sessionFilters{}, q) {
			title := str(ss, "title")
			if title == "" {
				title = l.UnnamedSession()
			}
			detail := projectDirectory(ss).Title + " · " + s.environmentName(str(ss, "deviceId"))
			results = append(results, action{base.CommandItem{ID: "session-" + sessionIdentity(ss), Label: title, Description: detail, Icon: lucide.MessageSquare()}, func() { s.selectSession(ss) }})
			if len(results) >= 100-choose(text != "", 1, 0) {
				break
			}
		}
		if text != "" {
			// Keep Enter on the first matching command or title. Offer the same
			// query in message search without making users retype it.
			results = slices.Insert(results, min(1, len(results)), search)
		}
		return results
	}, nil)
	command := ui.Command{
		TestID: "command-palette", Label: d.Label, AutoFocus: true, NoFilter: true, Style: fill,
		PlaceholderFunc: l.CommandSearch, SearchLabelFunc: l.CommandSearch,
		OnQueryChange: query.Set, OnCancel: close,
		Items: func() []base.CommandItem {
			rows := actions.Get()
			items := make([]base.CommandItem, len(rows))
			for i, row := range rows {
				items[i] = row.CommandItem
			}
			return items
		},
		OnSelect: func(id string) {
			for _, row := range actions.GetUntracked() {
				if row.ID == id {
					close()
					row.run()
					return
				}
			}
		},
	}
	d.Children = []core.Node{core.View{StyleFunc: func() core.Style {
		return core.Style{Height: core.Pt(min(416, max(100, cx.Env().Window().Height-cx.Env().KeyboardHeight()-80)))}
	}, Children: []core.Node{command}}}
	return d
}
