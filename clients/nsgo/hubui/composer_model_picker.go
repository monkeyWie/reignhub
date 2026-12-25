package hubui

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type modelOption struct {
	id, name    string
	vision      bool
	unavailable bool
}

func effortControl(control Object) bool {
	return str(control, "id") == "effort" || str(control, "kind") == "effort"
}

func (s *State) modelEffortControl() Object {
	if s.composerControlsModel == s.model && s.agentCapability("composerSettings") {
		for _, control := range s.composerControls {
			if effortControl(control) {
				return control
			}
		}
	}
	return nil
}

func catalogueModelOptions(models []Object) []modelOption {
	var options []modelOption
	for _, m := range models {
		model := provider.Model{ID: str(m, "id"), Name: str(m, "name")}
		options = append(options, modelOption{id: model.ID, name: model.DisplayName(), vision: flag(m, "imageInput")})
	}
	return options
}

func (s *State) modelOptions() []modelOption {
	options := catalogueModelOptions(s.models)
	// Session-specific native choices can change independently of discovery.
	if c := s.composerControl("model"); c != nil && s.composerControlsModel == s.model {
		discovered := options
		options = nil
		offered := map[string]bool{}
		for _, v := range objects(c["choices"]) {
			id := str(v, "id")
			offered[id] = true
			index := slices.IndexFunc(discovered, func(m modelOption) bool { return m.id == id })
			model := provider.Model{ID: id, Name: str(v, "label")}
			if index >= 0 && (model.Name == "" || model.Name == id) {
				model.Name = discovered[index].name
			}
			options = append(options, modelOption{id: id, name: model.DisplayName(), vision: index >= 0 && discovered[index].vision})
		}
		for _, m := range discovered {
			if !offered[m.id] {
				m.unavailable = true
				options = append(options, m)
			}
		}
	}
	if s.model != "" && !slices.ContainsFunc(options, func(m modelOption) bool { return m.id == s.model }) {
		options = append(options, modelOption{id: s.model, name: (provider.Model{ID: s.model}).DisplayName(), unavailable: true})
	}
	return options
}

func (s *State) composerModelPicker(cx *core.Scope, running func() bool, open *core.Signal[bool]) core.Node {
	browse := core.NewSignal[*modelBrowse](cx, nil)
	stopBrowse := func() {}
	chooseAgent := func(id string) { stopBrowse(); stopBrowse = s.browseModels(cx, browse, id) }
	clearBrowse := func() { stopBrowse(); browse.Set(nil) }
	// A list refreshed in the background replaces the one being browsed. A
	// manual refresh is already waiting for its own result.
	catalogue := core.NewMemo(cx, func() uint64 { s.read(); return s.modelCatalogueRevision })
	cx.Effect(func() {
		_ = catalogue.Get()
		b := browse.GetUntracked()
		if b == nil || b.loading {
			return
		}
		models, ok := s.draftModels.lookup(s.api, composerDestination{s.target, b.agent, s.messageCWD()})
		if ok && !reflect.DeepEqual(models, b.models) {
			browse.Set(catalogueView(b, models, nil))
		}
	})
	var pending *modelBrowse
	cx.Cleanup(func() {
		clearBrowse()
		if pending != nil && s.switchSelection == pending {
			s.switchSelection = nil
		}
	})
	finish := func() {
		pick := browse.GetUntracked()
		clearBrowse()
		if pick == nil || pick.source != s.key() || !s.canCreateAt(s.target, pick.agent) {
			return
		}
		// A new session is still a local draft. Its first send resolves the
		// destination project and creates the native session.
		if d := s.projectDraft(s.selected); d != nil {
			if d.Creating || s.pendingSend() != "" || !s.draftReady() {
				return
			}
			s.selectProjectAgent(d, pick.agent)
			s.setDraftBrowseChoice(d, pick)
			return
		}
		// Keep an outside click from submitting the source draft, but let the
		// popover leave the native tree before a modal captures its focus.
		// AppKit may still have the overlay panel itself as first responder.
		pending, s.switchSelection = pick, pick
		generation := s.sessionGeneration
		cx.Post(func() {
			cx.RequestAnimationFrame(func(time.Time) {
				if pending != pick || s.switchSelection != pick {
					return
				}
				pending = nil
				if open.GetUntracked() || s.dialog.GetUntracked() != "" || generation != s.sessionGeneration ||
					pick.source != s.key() || !s.canCreateAt(s.target, pick.agent) {
					s.switchSelection = nil
					return
				}
				s.dialog.Set("switch-agent:" + pick.agent)
			})
		})
	}
	return s.modelPicker(cx, s.target, running, open, browse, chooseAgent, finish, func() {
		if b := browse.GetUntracked(); b != nil {
			chooseAgent(b.agent)
			return
		}
		if d := s.projectDraft(s.selected); d != nil {
			if s.watchCancel != nil {
				s.watchCancel()
			}
			s.loadProjectModels(d, true)
			return
		}
		s.refreshSessionModels()
	})
}

// Catalogue selections belong to the caller. A bound conversation confirms
// Agent changes on close, while an unbound home composer edits its own choices.
func (s *State) modelPicker(cx *core.Scope, target string, running func() bool, open *core.Signal[bool], browse *core.Signal[*modelBrowse], chooseAgent func(string), finish, refresh func()) core.Node {
	options := core.NewMemoFunc(cx, func() []modelOption {
		s.read()
		if b := browse.Get(); b != nil {
			return catalogueModelOptions(b.models)
		}
		return s.modelOptions()
	}, slices.Equal)
	type caption struct{ model, effort string }
	current := core.NewMemo(cx, func() caption {
		s.read()
		l := locales.For(cx)
		model, control := s.model, s.modelEffortControl()
		selected := str(control, "selected")
		pick := browse.Get()
		if pick != nil {
			model, control = pick.model, pick.effortControl()
			selected = cmp.Or(pick.effort, str(control, "selected"))
		}
		name := ""
		cached := s.lastCaption
		useCached := pick == nil && s.selected != nil && s.projectDraft(s.selected) == nil && (model == "" || model == cached.ID)
		if useCached {
			name = cached.Name
		}
		for _, m := range options.Get() {
			if m.id == model {
				if name == "" {
					name = m.name
				}
				break
			}
		}
		if name == "" {
			name = l.PickerChooseModel()
			if pick != nil || s.projectDraft(s.selected) != nil {
				name = l.AgentDefault()
			}
		}
		for _, choice := range objects(control["choices"]) {
			if selected != "" && str(choice, "id") == selected {
				return caption{name, effortLabel(l, str(choice, "effortLevel"), selected, str(choice, "label"))}
			}
		}
		if useCached && control == nil && cached.Effort != "" {
			return caption{name, effortLabel(l, cached.EffortLevel, cached.Effort, cached.EffortLabel)}
		}
		return caption{model: name}
	})
	modelText := func(cx *core.Scope, parts func() caption, size core.Points) core.Text {
		t := singleLine(cx, nil, size, false)
		t.EllipsizeMode = core.EllipsizeMiddle
		t.SpansFunc = func() []core.Span {
			c := parts()
			spans := []core.Span{{Content: c.model}}
			if c.effort != "" {
				spans = append(spans, core.Span{Content: " " + c.effort, Style: core.Style{Color: palette(cx).mutedText}})
			}
			return spans
		}
		return t
	}
	selectedAgent := func() string {
		if b := browse.Get(); b != nil {
			return b.agent
		}
		s.read()
		return s.sessionAgent(s.selected)
	}
	captionRow := func(cx *core.Scope, parts func() caption, size core.Points, editable bool) core.Node {
		agent := core.NewMemo(cx, selectedAgent)
		nodes := []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			return core.View{TestID: "model-agent-" + agent.Get(), Style: core.Style{FlexShrink: core.Shrink(0)}, Children: []core.Node{agentGlyph(cx, agent.Get(), 16)}}
		}), modelText(cx, parts, size)}
		if editable {
			nodes = append(nodes, glyph(cx, lucide.ChevronDown, 12))
		}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}, Children: nodes}
	}
	return core.Show{When: running, Then: func(cx *core.Scope) core.Node { return captionRow(cx, current.Get, 12, false) }, Else: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		cx.Cleanup(func() { open.Set(false) })
		query := core.NewSignal(cx, "")
		closePicker := func() {
			if !open.GetUntracked() {
				return
			}
			open.Set(false)
			query.Set("")
			finish()
		}
		selectedModel := func() string {
			if b := browse.Get(); b != nil {
				return b.model
			}
			s.read()
			return s.model
		}
		saving := func() bool { s.read(); return s.composerWrites[s.key()] || s.bindingProject() }
		trigger := func() caption {
			if open.Get() {
				return caption{model: l.PickerChooseModel()}
			}
			return current.Get()
		}
		mobile := isMobile(cx) || cx.Env().Window().Width < 500 && cx.Env().Window().Height >= 500
		// The header and the scrollable rows share one trailing icon column.
		const listInset = 5
		iconSize := choose(mobile, core.Points(44), 36)
		iconColumn := core.Style{Width: core.Pt(iconSize), FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
		headerInset := (48 - iconSize) / 2
		changeOpen := func(v bool, _ base.Reason) {
			if v {
				open.Set(true)
				query.Set("")
			} else {
				closePicker()
			}
		}
		triggerView := core.View{TestID: "model-selector", Role: core.RoleButton, Expanded: open.Get, ShowsExpanded: true,
			LabelFunc: func() string { c := trigger(); return strings.TrimSpace(c.model + " " + c.effort) },
			OnPress:   func(core.PressEvent) { open.Set(true) },
			Style:     core.Style{MaxWidth: core.Pt(220), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), MinHeight: core.Pt(30), Padding: core.Symmetric(2, 10), CornerRadius: 8, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				st := pressStyle(cx)
				if open.Get() {
					st.Background = palette(cx).muted
				}
				return st
			},
			Children: []core.Node{captionRow(cx, trigger, 13, true)},
		}
		panel := &core.Ref{}
		var focusOutside func()
		if !mobile {
			focusOutside = func() {
				cx.RequestAnimationFrame(func(time.Time) {
					// Replacing the refresh button or pressing a disabled control
					// can clear focus. The popover handles outside presses itself.
					if open.GetUntracked() && core.FocusedRef(cx) != nil && !panel.HoldsFocus() {
						closePicker()
					}
				})
			}
		}
		rail, railHeight := s.modelAgentRail(cx, target, selectedAgent, func(id string) { query.Set(""); chooseAgent(id) })
		loading := func() bool {
			if b := browse.Get(); b != nil {
				return b.loading
			}
			s.read()
			if d := s.projectDraft(s.selected); d != nil {
				return d.modelsLoading
			}
			return s.actionPending("refresh-models")
		}
		children := []core.Node{core.View{TestID: "model-panel", Ref: panel, OnFocusOut: focusOutside, Style: core.Style{Direction: core.Row, MinHeight: core.Pt(0), FlexShrink: core.Shrink(1), FlexGrow: 1}, Children: []core.Node{
			rail,
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.Shrink(0), Gap: 8, Padding: core.Edges{Top: headerInset, Bottom: headerInset, Left: 13, Right: listInset}}, Children: []core.Node{
					glyph(cx, lucide.Search, 14), editorInput{TestID: "model-search", OnKeyPress: func(key string) {
						if strings.EqualFold(key, "escape") {
							closePicker()
						}
					}, Label: l.PickerSearchModels(), Placeholder: l.PickerSearchModels(), Value: query.Get, OnChange: query.Set, AutoFocus: !isMobile(cx), Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, Height: core.Pt(30), FontSize: 13}, StyleFunc: func() core.Style { return textInputStyle(cx) }},
					core.View{Style: iconColumn.Merge(core.Style{Height: core.Pt(iconSize)}), Children: []core.Node{
						core.Show{When: func() bool { return loading() && len(options.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
							return actionSpinner(cx, "models-refreshing", l.RefreshModelList(), false, 16)
						}, Else: func(cx *core.Scope) core.Node {
							button := labelledIconButton(cx, "refresh-models", l.RefreshModelList(), lucide.RefreshCw, refresh).(core.View)
							button.Disabled = loading
							button.Style.Width, button.Style.Height, button.Style.Padding = core.Pt(iconSize), core.Pt(iconSize), core.All(0)
							return button
						}},
					}},
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					needle := strings.ToLower(strings.TrimSpace(query.Get()))
					if len(options.Get()) == 0 && loading() {
						return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{
							actionSpinner(cx, "loading-agent-models", l.PickerSearchModels(), false, 20),
						}}
					}
					var rows []core.Node
					for _, m := range options.Get() {
						if !strings.Contains(strings.ToLower(m.name+" "+m.id), needle) {
							continue
						}
						name := m.name
						selected := func() bool { s.read(); return selectedModel() == m.id }
						content := []core.Node{singleLine(cx, func() string { return name }, 14, false)}
						if m.vision {
							content = append(content, modelBadge(cx, l.PickerVision()))
						}
						content = append(content, spacer(), core.Show{When: selected, Then: func(cx *core.Scope) core.Node {
							return core.View{TestID: "model-selection-check", Style: iconColumn, Children: []core.Node{glyph(cx, lucide.Check, 16)}}
						}})
						rows = append(rows, core.View{Role: core.RoleButton, Label: name, Selected: selected, Disabled: func() bool { return m.unavailable || saving() },
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinHeight: choose(mobile, core.Pt(44), core.Pt(34)), Padding: core.Edges{Top: 2, Bottom: 2, Left: 9}, CornerRadius: 6},
							StyleFunc: func() core.Style {
								st := pressStyle(cx)
								if m.unavailable {
									st.Opacity = core.Alpha(.5)
								}
								return st
							},
							OnPress: func(core.PressEvent) {
								if m.unavailable || saving() || selectedModel() == m.id {
									return
								}
								if b := browse.GetUntracked(); b != nil {
									next := *b
									next.model, next.effort = m.id, ""
									browse.Set(&next)
									return
								}
								if d := s.projectDraft(s.selected); d != nil {
									if !d.Creating {
										d.Model, d.Effort = m.id, ""
										s.model = m.id
										s.updateProjectEffort(d)
										s.saveProjectDrafts()
										s.changed()
									}
								} else if s.composerControl("model") != nil {
									s.applyComposerChoice("model", m.id)
								} else {
									s.model = m.id
									s.persistDraft()
									s.changed()
								}
							}, Children: content})
					}
					if len(rows) == 0 {
						message := choose(needle == "", l.PickerNoModels(), l.PickerNoMatches())
						if needle == "" {
							if b := browse.Get(); b != nil {
								message = choose(b.err != "", l.PickerModelLoadFailed(), l.AgentDefault())
							} else if d := s.projectDraft(s.selected); d != nil {
								message = choose(d.modelsFailed, l.PickerModelLoadFailed(), l.AgentDefault())
							}
						}
						return emptySearchResults(cx, "model-search-empty", message)
					}
					return core.Scroll{TestID: "model-results", Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}), Children: []core.Node{
						core.View{Style: core.Style{Gap: choose(mobile, core.Points(0), 2), Padding: core.Edges{Left: listInset, Right: listInset, Bottom: listInset}}, Children: rows},
					}}
				}),
				core.Dynamic(func(cx *core.Scope) core.Node {
					cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, closePicker)
					return s.modelEffortPanel(cx, browse)
				}),
			}}}}}
		if mobile {
			return core.Group{triggerView, base.Sheet{
				TestID: "model-sheet", Label: l.PickerChooseModel(), Open: open.Get, OnOpenChange: changeOpen, BackdropStyle: sheetBackdrop,
				PopupStyleFunc: func() core.Style {
					st := bottomSheetStyle(cx)
					st.Height = core.Pt(364)
					return st
				}, Children: children,
			}}
		}
		return base.Popover{TestID: triggerView.TestID, LabelFunc: triggerView.LabelFunc, Trigger: triggerView.Children[0], Style: triggerView.Style, StyleFunc: triggerView.StyleFunc,
			Open: open.Get, OnOpenChange: changeOpen, Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 5, Margin: 8,
			PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10},
			PopupStyleFunc: func() core.Style {
				c := palette(cx)
				// Size from the Agent column, independent of discovery, search and effort.
				window := cx.Env().Window()
				height := min(railHeight()+2, max(0, window.Height-80))
				return core.Style{Width: core.Pt(min(358, window.Width-16)), Height: core.Pt(height), Background: c.elevated, BorderColor: c.border, Shadows: []core.BoxShadow{ui.Shadow(0, 5, 16, 0, ui.Black(.16))}}
			}, Children: children,
		}
	}}
}

func modelBadge(cx *core.Scope, title string) core.Node {
	return core.View{Style: core.Style{CornerRadius: 10, BorderWidth: 1, Padding: core.Symmetric(0, 5), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { c := palette(cx); return core.Style{BorderColor: c.border, Background: c.muted} }, Children: []core.Node{label(cx, title, 10, true)}}
}

type effortLevel struct{ id, name string }

func effortLabel(l locales.Messages, level, id, name string) string {
	canonical := provider.EffortLevel(level)
	if canonical == "" {
		canonical = provider.NormalizeEffortLevel(id, name)
	}
	switch canonical {
	case provider.EffortOff:
		return l.EffortOff()
	case provider.EffortOn:
		return l.EffortOn()
	case provider.EffortAuto:
		return l.EffortAuto()
	case provider.EffortAdaptive:
		return l.EffortAdaptive()
	case provider.EffortMinimal:
		return l.EffortMinimal()
	case provider.EffortLow:
		return l.EffortLow()
	case provider.EffortMedium:
		return l.EffortMedium()
	case provider.EffortHigh:
		return l.EffortHigh()
	case provider.EffortXHigh:
		return l.EffortExtraHigh()
	case provider.EffortMax:
		return l.EffortMax()
	case provider.EffortUltra:
		return l.EffortUltra()
	case provider.EffortPersistent:
		return l.EffortPersistent()
	}
	if name != "" {
		return name
	}
	return id
}

func (s *State) modelEffortPanel(cx *core.Scope, browse *core.Signal[*modelBrowse]) core.Node {
	type settings struct {
		model, control string
		levels         []effortLevel
	}
	l := locales.For(cx)
	available := core.NewMemoFunc(cx, func() settings {
		s.read()
		c := s.modelEffortControl()
		model := s.model
		if b := browse.Get(); b != nil {
			model, c = b.model, b.effortControl()
		} else if !s.canWriteSession() {
			return settings{model: model}
		}
		v := settings{model: model, control: str(c, "id")}
		for _, opt := range objects(c["choices"]) {
			id := str(opt, "id")
			v.levels = append(v.levels, effortLevel{id, effortLabel(l, str(opt, "effortLevel"), id, str(opt, "label"))})
		}
		return v
	}, func(a, b settings) bool {
		return a.model == b.model && a.control == b.control && slices.Equal(a.levels, b.levels)
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		set := available.Get()
		// Keep a disabled track even if the Agent never provides choices.
		// The default label is presentation only and must never be sent.
		adjustable := len(set.levels) > 1
		preview := core.NewSignal(cx, -1)
		busy := core.NewMemo(cx, func() bool { s.read(); return s.composerWrites[s.key()] })
		cx.Effect(func() {
			if !busy.Get() {
				preview.Set(-1)
			}
		})
		selected := func() int {
			if i := preview.Get(); i >= 0 {
				return i
			}
			s.read()
			id := str(s.composerControl(set.control), "selected")
			if b := browse.Get(); b != nil {
				id = cmp.Or(b.effort, str(b.effortControl(), "selected"))
			}
			return slices.IndexFunc(set.levels, func(level effortLevel) bool { return level.id == id })
		}
		name := func() string {
			if i := selected(); i >= 0 {
				return set.levels[i].name
			}
			return l.EffortDefault()
		}
		commit := func(i int) {
			if adjustable && i >= 0 && i < len(set.levels) && !busy.GetUntracked() && s.pendingSend() == "" {
				if b := browse.GetUntracked(); b != nil {
					if set.model == b.model {
						next := *b
						next.effort = set.levels[i].id
						browse.Set(&next)
					}
				} else if set.model == s.model {
					s.applyComposerChoice(set.control, set.levels[i].id)
				}
			}
			if !s.composerWrites[s.key()] {
				preview.Set(-1)
			}
		}
		grade := singleLine(cx, name, 15, false)
		grade.Style.FontWeight = ui.Semibold
		grade.StyleFunc = func() core.Style {
			p := palette(cx)
			return core.Style{Color: choose(selected() >= 0, p.brand, p.foreground)}
		}
		head := core.View{TestID: "effort-heading", Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinHeight: core.Pt(24),
		}, Children: []core.Node{label(cx, l.ThinkingEffort(), 12, true), grade,
			core.Show{When: busy.Get, Then: func(cx *core.Scope) core.Node {
				return actionSpinner(cx, "model-effort-saving", l.ThinkingEffort(), false, 14)
			}}}}
		if adjustable && cx.Env().Desktop() {
			s.bindShortcut(cx, keyEffort, func() { commit((selected() + 1) % len(set.levels)) })
			head.Children = append(head.Children, spacer(), modelBadge(cx, cx.KeyLabel(s.shortcutKey(keyEffort))))
		}
		panel := core.View{Style: core.Style{FlexShrink: core.Shrink(0), Padding: core.Symmetric(8, 13), Gap: 3}, Children: []core.Node{head}}
		// The indicator measures travel between stop centers; its caps extend under the thumb.
		const capRadius = 12
		marks := []core.Node{core.View{
			PointerEvents: core.PointerEventsNone,
			Style:         core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(-capRadius), Right: core.Pt(-capRadius), CornerRadius: capRadius, BorderWidth: 1},
			StyleFunc: func() core.Style {
				ink := palette(cx).foreground
				return core.Style{Background: ink.Faded(.10), BorderColor: ink.Faded(.08)}
			},
		}}
		if adjustable {
			for i, level := range set.levels {
				fraction := float32(i) / float32(len(set.levels)-1)
				marks = append(marks, effortSliderStop(cx, level.id, fraction, func() bool { return i <= selected() }))
			}
		} else {
			// Decorative marks keep the track legible without creating effort choices.
			dot := core.View{Style: core.Style{Width: core.Pt(4), Height: core.Pt(4), CornerRadius: 2},
				StyleFunc: func() core.Style { return core.Style{Background: palette(cx).foreground.Faded(.30)} }}
			marks = append(marks, core.View{TestID: "effort-placeholder", PointerEvents: core.PointerEventsNone,
				Style: core.Style{Position: core.Absolute, Left: core.Pt(-2), Right: core.Pt(-2), Top: core.Pt(0), Bottom: core.Pt(0),
					Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
				Children: []core.Node{dot, dot, dot, dot}})
		}
		panel.Children = append(panel.Children, base.Slider{
			TestID: "composer-setting-effort", ThumbTestID: "effort-thumb", Label: l.ThinkingEffort(), Marks: marks,
			ValueText: func(v float64) string {
				if !adjustable || selected() < 0 {
					return name()
				}
				return set.levels[int(v)].name
			},
			Value: func() base.SliderValue { return base.SingleValue(float64(max(0, selected()))) },
			Max:   func() float64 { return float64(max(1, len(set.levels)-1)) }, Step: func() float64 { return 1 },
			OnChange:    func(v base.SliderValue) { preview.Set(int(v.End)) },
			OnChangeEnd: func(v base.SliderValue) { commit(int(v.End)) },
			Disabled: func() bool {
				return !adjustable || busy.Get() || s.pendingSend() != "" || browse.Get() == nil && !s.draftReady()
			},
			Style:          core.Style{AlignSelf: core.AlignStretch, MinWidth: core.Pt(0)},
			TrackStyle:     core.Style{Height: core.Pt(44), JustifyContent: core.JustifyCenter},
			IndicatorStyle: core.Style{Height: core.Pt(2 * capRadius), Margin: core.Symmetric(0, 14)},
			RangeStyle:     core.Style{Margin: core.Symmetric(0, -capRadius), CornerRadius: capRadius},
			RangeStyleFunc: func() core.Style {
				return core.Style{Background: palette(cx).brand.Faded(.86), Opacity: core.Alpha(choose(adjustable && selected() >= 0, float32(1), float32(0)))}
			},
			ThumbStyle: core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 14, ZIndex: 2},
			ThumbStyleFunc: func() core.Style {
				st := core.Style{FocusVisible: ui.FocusRing(cx, 2)}
				if adjustable && selected() >= 0 {
					st.Background = ui.White(1)
					st.Shadows = []core.BoxShadow{ui.Shadow(0, 1, 3, 0, ui.Black(.15))}
				}
				return st
			},
		})
		return core.Group{core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} }}, panel}
	})
}

// Keep the hover target fixed while the dot scales. The parent slider still owns presses and drags.
func effortSliderStop(cx *core.Scope, id string, fraction float32, filled func() bool) core.Node {
	scale := core.NewAnimatedValue(cx, 1)
	hovered := core.NewSignal(cx, false)
	wasHovered := false
	cx.Effect(func() {
		over := hovered.Get()
		if !over && !wasHovered {
			return
		}
		wasHovered = over
		target := choose(over, 2.0, 1.0)
		if cx.Env().ReduceMotion() {
			scale.Set(target)
			return
		}
		move := core.Timing(scale, target, core.TimingConfig{Duration: 150 * time.Millisecond, Easing: core.BezierEasing(core.EaseOut)})
		if over {
			breathe := core.ValueKeyframes(scale, core.KeyframeTiming{Duration: 1250 * time.Millisecond, Easing: core.BezierEasing(core.EaseInOut), Iterations: core.Forever}, core.Stops(2, 1.6, 2)...)
			move = core.Sequence(move, breathe)
		}
		cx.StartAnimation(core.AtFrameRate(move, 30), nil)
	})
	return core.View{
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style: core.Style{Position: core.Absolute, Top: core.Pct(50), Width: core.Pt(24), Height: core.Pt(24), ZIndex: 1,
			Transform: core.Transform{TranslateXPercent: -50, TranslateYPercent: -50}, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			x := fraction
			if cx.Env().RTL() {
				x = 1 - x
			}
			return core.Style{Left: core.Pct(100 * x)}
		},
		Children: []core.Node{core.View{TestID: "effort-stop-" + id, PointerEvents: core.PointerEventsNone,
			Style: core.Style{Width: core.Pt(4), Height: core.Pt(4), CornerRadius: 2, Animated: &core.AnimatedStyle{Scale: scale}},
			StyleFunc: func() core.Style {
				color := palette(cx).foreground.Faded(.30)
				if filled() {
					color = ui.White(.56)
				}
				return core.Style{Background: color}
			},
		}},
	}
}
