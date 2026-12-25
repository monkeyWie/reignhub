package hubui

import (
	"cmp"
	"context"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const projectChoiceInset core.Points = 10

type projectLocation struct {
	History                                      *switchHistory
	Target, Provider, Path, Title, RepositoryKey string
	Model, Effort                                string
	NativeProjects                               map[string]string
	Owner, OwnerID                               string
}

type deviceProjectKey struct{ target, project string }

func (k deviceProjectKey) rowID() string {
	return sessionFilterID("location", k.target+"\x00"+k.project)
}

// All branches containing the same device/project share its first sidebar rank.
func (s *State) sidebarProjectOrder() map[deviceProjectKey]int {
	order := map[deviceProjectKey]int{}
	rank := 0
	var visit func([]*sessionTreeNode)
	visit = func(nodes []*sessionTreeNode) {
		for _, node := range nodes {
			if node.Kind != "project" {
				visit(node.Children)
				continue
			}
			rank++
			for _, ss := range node.Sessions {
				key := deviceProjectKey{str(ss, "deviceId"), node.Project}
				if order[key] == 0 {
					order[key] = rank
				}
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
	for _, p := range s.workspace(target).providers {
		if str(p, "id") == agent {
			return p["enabled"] != false && providerReady(p) && flag(object(p["capabilities"]), "create")
		}
	}
	return false
}

type projectChoice struct {
	directoryRow
	// Only the owning Agent accepts a native project ID. Scope each ID to
	// its checkout so switching Agents cannot attach a different project.
	definition    Object
	owner         string
	nativeIDs     map[string]map[string]string
	repositoryKey string
	multiRoot     bool
	recent        int64
	named         bool
}

func (c *projectChoice) addRecord(s *State, ss Object, dir Directory, nativeID string, session bool) {
	if assignedProjectID(ss) != "" && hasMultipleProjectRoots(ss) {
		c.multiRoot = true
	}
	if key := str(ss, "projectKey"); key != "" && !c.multiRoot {
		c.repositoryKey = key
	}
	oldPath := c.Path
	recent := sessionRecency(ss)
	if c.Path == "" || recent > c.recent || recent == c.recent && dir.Path < c.Path {
		c.Path, c.recent = dir.Path, recent
	}
	if c.Path != oldPath {
		c.definition, c.owner = nil, ""
	}
	named := str(object(ss["project"]), "name") != ""
	if c.Title == "" || named && !c.named || named == c.named && dir.Title < c.Title {
		c.Title, c.named = dir.Title, named
	}
	c.Repositories, c.Directories = appendProjectDetails(c.Repositories, c.Directories, ss)
	if session {
		c.Count++
		if s.sessionActive(ss) {
			c.Active++
		}
	}
	if nativeID != "" && dir.Key == projectPath(c.Path) && s.managesProject(str(ss, "deviceId"), s.sessionAgent(ss)) {
		pr := object(ss["project"])
		owner := s.sessionAgent(ss)
		if ref := object(pr["origin"]); str(ref, "id") != "" {
			owner = str(ref, "provider")
		}
		// Prefer a fresh registered definition from the owning Agent.
		if c.definition == nil || !session && owner == s.sessionAgent(ss) {
			c.definition, c.owner = pr, owner
		}
	}
	if nativeID != "" {
		if c.nativeIDs == nil {
			c.nativeIDs = map[string]map[string]string{}
		}
		path := dir.Key
		if c.nativeIDs[path] == nil {
			c.nativeIDs[path] = map[string]string{}
		}
		owner := s.sessionAgent(ss)
		if old := c.nativeIDs[path][owner]; old == "" || nativeID < old {
			c.nativeIDs[path][owner] = nativeID
		}
	}
}

func (s *State) projectChoices(scope *directoryRow, registered map[string][]Object, order map[deviceProjectKey]int) []projectChoice {
	choices := map[deviceProjectKey]*projectChoice{}
	// A registered directory may arrive without the Git identity known from history.
	repositories := map[groupDirectory]string{}
	for _, ss := range s.sessions {
		if repo := str(ss, "projectKey"); repo != "" && !s.removedSessions[sessionIdentity(ss)] && !(assignedProjectID(ss) != "" && hasMultipleProjectRoots(ss)) {
			k := groupDirectory{str(ss, "deviceId"), projectDirectory(ss).Key}
			if repositories[k] == "" || repo < repositories[k] {
				repositories[k] = repo
			}
		}
	}
	add := func(ss Object, registered bool, nativeID string) {
		target := str(ss, "deviceId")
		dir := projectDirectory(ss)
		if assignedProjectID(ss) != "" {
			dir.Path = cmp.Or(str(object(ss["project"]), "root"), projectRoots(ss)[0])
			dir.Key = projectPath(dir.Path)
		}
		if dir.Path == "" {
			return
		}
		if str(ss, "projectKey") == "" && (scope == nil || scope.Project != sessionProjectKey(ss)) {
			if repo := repositories[groupDirectory{target, dir.Key}]; repo != "" {
				ss = copyObject(ss)
				ss["projectKey"] = repo
			}
		}
		key := deviceProjectKey{target, sessionProjectKey(ss)}
		if scope != nil && (scope.Project != key.project || scope.Target != "" && scope.Target != target || len(s.filters.Devices) > 0 && !s.filters.Devices[target]) {
			return
		}
		c := choices[key]
		if c == nil {
			c = &projectChoice{directoryRow: directoryRow{ID: key.rowID(), Kind: "location", Target: target, Project: key.project}}
			choices[key] = c
		}
		c.addRecord(s, ss, dir, nativeID, !registered)
	}
	for _, ss := range s.sessions {
		if !s.removedSessions[sessionIdentity(ss)] {
			add(ss, false, assignedProjectID(ss))
		}
	}
	for target, records := range registered {
		for _, pr := range records {
			ss := Object{"deviceId": target, "providerId": str(pr, "providerId"), "project": pr, "cwd": str(pr, "root"), "projectAssigned": str(pr, "id") != ""}
			add(ss, true, str(pr, "nativeCreateId"))
		}
	}
	out := make([]projectChoice, 0, len(choices))
	deviceIndex := map[string]int{}
	for i, device := range s.devices {
		deviceIndex[str(device, "id")] = i
	}
	for _, c := range choices {
		out = append(out, *c)
	}
	rank := func(c projectChoice) int { return cmp.Or(order[deviceProjectKey{c.Target, c.Project}], math.MaxInt) }
	slices.SortFunc(out, func(a, b projectChoice) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Title, b.Title), cmp.Compare(deviceIndex[a.Target], deviceIndex[b.Target]), cmp.Compare(a.Path, b.Path), cmp.Compare(a.ID, b.ID))
	})
	return out
}

type projectPicker struct {
	s                  *State
	ctx                context.Context
	editor             *projectEditor
	saved              func(string, string, Object)
	scope              *directoryRow
	query, target      *core.Signal[string]
	manual             *core.Signal[bool]
	feedback           *core.Signal[string]
	choices, locations *core.Memo[[]projectChoice]
	filters            filterMenuModel
	create             func(projectLocation, ...string)
}

func (s *State) creationDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	l := locales.For(cx)
	ctx, cancel := context.WithCancel(s.ctx)
	cx.Cleanup(cancel)
	p := &projectPicker{s: s, ctx: ctx, scope: s.createProject, query: core.NewSignal(cx, ""), target: core.NewSignal(cx, ""), manual: core.NewSignal(cx, false), feedback: core.NewSignal(cx, "")}
	registered := map[string][]Object{}
	version := core.NewSignal(cx, 0)
	p.editor = newProjectEditor(cx, p)
	p.saved = func(target, agent string, project Object) {
		record := copyObject(project)
		record["providerId"], record["nativeCreateId"] = agent, str(project, "id")
		records := slices.DeleteFunc(registered[target], func(r Object) bool { return str(r, "id") == str(project, "id") && str(r, "providerId") == agent })
		registered[target] = append(records, record)
		version.Set(version.GetUntracked() + 1)
	}
	stamp := core.NewMemo(cx, func() uint64 { s.read(); return s.catalogueVersion })
	order := core.NewMemoFunc(cx, func() map[deviceProjectKey]int {
		stamp.Get()
		return core.Untracked(cx, s.sidebarProjectOrder)
	}, nil)
	all := core.NewMemoFunc(cx, func() []projectChoice {
		stamp.Get()
		version.Get()
		return s.projectChoices(p.scope, registered, order.Get())
	}, func(a, b []projectChoice) bool { return reflect.DeepEqual(a, b) })
	p.locations = all
	filterRevision := core.NewSignal(cx, 0)
	p.filters = filterMenuModel{
		sessionFilters: &sessionFilters{},
		read:           func() { filterRevision.Get() },
		changed:        func() { filterRevision.Set(filterRevision.GetUntracked() + 1) },
		options: func(dimension string) []sessionFilterOption {
			stamp.Get()
			devices, agents := map[string]bool{}, map[string]string{}
			ready := map[string]bool{}
			for _, loc := range all.Get() {
				if devices[loc.Target] {
					continue
				}
				for _, agent := range s.workspaces[loc.Target].providers {
					id := str(agent, "id")
					if p.eligibleAgent(id, agent) {
						devices[loc.Target] = true
						agents[id] = s.providerName(loc.Target, id)
						ready[id] = ready[id] || s.canCreateAt(loc.Target, id)
					}
				}
			}
			if dimension == "agent" {
				return sortedAgentOptions(agents, ready)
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
	p.choices = core.NewMemoFunc(cx, func() []projectChoice {
		q := strings.ToLower(strings.TrimSpace(p.query.Get()))
		p.filters.read()
		stamp.Get()
		var matches []projectChoice
		for _, loc := range all.Get() {
			if p.projectAgent(loc.Target, false) == "" {
				continue
			}
			if q == "" || strings.Contains(strings.ToLower(loc.Title+" "+loc.Path), q) || slices.ContainsFunc(loc.Directories, func(d groupDirectory) bool { return strings.Contains(strings.ToLower(d.Path), q) }) {
				matches = append(matches, loc)
			}
		}
		return matches
	}, func(a, b []projectChoice) bool { return reflect.DeepEqual(a, b) })
	if p.scope == nil {
		p.loadProjects(ctx, cx, registered, version)
	}
	origin := s.dialog.GetUntracked()
	p.create = func(loc projectLocation, roots ...string) {
		if origin != s.dialog.GetUntracked() {
			return
		}
		if loc.Path == "" || !s.canCreateAt(loc.Target, loc.Provider) {
			return
		}
		if origin == "create:home" {
			if pick := s.homeModels.GetUntracked(); pick != nil && pick.source == loc.Target && s.canCreateAt(loc.Target, pick.agent) && p.filters.matches(loc.Target, pick.agent) {
				loc.Provider, loc.Model, loc.Effort = pick.agent, pick.model, pick.effort
			}
		}
		if draft := s.newProjectDraft(loc, roots...); draft != nil {
			close()
			s.selectSession(draft)
			if origin == "create:home" {
				s.takeHomePrompt()
			}
		}
	}
	d.LabelFunc = func() string {
		if p.manual.Get() {
			return p.editor.title()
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
	feedback := core.Show{When: func() bool { return p.feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, p.feedback.Get, 12, true) }}
	escape := core.Show{When: editing.Get, Then: func(cx *core.Scope) core.Node {
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
		return nil
	}}
	return core.Show{When: p.manual.Get, Then: func(cx *core.Scope) core.Node {
		return p.editorDialog(cx, d, close)
	}, Else: func(cx *core.Scope) core.Node {
		d.Children = []core.Node{escape, p.projectsView(cx), feedback}
		folder := sidebarIconButton(cx, "choose-other-folder", l.NewProject(), lucide.FolderPlus, p.editor.start)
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
		return modalWithHeader(cx, d, row(search, p.s.filterMenu(cx, "project-picker", p.filters, open), folder))
	}}
}

func (p *projectPicker) editorDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	d.LabelFunc = p.editor.title
	d.ContentStyle = core.Style{Gap: 6, Padding: core.All(12)}
	d.Style.CornerRadius = 16
	editing := core.NewSignal(cx, false)
	focusInput := func() { editing.Set(true) }
	blurInput := func() { editing.Set(false) }
	escape := core.Show{When: editing.Get, Then: func(cx *core.Scope) core.Node {
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
		return nil
	}}
	feedback := core.Show{When: func() bool { return p.feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, p.feedback.Get, 12, true) }}
	return core.Show{When: func() bool { return p.editor.stage.Get() == "folders" }, Then: func(cx *core.Scope) core.Node {
		target := p.target.GetUntracked()
		return p.folderBrowser(cx, d, target, p.editor.agent(target), close)
	}, Else: func(cx *core.Scope) core.Node {
		form := d
		form.Style.Width = core.Pt(504)
		form.Style.Padding = core.All(18)
		form.Style.Gap = 14
		form.Children = []core.Node{escape, core.View{OnFocusIn: focusInput, OnFocusOut: blurInput, Children: []core.Node{p.manualView(cx)}}, feedback}
		form.Footer = []core.Node{core.Show{When: func() bool { return p.editor.stage.Get() == "form" }, Then: func(cx *core.Scope) core.Node { return p.editor.footer(cx) }}}
		return modalWithHeader(cx, form, p.editor.header(cx))
	}}
}

func (p *projectPicker) loadProjects(ctx context.Context, cx *core.Scope, result map[string][]Object, version *core.Signal[int]) {
	type source struct {
		target, agent string
		nativeCreate  bool
	}
	var sources []source
	for _, d := range p.s.devices {
		target := str(d, "id")
		if !p.s.connectionReady(target) {
			continue
		}
		for _, a := range p.s.workspaces[target].providers {
			if providerReady(a) && flag(object(a["capabilities"]), "projectList") {
				sources = append(sources, source{target, str(a, "id"), flag(object(a["capabilities"]), "projectCreate")})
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
				v, err := rpc(ctx, p.s.api, src.target, src.agent, "", "projects", Object{"fresh": true})
				cx.Post(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						p.feedback.Set(p.s.environmentName(src.target) + " · " + locales.For(cx).ProjectListUnavailable())
						return
					}
					for _, pr := range objects(v) {
						record := copyObject(pr)
						record["providerId"] = src.agent
						if src.nativeCreate {
							record["nativeCreateId"] = str(pr, "id")
						}
						result[src.target] = append(result[src.target], record)
					}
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

func (p *projectPicker) eligibleAgent(id string, agent Object) bool {
	return flag(object(agent["capabilities"]), "create") && (p.scope == nil || (p.scope.Provider == "" || p.scope.Provider == id) && (len(p.s.filters.Agents) == 0 || p.s.filters.Agents[id]))
}

// Filters choose the draft's initial Agent. The composer can change it until send.
func (p *projectPicker) projectAgent(target string, ready bool) string {
	p.filters.read()
	for _, agent := range p.s.workspaces[target].providers {
		id := str(agent, "id")
		if p.eligibleAgent(id, agent) && p.filters.matches(target, id) && (!ready || p.s.canCreateAt(target, id)) {
			return id
		}
	}
	return ""
}

func (p *projectPicker) projectsView(cx *core.Scope) core.Node {
	const rowEstimate = 54
	l := locales.For(cx)
	return core.View{TestID: "project-search-results", StyleFunc: func() core.Style {
		height := min(core.Points(max(1, len(p.locations.Get())))*rowEstimate, cx.Env().Window().Height*.36)
		return core.Style{Height: core.Pt(height), MinHeight: core.Pt(0)}
	}, Children: []core.Node{
		core.Show{When: func() bool { return len(p.choices.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.List{TestID: "project-choices", Style: fill, Count: func() int { return len(p.choices.Get()) }, Key: func(i int) any { return p.choices.Get()[i].ID }, EstimatedSize: rowEstimate, Row: func(cx *core.Scope, r core.ListRow) core.Node {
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
		}, Else: func(cx *core.Scope) core.Node {
			return emptySearchResults(cx, "project-search-empty", l.NoProjectMatches())
		}},
	}}
}

func (p *projectPicker) projectRow(cx *core.Scope, loc projectChoice) core.Node {
	s := p.s
	id := loc.ID
	devicePath := func() string {
		s.read()
		return s.environmentName(loc.Target) + " · " + loc.Path
	}
	trigger := core.View{TestID: id, Role: core.RoleButton,
		LabelFunc: func() string {
			return loc.Title + " · " + devicePath()
		},
		Disabled: func() bool { s.read(); return p.projectAgent(loc.Target, true) == "" },
		OnPress: func(core.PressEvent) {
			agent := p.projectAgent(loc.Target, true)
			if agent == "" {
				return
			}
			native := map[string]string{}
			for _, pr := range s.workspaces[loc.Target].providers {
				id := str(pr, "id")
				if projectID := loc.nativeIDs[projectPath(loc.Path)][id]; projectID != "" && flag(object(pr["capabilities"]), "projectCreate") {
					native[id] = projectID
				}
			}
			var roots []string
			if loc.multiRoot {
				for _, dir := range loc.Directories {
					roots = append(roots, dir.Path)
				}
			}
			location := projectLocation{Target: loc.Target, Provider: agent, Path: loc.Path, Title: loc.Title, RepositoryKey: loc.repositoryKey, NativeProjects: native}
			if loc.definition != nil {
				location.Owner, location.OwnerID = loc.owner, projectOwnerID(loc.definition)
				location.Path = cmp.Or(str(loc.definition, "root"), location.Path)
				roots = projectRoots(Object{"project": loc.definition, "cwd": location.Path})
			}
			p.create(location, roots...)
		},
		Style: core.Style{Gap: 4, Padding: core.Symmetric(6, projectChoiceInset), MinHeight: core.Pt(52), CornerRadius: 8},
		StyleFunc: func() core.Style {
			st := pressStyle(cx)
			st.Disabled = &core.Style{Opacity: core.Alpha(.5)}
			return st
		},
		Children: []core.Node{
			singleLine(cx, func() string { return loc.Title }, 14, false),
			s.deviceAgentLine(cx, id, loc.Target, "", dynamicText(cx, devicePath, 11, true)),
		},
	}
	item := func() directoryRow { return loc.directoryRow }
	if cx.Env().Desktop() {
		return detailsHoverCard(cx, trigger, s.groupInfo(cx, item))
	}
	menu := core.NewSignal(cx, false)
	return ui.ContextMenu{Trigger: trigger, Open: menu.Get, OnOpenChange: func(open bool, _ base.Reason) { menu.Set(open) },
		Children: []core.Node{core.Show{When: menu.Get, Then: func(cx *core.Scope) core.Node {
			return s.groupInfo(cx, item)
		}}},
	}
}
func (p *projectPicker) manualView(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.editor.stage.Get() {
		case "reading", "failed", "unknown", "unregistered":
			return p.editor.readStatus(cx)
		case "matches":
			return p.editor.matchList(cx)
		case "form":
			target := p.target.Get()
			return core.Untracked(cx, func() core.Node { return p.editor.form(cx, target) })
		}
		return p.deviceChoices(cx, func(id string) { p.feedback.Set(""); p.target.Set(id); p.editor.stage.Set("form") })
	})
}

func (p *projectPicker) deviceChoices(cx *core.Scope, selectDevice func(string)) core.Node {
	l := locales.For(cx)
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
			if p.editor.agent(id) == "" {
				return l.NoCreateAgent()
			}
			return ""
		}
		return core.View{TestID: "project-device-" + id, Role: core.RoleButton, LabelFunc: name,
			Disabled:  func() bool { return reason() != "" },
			OnPress:   func(core.PressEvent) { selectDevice(id) },
			Style:     core.Style{Direction: core.Row, Gap: 9, Padding: core.All(10), MinHeight: core.Pt(44), AlignItems: core.AlignCenter, CornerRadius: 8},
			StyleFunc: func() core.Style { st := pressStyle(cx); st.Disabled = &core.Style{Opacity: core.Alpha(.5)}; return st },
			Children:  []core.Node{p.s.hostGlyph(cx, id, 16), singleLine(cx, name, 14, false), spacer(), dynamicText(cx, reason, 11, true), core.Show{When: func() bool { return p.target.Get() == id }, Then: func(cx *core.Scope) core.Node { return glyph(cx, lucide.Check, 14) }}}}
	})}}
}
