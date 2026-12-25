package hubui

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// Split on the host's separator before resolving the parent. The leaf is always
// a search, even when it exactly names an existing directory.
func folderQuery(input, home string, windows bool) (parent, leaf string) {
	sep := "/"
	if windows {
		sep = "\\"
		input = strings.ReplaceAll(input, "/", sep)
	}
	i := strings.LastIndex(input, sep) + 1
	base, leaf := input[:i], input[i:]
	if strings.HasPrefix(base, sep) || windows && len(base) >= 3 && base[1:3] == ":\\" {
		return base, leaf
	}
	base = strings.TrimPrefix(base, "~"+sep)
	if base == "" || home == "" {
		return "", leaf // directory.list resolves an empty path to the host's home.
	}
	return strings.TrimSuffix(home, sep) + sep + base, leaf
}

type folderBrowser struct {
	s                                   *State
	cx                                  *core.Scope
	ctx                                 context.Context
	target, agent, home, parent, cursor string
	windows                             bool
	input, query, confirmed, problem    *core.Signal[string]
	highlight                           *core.Signal[string]
	visible                             []core.ViewToken
	rows                                *core.Signal[[]Object]
	matches                             *core.Memo[[]Object]
	loading                             *core.Signal[bool]
	list, pathField                     core.Ref
	cancel                              context.CancelFunc
	request                             uint64
}

func (p *projectPicker) folderBrowser(cx *core.Scope, d ui.Dialog, target, agent string, close func()) core.Node {
	return p.s.browseFolder(cx, d, folderChoice{target: target, agent: agent, back: p.editor.back, close: close,
		label: locales.For(cx).AddProjectFolder(), use: func(path string) { p.editor.add(target, path) }})
}

type folderChoice struct {
	target, agent, initial, label string
	back, close                   func()
	use                           func(string)
	extra                         core.Node
}

func (s *State) browseFolder(cx *core.Scope, d ui.Dialog, choice folderChoice) core.Node {
	target, agent := choice.target, choice.agent
	ctx, stop := context.WithCancel(s.ctx)
	cx.Cleanup(stop)
	b := &folderBrowser{s: s, cx: cx, ctx: ctx, target: target, agent: agent,
		windows: str(s.networkDevice(target), "platform") == "windows",
		input:   core.NewSignal(cx, "~/"), query: core.NewSignal(cx, ""), confirmed: core.NewSignal(cx, ""), problem: core.NewSignal(cx, ""),
		highlight: core.NewSignal(cx, ""), rows: core.NewSignalFunc(cx, []Object(nil), nil), loading: core.NewSignal(cx, false)}
	b.matches = core.NewMemoFunc(cx, func() []Object {
		q, dirs := strings.ToLower(b.query.Get()), b.rows.Get()
		if q == "" {
			return dirs
		}
		var matches []Object
		for _, dir := range dirs {
			if strings.Contains(strings.ToLower(str(dir, "name")), q) {
				matches = append(matches, dir)
			}
		}
		return matches
	}, nil)
	if dir := choice.initial; dir != "" {
		sep := choose(b.windows || strings.HasPrefix(dir, `\\`) || len(dir) > 2 && dir[1] == ':', `\`, "/")
		b.windows = sep != "/"
		input := strings.TrimSuffix(dir, sep) + sep
		b.input.Set(input)
		b.parent, _ = folderQuery(input, "", b.windows)
	}
	b.read("")
	l := locales.For(cx)
	h := choose(ui.Touch(cx), core.Points(44), 40)
	back := labelledIconButton(cx, "back-to-projects", l.NavigateBack(), lucide.ArrowLeft, choice.back).(core.View)
	back.Style.Width, back.Style.Height, back.Style.MinHeight, back.Style.Padding = core.Pt(h), core.Pt(h), core.Pt(h), core.All(0)
	confirm := func() {
		if b.ready() {
			choice.use(b.confirmed.GetUntracked())
		}
	}
	use := button(cx, "folder-use", choice.label, nil, "outline", confirm).(core.View)
	use.Style.Height, use.Style.MinHeight, use.Style.CornerRadius = core.Pt(h), core.Pt(h), 8
	use.Disabled = func() bool { return !b.ready() }
	path := editorInput{TestID: "new-session-cwd", Label: l.FolderPath(), Placeholder: l.FolderPath(), Value: b.input.Get, OnChange: b.change, Disabled: b.busy, AutoFocus: cx.Env().Desktop(), NoAutoCorrect: true,
		OnSubmit: func(v string) {
			if v == b.input.GetUntracked() {
				confirm()
			}
		}, Style: core.Style{Width: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(h), FontSize: 16, CornerRadius: 6, Padding: core.Edges{Right: 4}},
		StyleFunc: func() core.Style {
			return textInputStyle(cx).Merge(core.Style{Hover: &core.Style{Background: palette(cx).muted}})
		}}
	keyboard := cx.Env().Desktop() || cx.Env().OS() == core.OSWeb
	var bindings core.Node
	if keyboard {
		focused, composing := core.NewSignal(cx, false), core.NewSignal(cx, false)
		path.Ref = &b.pathField
		path.OnFocus = func() { focused.Set(true) }
		path.OnBlur = func() { focused.Set(false); composing.Set(false); b.highlight.Set("") }
		path.OnCompositionChange = func(c core.Composition) { composing.Set(c.Composing) }
		path.SubmitBehavior = core.SubmitBehaviorSubmit
		path.OnSubmit = func(value string) {
			if value != b.input.GetUntracked() || composing.GetUntracked() || b.busy() {
				return
			}
			if active := b.highlight.GetUntracked(); active != "" {
				for _, dir := range b.matches.GetUntracked() {
					if str(dir, "path") == active {
						b.enter(str(dir, "name"))
						break
					}
				}
				return
			}
			confirm()
		}
		bindings = core.Show{When: func() bool { return focused.Get() && !composing.Get() }, Then: func(cx *core.Scope) core.Node {
			opts := core.KeyOptions{When: core.KeyAlways, Repeat: true}
			cx.OnKeyWith("down", opts, func() { b.moveHighlight(1) })
			cx.OnKeyWith("up", opts, func() { b.moveHighlight(-1) })
			return nil
		}}
	}
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{back, path, use, bindings}}
	cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, choice.close)
	d.Style.Width, d.Style.Padding, d.Style.Gap = core.Pt(540), core.All(12), 10
	d.Children = []core.Node{b.results(cx, h)}
	d.Footer = []core.Node{b.createFolder(cx, h)}
	if choice.extra != nil {
		d.Children = append(d.Children, choice.extra)
	}
	return modalWithHeader(cx, d, header)
}

func (b *folderBrowser) busy() bool { return b.s.actionPending("new-project-folder:" + b.target) }

func (b *folderBrowser) ready() bool {
	return b.input.Get() != "" && b.query.Get() == "" && b.confirmed.Get() != "" && !b.busy() && b.s.canCreateAt(b.target, b.agent)
}

func (b *folderBrowser) moveHighlight(step int) {
	dirs := b.matches.GetUntracked()
	if len(dirs) == 0 || b.busy() {
		return
	}
	current := b.highlight.GetUntracked()
	index := slices.IndexFunc(dirs, func(dir Object) bool { return str(dir, "path") == current })
	if index < 0 && step < 0 {
		index = len(dirs)
	}
	index = min(len(dirs)-1, max(0, index+step))
	dir := dirs[index]
	b.highlight.Set(str(dir, "path"))
	b.cx.Announce(str(dir, "name"))
	if !slices.ContainsFunc(b.visible, func(row core.ViewToken) bool { return row.Index == index }) {
		b.list.ScrollToIndexAt(index, choose(step > 0, float32(1), 0), 0, false)
	}
}

func (b *folderBrowser) change(input string) {
	b.highlight.Set("")
	b.input.Set(input)
	dir, q := folderQuery(input, b.home, b.windows)
	b.query.Set(q)
	b.list.ScrollTo(core.Point{}, false)
	if dir != b.parent {
		b.parent = dir
		b.read("")
		return
	}
	b.fillMatches()
}

func (b *folderBrowser) enter(name string) {
	input, leaf := b.input.GetUntracked(), b.query.GetUntracked()
	base := strings.TrimSuffix(input, leaf)
	if base == "" {
		base = "~" + choose(b.windows, "\\", "/")
	}
	sep := base[len(base)-1:]
	b.change(base + name + sep)
}

func (b *folderBrowser) fillMatches() {
	// With a narrow filter even a whole page may be invisible. Read until the
	// list can scroll, then let its usual end-of-list trigger fetch the rest.
	if b.cursor != "" && !b.loading.GetUntracked() && b.problem.GetUntracked() == "" && len(b.matches.GetUntracked()) < 12 {
		b.read(b.cursor)
	}
}

func (b *folderBrowser) read(cursor string) {
	if b.cancel != nil {
		b.cancel()
	}
	b.request++
	request := b.request
	ctx, cancel := context.WithCancel(b.ctx)
	b.cancel = cancel
	dir := b.parent
	if cursor == "" {
		b.rows.Set(nil)
		b.confirmed.Set("")
		b.cursor = ""
	}
	b.loading.Set(true)
	b.problem.Set("")
	go func() {
		v, err := rpc(ctx, b.s.api, b.target, b.agent, "", "directory.list", Object{"params": Object{"path": dir}, "cursor": cursor, "fresh": true})
		b.cx.Post(func() {
			defer cancel()
			if b.ctx.Err() != nil || request != b.request {
				return
			}
			b.loading.Set(false)
			if err != nil {
				b.problem.Set(err.Error())
				return
			}
			page := object(v)
			confirmed := str(page, "path")
			if confirmed == "" {
				b.problem.Set(locales.For(b.cx).ProjectListUnavailable())
				return
			}
			if dir == "" {
				b.home = confirmed
				b.windows = strings.HasPrefix(confirmed, "\\\\") || len(confirmed) >= 3 && confirmed[1:3] == ":\\"
				input := b.input.GetUntracked()
				if b.windows && input == "~/" {
					input = "~\\"
					b.input.Set(input)
				}
				parent, q := folderQuery(input, b.home, b.windows)
				b.query.Set(q)
				if parent != dir {
					b.parent = parent
					b.read("")
					return
				}
			}
			b.confirmed.Set(confirmed)
			b.cursor = str(page, "nextCursor")
			dirs := append(slices.Clone(b.rows.GetUntracked()), objects(page["folders"])...)
			slices.SortFunc(dirs, func(a, c Object) int { return cmp.Compare(str(a, "path"), str(c, "path")) })
			b.rows.Set(slices.CompactFunc(dirs, func(a, c Object) bool { return str(a, "path") == str(c, "path") }))
			b.fillMatches()
		})
	}()
}

func (b *folderBrowser) results(cx *core.Scope, h core.Points) core.Node {
	l := locales.For(cx)
	caption := label(cx, l.FolderResults(), 12, true)
	caption.Style.Padding = core.Edges{Left: (h - 16) / 2, Top: 4, Bottom: 4}
	list := core.List{TestID: "folder-list", Ref: &b.list, Style: fill, EstimatedSize: h,
		ViewabilityConfig:     core.ViewabilityConfig{ItemVisiblePercentThreshold: 100},
		OnViewableItemsChange: func(items core.ViewableItems) { b.visible = items.Viewable },
		Count:                 func() int { return len(b.matches.Get()) },
		Key:                   func(i int) any { return str(b.matches.Get()[i], "path") }, OnLoadMore: func() {
			if !b.loading.GetUntracked() && b.problem.GetUntracked() == "" && b.cursor != "" {
				b.read(b.cursor)
			}
		}, Row: func(cx *core.Scope, r core.ListRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				dirs, i := b.matches.Get(), r.Index()
				if i < 0 || i >= len(dirs) {
					return nil
				}
				folder := dirs[i]
				name, path := str(folder, "name"), str(folder, "path")
				v := leftButton(button(cx, sessionFilterID("folder", path), name, lucide.Folder, "ghost", func() {
					b.enter(name)
					if cx.Env().Desktop() {
						b.pathField.Focus()
					}
				})).(core.View)
				v.Selected = func() bool { return b.highlight.Get() == path }
				style := v.StyleFunc
				v.StyleFunc = func() core.Style {
					result := style()
					if v.Selected() {
						result.Background = palette(cx).selected
					}
					return result
				}
				v.Disabled = b.busy
				v.Style.Height, v.Style.MinHeight, v.Style.Padding, v.Style.Gap = core.Pt(h), core.Pt(h), core.Symmetric(0, (h-16)/2), (h-16)/2+4
				return v
			})
		}}
	body := core.Show{When: func() bool { return len(b.matches.Get()) > 0 }, Then: func(*core.Scope) core.Node { return list }, Else: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if b.problem.Get() != "" {
				return nil
			}
			if b.loading.Get() {
				return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{b.s.loadingRing("folder-loading", l.LoadingFolders(), 16)}}
			}
			return emptySearchResults(cx, "folder-empty", choose(b.query.Get() == "", l.NoSubfolders(), l.NoFolderMatches()))
		})
	}}
	failure := core.Show{When: func() bool { return b.problem.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		msg := dynamicText(cx, b.problem.Get, 13, true)
		msg.Style.TextAlign = core.TextAlignCenter
		return core.View{Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexGrow: 1, Padding: core.Symmetric(4, 12)}, Children: []core.Node{msg, button(cx, "folder-retry", l.PreviewRetry(), nil, "ghost", func() { b.read(b.cursor) })}}
	}}
	return core.View{Children: []core.Node{caption, core.View{StyleFunc: func() core.Style {
		room := cx.Env().Window().Height - cx.Env().KeyboardHeight()
		return core.Style{Height: core.Pt(min(5*h, max(2*h, room*.36)))}
	}, Children: []core.Node{body, failure}}}}
}

func (b *folderBrowser) createFolder(cx *core.Scope, h core.Points) core.Node {
	l := locales.For(cx)
	name, adding := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	notice := core.NewSignal(cx, "")
	create := func() {
		child := name.GetUntracked()
		if !b.ready() || strings.TrimSpace(child) == "" {
			return
		}
		dir := b.confirmed.GetUntracked()
		b.s.runActionResult(b.s.ctx, "new-project-folder:"+b.target, false, func(ctx context.Context) (any, error) {
			return rpc(ctx, b.s.api, b.target, b.agent, "", "directory.create", Object{"params": Object{"path": dir, "name": child}})
		}, func(v any, err error) {
			if b.ctx.Err() != nil {
				return
			}
			if err != nil {
				if control.OutcomeUnknown(err) || transportError(err) {
					adding.Set(false)
					name.Set("")
					b.read("")
					notice.Set(l.FolderUnconfirmed())
				} else {
					notice.Set(err.Error())
				}
				return
			}
			adding.Set(false)
			name.Set("")
			notice.Set("")
			created := str(object(v), "path")
			if created == "" {
				b.read("")
				notice.Set(l.FolderUnconfirmed())
				return
			}
			b.enter(child)
		})
	}
	newFolder := leftButton(button(cx, "folder-new", l.NewFolder(), lucide.FolderPlus, "ghost", func() { name.Set(""); notice.Set(""); adding.Set(true) })).(core.View)
	newFolder.Disabled = func() bool { return !b.ready() }
	newFolder.Style.Height, newFolder.Style.MinHeight, newFolder.Style.Padding, newFolder.Style.Gap = core.Pt(h), core.Pt(h), core.Symmetric(0, (h-16)/2), (h-16)/2+4
	return core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Borders: core.Edges{Top: 1}, Padding: core.Edges{Top: 6}}, StyleFunc: func() core.Style { return core.Style{BorderColor: palette(cx).border} }, Children: []core.Node{
		core.Show{When: adding.Get, Else: func(*core.Scope) core.Node { return newFolder }, Then: func(cx *core.Scope) core.Node {
			field := formInput{TestID: "folder-name", Label: l.FolderName(), Placeholder: l.FolderName(), Value: name.Get, OnChange: name.Set, Disabled: b.busy, AutoFocus: true, OnSubmit: func(string) { create() }, Style: projectInputStyle(cx).Merge(core.Style{Width: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0)})}
			ok := busyButton(cx, "folder-create", l.CreateChatAction(), nil, "outline", b.busy, create).(core.View)
			ok.Disabled = func() bool { return !b.ready() || strings.TrimSpace(name.Get()) == "" }
			ok.Style.Height, ok.Style.MinHeight = core.Pt(h), core.Pt(h)
			cancel := labelledIconButton(cx, "folder-cancel", l.CancelRemoval(), lucide.X, func() { adding.Set(false); notice.Set("") }).(core.View)
			cancel.Disabled = b.busy
			cancel.Style.Width, cancel.Style.Height, cancel.Style.MinHeight, cancel.Style.Padding = core.Pt(h), core.Pt(h), core.Pt(h), core.All(0)
			return row(field, ok, cancel)
		}},
		core.Show{When: func() bool { return notice.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, notice.Get, 12, true) }},
	}}
}
