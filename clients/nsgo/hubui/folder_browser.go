package hubui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (p *projectPicker) folderBrowser(cx *core.Scope, target, agent string) core.Node {
	l := locales.For(cx)
	ctx, stop := context.WithCancel(p.s.ctx)
	cx.Cleanup(stop)
	path := core.NewSignal(cx, "")
	current := core.NewSignal(cx, "")
	parent := core.NewSignal(cx, "")
	next := core.NewSignal(cx, "")
	rows := core.NewSignalFunc(cx, []Object(nil), nil)
	loading := core.NewSignal(cx, false)
	problem := core.NewSignal(cx, "")
	var cancelRead context.CancelFunc
	var generation int
	load := func(dir, cursor string) {
		if cancelRead != nil {
			cancelRead()
		}
		read, cancel := context.WithTimeout(ctx, 15*time.Second)
		cancelRead = cancel
		generation++
		request := generation
		if cursor == "" {
			path.Set(dir)
			current.Set("")
			parent.Set("")
			next.Set("")
			rows.Set(nil)
		}
		loading.Set(true)
		problem.Set("")
		go func() {
			v, err := rpc(read, p.s.api, target, agent, "", "directory.list", Object{"params": Object{"path": dir}, "cursor": cursor, "fresh": true})
			cx.Post(func() {
				defer cancel()
				if ctx.Err() != nil || request != generation {
					return
				}
				loading.Set(false)
				if err != nil {
					problem.Set(err.Error())
					return
				}
				page := object(v)
				confirmed := str(page, "path")
				if confirmed == "" {
					problem.Set(l.ProjectListUnavailable())
					return
				}
				if path.GetUntracked() == dir {
					path.Set(confirmed)
				}
				current.Set(confirmed)
				parent.Set(str(page, "parent"))
				next.Set(str(page, "nextCursor"))
				folders := append(slices.Clone(rows.GetUntracked()), objects(page["folders"])...)
				slices.SortFunc(folders, func(a, b Object) int { return cmp.Compare(str(a, "path"), str(b, "path")) })
				rows.Set(slices.CompactFunc(folders, func(a, b Object) bool { return str(a, "path") == str(b, "path") }))
			})
		}()
	}
	load("", "")
	name := core.NewSignal(cx, "")
	adding := core.NewSignal(cx, false)
	key := "new-project-folder:" + target
	busy := func() bool { return p.s.actionPending(key) }
	ready := func() bool {
		return !busy() && !loading.Get() && current.Get() != "" && current.Get() == path.Get() && p.s.canCreateAt(target, agent)
	}
	open := labelledIconButton(cx, "folder-open", l.OpenFolder(), lucide.ArrowRight, func() { load(path.GetUntracked(), "") }).(core.View)
	open.Disabled = busy
	up := labelledIconButton(cx, "folder-parent", l.ParentFolder(), lucide.ArrowUp, func() { load(parent.GetUntracked(), "") }).(core.View)
	up.Disabled = func() bool { return busy() || parent.Get() == "" }
	use := button(cx, "create-session-confirm", l.NewProject(), nil, "primary", func() {
		if ready() {
			p.create(projectLocation{Target: target, Provider: p.s.firstProjectAgent(target), Path: current.GetUntracked()})
		}
	}).(core.View)
	use.Disabled = func() bool { return !ready() }
	mkdir := button(cx, "folder-new", l.NewFolder(), lucide.FolderPlus, "ghost", func() { adding.Set(!adding.GetUntracked()) }).(core.View)
	mkdir.Disabled = func() bool { return !ready() }
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		row(up, formInput{TestID: "new-session-cwd", Label: l.FolderPath(), Placeholder: l.FolderPath(), Value: path.Get, OnChange: path.Set, OnSubmit: func(v string) {
			if !busy() {
				load(v, "")
			}
		}, Disabled: busy, Style: core.Style{Width: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0)}},
			open),
		core.Show{When: loading.Get, Then: func(cx *core.Scope) core.Node { return p.s.loadingRing("folder-loading", l.LoadingFolders(), 16) }},
		core.Show{When: func() bool { return problem.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, problem.Get, 12, true) }},
		core.Show{When: func() bool { return len(rows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.List{TestID: "folder-list", StyleFunc: func() core.Style {
				return core.Style{Height: core.Pt(min(core.Points(len(rows.Get()))*38, cx.Env().Window().Height*.29))}
			}, Count: func() int { return len(rows.Get()) }, Key: func(i int) any { return str(rows.Get()[i], "path") }, EstimatedSize: 38, Row: func(cx *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					i, dirs := r.Index(), rows.Get()
					if i < 0 || i >= len(dirs) {
						return nil
					}
					folder := dirs[i]
					dir := str(folder, "path")
					btn := leftButton(button(cx, sessionFilterID("folder", dir), str(folder, "name"), lucide.Folder, "ghost", func() { load(dir, "") })).(core.View)
					btn.Disabled = busy
					return btn
				})
			}}
		}, Else: func(cx *core.Scope) core.Node {
			return core.Show{When: func() bool { return current.Get() != "" && !loading.Get() && next.Get() == "" }, Then: func(cx *core.Scope) core.Node { return label(cx, l.NoSubfolders(), 12, true) }}
		}},
		core.Show{When: func() bool { return next.Get() != "" && !loading.Get() }, Then: func(cx *core.Scope) core.Node {
			return button(cx, "folder-more", l.MoreFolders(), nil, "ghost", func() { load(current.GetUntracked(), next.GetUntracked()) })
		}},
		core.Show{When: adding.Get, Then: func(cx *core.Scope) core.Node {
			confirm := busyButton(cx, "folder-create", l.CreateChatAction(), nil, "outline", func() bool { return p.s.actionPending(key) }, func() {
				if !ready() || strings.TrimSpace(name.GetUntracked()) == "" {
					return
				}
				dir, child := current.GetUntracked(), name.GetUntracked()
				p.s.runActionResult(p.s.ctx, key, false, func(ctx context.Context) (any, error) {
					return rpc(ctx, p.s.api, target, agent, "", "directory.create", Object{"params": Object{"path": dir, "name": child}})
				}, func(v any, err error) {
					if ctx.Err() != nil {
						return
					}
					if err != nil && (control.OutcomeUnknown(err) || transportError(err)) {
						name.Set("")
						adding.Set(false)
						load(dir, "")
						problem.Set(l.FolderUnconfirmed())
						return
					}
					if err != nil {
						problem.Set(err.Error())
						return
					}
					name.Set("")
					adding.Set(false)
					load(str(object(v), "path"), "")
				})
			}).(core.View)
			confirm.Disabled = func() bool { return !ready() || strings.TrimSpace(name.Get()) == "" }
			return row(formInput{TestID: "folder-name", Placeholder: l.FolderName(), Label: l.FolderName(), Value: name.Get, OnChange: name.Set, Style: core.Style{Width: core.Pt(0), FlexGrow: 1}}, confirm)
		}},
		row(mkdir, spacer(), use),
	}}
}
