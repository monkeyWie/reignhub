package hubui

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type projectForm struct {
	name  string
	roots []string
}
type projectEditor struct {
	p          *projectPicker
	cx         *core.Scope
	stage      *core.Signal[string]
	revision   *core.Signal[int]
	forms      map[string]*projectForm
	owner, id  string
	readCancel context.CancelFunc
}

func newProjectEditor(cx *core.Scope, p *projectPicker) *projectEditor {
	return &projectEditor{p: p, cx: cx, stage: core.NewSignal(cx, "devices"), revision: core.NewSignal(cx, 0)}
}
func (s *State) managesProject(target, agent string) bool {
	for _, a := range s.workspace(target).providers {
		if str(a, "id") == agent {
			return flag(object(a["capabilities"]), "projectManage")
		}
	}
	return false
}
func projectOwnerID(pr Object) string {
	if ref := object(pr["origin"]); str(ref, "id") != "" {
		return str(ref, "id")
	}
	return str(pr, "id")
}
func (e *projectEditor) agent(target string) string {
	if e.owner != "" {
		return e.owner
	}
	for _, a := range e.p.s.workspace(target).providers {
		id := str(a, "id")
		if e.p.s.canCreateAt(target, id) && e.p.s.managesProject(target, id) {
			return id
		}
	}
	return ""
}
func (p *projectPicker) choiceWithEdit(cx *core.Scope, c projectChoice) core.Node {
	entry := p.projectRow(cx, c)
	if c.definition == nil {
		return entry
	}
	return row(core.View{Style: core.Style{FlexGrow: 1, Width: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{entry}}, sidebarIconButton(cx, "edit-"+c.ID, locales.For(cx).EditProject(), lucide.Pencil, func() { p.editor.start(&c) }))
}
func (e *projectEditor) start(c *projectChoice) {
	if e.readCancel != nil {
		e.readCancel()
	}
	e.owner, e.id = "", ""
	e.forms = map[string]*projectForm{}
	e.p.feedback.Set("")
	e.p.target.Set("")
	e.stage.Set("devices")
	if c != nil {
		e.owner, e.id = c.owner, projectOwnerID(c.definition)
		e.p.target.Set(c.Target)
		e.stage.Set("reading")
		read, cancel := context.WithCancel(e.p.ctx)
		e.readCancel = cancel
		target, owner, id := c.Target, e.owner, e.id
		go func() {
			ctx, stop := context.WithTimeout(read, 10*time.Second)
			defer stop()
			project, err := syncProject(ctx, e.p.s.api, target, owner, owner, id)
			e.cx.Post(func() {
				if read.Err() != nil {
					return
				}
				cancel()
				if err != nil {
					e.p.feedback.Set(err.Error())
					e.p.manual.Set(false)
					return
				}
				e.forms[target] = &projectForm{name: str(project, "name"), roots: slices.Clone(projectRoots(Object{"project": project}))}
				e.stage.Set("form")
			})
		}()

	}
	if c == nil {
		for _, device := range e.p.s.devices {
			id := str(device, "id")
			if e.agent(id) != "" {
				e.p.target.Set(id)
				e.stage.Set("form")
				break
			}
		}
	}
	e.p.manual.Set(true)
}
func (e *projectEditor) title() string {
	l := locales.For(e.cx)
	if e.stage.Get() == "folders" {
		return l.ChooseOtherFolder()
	}
	if e.id != "" {
		return l.EditProject()
	}
	return l.NewProject()
}
func (e *projectEditor) back() {
	if e.p.s.actionPending("save-project") {
		return
	}
	if e.readCancel != nil {
		e.readCancel()
	}
	e.p.feedback.Set("")
	switch e.stage.GetUntracked() {
	case "folders":
		e.stage.Set("form")
	case "devices":
		if e.p.target.GetUntracked() != "" {
			e.stage.Set("form")
			return
		}
		fallthrough
	default:
		e.p.manual.Set(false)
	}
}
func (e *projectEditor) formData(target string) *projectForm {
	f := e.forms[target]
	if f == nil {
		f = &projectForm{}
		e.forms[target] = f
	}
	return f
}
func (e *projectEditor) changed() { e.revision.Set(e.revision.GetUntracked() + 1) }
func (e *projectEditor) add(target, path string) {
	f := e.formData(target)
	if !slices.ContainsFunc(f.roots, func(r string) bool { return projectPath(r) == projectPath(path) }) {
		f.roots = append(f.roots, path)
	}
	e.changed()
	e.stage.Set("form")
}
func (e *projectEditor) header(cx *core.Scope) core.Node {
	l := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		stage := e.stage.Get()
		if stage == "devices" {
			return row(sidebarIconButton(cx, "back-to-projects", l.BackToProjects(), lucide.ArrowLeft, e.back), label(cx, l.ChooseProjectDevice(), 16, false))
		}
		return dialogHeader(cx, "project-editor-close", e.title(), e.back)
	})
}

func projectField(cx *core.Scope, title string, control core.Node) core.Node {
	caption := label(cx, title, 13, false)
	caption.Style.FontWeight = core.FontWeightMedium
	return core.View{Style: core.Style{Gap: 7}, Children: []core.Node{caption, control}}
}

func projectInputStyle(cx *core.Scope) core.Style {
	height := choose(ui.Touch(cx), core.Points(44), 40)
	return core.Style{Height: core.Pt(height), MinHeight: core.Pt(height), FlexShrink: core.Shrink(0), CornerRadius: 8, Padding: core.Symmetric(0, 12), FontSize: 14}
}

func (e *projectEditor) form(cx *core.Scope, target string) core.Node {
	l := locales.For(cx)
	f := e.formData(target)
	field := projectInputStyle(cx)
	name := formInput{TestID: "project-name", Label: l.OptionalProjectName(), Placeholder: l.ProjectNamePlaceholder(), Value: func() string { return f.name }, OnChange: func(v string) { f.name = v }, Disabled: e.saving, Style: field}
	return core.View{Style: core.Style{Gap: 18}, Children: []core.Node{
		projectField(cx, l.OptionalProjectName(), name),
		projectField(cx, l.ProjectDevice(), e.deviceField(cx, target, field)),
		projectField(cx, l.SourceFolders(), e.folders(cx, f)),
	}}
}

func (e *projectEditor) saving() bool { return e.p.s.actionPending("save-project") }

func (e *projectEditor) deviceField(cx *core.Scope, target string, field core.Style) core.Node {
	name := func() string { e.p.s.read(); return e.p.s.environmentName(target) }
	title := singleLine(cx, name, 14, false)
	title.Style.FlexGrow = 1
	nodes := []core.Node{e.p.s.hostGlyph(cx, target, 16), title}
	field = field.Merge(core.Style{Direction: core.Row, Gap: 9, AlignItems: core.AlignCenter, BorderWidth: 1})
	colors := ui.ColorsOf(cx)
	surface := func() core.Style { return core.Style{Background: colors.Field(), BorderColor: colors.FieldBorder()} }
	if e.id != "" {
		return core.View{TestID: "project-change-device", Role: core.RoleButton, LabelFunc: name, Disabled: func() bool { return true }, Style: field, StyleFunc: surface, Children: nodes}
	}
	open := core.NewSignal(cx, false)
	width := core.NewSignal(cx, core.Points(0))
	nodes = append(nodes, glyph(cx, lucide.ChevronDown, 15))
	return base.Popover{TestID: "project-change-device", LabelFunc: name, Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) {
		if !v || !e.saving() {
			open.Set(v)
		}
	},
		Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 8,
		Style: field, StyleFunc: func() core.Style {
			return surface().Merge(core.Style{Hover: &core.Style{BorderColor: ui.Mix(colors.FieldBorder(), colors.Text(), .25)}, FocusVisible: &core.Style{OutlineColor: palette(cx).focus, OutlineWidth: 2}})
		},
		Trigger:    core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: nodes},
		OnLayout:   func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		PopupStyle: core.Style{Padding: core.All(4), CornerRadius: 9, BorderWidth: 1}, PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Width: core.Pt(width.Get()), Background: c.elevated, BorderColor: c.border, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 4}, Blur: 14, Color: core.RGB(0).Faded(.12)}}}
		},
		Children: []core.Node{e.p.deviceChoices(cx, func(id string) { open.Set(false); e.p.feedback.Set(""); e.p.target.Set(id) })},
	}
}

func (e *projectEditor) folders(cx *core.Scope, f *projectForm) core.Node {
	l := locales.For(cx)
	add := func() { e.stage.Set("folders") }
	return core.Show{When: func() bool { e.revision.Get(); return len(f.roots) > 0 }, Then: func(cx *core.Scope) core.Node {
		rows := core.Each(func() []string { e.revision.Get(); return slices.Clone(f.roots) }, func(dir string) string { return dir }, func(cx *core.Scope, path func() string, index func() int) core.Node {
			return e.folderRow(cx, f, path(), index)
		})
		more := leftButton(button(cx, "project-add-folder", l.AddProjectFolder(), lucide.FolderPlus, "ghost", add)).(core.View)
		more.Disabled = e.saving
		more.Style.MinHeight, more.Style.CornerRadius = core.Pt(44), 0
		return core.View{Style: core.Style{CornerRadius: 9, Overflow: core.Hidden, BorderWidth: 1}, StyleFunc: func() core.Style { return core.Style{BorderColor: ui.ColorsOf(cx).FieldBorder()} },
			Children: []core.Node{core.Scroll{StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(min(216, cx.Env().Window().Height*.25))} }, Children: []core.Node{rows}}, more}}
	}, Else: func(cx *core.Scope) core.Node {
		empty := button(cx, "project-add-folder", l.ChooseProjectFolder(), nil, "ghost", add).(core.View)
		empty.Disabled = e.saving
		empty.Style = core.Style{Height: core.Pt(108), CornerRadius: 9, BorderWidth: 1, BorderStyle: core.BorderDashed, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 8}
		empty.StyleFunc = func() core.Style { return pressStyle(cx).Merge(core.Style{BorderColor: ui.ColorsOf(cx).FieldBorder()}) }
		empty.Children = []core.Node{core.View{Style: core.Style{Width: core.Pt(34), Height: core.Pt(34), CornerRadius: 17, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{glyph(cx, lucide.FolderPlus, 17)}}, label(cx, l.ChooseProjectFolder(), 14, false)}
		return empty
	}}
}

func (e *projectEditor) folderRow(cx *core.Scope, f *projectForm, dir string, index func() int) core.Node {
	l := locales.For(cx)
	id := sessionFilterID("root", dir)
	full := core.NewSignal(cx, false)
	name := path.Base(strings.ReplaceAll(dir, "\\", "/"))
	folder := core.View{TestID: "name-" + id, Role: core.RoleButton, Label: dir, Tooltip: tooltipCard(cx, label(cx, dir, 12, false)),
		OnPress: func(core.PressEvent) { full.Set(!full.GetUntracked()) }, Expanded: full.Get, ShowsExpanded: true,
		Style: core.Style{FlexGrow: 1, Width: core.Pt(0), MinWidth: core.Pt(0), MinHeight: core.Pt(44), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
		Children: []core.Node{glyph(cx, lucide.Folder, 16), singleLine(cx, func() string {
			e.revision.Get()
			for _, other := range f.roots {
				if other != dir && strings.EqualFold(path.Base(strings.ReplaceAll(other, "\\", "/")), name) {
					return strings.ReplaceAll(dir, "\\", "/")
				}
			}
			return name
		}, 14, false)}}
	primary := core.Show{When: func() bool { return index() == 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Symmetric(2, 7), BorderWidth: 1, CornerRadius: 5}, StyleFunc: func() core.Style { return core.Style{BorderColor: ui.ColorsOf(cx).FieldBorder()} }, Children: []core.Node{label(cx, l.PrimaryFolder(), 12, true)}}
	}, Else: func(cx *core.Scope) core.Node {
		set := button(cx, "primary-"+id, l.SetPrimaryFolder(), nil, "ghost", func() {
			i := index()
			copy(f.roots[1:i+1], f.roots[:i])
			f.roots[0] = dir
			e.changed()
		}).(core.View)
		set.Disabled = e.saving
		set.Style.Padding = core.Symmetric(4, 6)
		set.Style.MinHeight = core.Pt(choose(ui.Touch(cx), core.Points(44), 32))
		set.Children = []core.Node{label(cx, l.SetPrimaryFolder(), 12, true)}
		return set
	}}
	remove := labelledIconButton(cx, "remove-"+id, l.MenuRemove(), lucide.X, func() {
		i := index()
		f.roots = slices.Delete(f.roots, i, i+1)
		e.changed()
	}).(core.View)
	remove.Disabled = e.saving
	move := core.Show{When: func() bool { return index() > 1 }, Then: func(cx *core.Scope) core.Node {
		v := labelledIconButton(cx, "move-"+id, l.MoveFolderUp(), lucide.ArrowUp, func() {
			i := index()
			if i > 1 && i < len(f.roots) {
				f.roots[i], f.roots[i-1] = f.roots[i-1], f.roots[i]
				e.changed()
			}
		}).(core.View)
		v.Disabled = e.saving
		return v
	}}
	hit := choose(ui.Touch(cx), core.Points(44), 32)
	remove.Style.Width, remove.Style.Height, remove.Style.MinHeight, remove.Style.Padding = core.Pt(hit), core.Pt(hit), core.Pt(hit), core.All(7)
	return core.View{Style: core.Style{Padding: core.Edges{Left: 12, Right: 4}, Borders: core.Edges{Bottom: 1}}, StyleFunc: func() core.Style { return core.Style{BorderColor: palette(cx).border} }, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 4, AlignItems: core.AlignCenter, MinHeight: core.Pt(46)}, Children: []core.Node{folder, primary, move, remove}},
		core.Show{When: full.Get, Then: func(cx *core.Scope) core.Node {
			text := label(cx, dir, 12, true)
			text.TestID = "path-" + id
			text.Style.Margin = core.Edges{Left: 24, Bottom: 8, Right: 8}
			return text
		}},
	}}
}

func (e *projectEditor) footer(cx *core.Scope) core.Node {
	l := locales.For(cx)
	cancel := button(cx, "project-cancel", l.CancelRemoval(), nil, "outline", e.back).(core.View)
	cancel.Disabled = e.saving
	title := l.NewProject()
	if e.id != "" {
		title = l.SaveProject()
	}
	save := busyButton(cx, "create-session-confirm", title, nil, "primary", e.saving, func() { e.save(e.p.target.GetUntracked()) }).(core.View)
	save.Disabled = func() bool {
		target := e.p.target.Get()
		e.revision.Get()
		return e.saving() || len(e.formData(target).roots) == 0 || !e.p.s.canCreateAt(target, e.agent(target))
	}
	height := core.Pt(choose(ui.Touch(cx), core.Points(44), 36))
	cancel.Style.MinHeight, save.Style.MinHeight = height, height
	cancel.Style.CornerRadius, save.Style.CornerRadius = 8, 8
	return core.View{Style: core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd, Gap: 8, FlexGrow: 1}, Children: []core.Node{cancel, save}}
}

func (e *projectEditor) save(target string) {
	p := e.p
	f := e.formData(target)
	agent := e.agent(target)
	id := e.id
	params := Object{"id": id, "name": f.name, "roots": slices.Clone(f.roots)}
	p.s.runActionResult(p.s.ctx, "save-project", false, func(ctx context.Context) (any, error) {
		return rpc(ctx, p.s.api, target, agent, "", "project.save", Object{"params": params})
	}, func(v any, err error) {
		if p.ctx.Err() != nil {
			return
		}
		if err != nil {
			if control.OutcomeUnknown(err) || transportError(err) || errors.Is(err, context.DeadlineExceeded) {
				p.manual.Set(false)
				p.feedback.Set(locales.For(e.cx).ProjectUnconfirmed())
				return
			}
			p.feedback.Set(err.Error())
			return
		}
		project := object(v)
		pid, path := str(project, "id"), str(project, "root")
		if pid == "" || path == "" {
			p.feedback.Set(locales.For(e.cx).ProjectUnconfirmed())
			return
		}
		roots := projectRoots(Object{"project": project, "cwd": path})
		p.saved(target, agent, project)
		p.feedback.Set("")
		if id != "" {
			for _, d := range p.s.projectDrafts {
				if d.Target == target && d.ProjectAgent == agent && d.ProjectID == pid {
					d.Path, d.ProjectName, d.ProjectRoots = path, str(project, "name"), slices.Clone(roots)
				}
			}
			p.s.saveProjectDrafts()
			p.s.publishWorkspaces()
			p.s.pollCatalogues()
			p.manual.Set(false)
			return
		}
		p.create(projectLocation{Target: target, Provider: agent, Path: path, Title: str(project, "name"), NativeProjects: map[string]string{agent: pid}, Owner: agent, OwnerID: pid}, roots...)
	})
}
