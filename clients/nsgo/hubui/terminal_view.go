//go:build darwin || windows || (linux && (!android || arm64)) || (js && wasm && !nsgominiprogram && !nsgoharmony)

package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	model "github.com/monkeyWie/reignhub/internal/terminal"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	uiterminal "github.com/nsgo-dev/nsgo/ui/terminal"
)

func (s *State) selectedTerminal() *terminalPanel {
	if s.terminalPanels == nil {
		s.terminalPanels = map[string]*terminalPanel{}
	}
	k := s.key()
	p := s.terminalPanels[k]
	if p == nil {
		p = &terminalPanel{height: 260}
		p.addTab()
		s.terminalPanels[k] = p
	}
	return p
}

func (s *State) terminalDirectory() string {
	return cmp.Or(str(s.selected, "cwd"), str(s.selected, "projectDir"))
}

func (s *State) currentTerminalRoute() terminalRoute {
	return terminalRoute{target: s.target, cwd: s.terminalDirectory()}
}

func (s *State) terminalCapability(name string) bool {
	s.read()
	return flag(s.device(), name) && s.terminalDirectory() != ""
}

func (s *State) canToggleTerminal() bool {
	if env := s.cx.Env(); !isWeb() && env.OS() == core.OSAndroid && !env.OSVersion().AtLeast(29, 0) {
		return false
	}
	s.read()
	if p := s.terminalPanels[s.key()]; p != nil && (p.visible || p.active != nil && p.active.route.target != "") {
		return true
	}
	return s.selected != nil && s.terminalCapability("terminal")
}

func (s *State) tabTerminalCall(tab *terminalTab) model.Call {
	if tab.route.target == "" {
		tab.route = s.currentTerminalRoute()
	}
	return tab.route.call(s.api)
}
func (s *State) toggleTerminal() {
	if !s.canToggleTerminal() {
		return
	}
	p := s.selectedTerminal()
	if !p.visible && p.active == nil {
		p.addTab()
	}
	p.visible = !p.visible
	s.changed()
	if !p.visible && s.composerRef != nil {
		s.composerRef.Focus()
	}
}
func (s *State) terminalMenuItem(cx *core.Scope) *conversationMenuAction {
	return &conversationMenuAction{id: "terminal-toggle", title: locales.For(cx).Terminal(), icon: lucide.SquareTerminal, selectAction: s.toggleTerminal, disabled: func() bool { return !s.canToggleTerminal() }, count: func() int {
		s.read()
		p := s.terminalPanels[s.key()]
		if p == nil || !p.visible && (p.active == nil || p.active.route.target == "") {
			return 0
		}
		return len(p.tabs)
	}}
}
func (s *State) terminalButton(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		supported := core.NewMemo(cx, s.canToggleTerminal)
		return core.Dynamic(func(cx *core.Scope) core.Node {
			ok := supported.Get()
			title := locales.For(cx).ToggleTerminal()
			if cx.Env().Desktop() {
				title += " (" + cx.KeyLabel(s.shortcutKey(keyTerminal)) + ")"
			}
			if !ok {
				title = locales.For(cx).TerminalUnsupported()
			}
			v := contextualIconButton(cx, "terminal-toggle", title, lucide.SquareTerminal, s.toggleTerminal)
			v.Desktop.WindowDrag = core.WindowDragOff
			v.Disabled = func() bool { return !ok }
			return v
		})
	})
}
func (s *State) withTerminal(cx *core.Scope, chat core.Node) core.Node {
	p := s.selectedTerminal()
	s.bindShortcut(cx, keyTerminal, s.toggleTerminal)
	visible := func() bool { s.read(); return p.visible }
	available := core.NewSignal(cx, core.Untracked(cx, func() core.Points { return cx.Env().Window().Height }))
	height := core.NewSignal(cx, p.height)
	limits := func() (core.Points, core.Points) {
		const chatMin, terminalMin, terminalMax = 180, 100, 600
		h := available.Get()
		lo := min(terminalMin, h*terminalMin/(chatMin+terminalMin))
		return lo, max(lo, min(terminalMax, h-chatMin))
	}
	panelHeight := func() core.Points {
		lo, hi := limits()
		return min(max(height.Get(), lo), hi)
	}
	return core.View{TestID: "conversation-split", Style: fill, OnLayout: func(b core.Bounds) {
		available.Set(b.Size.Height)
	}, Children: []core.Node{chat, core.Show{When: visible, Then: func(cx *core.Scope) core.Node {
		var start core.Points
		handle := base.ResizeHandle{TestID: "conversation-split-handle-0", Axis: base.Vertical, Label: locales.For(cx).ResizeTerminal(),
			StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} },
			Value: func() core.AccessibilityValue {
				lo, hi := limits()
				h := available.Get()
				return core.AccessibilityValue{Min: float32(h - hi), Max: float32(h - lo), Now: float32(h - panelHeight())}
			},
			OnDragStart: func() { start = panelHeight() },
			OnDragMove: func(offset core.Points) {
				lo, hi := limits()
				p.height = min(max(start-offset, lo), hi)
				height.Set(p.height)
			},
		}
		return core.Group{handle, core.View{StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(panelHeight()), FlexShrink: core.Shrink(0), MinWidth: core.Pt(0)}
		}, Children: []core.Node{s.terminalPane(cx, p)}}}
	}}}}
}

func (p *terminalPanel) addTab() {
	p.nextNumber++
	p.active = &terminalTab{id: device.Random(), number: p.nextNumber}
	p.tabs = append(p.tabs, p.active)
}

// Closing belongs to the conversation even if its terminal view is hidden or
// another tab is selected while the host is completing the request.
func (s *State) closeTerminal(p *terminalPanel, tab *terminalTab, reopen bool) {
	if tab == nil || tab.closing {
		return
	}
	tab.closing, tab.closeError = true, ""
	id := tab.id
	call := s.tabTerminalCall(tab)
	s.changed()
	go func() {
		params := model.Params{ID: id}
		_, err := call(s.ctx, "terminal.close", params)
		var response *control.ResponseError
		unconfirmed := err != nil && (transportError(err) || control.OutcomeUnknown(err) ||
			errors.Is(err, model.ErrCloseUnconfirmed) || errors.As(err, &response) && response.Code == "TERMINAL_CLOSE_UNCONFIRMED")
		if unconfirmed && s.ctx.Err() == nil {
			_, err = call(s.ctx, "terminal.closeStatus", params)
		}
		s.cx.Post(func() {
			tab.closing = false
			switch {
			case err != nil:
				tab.closeError = err.Error()
				if unconfirmed {
					tab.closeError = s.messages().TerminalCloseUnconfirmed()
				}
			case reopen:
				s.forgetTerminalReceiver(tab)
				tab.inputUnconfirmed = false
				tab.id, tab.title, tab.openDone = device.Random(), "", nil
				tab.route = terminalRoute{}
				tab.reportedPath, tab.reportedShell = "", ""
				tab.revision++
			default:
				s.forgetTerminalReceiver(tab)
				i := slices.Index(p.tabs, tab)
				if i < 0 {
					return
				}
				p.tabs = slices.Delete(p.tabs, i, i+1)
				if len(p.tabs) == 0 {
					wasVisible := p.visible
					p.active, p.visible = nil, false
					if wasVisible && s.terminalPanels[s.key()] == p && s.composerRef != nil {
						s.composerRef.Focus()
					}
				} else if p.active == tab {
					p.active = p.tabs[min(i, len(p.tabs)-1)]
				}
			}
			s.changed()
		})
	}()
}

func (route terminalRoute) request(ctx context.Context, api API, method string, params Object) (any, error) {
	request := Object{"method": method, "params": params}
	return api.Call(ctx, "client.call", nil, route.target, request)
}

func (route terminalRoute) call(api API) model.Call {
	return func(ctx context.Context, method string, p model.Params) (model.Snapshot, error) {
		if method == "terminal.open" || method == "terminal.openProfile" {
			p.CWD = route.cwd
		}
		b, err := json.Marshal(p)
		if err != nil {
			return model.Snapshot{}, err
		}
		var params Object
		if err := json.Unmarshal(b, &params); err != nil {
			return model.Snapshot{}, err
		}
		out, err := route.request(ctx, api, method, params)
		if err != nil {
			return model.Snapshot{}, err
		}
		var snapshot model.Snapshot
		b, err = json.Marshal(out)
		if err == nil {
			err = json.Unmarshal(b, &snapshot)
		}
		return snapshot, err
	}
}

const maxCachedTerminals = 8

type terminalReceiver struct {
	cancel                context.CancelFunc
	conn                  *model.Conn
	visible               bool
	live                  *core.Signal[*terminal.Terminal]
	problem               *core.Signal[string]
	busy, exited, missing *core.Signal[bool]
}

func (s *State) forgetTerminalReceiver(tab *terminalTab) {
	r := tab.receiver
	if r == nil {
		return
	}
	if r.conn != nil {
		_ = r.conn.Close()
		tab.inputUnconfirmed = tab.inputUnconfirmed || r.conn.InputUnconfirmed()
	}
	r.cancel()
	tab.receiver = nil
	if i := slices.Index(s.terminalCache, tab); i >= 0 {
		s.terminalCache = slices.Delete(s.terminalCache, i, i+1)
	}
}

func (s *State) forgetDeviceTerminals(target string) {
	for key, panel := range s.terminalPanels {
		if strings.HasPrefix(key, target+"|") {
			for _, tab := range panel.tabs {
				s.forgetTerminalReceiver(tab)
			}
			delete(s.terminalPanels, key)
		}
	}
}

func (s *State) useTerminalReceiver(tab *terminalTab) *terminalReceiver {
	if i := slices.Index(s.terminalCache, tab); i >= 0 {
		s.terminalCache = slices.Delete(s.terminalCache, i, i+1)
	}
	if len(s.terminalCache) >= maxCachedTerminals {
		s.forgetTerminalReceiver(s.terminalCache[0])
	}
	s.terminalCache = append(s.terminalCache, tab)
	if tab.receiver == nil {
		s.startTerminalReceiver(tab)
	}
	return tab.receiver
}

func (s *State) startTerminalReceiver(tab *terminalTab) {
	ctx, cancel := context.WithCancel(s.ctx)
	live := core.NewSignal[*terminal.Terminal](s.cx, nil)
	problem := core.NewSignal(s.cx, "")
	busy := core.NewSignal(s.cx, true)
	exited := core.NewSignal(s.cx, false)
	missing := core.NewSignal(s.cx, false)
	r := &terminalReceiver{cancel: cancel, live: live, problem: problem, busy: busy, exited: exited, missing: missing}
	tab.receiver = r
	if tab.inputUnconfirmed {
		problem.Set(model.ErrInputUnconfirmed.Error())
		busy.Set(false)
		return
	}
	id := tab.id
	call := s.tabTerminalCall(tab)
	post := func(f func()) {
		s.cx.Post(func() {
			if ctx.Err() == nil {
				f()
			}
		})
	}
	profile := tab.profile
	create := tab.openDone == nil
	if create {
		tab.openDone = make(chan struct{})
	}
	openDone := tab.openDone
	go func() {
		if !create {
			select {
			case <-ctx.Done():
				return
			case <-openDone:
			}
		}
		for attempt := 0; attempt < 5; attempt++ {
			if attempt > 0 {
				timer := time.NewTimer(time.Duration(attempt) * time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			var conn *model.Conn
			var err error
			if create {
				conn, err = model.OpenConn(ctx, s.ctx, call, id, profile)
				close(openDone)
			} else {
				conn, err = model.AttachConn(ctx, call, id)
			}
			if ctx.Err() != nil {
				if conn != nil {
					_ = conn.Close()
				}
				return
			}
			if err != nil {
				retry := !create && attempt < 4 && retryTerminalConnection(err)
				post(func() { problem.Set(err.Error()); busy.Set(retry); missing.Set(terminalGone(err)) })
				if retry {
					continue
				}
				return
			}
			create = false
			t, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Scrollback: 512 << 10, OnTitle: func(title string) {
				title = strings.TrimSpace(title)
				post(func() {
					if tab.setTitle(title) {
						s.changed()
					}
				})
			}})
			if err != nil {
				_ = conn.Close()
				post(func() { problem.Set(err.Error()); busy.Set(false) })
				return
			}
			failure := make(chan error, 1)
			post(func() {
				busy.Set(false)
				problem.Set("")
				missing.Set(false)
				exited.Set(false)
				r.conn = conn
				conn.SetVisible(r.visible)
				conn.Bind(func(size model.Size) { t.ResizePixels(size.Cols, size.Rows, size.CellWidth, size.CellHeight) }, func(err error, ended bool) {
					if err != nil {
						select {
						case failure <- err:
						default:
						}
					}
					post(func() {
						exited.Set(ended)
						missing.Set(terminalGone(err))
						if err != nil {
							if errors.Is(err, model.ErrInputUnconfirmed) {
								tab.inputUnconfirmed = true
							}
							problem.Set(err.Error())
						}
					})
				})
				live.Set(t)
			})
			<-conn.Done()
			post(func() {
				tab.inputUnconfirmed = tab.inputUnconfirmed || conn.InputUnconfirmed()
				r.conn = nil
				live.Set(nil)
			})
			_ = t.Close()
			if ctx.Err() != nil {
				return
			}
			var cause error
			select {
			case cause = <-failure:
			default:
			}
			if !retryTerminalConnection(cause) {
				post(func() { busy.Set(false) })
				return
			}
			if attempt == 4 {
				post(func() { busy.Set(false) })
				return
			}
			post(func() { busy.Set(true) })
		}
	}()
}

func (s *State) terminalContent(cx *core.Scope, p *terminalPanel, tab *terminalTab) core.Node {
	r := s.useTerminalReceiver(tab)
	r.visible = true
	if r.conn != nil {
		r.conn.SetVisible(true)
	}
	cx.Cleanup(func() {
		r.visible = false
		if r.conn != nil {
			r.conn.SetVisible(false)
		}
	})
	live, problem, busy, exited, missing := r.live, r.problem, r.busy, r.exited, r.missing
	// Leave the mounted grid and its selection intact for unrelated key changes.
	keys := core.NewMemoFunc(cx, func() shortcutMap {
		return shortcutMap{keyTerminal.id: s.shortcutKey(keyTerminal), keyMarkUp.id: s.shortcutKey(keyMarkUp), keyMarkDown.id: s.shortcutKey(keyMarkDown)}
	}, maps.Equal[shortcutMap, shortcutMap])

	retry := func() {
		if exited.GetUntracked() || missing.GetUntracked() {
			s.closeTerminal(p, tab, true)
			return
		}
		s.forgetTerminalReceiver(tab)
		tab.inputUnconfirmed = false
		tab.revision++
		s.changed()
	}
	hasProblem := func() bool {
		s.read()
		return !tab.closing && (problem.Get() != "" || exited.Get())
	}
	return core.View{Style: fill, Children: []core.Node{
		core.Show{When: func() bool {
			s.read()
			return busy.Get() || hasProblem() || tab.closeError != ""
		}, Then: func(cx *core.Scope) core.Node {
			status := dynamicText(cx, func() string {
				s.read()
				if tab.closeError != "" {
					return tab.closeError
				}
				if err := problem.Get(); err != "" {
					return err
				}
				return locales.For(cx).TerminalExited()
			}, 11, true)
			status.Role = core.RoleStatus
			status.Style.FlexShrink, status.Style.MinWidth = core.Shrink(1), core.Pt(0)
			status.Style.TextAlign, status.Style.WhiteSpace = core.TextAlignCenter, core.WhiteSpaceNormal
			return core.View{Style: core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.Symmetric(2, 12), Gap: 6,
			}, StyleFunc: func() core.Style {
				if live.Get() == nil {
					return fill
				}
				return core.Style{} // Keep the final shell output readable below the status.
			}, Children: []core.Node{
				core.Show{When: busy.Get, Then: func(cx *core.Scope) core.Node {
					return s.loadingRing("terminal-connecting", locales.For(cx).TerminalConnecting(), 12)
				}},
				core.Show{When: func() bool { s.read(); return hasProblem() || tab.closeError != "" }, Then: func(*core.Scope) core.Node {
					status.TestID = "terminal-error"
					return status
				}},
				core.Show{When: hasProblem, Then: func(cx *core.Scope) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						title := locales.For(cx).ReconnectTerminal()
						if exited.Get() || missing.Get() {
							title = locales.For(cx).ReopenTerminal()
						}
						v := contextualIconButton(cx, "terminal-reconnect", title, lucide.RefreshCw, retry)
						if ui.Touch(cx) {
							v.Style.Width, v.Style.Height, v.Style.Padding = core.Pt(44), core.Pt(44), core.All(12)
						}
						v.Disabled = func() bool { s.read(); return tab.closing || busy.Get() }
						return v
					})
				}},
			}}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			t := live.Get()
			if t == nil {
				return nil
			}
			ref := &terminal.Ref{}
			light, dark := terminal.LightTheme(), terminal.DarkTheme()
			light.Background, light.Foreground = core.RGB(lightColors.page), core.RGB(lightColors.text)
			dark.Background, dark.Foreground = core.RGB(darkColors.page), core.RGB(darkColors.text)
			view := reservedTerminalView{keys: keys.Get(), View: terminal.View{Terminal: t, Ref: ref, OnOpenLink: func(link terminal.Link) bool {
				u, err := webpreview.Parse(link.URL)
				if err != nil {
					return false
				}
				s.openService(tab.route.target, u, "", portSourceTerminal)
				return true
			}, TestID: "conversation-terminal", Label: locales.For(cx).Terminal(), AutoFocus: true, RightClickAction: terminal.RightClickIgnore, Theme: light, DarkTheme: dark, Style: fill}, toggle: s.toggleTerminal}
			noMarks := func() bool { return len(t.CommandMarks()) == 0 }
			return ui.ContextMenu{TestID: "terminal-menu", Style: fill, Trigger: view, Children: []core.Node{
				ui.MenuItem{Text: locales.For(cx).Copy(), Icon: lucide.Copy, Disabled: func() bool { return !ref.Selected() }, OnSelect: ref.Copy},
				ui.MenuItem{Text: locales.For(cx).TerminalPaste(), Icon: lucide.ClipboardPaste, OnSelect: ref.Paste},
				ui.MenuItem{Text: locales.For(cx).SelectAll(), OnSelect: ref.SelectAll},
				ui.MenuSeparator{},
				ui.MenuItem{TestID: "terminal-previous-command", Text: locales.For(cx).TerminalPreviousCommand(), Shortcut: view.keys.key(keyMarkUp), Icon: lucide.ChevronUp, Disabled: noMarks, OnSelect: func() { ref.Perform(terminal.PreviousCommandMark, 0) }},
				ui.MenuItem{TestID: "terminal-next-command", Text: locales.For(cx).TerminalNextCommand(), Shortcut: view.keys.key(keyMarkDown), Icon: lucide.ChevronDown, Disabled: noMarks, OnSelect: func() { ref.Perform(terminal.NextCommandMark, 0) }},
			}}
		}),
	}}
}

func terminalGone(err error) bool {
	var response *control.ResponseError
	return errors.Is(err, model.ErrMissing) || errors.As(err, &response) && response.Code == "TERMINAL_GONE"
}
func retryTerminalConnection(err error) bool {
	if errors.Is(err, model.ErrInputUnconfirmed) || terminalGone(err) || errors.Is(err, model.ErrDetached) || errors.Is(err, model.ErrClosing) {
		return false
	}
	var response *control.ResponseError
	if errors.As(err, &response) {
		switch response.Code {
		case "TERMINAL_DENIED", "TERMINAL_DETACHED", "TERMINAL_CLOSING", "TERMINAL_UNSUPPORTED", control.ConnectionAuthorizationExpired:
			return false
		}
	}
	return true
}

// Pass only application shortcuts through the terminal's native key encoder.
type reservedTerminalView struct {
	terminal.View
	keys   shortcutMap
	toggle func()
}

func (v reservedTerminalView) Render(cx *core.Scope) core.Node {
	view := v.View
	view.Keybinds = append(view.Keybinds, terminal.Keybind{Key: v.keys.key(keyMarkUp), Action: terminal.PreviousCommandMark}, terminal.Keybind{Key: v.keys.key(keyMarkDown), Action: terminal.NextCommandMark})
	view.PassKeys = []string{v.keys.key(keyTerminal)}
	if cx.Env().Desktop() && cx.Env().AppleKeys() {
		view.PassKeys = append(view.PassKeys, "alt+left", "alt+right")
	}
	if !cx.Env().Desktop() {
		view = uiterminal.View(view).Render(cx).(terminal.View)
	}
	root := view.Render(cx).(core.View)
	if !cx.Env().Desktop() {
		// The conversation already sizes the panel above the IME. The default terminal measures overlap again from the terminal's last page
		// position, which can predate the split moving up. Let its grid
		// and accessory keys fill the space the conversation allocated.
		gridAndKeys := root.Children[0].(core.View)
		gridAndKeys.StyleFunc = nil
		gridAndKeys.Style = core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0)}
		root.Children[0] = gridAndKeys
	}
	if !cx.Env().Desktop() {
		return root
	}
	// Scope the two application actions to the mounted terminal. NSGo encodes
	// the shell input in its live key mode, including after a new IME session.
	focus := &core.Ref{}
	opts := core.KeyOptions{When: core.KeyAlways, FocusWithin: focus}
	cx.OnKeyWith(v.keys.key(keyTerminal), opts, v.toggle)
	if cx.Env().AppleKeys() {
		// Match Terminal.app's word motion without changing other Option text.
		opts.Repeat = true
		cx.OnKeyWith("alt+left", opts, func() { v.Terminal.SendKey("alt+b") })
		cx.OnKeyWith("alt+right", opts, func() { v.Terminal.SendKey("alt+f") })
	}
	return core.View{Ref: focus, Style: fill, Children: []core.Node{root}}
}
