package agents

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func (p *Provider) ProjectPermissions(ctx context.Context, cwd string) ([]provider.ComposerControl, error) {
	p.mu.Lock()
	rt := p.probe
	p.mu.Unlock()
	if rt == nil {
		return nil, provider.ErrUnavailable
	}
	switch r := rt.(type) {
	case *zcodeRuntime:
		settings, err := r.workspaceModels(ctx, cwd)
		if err != nil {
			return nil, err
		}
		return []provider.ComposerControl{zcodePermissionControl(settings.liveMode())}, nil
	case *piRuntime:
		return []provider.ComposerControl{piPermissionControl(provider.PermissionAsk)}, nil
	}
	controls, err := rt.controls(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, control := range controls {
		if control.Kind == "permission" && len(control.Choices) > 0 {
			return []provider.ComposerControl{control}, nil
		}
	}
	// AGY reports its mode selector only after session/new. Preview the
	// standard preset without creating a conversation. The live controls
	// validate the selected ID again before the first prompt.
	if p.standardAgyCLI() && p.fullAccessFlag(ctx) != "" {
		mode := provider.ComposerControl{ID: "acp:mode", Kind: "permission", Label: "权限", Choices: []provider.ComposerChoice{
			acpChoice(p.id, "mode", "default", "Default"),
			acpChoice(p.id, "mode", "accept-edits", "Accept edits"),
			acpChoice(p.id, "mode", "auto", "Auto"),
			acpChoice(p.id, "mode", "plan", "Plan"),
			agyFullChoice(),
		}}
		classifyACPControl(&mode, "mode")
		return []provider.ComposerControl{mode}, nil
	}
	return []provider.ComposerControl{}, nil
}

func (p *Provider) ProjectModels(ctx context.Context, cwd string) ([]provider.Model, error) {
	p.mu.Lock()
	rt := p.probe
	p.mu.Unlock()
	if rt == nil {
		return nil, provider.ErrUnavailable
	}
	if p.standardAgyCLI() {
		return p.agyModels(ctx, cwd)
	}
	if z, ok := rt.(*zcodeRuntime); ok {
		settings, err := z.workspaceModels(ctx, cwd)
		return settings.models(), err
	}
	models := rt.Models()
	controls, err := rt.controls(ctx, "")
	if err != nil {
		return models, nil
	}
	var selected string
	var effort *provider.ComposerControl
	for i := range controls {
		c := &controls[i]
		if c.ID == "model" {
			selected = c.Selected
		}
		if c.ID == "effort" || c.Kind == "effort" {
			effort = c
		}
	}
	for i := range models {
		if selected != "" {
			models[i].Default = models[i].ID == selected
		}
		if models[i].Default {
			models[i].Effort = effort
		}
	}
	return models, nil
}

func (p *Provider) ComposerControls(ctx context.Context, id, model string) ([]provider.ComposerControl, error) {
	if p.def.Protocol == "zcode" {
		settings, err := p.zcodeSessionModels(ctx, id)
		return settings.controls(), err
	}
	rt, err := p.ensureRuntime(ctx, id)
	if err != nil {
		return nil, err
	}
	return rt.controls(ctx, model)
}
func (p *Provider) ConfigureComposer(ctx context.Context, id string, change provider.ComposerChange) error {
	if p.def.Protocol == "zcode" {
		access, err := p.SessionWriteAccess(ctx, id)
		if err != nil {
			return err
		}
		if access != provider.WriteAllowed {
			return provider.ErrSessionReadOnly
		}
	}
	rt, err := p.sessionRuntime(ctx, id, true)
	if err != nil {
		return err
	}
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || s.runtime != rt || s.sending || s.removing || s.configuring {
		p.mu.Unlock()
		return errors.New("请等待当前操作完成后再修改设置")
	}
	s.configuring = true
	p.mu.Unlock()
	defer func() { p.mu.Lock(); s.configuring = false; p.mu.Unlock() }()
	if acpRT, ok := rt.(*acpRuntime); ok {
		controls, err := acpRT.controls(ctx, "")
		if err != nil {
			return err
		}
		resolved, err := provider.ResolveComposerChange(controls, change)
		if err != nil {
			return err
		}
		ctrl := findComposerControl(controls, resolved.Control, "")
		choice, _ := findComposerChoice(ctrl, resolved.Value)
		enteringFull := ctrl != nil && ctrl.Kind == "permission" && resolved.Value == acpFullAccessChoiceID && !acpRT.fullAccess
		leavingFull := ctrl != nil && ctrl.Kind == "permission" && resolved.Value != acpFullAccessChoiceID && acpRT.fullAccess
		if enteringFull || leavingFull {
			return p.switchACPFullAccess(ctx, id, acpRT, enteringFull, controls, resolved, choice)
		}
		if ctrl != nil && ctrl.Kind == "permission" && resolved.Value == acpFullAccessChoiceID && acpRT.fullAccess {
			return nil
		}
		if err := acpRT.configure(ctx, resolved); err != nil {
			return err
		}
		p.mu.Lock()
		if p.sessions[id] == s {
			p.recordACPSettingLocked(s, controls, resolved)
			if resolved.Control == "model" {
				s.Session.Model = resolved.Value
			}
			if s.Turns == nil {
				s.Turns = []provider.Turn{}
			}
		}
		p.mu.Unlock()
		p.log.Publish(provider.StreamEvent{Kind: "composerSettings", SessionID: id})
		return p.persist(id)
	}
	if err := rt.configure(ctx, change); err != nil {
		return err
	}
	p.log.Publish(provider.StreamEvent{Kind: "composerSettings", SessionID: id})
	if change.Control == "model" {
		p.mu.Lock()
		s.Session.Model = change.Value
		if s.Turns == nil {
			s.Turns = []provider.Turn{}
		}
		p.mu.Unlock()
		return p.persist(id)
	}
	return nil
}

func acpControlCategory(category string) string {
	switch category {
	case "permission_mode", "permissionMode", "permission-mode":
		return "permission"
	}
	return category
}

// Only normalize native values with known permission semantics. In particular,
// a generic ACP "mode" can also select a workflow or a personality.
func acpPermissionMode(agent, category, value string) provider.PermissionMode {
	switch acpControlCategory(category) {
	case "mode", "permission":
	default:
		return ""
	}
	switch value {
	case "read-only", "readOnly", "read_only":
		return provider.PermissionReadOnly
	case "ask", "on-request", "on_request", "onRequest":
		return provider.PermissionAsk
	case "acceptEdits", "accept-edits", "accept_edits", "auto_edit", "autoEdit", "auto-edit":
		return provider.PermissionAcceptEdits
	case "bypassPermissions", "yolo", "full-access", "full_access", "fullAccess", "danger-full-access", "dangerFullAccess":
		return provider.PermissionFull
	case "full":
		if acpControlCategory(category) == "permission" {
			return provider.PermissionFull
		}
	case "default":
		if agent == "claude-code" || agent == "gemini" || agent == "antigravity" || category != "mode" {
			return provider.PermissionAsk
		}
	case "auto-review", "auto_review", "autoReview":
		return provider.PermissionAutoReview
	case "auto":
		if agent == "claude-code" || agent == "antigravity" {
			return provider.PermissionAutoReview
		}
	}
	return ""
}

func acpChoice(agent, category, value, label string) provider.ComposerChoice {
	mode := acpPermissionMode(agent, category, value)
	return provider.ComposerChoice{ID: value, Label: label, PermissionMode: mode, FullAccess: mode == provider.PermissionFull}
}

func classifyACPControl(control *provider.ComposerControl, category string) {
	if acpControlCategory(category) == "permission" {
		control.Kind = "permission"
	}
	for _, choice := range control.Choices {
		if choice.PermissionMode.Inheritable() {
			control.Kind = "permission"
			break
		}
	}
	if control.Kind == "permission" {
		for i := range control.Choices {
			if control.Choices[i].PermissionMode == "" {
				switch strings.ToLower(strings.NewReplacer("-", "_", " ", "_").Replace(control.Choices[i].ID)) {
				case "plan", "plan_mode":
					control.Choices[i].PermissionMode = provider.PermissionPlan
				}
			}
		}
		provider.NormalizePermissionControl(control)
	}
}

func selectChoices(v *acp.SessionConfigOptionSelect, agent, category string) []provider.ComposerChoice {
	var choices []provider.ComposerChoice
	add := func(rows []acp.SessionConfigSelectOption) {
		for _, row := range rows {
			c := acpChoice(agent, category, string(row.Value), row.Name)
			if row.Description != nil {
				c.Description = *row.Description
			}
			choices = append(choices, c)
		}
	}
	if v.Options.Ungrouped != nil {
		add(*v.Options.Ungrouped)
	}
	if v.Options.Grouped != nil {
		for _, g := range *v.Options.Grouped {
			add(g.Options)
		}
	}
	return choices
}

func (r *acpRuntime) controls(ctx context.Context, _ string) ([]provider.ComposerControl, error) {
	r.mu.Lock()
	var out []provider.ComposerControl
	hasMode := false
	for _, o := range r.config {
		v := o.Select
		if v == nil {
			continue
		}
		category := string(v.Id)
		if v.Category != nil {
			category = string(*v.Category)
		}
		switch acpControlCategory(category) {
		case "model", "mode", "permission", "thought_level", "reasoning_effort":
		default:
			continue
		}
		choices := selectChoices(v, r.host.id, category)
		if len(choices) == 0 {
			continue
		}
		id := "acp:" + string(v.Id)
		if category == "model" {
			id = "model"
		}
		if category == "mode" {
			hasMode = true
		}
		control := provider.ComposerControl{ID: id, Label: v.Name, Selected: string(v.CurrentValue), Choices: choices}
		if category == "thought_level" || category == "reasoning_effort" {
			control.Kind = "effort"
			if r.host.standardAgyCLI() && v.Id == "thought_level" {
				control.ID = "effort"
			}
			provider.NormalizeEffortControl(&control)
		}
		classifyACPControl(&control, category)
		out = append(out, control)
	}
	if !hasMode && r.modes != nil && len(r.modes.AvailableModes) > 0 {
		mode := provider.ComposerControl{ID: "mode", Label: "会话模式", Selected: string(r.modes.CurrentModeId)}
		for _, v := range r.modes.AvailableModes {
			c := acpChoice(r.host.id, "mode", string(v.Id), v.Name)
			if v.Description != nil {
				c.Description = *v.Description
			}
			mode.Choices = append(mode.Choices, c)
		}
		classifyACPControl(&mode, "mode")
		out = append(out, mode)
	}
	fullAccess := r.fullAccess
	localID := r.localID
	basePerm := cloneControl(r.basePermission)
	r.mu.Unlock()

	fullFlag := ""
	if localID != "" {
		fullFlag = r.host.fullAccessFlag(ctx)
	}
	if fullFlag != "" || fullAccess {
		permIdx := -1
		for i := range out {
			if out[i].Kind == "permission" {
				permIdx = i
				break
			}
		}
		if permIdx < 0 && fullAccess {
			if basePerm != nil {
				out = append(out, *basePerm)
			} else {
				out = append(out, provider.ComposerControl{
					ID:    "permission",
					Kind:  "permission",
					Label: "权限",
					Choices: []provider.ComposerChoice{
						{ID: "default", Label: "请求批准", PermissionMode: provider.PermissionAsk},
					},
				})
			}
			permIdx = len(out) - 1
		}
		if permIdx >= 0 {
			if !fullAccess {
				r.mu.Lock()
				r.basePermission = cloneControl(&out[permIdx])
				r.mu.Unlock()
			}
			fullID := ""
			for _, c := range out[permIdx].Choices {
				if c.PermissionMode == provider.PermissionFull {
					fullID = c.ID
					break
				}
			}
			if fullID == "" && (fullFlag != "" || fullAccess) {
				fullID = acpFullAccessChoiceID
				out[permIdx].Choices = append(out[permIdx].Choices, agyFullChoice())
			}
			if fullAccess && fullID != "" {
				out[permIdx].Selected = fullID
				out[permIdx].SelectedPermission = provider.PermissionFull
				out[permIdx].SelectedLabel = ""
			}
			provider.NormalizePermissionControl(&out[permIdx])
		}
	}
	return out, nil
}

func (r *acpRuntime) configure(ctx context.Context, c provider.ComposerChange) error {
	controls, _ := r.controls(ctx, "")
	resolved, err := provider.ResolveComposerChange(controls, c)
	if err != nil {
		return err
	}
	c = resolved
	for _, control := range controls {
		if control.ID == "model" && c.Control != "model" && c.Model != "" && c.Model != control.Selected {
			return errors.New("当前模型已改变，请重新选择设置")
		}
	}
	r.mu.Lock()
	native := r.native
	configID := acp.SessionConfigId(strings.TrimPrefix(c.Control, "acp:"))
	if c.Control == "effort" && r.host.standardAgyCLI() {
		configID = "thought_level"
	}
	if c.Control == "model" {
		for _, o := range r.config {
			if o.Select != nil && (o.Select.Id == "model" || o.Select.Category != nil && *o.Select.Category == "model") {
				configID = o.Select.Id
				break
			}
		}
	}
	r.mu.Unlock()
	if c.Control == "mode" {
		_, err := r.conn.SetSessionMode(ctx, acp.SetSessionModeRequest{SessionId: native, ModeId: acp.SessionModeId(c.Value)})
		if err == nil {
			r.mu.Lock()
			if r.modes != nil {
				r.modes.CurrentModeId = acp.SessionModeId(c.Value)
			}
			r.mu.Unlock()
		}
		return err
	}
	resp, err := r.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: native, ConfigId: configID, Value: acp.SessionConfigValueId(c.Value)}})
	if err == nil {
		r.mu.Lock()
		if len(resp.ConfigOptions) > 0 {
			r.config = resp.ConfigOptions
		} else {
			for i := range r.config {
				if r.config[i].Select != nil && r.config[i].Select.Id == configID {
					r.config[i].Select.CurrentValue = acp.SessionConfigValueId(c.Value)
					break
				}
			}
		}
		r.mu.Unlock()
	}
	return err
}

type piModel struct{ Provider, ID string }
type piState struct {
	Model         piModel
	ThinkingLevel string
}

func (r *piRuntime) state(ctx context.Context) (piState, error) {
	var state piState
	data, err := r.request(ctx, map[string]any{"type": "get_state"})
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	return state, err
}

func (r *piRuntime) controls(ctx context.Context, _ string) ([]provider.ComposerControl, error) {
	state, err := r.state(ctx)
	if err != nil {
		return nil, err
	}
	model := provider.ComposerControl{ID: "model", Label: "模型"}
	for _, m := range r.Models() {
		model.Choices = append(model.Choices, provider.ComposerChoice{ID: m.ID, Label: m.Name})
		var v piModel
		_ = json.Unmarshal([]byte(m.ID), &v)
		if state.Model == v {
			model.Selected = m.ID
		}
	}
	out := []provider.ComposerControl{model}
	if r.localID != "" && r.permissionReady.Load() {
		r.mu.Lock()
		out = append(out, piPermissionControl(r.permissionMode))
		r.mu.Unlock()
	}
	data, err := r.request(ctx, map[string]any{"type": "get_available_thinking_levels"})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unknown command") {
			return out, nil
		}
		return nil, err
	}
	var available struct{ Levels []string }
	if err = json.Unmarshal(data, &available); err != nil {
		return nil, err
	}
	if len(available.Levels) > 1 {
		control := provider.ComposerControl{ID: "effort", Kind: "effort", Label: "推理级别", Selected: state.ThinkingLevel}
		for _, level := range available.Levels {
			control.Choices = append(control.Choices, provider.ComposerChoice{ID: level, Label: level})
		}
		provider.NormalizeEffortControl(&control)
		out = append(out, control)
	}
	return out, nil
}

func (r *piRuntime) configure(ctx context.Context, c provider.ComposerChange) error {
	controls, err := r.controls(ctx, "")
	if err != nil {
		return err
	}
	resolved, err := provider.ResolveComposerChange(controls, c)
	if err != nil {
		return err
	}
	c = resolved
	if c.Control == "permission" {
		return r.setPermission(provider.PermissionMode(c.Value))
	}
	if c.Control == "model" {
		var m struct{ Provider, ID string }
		if err = json.Unmarshal([]byte(c.Value), &m); err != nil {
			return err
		}
		_, err = r.request(ctx, map[string]any{"type": "set_model", "provider": m.Provider, "modelId": m.ID})
	} else {
		if c.Model != "" && controls[0].Selected != c.Model {
			return errors.New("当前模型已改变，请重新选择推理级别")
		}
		_, err = r.request(ctx, map[string]any{"type": "set_thinking_level", "level": c.Value})
	}
	return err
}
