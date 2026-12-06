package hubui

import (
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type projectFilterOption struct{ key, title, detail, searchable string }

func (s *State) projectFilterOptions() []projectFilterOption {
	sessions := slices.DeleteFunc(uniqueSessions(s.sessions), func(ss Object) bool { return s.removedSessions[sessionIdentity(ss)] })
	projects := s.sessionTreeBy(sessions, groupProject)
	names := make(map[string]int, len(projects))
	for _, project := range projects {
		names[project.Title]++
	}
	options := make([]projectFilterOption, 0, len(projects))
	for _, project := range projects {
		terms := []string{project.Title}
		detail := ""
		for _, dir := range project.Directories {
			location := s.environmentName(dir.Target) + " · " + dir.Path
			terms = append(terms, location)
			if names[project.Title] > 1 && detail == "" {
				detail = location
			}
		}
		if names[project.Title] > 1 && detail == "" {
			detail = s.environmentName(project.Target)
		}
		options = append(options, projectFilterOption{key: project.Project, title: project.Title, detail: detail, searchable: strings.ToLower(strings.Join(terms, "\n"))})
	}
	return options
}

func (s *State) projectFilterMenu(cx *core.Scope, f filterMenuModel) core.Node {
	l := locales.For(cx)
	items := core.Func(func(cx *core.Scope) core.Node { return s.projectFilterChoices(cx, f) })
	return sessionFilterSubmenu(cx, "filter-menu-project", l.FilterProjects(), lucide.Folder, func() int { f.read(); return len(f.Projects) }, []core.Node{items})
}

func (s *State) projectFilterChoices(cx *core.Scope, f filterMenuModel) core.Node {
	l := locales.For(cx)
	query := core.NewSignal(cx, "")
	revision := core.NewMemo(cx, func() uint64 { s.read(); return s.catalogueVersion })
	options := core.NewMemoFunc(cx, func() []projectFilterOption { revision.Get(); return s.projectFilterOptions() }, slices.Equal[[]projectFilterOption])
	matches := core.NewMemoFunc(cx, func() []projectFilterOption {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		if q == "" {
			return options.Get()
		}
		var result []projectFilterOption
		for _, opt := range options.Get() {
			if strings.Contains(opt.searchable, q) {
				result = append(result, opt)
			}
		}
		return result
	}, slices.Equal[[]projectFilterOption])
	search := searchField{iconInset: 10, editorInput: editorInput{TestID: "project-filter-search", Label: l.SearchProjects(), Value: query.Get, OnChange: query.Set}}
	all := sessionFilterChoice(cx, "filter-project-all", l.FilterAll, nil, func() bool { f.read(); return len(f.Projects) == 0 }, func() { f.Projects = nil; f.changed() })
	limit := func() core.Points { return max(0, min(230, (cx.Env().Window().Height-cx.Env().KeyboardHeight())*.42)) }
	list := core.Show{When: func() bool { return len(matches.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{TestID: "project-filter-results", Behavior: core.ScrollBehavior{KeyboardShouldPersistTaps: core.KeyboardTapsAlways}, StyleFunc: func() core.Style {
			if ui.Touch(cx) && len(options.Get()) >= 5 {
				return core.Style{Height: core.Pt(limit())}
			}
			return core.Style{MaxHeight: core.Pt(limit()), MinHeight: core.Pt(0)}
		}, Children: []core.Node{core.Each(matches.Get, func(o projectFilterOption) string { return o.key }, func(cx *core.Scope, opt func() projectFilterOption, _ func() int) core.Node {
			key := opt().key
			title := func() string { return opt().title }
			return sessionFilterChoice(cx, sessionFilterID("project", key), title, glyph(cx, lucide.Folder, 15),
				func() bool { f.read(); return f.Projects[key] },
				func() { f.toggle(&f.Projects, key) },
				func() string { return opt().detail })
		})}}
	}, Else: func(cx *core.Scope) core.Node {
		empty := emptySearchResults(cx, "project-filter-empty", l.NoProjectMatches())
		empty.StyleFunc = func() core.Style {
			h := min(limit(), max(64, core.Points(len(options.Get()))*choose(ui.Touch(cx), core.Points(44), 34)))
			if ui.Touch(cx) && len(options.Get()) >= 5 {
				h = limit()
			}
			return core.Style{Height: core.Pt(h)}
		}
		return empty
	}}

	return core.View{Style: core.Style{MinWidth: core.Pt(0)}, Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(choose(ui.Touch(cx), core.Points(44), 36))}, Children: []core.Node{search}}, all, ui.MenuSeparator{}, list}}
}
