package hubui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type projectEditRef struct{ target, owner, id string }

// Only explicit assignments participate in membership and draft updates.
func (s *State) sessionProjectRef(ss Object) projectEditRef {
	if assignedProjectID(ss) == "" {
		return projectEditRef{}
	}
	return sourceProjectRef(str(ss, "deviceId"), s.sessionAgent(ss), object(ss["project"]))
}

func sourceProjectRef(target, owner string, project Object) projectEditRef {
	id := str(project, "id")
	if origin := object(project["origin"]); str(origin, "id") != "" {
		owner, id = str(origin, "provider"), str(origin, "id")
	}
	return projectEditRef{target, owner, id}
}

// A directory-only session can look up a project on demand. Never infer
// membership from that lookup or use a different device's project group.
func (s *State) projectEditTarget(ss Object) projectEditRef {
	if ref := s.sessionProjectRef(ss); ref.id != "" {
		return ref
	}
	target, agent := str(ss, "deviceId"), s.sessionAgent(ss)
	if projectDirectory(ss).Key != "" && s.managesProject(target, agent) {
		return projectEditRef{target: target, owner: agent}
	}
	return projectEditRef{}
}

func (r projectEditRef) available(s *State) bool {
	s.read()
	caps := s.sessionMenuCapabilities(Object{"deviceId": r.target, "providerId": r.owner})
	return r.owner != "" && s.connectionReady(r.target) && flag(caps, "projectManage") && (r.id != "" || flag(caps, "projectList"))
}

func (s *State) editProjectDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	ref := s.projectEditTarget(s.sessionMenuTarget)
	ctx, cancel := context.WithCancel(s.ctx)
	cx.Cleanup(cancel)
	p := &projectPicker{s: s, ctx: ctx, target: core.NewSignal(cx, ref.target), feedback: core.NewSignal(cx, "")}
	p.editor = newProjectEditor(cx, p)
	p.editor.ref, p.editor.close = ref, close
	if ref.id == "" {
		p.editor.lookup.agent = ref.owner
		p.editor.lookup.key = projectDirectory(s.sessionMenuTarget).Key
	}
	p.editor.load()
	return p.editorDialog(cx, d, close)
}

type projectEditMatch struct {
	ref           projectEditRef
	name, folders string
}

func projectUsesFolder(project Object, key string) bool {
	if key == "" {
		return false
	}
	return projectPath(str(project, "root")) == key || slices.ContainsFunc(projectRoots(Object{"project": project}), func(path string) bool { return projectPath(path) == key })
}

func matchingProjects(r projectEditRef, key string, projects []Object) []projectEditMatch {
	seen := map[projectEditRef]bool{}
	var matches []projectEditMatch
	for _, project := range projects {
		ref := sourceProjectRef(r.target, r.owner, project)
		if ref.id == "" || ref.owner == "" || seen[ref] || !projectUsesFolder(project, key) {
			continue
		}
		seen[ref] = true
		row := Object{"project": project, "cwd": str(project, "root")}
		matches = append(matches, projectEditMatch{ref, projectDirectory(row).Title, strings.Join(projectRoots(row), " · ")})
	}
	return matches
}

func (e *projectEditor) matchList(cx *core.Scope) core.Node {
	list := core.Scroll{TestID: "project-edit-choices", StyleFunc: func() core.Style {
		return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .48)}
	}}
	for i, match := range e.matches {
		list.Children = append(list.Children, core.View{
			TestID: "project-edit-choice-" + strconv.Itoa(i), Role: core.RoleButton, Label: match.name + " · " + match.folders,
			Style:     core.Style{MinHeight: core.Pt(52), Gap: 4, Padding: core.Symmetric(8, projectChoiceInset), CornerRadius: 8},
			StyleFunc: func() core.Style { return pressStyle(cx) },
			Children:  []core.Node{label(cx, match.name, 14, false), label(cx, match.folders, 12, true)},
			OnPress: func(core.PressEvent) {
				e.ref = match.ref
				e.load()
			},
		})
	}
	return list
}

func (e *projectEditor) findProjects() {
	p, r, key := e.p, e.ref, e.lookup.key
	go func() {
		v, err := rpc(p.ctx, p.s.api, r.target, r.owner, "", "projects", Object{"fresh": true})
		e.cx.Post(func() {
			if p.ctx.Err() != nil {
				return
			}
			if err != nil {
				e.stage.Set("failed")
				return
			}
			e.matches = matchingProjects(r, key, objects(v))
			switch len(e.matches) {
			case 0:
				e.stage.Set("unregistered")
			case 1:
				e.ref = e.matches[0].ref
				e.load()
			default:
				e.stage.Set("matches")
			}
		})
	}()
}

func (e *projectEditor) load() {
	p, r := e.p, e.ref
	e.stage.Set("reading")
	if !r.available(p.s) {
		e.stage.Set("failed")
		return
	}
	if r.id == "" {
		e.findProjects()
		return
	}
	go func() {
		project, err := syncProject(p.ctx, p.s.api, r.target, r.owner, r.owner, r.id)
		e.cx.Post(func() {
			if p.ctx.Err() != nil {
				return
			}
			if err != nil || str(project, "id") != r.id || str(object(project["origin"]), "id") != "" {
				e.stage.Set("failed")
				return
			}
			if e.lookup.key != "" && !projectUsesFolder(project, e.lookup.key) {
				e.stage.Set("failed")
				return
			}
			// Once verified, reload this exact project after an uncertain save,
			// even when that edit may have removed the matching folder.
			e.lookup.key = ""
			e.forms = map[string]*projectForm{r.target: {name: str(project, "name"), roots: slices.Clone(projectRoots(Object{"project": project, "cwd": str(project, "root")}))}}
			e.stage.Set("form")
		})
	}()
}

func (e *projectEditor) readStatus(cx *core.Scope) core.Node {
	l := locales.For(cx)
	panel := core.View{Style: core.Style{MinHeight: core.Pt(138), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12}}
	if e.stage.Get() == "reading" {
		panel.Children = []core.Node{actionSpinner(cx, "project-reading", l.EditProject(), false, 18)}
	} else {
		message := l.ProjectReadFailed()
		switch e.stage.Get() {
		case "unknown":
			message = l.ProjectEditUnknown()
		case "unregistered":
			message = l.ProjectNotRegistered()
		}
		msg := label(cx, message, 13, true)
		msg.Style.TextAlign = core.TextAlignCenter
		msg.Role = core.RoleStatus
		panel.Children = []core.Node{msg, button(cx, "project-reload", l.ProjectReload(), lucide.RefreshCw, "outline", func() {
			if e.lookup.key != "" {
				e.ref = projectEditRef{target: e.ref.target, owner: e.lookup.agent}
			}
			e.load()
		})}
	}
	return panel
}

func (e *projectEditor) finishEdit(project Object, err error) {
	p, r := e.p, e.ref
	if err == nil && str(project, "id") == r.id && str(project, "root") != "" {
		p.s.applyProjectEdit(r, project)
		if p.ctx.Err() == nil {
			e.close()
		}
		return
	}
	if p.ctx.Err() != nil {
		return
	}
	if err == nil || control.OutcomeUnknown(err) || transportError(err) || errors.Is(err, context.DeadlineExceeded) {
		e.stage.Set("unknown")
		return
	}
	p.feedback.Set(locales.For(e.cx).ProjectSaveFailed())
}

// Update only references to this exact source on this device. Existing
// sessions keep their working directory. Unsent drafts use the new primary.
func (s *State) applyProjectEdit(r projectEditRef, project Object) {
	w, ok := s.workspaces[r.target]
	if !ok {
		return
	}
	path := str(project, "root")
	roots := projectRoots(Object{"project": project, "cwd": path})
	update := func(ss Object) Object {
		if s.sessionProjectRef(ss) != r {
			return ss
		}
		next := copyObject(ss)
		pr := copyObject(object(ss["project"]))
		pr["name"], pr["root"], pr["roots"] = project["name"], path, roots
		next["project"] = pr
		return next
	}
	w.sessions = slices.Clone(w.sessions)
	for i, row := range w.sessions {
		if str(row, "deviceId") == "" {
			if assignedProjectID(row) == "" {
				continue
			}
			row = copyObject(row)
			row["deviceId"] = r.target
		}
		w.sessions[i] = update(row)
	}
	s.workspaces[r.target] = w
	s.selected = update(s.selected)
	changed := false
	for _, d := range s.projectDrafts {
		if d == nil || d.Creating || s.sessionProjectRef(s.draftSummary(d)) != r {
			continue
		}
		if projectPath(path) != projectPath(d.Path) {
			d.ProjectKey = ""
		}
		d.Path, d.ProjectName, d.ProjectRoots = path, str(project, "name"), slices.Clone(roots)
		if s.projectDraft(s.selected) == d {
			s.selected = s.draftSummary(d)
		}
		changed = true
	}
	if changed {
		s.saveProjectDrafts()
	}
	s.publishWorkspaces()
	s.changed()
}
