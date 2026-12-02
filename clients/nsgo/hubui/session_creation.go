package hubui

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const projectChoiceInset core.Points = 10

type projectLocation struct{ Target, Provider, Path, Title string }

type projectOrderKey struct{ target, agent, path string }

// Rank host paths by the sidebar's tree traversal, including collapsed branches.
func (s *State) sidebarProjectOrder() map[projectOrderKey]int {
	order := map[projectOrderKey]int{}
	rank := 0
	var visit func([]*sessionTreeNode)
	visit = func(nodes []*sessionTreeNode) {
		for _, node := range nodes {
			if node.Kind != "project" {
				visit(node.Children)
				continue
			}
			rank++
			agent := ""
			if s.grouping == groupAgent {
				agent = node.Provider
			}
			add := func(target, path string) {
				key := projectOrderKey{target, agent, projectPath(path)}
				if order[key] == 0 {
					order[key] = rank
				}
				// Agents that can create here but have no sidebar branch share
				// the first occurrence of this host directory.
				key.agent = ""
				if order[key] == 0 {
					order[key] = rank
				}
			}
			for _, dir := range node.Directories {
				add(dir.Target, dir.Path)
			}
			for _, ss := range node.Sessions {
				add(str(ss, "deviceId"), projectDirectory(ss).Path)
			}
		}
	}
	visit(s.sessionTree(s.sidebarProjectSessions()))
	return order
}

func (s *State) openSessionCreation(project *directoryRow) {
	s.createProject = project
	s.dialog.Set("create")
}

func (s *State) canCreateAt(target, agent string) bool {
	s.read()
	if !s.connectionReady(target) {
		return false
	}
	for _, p := range s.workspaces[target].providers {
		if str(p, "id") == agent {
			return p["enabled"] != false && providerReady(p) && flag(object(p["capabilities"]), "create")
		}
	}
	return false
}

// Project paths belong to their host. Any creation-capable Agent on that same
// host can open the directory, including Agents with no session in it yet.
func (s *State) projectChoices(scope *directoryRow, registered map[string][]Object, order map[projectOrderKey]int) []projectLocation {
	type root struct{ target, path string }
	dirs := map[root]Directory{}
	add := func(target string, dir Directory) {
		if dir.Path != "" {
			dirs[root{target, dir.Key}] = dir
		}
	}
	for _, ss := range s.sessions {
		if s.removedSessions[sessionIdentity(ss)] {
			continue
		}
		target := str(ss, "deviceId")
		if scope != nil && (scope.Project != sessionProjectKey(ss) || scope.Target != "" && scope.Target != target || len(s.filters.Devices) > 0 && !s.filters.Devices[target]) {
			continue
		}
		add(target, projectDirectory(ss))
	}
	if scope == nil {
		for target, projects := range registered {
			for _, pr := range projects {
				_, roots := appendProjectDetails(nil, nil, Object{"deviceId": target, "project": pr, "cwd": str(pr, "root")})
				for _, r := range roots {
					add(target, projectDirectory(Object{"cwd": r.Path, "project": pr}))
				}
			}
		}
	}
	var out []projectLocation
	ranks := map[projectLocation]int{}
	deviceIndex := map[string]int{}
	for i, device := range s.devices {
		target := str(device, "id")
		deviceIndex[target] = i
		for _, p := range s.workspaces[target].providers {
			agent := str(p, "id")
			if !flag(object(p["capabilities"]), "create") || scope != nil && (scope.Provider != "" && scope.Provider != agent || len(s.filters.Agents) > 0 && !s.filters.Agents[agent]) {
				continue
			}
			for k, dir := range dirs {
				if k.target == target {
					loc := projectLocation{target, agent, dir.Path, dir.Title}
					out = append(out, loc)
					ranks[loc] = cmp.Or(order[projectOrderKey{target, agent, k.path}], order[projectOrderKey{target, "", k.path}], math.MaxInt)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b projectLocation) int {
		return cmp.Or(cmp.Compare(ranks[a], ranks[b]), cmp.Compare(a.Title, b.Title), cmp.Compare(deviceIndex[a.Target], deviceIndex[b.Target]),
			cmp.Compare(a.Path, b.Path), cmp.Compare(a.Provider, b.Provider))
	})
	return out
}

type projectPicker struct {
	s                  *State
	scope              *directoryRow
	query, target      *core.Signal[string]
	manual             *core.Signal[bool]
	feedback           *core.Signal[string]
	choices, locations *core.Memo[[]projectLocation]
	details            func(projectLocation) directoryRow
	filters            filterMenuModel
	create             func(projectLocation)
}

func (s *State) creationDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	l := locales.For(cx)
	ctx, cancel := context.WithCancel(s.ctx)
	cx.Cleanup(cancel)
	p := &projectPicker{s: s, scope: s.createProject, query: core.NewSignal(cx, ""), target: core.NewSignal(cx, ""), manual: core.NewSignal(cx, false), feedback: core.NewSignal(cx, "")}
	registered := map[string][]Object{}
	version := core.NewSignal(cx, 0)
	stamp := core.NewMemo(cx, func() uint64 { s.read(); return s.catalogueVersion })
	order := core.NewMemoFunc(cx, func() map[projectOrderKey]int {
		stamp.Get()
		return core.Untracked(cx, s.sidebarProjectOrder)
	}, nil)
	p.details = func(loc projectLocation) directoryRow {
		stamp.Get()
		version.Get()
		return s.projectLocationDetails(loc, registered[loc.Target])
	}
	all := core.NewMemoFunc(cx, func() []projectLocation {
		stamp.Get()
		version.Get()
		return s.projectChoices(p.scope, registered, order.Get())
	}, slices.Equal[[]projectLocation])
	p.locations = all
	filterRevision := core.NewSignal(cx, 0)
	p.filters = filterMenuModel{
		sessionFilters: &sessionFilters{},
		read:           func() { filterRevision.Get() },
		changed:        func() { filterRevision.Set(filterRevision.GetUntracked() + 1) },
		options: func(dimension string) []sessionFilterOption {
			devices, agents := map[string]bool{}, map[string]string{}
			for _, loc := range all.Get() {
				devices[loc.Target] = true
				agents[loc.Provider] = s.providerName(loc.Target, loc.Provider)
			}
			if dimension == "agent" {
				return sortedAgentOptions(agents)
			}
			var options []sessionFilterOption
			for _, d := range s.devices {
				id := str(d, "id")
				if devices[id] {
					options = append(options, sessionFilterOption{id, s.environmentName(id)})
				}
			}
			return options
		},
	}
	p.choices = core.NewMemoFunc(cx, func() []projectLocation {
		q := strings.ToLower(strings.TrimSpace(p.query.Get()))
		p.filters.read()
		var matches []projectLocation
		for _, loc := range all.Get() {
			if p.filters.matches(loc.Target, loc.Provider) && (q == "" || strings.Contains(strings.ToLower(loc.Title+" "+loc.Path), q)) {
				matches = append(matches, loc)
			}
		}
		return matches
	}, slices.Equal[[]projectLocation])
	if p.scope == nil {
		p.loadProjects(ctx, cx, registered, version)
	}
	p.create = func(loc projectLocation) {
		if loc.Path != "" && s.canCreateAt(loc.Target, loc.Provider) {
			if draft := s.newProjectDraft(loc); draft != nil {
				close()
				s.selectSession(draft)
			}
		}
	}
	d.LabelFunc = func() string {
		if p.manual.Get() {
			return l.NewProject()
		}
		return l.NewSession()
	}
	d.Style.Width = core.Pt(580)
	d.Style.CornerRadius = 16
	d.Style.Gap = 6
	d.Style.Padding = core.All(12)
	d.ContentStyle = core.Style{Gap: 6, Padding: core.All(12)}
	editing := core.NewSignal(cx, false)
	focusInput := func() { editing.Set(true) }
	blurInput := func() { editing.Set(false) }
	d.Children = []core.Node{
		core.Show{When: editing.Get, Then: func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
			return nil
		}},
		core.Show{When: p.manual.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{OnFocusIn: focusInput, OnFocusOut: blurInput, Children: []core.Node{p.manualView(cx)}}
		}, Else: func(cx *core.Scope) core.Node { return p.projectsView(cx) }},
		core.Show{When: func() bool { return p.feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, p.feedback.Get, 12, true) }},
	}
	header := core.Show{When: p.manual.Get, Then: func(cx *core.Scope) core.Node {
		return row(dynamicText(cx, func() string {
			if target := p.target.Get(); target != "" {
				s.read()
				return s.environmentName(target)
			}
			return l.ChooseProjectDevice()
		}, 14, false), spacer(), sidebarIconButton(cx, "back-to-projects", l.BackToProjects(), lucide.ArrowLeft, func() {
			p.feedback.Set("")
			if p.target.GetUntracked() != "" {
				p.target.Set("")
			} else {
				p.manual.Set(false)
			}
		}))
	}, Else: func(cx *core.Scope) core.Node {
		folder := sidebarIconButton(cx, "choose-other-folder", l.NewProject(), lucide.FolderPlus, func() {
			p.feedback.Set("")
			p.manual.Set(true)
		})
		open := core.NewSignal(cx, false)
		search := searchField{iconInset: projectChoiceInset, editorInput: editorInput{
			TestID: "project-search", Label: l.SearchProjects(), Ref: &core.Ref{},
			Value: p.query.Get, OnChange: p.query.Set, AutoFocus: cx.Env().Desktop(), OnFocus: focusInput, OnBlur: blurInput,
		}}
		cx.Effect(func() {
			if open.Get() {
				search.Ref.Blur()
			}
		})
		return row(search, p.s.filterMenu(cx, "project-picker", p.filters, open), folder)
	}}
	return modalWithHeader(cx, d, header)
}

func (p *projectPicker) loadProjects(ctx context.Context, cx *core.Scope, result map[string][]Object, version *core.Signal[int]) {
	type source struct{ target, agent string }
	var sources []source
	for _, d := range p.s.devices {
		target := str(d, "id")
		if !p.s.connectionReady(target) {
			continue
		}
		for _, a := range p.s.workspaces[target].providers {
			if providerReady(a) && flag(object(a["capabilities"]), "projectList") {
				sources = append(sources, source{target, str(a, "id")})
			}
		}
	}
	jobs := make(chan source, len(sources))
	for _, src := range sources {
		jobs <- src
	}
	close(jobs)
	for range min(4, len(sources)) {
		go func() {
			for src := range jobs {
				if ctx.Err() != nil {
					return
				}
				read, stop := context.WithTimeout(ctx, 10*time.Second)
				v, err := rpc(read, p.s.api, src.target, src.agent, "", "projects", Object{"fresh": true})
				stop()
				cx.Post(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						p.feedback.Set(p.s.environmentName(src.target) + " · " + locales.For(cx).ProjectListUnavailable())
						return
					}
					result[src.target] = append(result[src.target], objects(v)...)
					version.Set(version.GetUntracked() + 1)
				})
			}
		}()
	}
}

func (s *State) firstProjectAgent(target string) string {
	for _, agent := range s.workspaces[target].providers {
		id := str(agent, "id")
		if s.canCreateAt(target, id) {
			return id
		}
	}
	return ""
}

func (p *projectPicker) projectsView(cx *core.Scope) core.Node {
	const rowEstimate = 54
	l := locales.For(cx)
	return core.View{StyleFunc: func() core.Style {
		height := min(core.Points(max(1, len(p.locations.Get())))*rowEstimate, cx.Env().Window().Height*.36)
		return core.Style{Height: core.Pt(height), MinHeight: core.Pt(0)}
	}, Children: []core.Node{
		core.Show{When: func() bool { return len(p.choices.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.List{TestID: "project-choices", Style: fill, Count: func() int { return len(p.choices.Get()) }, Key: func(i int) any { return p.choices.Get()[i] }, EstimatedSize: rowEstimate, Row: func(cx *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					i := r.Index()
					choices := p.choices.Get()
					if i < 0 || i >= len(choices) {
						return nil
					}
					loc := choices[i]
					return core.Untracked(cx, func() core.Node { return p.projectRow(cx, loc) })
				})
			}}
		}, Else: func(cx *core.Scope) core.Node { return label(cx, l.NoProjectMatches(), 13, true) }},
	}}
}

func (p *projectPicker) projectRow(cx *core.Scope, loc projectLocation) core.Node {
	s := p.s
	id := projectChoiceID(loc)
	devicePath := func() string {
		s.read()
		return s.environmentName(loc.Target) + " · " + loc.Path
	}
	trigger := core.View{TestID: id, Role: core.RoleButton,
		LabelFunc: func() string {
			return strings.Join([]string{loc.Title, devicePath(), s.providerName(loc.Target, loc.Provider)}, " · ")
		},
		Disabled: func() bool { return !s.canCreateAt(loc.Target, loc.Provider) },
		OnPress:  func(core.PressEvent) { p.create(loc) },
		Style:    core.Style{Gap: 4, Padding: core.Symmetric(6, projectChoiceInset), MinHeight: core.Pt(52), CornerRadius: 8},
		StyleFunc: func() core.Style {
			st := pressStyle(cx)
			st.Disabled = &core.Style{Opacity: core.Alpha(.5)}
			return st
		},
		Children: []core.Node{
			singleLine(cx, func() string { return loc.Title }, 14, false),
			s.deviceAgentLine(cx, id, loc.Target, loc.Provider, dynamicText(cx, devicePath, 11, true)),
		},
	}
	menu := core.NewSignal(cx, false)
	return ui.ContextMenu{Trigger: trigger, Open: menu.Get, OnOpenChange: func(open bool, _ base.Reason) { menu.Set(open) },
		Children: []core.Node{core.Show{When: menu.Get, Then: func(cx *core.Scope) core.Node {
			item := core.NewMemoFunc(cx, func() directoryRow { return p.details(loc) }, nil)
			return s.groupInfo(cx, item.Get, false)
		}}},
	}
}
func projectChoiceID(loc projectLocation) string {
	return sessionFilterID("location", loc.Target+"\x00"+loc.Provider+"\x00"+loc.Path)
}

func (p *projectPicker) manualView(cx *core.Scope) core.Node {
	l := locales.For(cx)
	return core.Show{When: func() bool { return p.target.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		target := p.target.GetUntracked()
		browser := core.NewMemo(cx, func() string {
			p.s.read()
			for _, agent := range p.s.workspaces[target].providers {
				id := str(agent, "id")
				if p.s.canCreateAt(target, id) && flag(object(agent["capabilities"]), "directoryBrowse") {
					return id
				}
			}
			return ""
		})
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if agent := browser.Get(); agent != "" {
				return core.Untracked(cx, func() core.Node { return p.folderBrowser(cx, target, agent) })
			}
			path := core.NewSignal(cx, "")
			use := button(cx, "create-session-confirm", l.NewProject(), nil, "primary", func() {
				p.create(projectLocation{Target: target, Provider: p.s.firstProjectAgent(target), Path: strings.TrimSpace(path.GetUntracked())})
			}).(core.View)
			use.Disabled = func() bool {
				return strings.TrimSpace(path.Get()) == "" || p.s.firstProjectAgent(target) == ""
			}
			return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{formInput{TestID: "new-session-cwd", Label: l.ExecutionDirectory(), Placeholder: l.ExecutionDirectory(), Value: path.Get, OnChange: path.Set}, use}}
		})
	}, Else: func(cx *core.Scope) core.Node {
		return core.Scroll{TestID: "project-devices", StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .42)}
		}, Children: []core.Node{core.Each(func() []Object { p.s.read(); return p.s.devices }, func(d Object) string { return str(d, "id") }, func(cx *core.Scope, device func() Object, _ func() int) core.Node {
			id := str(device(), "id")
			name := func() string { p.s.read(); return p.s.environmentName(id) }
			reason := func() string {
				p.s.read()
				if !p.s.connectionReady(id) {
					return l.DeviceOffline()
				}
				if p.s.firstProjectAgent(id) == "" {
					return l.NoCreateAgent()
				}
				return ""
			}
			return core.View{TestID: "project-device-" + id, Role: core.RoleButton, LabelFunc: name,
				Disabled:  func() bool { return reason() != "" },
				OnPress:   func(core.PressEvent) { p.feedback.Set(""); p.target.Set(id) },
				Style:     core.Style{Direction: core.Row, Gap: 9, Padding: core.All(10), MinHeight: core.Pt(44), AlignItems: core.AlignCenter, CornerRadius: 8},
				StyleFunc: func() core.Style { st := pressStyle(cx); st.Disabled = &core.Style{Opacity: core.Alpha(.5)}; return st },
				Children:  []core.Node{p.s.hostGlyph(cx, id, 16), singleLine(cx, name, 14, false), spacer(), dynamicText(cx, reason, 11, true), glyph(cx, lucide.ChevronRight, 14)}}
		})}}
	}}
}
