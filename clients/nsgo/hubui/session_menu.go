package hubui

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func sessionWorkingDirectory(ss Object) string { return cmp.Or(str(ss, "cwd"), str(ss, "projectDir")) }

func (s *State) sessionMenuCapabilities(ss Object) Object {
	for _, p := range s.workspace(str(ss, "deviceId")).providers {
		if str(p, "id") == s.sessionAgent(ss) && agentAvailable(p) {
			return object(p["capabilities"])
		}
	}
	return nil
}

type sessionMenuItem struct {
	TestID, Text string
	Icon         func() *core.SVG
	Disabled     func() bool
	OnSelect     func()
}

func sessionMenuRowHeight(cx *core.Scope) core.Points {
	return choose(cx.Env().Desktop(), core.Points(32), 44)
}

func sessionMenuRow(cx *core.Scope) core.Style {
	return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(sessionMenuRowHeight(cx)),
		Gap: 8, Padding: core.Symmetric(4, 9), CornerRadius: 7, Disabled: ui.Dimmed()}
}

func sessionMenuHighlight(cx *core.Scope) core.Style {
	fill := core.Style{Background: palette(cx).readingText.Faded(.10)}
	return core.Style{Hover: &fill, FocusVisible: &fill, Active: &fill}
}

func (item sessionMenuItem) face(cx *core.Scope) core.Group {
	ink := func() core.Color { return palette(cx).readingText }
	return core.Group{
		core.Icon{SVG: item.Icon(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0)}, StyleFunc: ui.Colored(ink)},
		core.Text{Content: item.Text, MaxLines: 1, Style: core.Style{FontSize: 13.5, LineHeight: 19, FontWeight: ui.Medium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: ui.Colored(ink)},
	}
}

func (item sessionMenuItem) Render(cx *core.Scope) core.Node {
	return base.MenuItem{TestID: item.TestID, Label: item.Text, Disabled: item.Disabled, OnSelect: item.OnSelect,
		Style: sessionMenuRow(cx), StyleFunc: func() core.Style { return sessionMenuHighlight(cx) }, Children: item.face(cx)}
}

func sessionMenuSurface(cx *core.Scope) core.Style {
	c := palette(cx)
	st := core.Style{Width: core.Pt(min(206, cx.Env().Window().Width-16)), Padding: core.All(5), CornerRadius: 12,
		BorderWidth: 1, BorderColor: c.readingText.Faded(.17), Shadows: []core.BoxShadow{ui.Shadow(0, 5, 18, 0, ui.Black(.18))}}
	if cx.Env().IncreaseContrast() {
		st.Background, st.BorderColor = c.elevated, c.mutedText
		return st
	}
	if conversationGlass(cx) {
		st.GlassEffect = core.GlassRegular
		return st
	}
	st.Background = c.elevated.Faded(.80)
	st.BackdropFilters = []core.Filter{core.Blur(18)}
	return st
}

func (s *State) sessionMenuItems(cx *core.Scope, item func() directoryRow, pin *core.Memo[bool]) []core.Node {
	l := locales.For(cx)
	openLabel := l.OpenInFileManager()
	switch cx.Env().OS() {
	case core.OSMacOS:
		openLabel = l.OpenInFinder()
	case core.OSWindows:
		openLabel = l.OpenInExplorer()
	}
	ss := func() Object { return item().Session }
	path := func() string { return sessionWorkingDirectory(ss()) }
	remoteURL := func() string { return str(object(ss()["gitInfo"]), "remoteUrl") }
	return []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			pinned := pin.Get()
			return sessionMenuItem{TestID: "session-pin-action", Icon: choose(pinned, lucide.PinOff, lucide.Pin), Text: choose(pinned, l.MenuUnpin(), l.MenuPin()), OnSelect: func() { s.togglePinned(ss()) }}
		}),
		s.pinOrderMenu(cx, item),
		sessionMenuItem{TestID: "session-rename-action", Icon: lucide.Pencil, Text: l.MenuRename(), Disabled: func() bool {
			s.read()
			if d := s.projectDraft(ss()); d != nil {
				return d.Creating
			}
			return !s.connectionReady(str(ss(), "deviceId")) || !flag(s.sessionMenuCapabilities(ss()), "sessionRename")
		}, OnSelect: func() { s.sessionMenuTarget = copyObject(ss()); s.dialog.Set("rename-session") }},
		s.sessionForkMenu(cx, ss),
		sessionMenuItem{TestID: "session-remove-action", Icon: lucide.Archive, Text: l.MenuRemove(), OnSelect: func() { s.requestSessionRemoval(ss()) }},
		ui.MenuSeparator{},
		sessionMenuItem{TestID: "session-open-folder", Icon: lucide.FolderOpen, Text: openLabel, Disabled: func() bool {
			return isWeb() || !cx.Env().Desktop() || str(ss(), "deviceId") != control.LocalTarget || !filepath.IsAbs(path())
		}, OnSelect: func() { s.openSessionFolder(path()) }},
		sessionMenuItem{TestID: "session-copy-path", Icon: lucide.Copy, Text: l.CopyWorkingPath(), Disabled: func() bool { return path() == "" }, OnSelect: func() { cx.SetClipboard(path()) }},
		sessionMenuItem{TestID: "session-copy-git", Icon: lucide.Link2, Text: l.CopyGitURL(), Disabled: func() bool { return remoteURL() == "" }, OnSelect: func() { cx.SetClipboard(remoteURL()) }},
	}
}

func sessionRoute(ss Object) string {
	return str(ss, "deviceId") + "|" + str(ss, "providerId") + "|" + str(ss, "id")
}

func (s *State) openSessionFolder(path string) {
	unavailable := locales.For(s.cx).FolderUnavailable()
	s.runAction("open-session-folder:"+path, func(context.Context) (any, error) {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New(unavailable)
		}
		return nil, nil
	}, func(any) {
		s.cx.OpenFile(core.SharedFile{Path: path}, func(opened bool, err error) {
			if err != nil {
				s.showNotice(err.Error())
			} else if !opened {
				s.showNotice(unavailable)
			}
		})
	})
}

func (s *State) sessionForkMenu(cx *core.Scope, source func() Object) core.Node {
	l := locales.For(cx)
	title := l.MenuFork()
	target := func() string { return str(source(), "deviceId") }
	ready := func() bool {
		s.read()
		ss := source()
		return s.projectDraft(ss) == nil && s.connectionReady(target()) && !s.actionPending("fork-chat:"+sessionRoute(ss))
	}
	original := func() bool {
		caps := s.sessionMenuCapabilities(source())
		return ready() && (flag(caps, "sessionFork") || flag(caps, "history") && s.canCreateAt(target(), str(source(), "providerId")) && sessionWorkingDirectory(source()) != "")
	}
	other := func() bool {
		if !ready() || sessionWorkingDirectory(source()) == "" || !flag(s.sessionMenuCapabilities(source()), "history") {
			return false
		}
		for _, a := range s.workspace(target()).providers {
			id := str(a, "id")
			if id != str(source(), "providerId") && s.canCreateAt(target(), id) {
				return true
			}
		}
		return false
	}
	face := sessionMenuItem{Text: title, Icon: lucide.GitBranch}
	return base.Submenu{TestID: "session-fork-action", Label: title, Disabled: func() bool { return !original() && !other() },
		Style: sessionMenuRow(cx), StyleFunc: func() core.Style { return sessionMenuHighlight(cx) },
		Trigger: append(face.face(cx), glyph(cx, lucide.ChevronRight, 14)),
		Children: []core.Node{
			sessionMenuItem{TestID: "fork-original", Text: l.ForkOriginal(), Icon: lucide.FolderOpen, Disabled: func() bool { return !original() }, OnSelect: func() { ss := copyObject(source()); s.forkInWorkingDirectory(ss, str(ss, "providerId")) }},
			sessionMenuItem{TestID: "fork-other-agent", Text: l.ForkOtherAgent(), Icon: lucide.Bot, Disabled: func() bool { return !other() }, OnSelect: func() { s.sessionMenuTarget = copyObject(source()); s.dialog.Set("fork-agent") }},
		}}
}

func (s *State) forkAgentPicker(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	source := s.sessionMenuTarget
	target, agent := str(source, "deviceId"), str(source, "providerId")
	l := locales.For(cx)
	d.Label = l.ChooseProjectAgent()
	d.Style.Width = core.Pt(320)
	d.Style.Padding, d.Style.Gap = core.All(12), 6
	query := core.NewSignal(cx, "")
	search := searchField{iconInset: 9, editorInput: editorInput{TestID: "fork-agent-search", Label: l.SearchAgents(),
		Value: query.Get, OnChange: query.Set, AutoFocus: cx.Env().Desktop(), OnKeyPress: func(key string) {
			if strings.EqualFold(key, "escape") {
				close()
			}
		}}}

	type option struct {
		id, name  string
		available bool
	}
	options := core.NewMemoFunc(cx, func() []option {
		s.read()
		var result []option
		for _, p := range s.workspace(target).providers {
			id := str(p, "id")
			if id != agent && p["enabled"] != false {
				result = append(result, option{id, s.providerName(target, id), s.canCreateAt(target, id)})
			}
		}
		slices.SortStableFunc(result, func(a, b option) int { return availabilityOrder(a.available, b.available) })
		return result
	}, slices.Equal[[]option])
	matches := core.NewMemoFunc(cx, func() []option {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		return slices.DeleteFunc(slices.Clone(options.Get()), func(a option) bool {
			return !strings.Contains(strings.ToLower(a.name), q) && !strings.Contains(strings.ToLower(a.id), q)
		})
	}, slices.Equal[[]option])
	list := core.Show{When: func() bool { return len(matches.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{Style: fill, Behavior: core.ScrollBehavior{KeyboardShouldPersistTaps: core.KeyboardTapsHandled}, Children: []core.Node{
			core.Each(matches.Get, func(a option) string { return a.id }, func(cx *core.Scope, get func() option, _ func() int) core.Node {
				id := get().id
				name := func() string { return get().name }
				return core.View{TestID: "fork-agent-" + id, Role: core.RoleButton, LabelFunc: name, Style: sessionMenuRow(cx), StyleFunc: func() core.Style { return sessionMenuHighlight(cx) },
					Disabled: func() bool { s.read(); return !get().available || !flag(s.sessionMenuCapabilities(source), "history") },
					Children: []core.Node{agentGlyph(cx, id, 18), singleLine(cx, name, 14, false)}, OnPress: func(core.PressEvent) { close(); s.forkInWorkingDirectory(source, id) }}
			}),
		}}
	}, Else: func(cx *core.Scope) core.Node { return emptySearchResults(cx, "fork-agent-empty", l.NoAgentMatches()) }}
	d.Children = []core.Node{core.View{StyleFunc: func() core.Style {
		available := max(0, cx.Env().Window().Height-cx.Env().KeyboardHeight())
		h := core.Points(max(1, len(options.Get()))) * sessionMenuRowHeight(cx)
		return core.Style{Height: core.Pt(min(h, available*.46))}
	}, Children: []core.Node{list}}}
	return modalWithHeader(cx, d, row(search))
}

// The menu supplies the source host and directory. The execution path below
// accepts an independent destination for a portable fork.
func (s *State) forkInWorkingDirectory(ss Object, agent string) {
	loc := projectLocation{Target: str(ss, "deviceId"), Provider: agent, Path: sessionWorkingDirectory(ss), Title: projectDirectory(ss).Title, RepositoryKey: str(ss, "projectKey")}
	if project := assignedProjectID(ss); project != "" && s.managesProject(loc.Target, str(ss, "providerId")) {
		loc.Owner, loc.OwnerID = str(ss, "providerId"), project
		if ref := object(object(ss["project"])["origin"]); str(ref, "id") != "" {
			loc.Owner, loc.OwnerID = str(ref, "provider"), str(ref, "id")
		}
		loc.Path = cmp.Or(str(object(ss["project"]), "root"), loc.Path)
		s.forkSessionAt(ss, loc, projectRoots(ss)...)
		return
	}
	if project := assignedProjectID(ss); project != "" && agent == str(ss, "providerId") && flag(s.sessionMenuCapabilities(ss), "projectCreate") {
		loc.NativeProjects = map[string]string{agent: project}
		s.forkSessionAt(ss, loc, projectRoots(ss)...)
		return
	}
	s.forkSessionAt(ss, loc)
}

func (s *State) forkSessionAt(ss Object, destination projectLocation, roots ...string) {
	target, agent, id := str(ss, "deviceId"), str(ss, "providerId"), str(ss, "id")
	native := destination.Target == target && destination.Provider == agent && destination.Path == sessionWorkingDirectory(ss) && flag(s.sessionMenuCapabilities(ss), "sessionFork")
	if !native && (destination.Path == "" || !s.canCreateAt(destination.Target, destination.Provider) || !flag(s.sessionMenuCapabilities(ss), "history")) {
		return
	}
	generation := s.sessionGeneration
	key := s.key()
	s.runActionResult(s.ctx, "fork-chat:"+sessionRoute(ss), true, func(ctx context.Context) (any, error) {
		if native {
			return rpc(ctx, s.api, target, agent, id, "session.fork", nil)
		}
		return readSwitchHistory(ctx, s.api, target, agent, id)
	}, func(v any, err error) {
		if err != nil {
			if native && (control.OutcomeUnknown(err) || transportError(err)) {
				s.error = locales.For(s.cx).ForkUnconfirmed()
				s.pollCatalogues()
			} else {
				s.error = err.Error()
			}
			return
		}
		var branch Object
		if native {
			branch = copyObject(object(v))
			if str(branch, "providerId") != agent || str(branch, "id") == "" || str(branch, "id") == id {
				s.error = locales.For(s.cx).ForkUnconfirmed()
				s.pollCatalogues()
				return
			}
			branch["deviceId"] = target
			s.cancelTargetCatalogue(target)
			s.applyEnvironmentPage(target, agent, []Object{branch}, false)
		} else {
			destination.History = v.(*switchHistory)
			branch = s.newProjectDraft(destination, roots...)
		}
		if branch != nil && s.key() == key && generation == s.sessionGeneration && s.cancelEntry == nil {
			s.selectSession(branch)
		}
	})
}

func (s *State) renameSessionDialog(cx *core.Scope) core.Node {
	ss := s.sessionMenuTarget
	target, agent, id := str(ss, "deviceId"), str(ss, "providerId"), str(ss, "id")
	name := core.NewSignal(cx, str(ss, "title"))
	l := locales.For(cx)
	feedback := core.NewSignal(cx, "")
	action := "rename:" + sessionRoute(ss)
	mounted := true
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if mounted {
			s.closeDialog()
		}
	}
	pending := func() bool { return s.actionPending(action) }
	disabled := func() bool { return pending() || strings.TrimSpace(name.Get()) == "" }
	save := func() {
		if disabled() {
			return
		}
		title := strings.TrimSpace(name.GetUntracked())
		if d := s.projectDraft(ss); d != nil {
			if d.Creating {
				return
			}
			old := d.Title
			d.Title = title
			if !s.saveProjectDrafts() {
				d.Title = old
				return
			}
			if s.projectDraft(s.selected) == d {
				s.selected = s.draftSummary(d)
			}
			s.publishWorkspaces()
			close()
			return
		}
		feedback.Set("")
		s.runActionResult(s.ctx, action, false, func(ctx context.Context) (any, error) {
			return rpc(ctx, s.api, target, agent, id, "session.rename", Object{"text": title})
		}, func(_ any, err error) {
			if err != nil {
				if mounted {
					feedback.Set(err.Error())
				} else {
					s.showNotice(err.Error())
				}
				return
			}
			s.applyRenamedTitle(ss, title)
			close()
		})
	}
	btn := busyButton(cx, "confirm-rename-session", l.SaveSessionName(), nil, "primary", pending, save).(core.View)
	btn.Disabled = disabled
	return modalDialog(cx, ui.Dialog{TestID: "dialog-rename-session", Title: l.RenameSession(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	}, Style: core.Style{Width: core.Pt(380), MaxWidth: core.Pct(96)}, Children: []core.Node{formInput{TestID: "session-name", Label: l.RenameSession(), Value: name.Get, OnChange: name.Set, AutoFocus: true, MaxLength: 200, Disabled: pending, OnSubmit: func(v string) { name.Set(v); save() }}, core.Show{When: func() bool { return feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, feedback.Get, 13, true) }}}, Footer: []core.Node{button(cx, "cancel-rename-session", l.CancelRemoval(), nil, "outline", close), btn}}, close)
}
func (s *State) applyRenamedTitle(ss Object, title string) {
	target, agent := str(ss, "deviceId"), str(ss, "providerId")
	s.cancelTargetCatalogue(target)
	w := s.workspace(target)
	for i, row := range w.sessions {
		if str(row, "id") == str(ss, "id") && str(row, "providerId") == agent {
			next := copyObject(row)
			next["title"] = title
			w.sessions[i] = next
			break
		}
	}
	s.workspaces[target] = w
	s.publishWorkspaces()
}
