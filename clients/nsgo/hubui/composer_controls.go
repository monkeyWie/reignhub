package hubui

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
)

func permissionCachePrefix(target string) string {
	return "composer-permissions/" + url.QueryEscape(target) + "/"
}

func permissionCacheKey(target, agent, id string) string {
	return permissionCachePrefix(target) + url.QueryEscape(agent) + "/" + url.QueryEscape(id)
}

func sessionSetting(control Object) bool {
	return str(control, "id") != "model" && !effortControl(control)
}

// Persist only session-wide controls. Model choices and reasoning effort
// belong to the queried model and are loaded independently.
func (s *State) saveSessionPermissions(target, agent, id string, controls []Object) {
	var confirmed []Object
	for _, c := range controls {
		if sessionSetting(c) && (str(c, "selected") != "" || str(c, "selectedLabel") != "") {
			confirmed = append(confirmed, c)
		}
	}
	store := s.cx.Storage()
	key := permissionCacheKey(target, agent, id)
	if len(confirmed) == 0 {
		store.RemoveItem(key)
		return
	}
	if raw, err := json.Marshal(confirmed); err == nil {
		_ = store.SetItem(key, string(raw))
	}
}

func (s *State) loadSessionPermissions(target, agent, id string) []Object {
	raw, ok := s.cx.Storage().GetItem(permissionCacheKey(target, agent, id))
	var controls []Object
	if ok && json.Unmarshal([]byte(raw), &controls) == nil {
		return controls
	}
	return nil
}

func (s *State) forgetDevicePermissions(target string) {
	store := s.cx.Storage()
	prefix := permissionCachePrefix(target)
	for _, key := range store.Keys() {
		if strings.HasPrefix(key, prefix) {
			store.RemoveItem(key)
		}
	}
}

func (s *State) watchComposerControls(cx *core.Scope) {
	key, generation := s.key(), s.sessionGeneration
	var stop context.CancelFunc
	cx.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	type query struct {
		draft       *projectDraft
		agent, path string
		enabled     bool
		model       string
		revision    uint64
	}
	request := core.NewMemo(cx, func() query {
		s.read()
		_, applying := s.pendingFirstSettings[key]
		q := query{enabled: s.key() == key && s.connected() && s.agentCapability("composerSettings") && !applying, model: s.model, revision: s.composerControlsRevision}
		if d := s.projectDraft(s.selected); d != nil {
			q.draft, q.agent, q.path, q.model = d, d.Agent, d.Path, ""
		}
		return q
	})
	// A list refreshed in the background replaces the draft's current one. A
	// manual refresh is already waiting for its own result.
	catalogue := core.NewMemo(cx, func() uint64 { s.read(); return s.modelCatalogueRevision })
	cx.Effect(func() {
		_ = catalogue.Get()
		d := s.projectDraft(s.selected)
		if s.key() != key || d == nil || d.modelsLoading {
			return
		}
		models, ok := s.draftModels.lookup(s.api, composerDestination{d.Target, d.Agent, d.Path})
		if ok && !reflect.DeepEqual(models, s.models) {
			s.applyProjectModels(d, models, nil)
			s.changed()
		}
	})
	cx.Effect(func() {
		q := request.Get()
		if stop != nil {
			stop()
		}
		if !q.enabled || s.sessionGeneration != generation {
			return
		}
		target, agent, id := s.target, str(s.selected, "providerId"), str(s.selected, "id")
		extra := Object{"model": q.model}
		if q.draft != nil {
			agent, id = q.agent, ""
			extra = Object{"fresh": true, "options": Object{"cwd": q.path}}
		}
		// Settings discovery is bounded by the API. This context only ends when the effect refreshes or unmounts.
		ctx, cancel := context.WithCancel(s.ctx)
		stop = cancel
		go func() {
			value, err := rpc(ctx, s.api, target, agent, id, "composer.settings", extra)
			cx.Post(func() {
				defer cancel()
				if ctx.Err() == context.Canceled || generation != s.sessionGeneration || s.key() != key || q.draft == nil && q.model != s.model || q.revision != s.composerControlsRevision {
					return
				}
				if d := q.draft; d != nil {
					if d != s.projectDraft(s.selected) || d.Agent != q.agent || d.Path != q.path {
						return
					}
					if err == nil {
						d.permissionOptions = nil
						for _, c := range objects(value) {
							if str(c, "kind") == "permission" && len(objects(c["choices"])) > 0 {
								d.permissionOptions = c
								break
							}
						}
						s.updateProjectEffort(d)
					}
					s.setConnectionIssue(target, "composer.settings", err)
					s.changed()
					return
				}
				if err != nil {
					s.setConnectionIssue(target, "composer.settings", err)
					s.changed()
					return
				}
				controls := objects(value)
				changed := s.composerControlsModel != q.model || s.connection(target).issues["composer.settings"] != ""
				if !reflect.DeepEqual(s.composerControls, controls) {
					s.saveSessionPermissions(target, agent, id, controls)
					changed = true
					s.composerControls = controls
					s.composerContentRevision++
				}
				s.composerControlsModel = q.model
				if native := s.composerControl("model"); native != nil {
					if selected := str(native, "selected"); selected != "" && selected != s.model {
						changed = true
						s.model, s.modelBase = selected, selected
						s.persistDraft()
					}
				}
				s.setConnectionIssue(target, "composer.settings", nil)
				previous := s.lastCaption
				s.rememberModelCaption(true)
				if changed || previous != s.lastCaption {
					s.changed()
				}
			})
		}()
	})
}

func (s *State) composerControl(id string) Object {
	for _, c := range s.composerControls {
		if str(c, "id") == id {
			return c
		}
	}
	return nil
}
func (s *State) composerChoice(control, value string) (choice Object, selected string) {
	c := s.composerControl(control)
	for _, v := range objects(c["choices"]) {
		if str(v, "id") == value {
			return v, str(c, "selected")
		}
	}
	return nil, ""
}

func isFullAccess(choice Object) bool {
	return str(choice, "permissionMode") == "full" || flag(choice, "fullAccess")
}

func (s *State) applyComposerChoice(control, value string) {
	choice, selected := s.composerChoice(control, value)
	if choice == nil || selected == value {
		return
	}
	agent := s.sessionAgent(s.selected)
	if !isFullAccess(choice) {
		s.writeComposerChoice(control, value)
		return
	}
	key, generation, model := s.key(), s.sessionGeneration, s.model
	s.confirmFullAccess(s.target, agent, func() {
		if key != s.key() || generation != s.sessionGeneration || agent != s.sessionAgent(s.selected) || model != s.model {
			return
		}
		current, nowSelected := s.composerChoice(control, value)
		if current != nil && nowSelected == selected && s.agentCapability("composerSettings") {
			s.writeComposerChoice(control, value)
		}
	})
}

func (s *State) composerControlDuringTurn(control Object) bool {
	return flag(control, "duringTurn")
}

func (s *State) canEditComposerControl(id string) bool {
	return s.canWriteSession() && (activeTurn(s.transcript) == nil || s.composerControlDuringTurn(s.composerControl(id)))
}

func permissionLabel(l locales.Messages, mode, fallback string) string {
	switch mode {
	case "read-only":
		return l.PermissionReadOnly()
	case "plan":
		return l.PermissionPlan()
	case "ask":
		return l.PermissionAsk()
	case "accept-edits":
		return l.PermissionAcceptEdits()
	case "auto":
		return l.PermissionAutoReview()
	case "guarded":
		return l.PermissionGuarded()
	case "full":
		return l.FullAccessLabel()
	}
	return fallback
}

func permissionDescription(l locales.Messages, mode, fallback string) string {
	switch mode {
	case "read-only":
		return l.PermissionReadOnlyHint()
	case "plan":
		return l.PermissionPlanHint()
	case "ask":
		return l.PermissionAskHint()
	case "accept-edits":
		return l.PermissionAcceptEditsHint()
	case "auto":
		return l.PermissionAutoReviewHint()
	case "guarded":
		return l.PermissionGuardedHint()
	case "full":
		return l.FullAccessHint()
	}
	return fallback
}

func (s *State) writeComposerChoice(control, value string) {
	if !s.canEditComposerControl(control) || s.pendingSend() != "" || s.composerWrites[s.key()] || !s.draftReady() {
		return
	}
	if d := s.projectDraft(s.selected); d != nil {
		if d.Creating {
			return
		}
		c := s.composerControl(control)
		switch {
		case effortControl(c):
			d.Effort = value
		case str(c, "kind") == "permission":
			d.PermissionControl, d.Permission = control, value
		default:
			return
		}
		s.updateProjectEffort(d)
		s.saveProjectDrafts()
		s.changed()
		return
	}
	key, generation, model := s.key(), s.sessionGeneration, s.model
	target, agent, id := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	params := Object{"control": control, "value": value, "model": s.model}
	if s.composerWrites == nil {
		s.composerWrites = map[string]bool{}
	}
	s.composerWrites[key] = true
	s.changed()
	go func() {
		_, err := rpc(s.ctx, s.api, target, agent, id, "composer.configure", Object{"params": params})
		s.cx.Post(func() {
			delete(s.composerWrites, key)
			if s.key() != key || s.sessionGeneration != generation {
				s.changed()
				return
			}
			if err != nil {
				f := &sessionOperationError{target: target, device: str(s.device(), "name"), provider: agent, session: id, method: "composer.configure", cause: err}
				s.error, s.failure = err.Error(), f
			} else {
				if c := s.composerControl(control); effortControl(c) && s.model == model {
					c["selected"] = value
					s.rememberModelCaption(true)
					s.composerContentRevision++
				}
				if control == "model" {
					s.model, s.modelBase = value, value
					s.persistDraft()
				}
				s.error = ""
				s.failure = nil
			}
			s.composerControlsRevision++
			s.changed()
		})
	}()
}

func (s *State) composerSettingsRow(cx *core.Scope) core.Node {
	content := core.NewMemo(cx, func() uint64 { s.read(); return s.composerContentRevision })
	editable := core.NewMemo(cx, func() bool {
		s.read()
		return s.agentCapability("composerSettings") && s.canWriteSession()
	})
	idle := core.NewMemo(cx, func() bool { s.read(); return activeTurn(s.transcript) == nil })
	return core.Show{When: func() bool {
		s.read()
		if capabilities := s.agentCapabilities(); capabilities != nil && !flag(capabilities, "composerSettings") {
			return false
		}
		for _, control := range s.composerControls {
			if sessionSetting(control) && (len(objects(control["choices"])) > 0 || str(control, "selectedLabel") != "") {
				return true
			}
		}
		return false
	}, Then: func(cx *core.Scope) core.Node {
		useEditorTheme(cx)
		return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				content.Get()
				canEdit, idleTurn := editable.Get(), idle.Get()
				var pickers core.Group
				for _, control := range s.composerControls {
					if !sessionSetting(control) {
						continue
					}
					id, selected, title, options, modes, fullIDs, fullSelected := composerOptions(cx, control)
					permission := str(control, "kind") == "permission" || id == "permission" || len(fullIDs) != 0 || fullSelected
					if len(options) == 0 || !canEdit || !idleTurn && !s.composerControlDuringTurn(control) {
						if permission {
							ink := func() core.Color {
								if fullSelected {
									return cx.Palette().Warning
								}
								return palette(cx).mutedText
							}
							if s.narrowLayout() {
								pickers = append(pickers, core.View{Role: core.RoleImage, Label: title, Tooltip: tooltipCard(cx, label(cx, title, 12, false)), Style: compactPermissionStyle(), Children: []core.Node{permissionGlyph(20, ink)}})
							} else {
								pickers = append(pickers, row(permissionGlyph(16, ink), ui.Text(title, 12, ui.Regular, ink)))
							}
							continue
						}
						caption := singleLine(cx, func() string { return title }, 12, true)
						pickers = append(pickers, caption)
						continue
					}
					if permission {
						pickers = append(pickers, permissionPicker(cx, id, title, selected, options, modes, fullIDs, fullSelected, s.narrowLayout(), func(value string) { s.applyComposerChoice(id, value) }))
						continue
					}
					pickers = append(pickers, chat.Picker{TestID: "composer-setting-" + id, Label: func() string { return title }, Selected: func() string { return selected }, Options: options, Width: min(320, cx.Env().Window().Width-32), OnChange: func(v string) { s.applyComposerChoice(id, v) }})
				}
				return pickers
			}),
			core.Show{When: func() bool { s.read(); return s.composerWrites[s.key()] }, Then: func(cx *core.Scope) core.Node {
				return actionSpinner(cx, "composer-setting-saving", locales.For(cx).ComposerSettingSaving(), false, 14)
			}},
		}}
	}}
}

func composerOptions(cx *core.Scope, control Object) (string, string, string, []chat.Option, map[string]string, map[string]bool, bool) {
	l := locales.For(cx)
	id, selected, title := str(control, "id"), str(control, "selected"), str(control, "label")
	isPermission := id == "permission" || str(control, "kind") == "permission"

	if current := str(control, "selectedLabel"); current != "" {
		title = current
	} else if isPermission && selected == "" {
		title = l.PermissionUnsynced()
	}
	mode := str(control, "selectedPermission")
	title = permissionLabel(l, mode, title)
	fullSelected := mode == "full"
	group := str(control, "label")
	if isPermission {
		group = l.PermissionLabel()
	}
	var options []chat.Option
	fullIDs := map[string]bool{}
	modes := map[string]string{}
	for _, v := range objects(control["choices"]) {
		option := chat.Option{ID: str(v, "id"), Label: str(v, "label"), Description: str(v, "description"), Group: group}
		modes[option.ID] = str(v, "permissionMode")
		if isFullAccess(v) && modes[option.ID] == "" {
			modes[option.ID] = "full"
		}
		option.Label = permissionLabel(l, modes[option.ID], option.Label)
		option.Description = permissionDescription(l, modes[option.ID], option.Description)
		if isFullAccess(v) {
			fullIDs[option.ID] = true
			option.Label = l.FullAccessLabel()
			option.Description = permissionDescription(l, "full", option.Description)
		}
		options = append(options, option)
		if selected == option.ID {
			title = option.Label
		}
	}
	fullSelected = fullSelected || fullIDs[selected]
	if fullSelected {
		title = l.FullAccessLabel()
	}

	return id, selected, title, options, modes, fullIDs, fullSelected
}

func (s *State) confirmFullAccess(target, agent string, apply func()) {
	l := s.messages()
	allow := l.AllowFullAccess()
	base.ShowAlertDialog(s.cx, base.AlertDialog{
		Title: l.FullAccessTitle(), Description: l.FullAccessWarning(s.providerName(target, agent), s.environmentName(target)),
		Actions:       []core.AlertAction{{Label: l.CancelFullAccess(), Role: core.AlertCancel}, {Label: allow, Role: core.AlertDestructive}},
		CloseOnEscape: core.ToggleOn, CloseOnBackdropPress: core.ToggleOn,
	}, func(answer string) {
		if answer == allow && s.ctx.Err() == nil {
			apply()
		}
	})
}
