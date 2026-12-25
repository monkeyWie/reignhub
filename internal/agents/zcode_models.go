package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

type zcodeModelRef struct {
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
}

func (ref zcodeModelRef) id() string {
	if ref.ProviderID == "" || ref.ModelID == "" {
		return ""
	}
	data, _ := json.Marshal(ref)
	return string(data)
}

type zcodeModelOptions struct {
	ReasoningLevel string `json:"reasoningLevel"`
}

type zcodeSelection struct {
	zcodeModelRef
	Options *zcodeModelOptions `json:"options,omitempty"`
}

type zcodeLevel struct {
	Value, Label, Description string
}

type zcodeModel struct {
	Ref            zcodeModelRef
	Label          string
	DisabledReason string
	Reasoning      struct {
		Levels       []zcodeLevel
		DefaultLevel string
	}
}

type zcodeSettings struct {
	sessionMode string // set only for an existing session
	Permission  struct{ Mode string }
	Mode        struct{ Current string }
	Model       struct {
		Available         []zcodeModel
		Current, LastUsed zcodeSelection
	}
	ThoughtLevel *struct {
		Enabled               bool
		Available             []zcodeLevel
		Current, DefaultLevel string
	}
}

type zcodeSnapshot struct {
	Protocol struct {
		Name    string
		Version int
	}
	Session  struct{ SessionID, SessionKind, Status string }
	Settings zcodeSettings
	Messages []struct {
		Info struct {
			Role  string
			Model zcodeSelection
		}
	}
}

// A deferred session can inherit workspace permissions while session.mode
// still says "build", even after setMode. Use the same live permission as
// state.updated and reject contradictory runtime settings.
func (s zcodeSettings) liveMode() string {
	if s.Mode.Current != "" && s.Mode.Current != s.Permission.Mode {
		return ""
	}
	return s.Permission.Mode
}

func (s zcodeSettings) currentLevel() string {
	if t := s.ThoughtLevel; t != nil && t.Current != "" {
		return t.Current
	}
	if options := s.Model.Current.Options; options != nil {
		return options.ReasoningLevel
	}
	return ""
}

func (s zcodeSettings) effort(m zcodeModel) *provider.ComposerControl {
	levels, selected := m.Reasoning.Levels, m.Reasoning.DefaultLevel
	if m.Ref == s.Model.Current.zcodeModelRef {
		// The active session can restrict the catalogue's choices. A cold
		// session instead reports its selection in the directory row.
		selected = s.currentLevel()
		if t := s.ThoughtLevel; t != nil {
			if !t.Enabled {
				return nil
			}
			levels = t.Available
			selected = cmp.Or(selected, t.DefaultLevel)
		}
		if s.sessionMode == "" {
			selected = cmp.Or(selected, m.Reasoning.DefaultLevel)
		}
	}
	control := &provider.ComposerControl{ID: "effort", Kind: "effort", Label: "推理级别"}
	for _, level := range levels {
		if level.Value == "" {
			continue
		}
		control.Choices = append(control.Choices, provider.ComposerChoice{ID: level.Value, Label: cmp.Or(level.Label, level.Value), Description: level.Description})
		if level.Value == selected {
			control.Selected = selected
		}
	}
	if len(control.Choices) == 0 {
		return nil
	}
	provider.NormalizeEffortControl(control)
	return control
}

func (s zcodeSettings) models() []provider.Model {
	var out []provider.Model
	for _, m := range s.Model.Available {
		id := m.Ref.id()
		// The runtime lists models the account cannot use together with a reason.
		if id == "" || m.DisabledReason != "" {
			continue
		}
		out = append(out, provider.Model{ID: id, Name: cmp.Or(m.Label, m.Ref.ModelID), Default: s.Model.Current.zcodeModelRef == m.Ref, Effort: s.effort(m)})
	}
	return out
}

func (s zcodeSettings) controls() []provider.ComposerControl {
	model := provider.ComposerControl{ID: "model", Label: "模型"}
	var effort *provider.ComposerControl
	for _, m := range s.models() {
		model.Choices = append(model.Choices, provider.ComposerChoice{ID: m.ID, Label: m.Name})
		if m.Default {
			model.Selected = m.ID
			effort = m.Effort
		}
	}
	var controls []provider.ComposerControl
	if len(model.Choices) > 0 {
		controls = append(controls, model)
	}
	if effort != nil {
		controls = append(controls, *effort)
	}
	if s.sessionMode != "" {
		controls = append(controls, zcodePermissionControl(s.sessionMode))
	}
	return controls
}

func (r *zcodeRuntime) modelSettings() zcodeSettings {
	r.mu.Lock()
	defer r.mu.Unlock()
	settings := r.settings
	settings.sessionMode = r.mode
	return settings
}

func (r *zcodeRuntime) Models() []provider.Model { return r.modelSettings().models() }

func (r *zcodeRuntime) controls(context.Context, string) ([]provider.ComposerControl, error) {
	return r.modelSettings().controls(), nil
}

func (r *zcodeRuntime) configure(ctx context.Context, change provider.ComposerChange) error {
	if change.Control == "permission" {
		controls, _ := r.controls(ctx, "")
		resolved, err := provider.ResolveComposerChange(controls, change)
		if err != nil {
			return err
		}
		change = resolved
		var snapshot zcodeSnapshot
		if err := r.client.Call(ctx, "session/setMode", map[string]string{"sessionId": r.native, "mode": change.Value}, &snapshot); err != nil {
			return err
		}
		mode := snapshot.Settings.liveMode()
		if snapshot.Session.SessionID != r.native || mode != change.Value {
			return errors.New("ZCode 未确认权限选择，请刷新会话")
		}
		r.mu.Lock()
		r.mode = mode
		cwd := r.cwd
		r.mu.Unlock()
		r.host.invalidateZCodeCatalog(cwd)
		return nil
	}
	settings := r.modelSettings()
	if change.Control == "effort" {
		current := settings.Model.Current.zcodeModelRef
		if change.Model != "" && change.Model != current.id() {
			return errors.New("当前模型已改变，请重新选择推理级别")
		}
		resolved, err := provider.ResolveComposerChange(settings.controls(), change)
		if err != nil {
			return err
		}
		change = resolved
		if settings.currentLevel() == change.Value {
			return nil
		}
		params := map[string]string{"sessionId": r.native, "thoughtLevel": change.Value}
		return r.applyModelSettings(ctx, "session/setThoughtLevel", params, current, change.Value)
	}
	if change.Control != "model" {
		return errors.New("ZCode 未提供此设置")
	}
	for _, entry := range settings.Model.Available {
		if change.Value == "" || entry.Ref.id() != change.Value || entry.DisabledReason != "" {
			continue
		}
		if entry.Ref == settings.Model.Current.zcodeModelRef {
			return nil
		}
		selected := zcodeSelection{zcodeModelRef: entry.Ref}
		if effort := settings.effort(entry); effort != nil && effort.Selected != "" {
			selected.Options = &zcodeModelOptions{ReasoningLevel: effort.Selected}
		}
		params := map[string]any{"sessionId": r.native, "model": selected}
		return r.applyModelSettings(ctx, "session/setModel", params, entry.Ref, "")
	}
	return errZCodeModelMissing
}

func (r *zcodeRuntime) applyModelSettings(ctx context.Context, method string, params any, model zcodeModelRef, level string) error {
	var snapshot zcodeSnapshot
	err := r.client.Call(ctx, method, params, &snapshot)
	next := snapshot.Settings
	if err != nil || snapshot.Session.SessionID != r.native || next.Model.Current.zcodeModelRef != model || level != "" && next.currentLevel() != level {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if level != "" {
			return errors.New("ZCode 未确认推理级别，请刷新会话")
		}
		return errors.New("ZCode 未确认模型选择，请刷新会话")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Settings writes can return only the current model. Keep the rest of
	// the catalogue in order without mutating a concurrent reader's slice.
	previous := r.settings.Model.Available
	if rows := next.Model.Available; rows == nil {
		next.Model.Available = previous
	} else if len(rows) == 1 && rows[0].Ref == model && len(previous) > 1 {
		next.Model.Available = slices.Clone(previous)
		for i, m := range previous {
			if m.Ref == model {
				next.Model.Available[i] = rows[0]
				break
			}
		}
	}
	r.settings = next
	r.standalone = r.useStandalone(model.ProviderID)
	return nil
}

// ZCode Protocol exposes workspace availability on a session snapshot. A
// deferred session stays out of native history. Its dedicated process owns
// teardown even when the create reply is lost or the controller disconnects.
func (r *zcodeRuntime) workspaceModels(ctx context.Context, cwd string) (zcodeSettings, error) {
	var empty zcodeSettings
	if cwd == "" {
		return empty, nil
	}
	// A login or logout in the desktop changes which models this process lists.
	_ = r.pushAccountConfig(ctx)
	r.mu.Lock()
	account := r.account
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case r.catalogSlot <- struct{}{}:
		defer func() { <-r.catalogSlot }()
	case <-ctx.Done():
		return empty, ctx.Err()
	}
	r.mu.Lock()
	cached := cwd == r.catalogCWD && account == r.catalogAccount && time.Since(r.catalogAt) < 15*time.Second
	catalog := r.catalog
	r.mu.Unlock()
	if cached {
		return catalog, nil
	}
	rt, err := newZCode(ctx, r.host, "")
	if err != nil {
		return empty, err
	}
	defer rt.Close()
	var snap zcodeSnapshot
	if err = rt.create(ctx, "session/create", map[string]any{"workspace": map[string]string{"workspaceKey": cwd, "workspacePath": cwd}, "persistence": "deferred"}, &snap); err != nil {
		return empty, err
	}
	if snap.Session.SessionID == "" || snap.Protocol.Name != "ZCode Protocol" || snap.Protocol.Version != 1 {
		return empty, errors.New("ZCode 模型目录协议不匹配")
	}
	if err = rt.client.Call(ctx, "session/close", map[string]string{"sessionId": snap.Session.SessionID}, nil); err != nil {
		return empty, err
	}
	r.mu.Lock()
	r.catalogCWD, r.catalogAccount, r.catalogAt, r.catalog = cwd, account, time.Now(), snap.Settings
	r.mu.Unlock()
	return snap.Settings, nil
}

func (p *Provider) invalidateZCodeCatalog(cwd string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	probe, _ := p.probe.(*zcodeRuntime)
	p.mu.Unlock()
	if probe == nil {
		return
	}
	probe.mu.Lock()
	if cwd == "" || probe.catalogCWD == cwd {
		probe.catalogAt = time.Time{}
	}
	probe.mu.Unlock()
}

func (p *Provider) zcodeSessionModels(ctx context.Context, id string) (zcodeSettings, error) {
	var empty zcodeSettings
	p.mu.Lock()
	s := p.sessions[id]
	probe, _ := p.probe.(*zcodeRuntime)
	if s == nil || probe == nil || p.removed[id] || s.removing {
		p.mu.Unlock()
		return empty, provider.ErrUnavailable
	}
	writer, _ := s.runtime.(*zcodeRuntime)
	native, cwd := s.NativeID, s.Session.CWD
	p.mu.Unlock()
	if writer != nil && writer.Alive() {
		return writer.modelSettings(), nil
	}
	if native == "" {
		settings, err := probe.workspaceModels(ctx, cwd)
		settings.sessionMode = settings.liveMode()
		return settings, err
	}
	row, err := probe.lookup(ctx, native)
	if err != nil || row.writeAccess() != provider.WriteAllowed {
		return empty, err
	}
	settings, err := probe.workspaceModels(ctx, cwd)
	settings.Model.Current = row.Model
	settings.ThoughtLevel = nil // the deferred workspace's effort belongs to a different session
	// session/list omits persisted project permission mode and falls back to
	// "build" for unloaded sessions; workspaceModels queries live workspace
	// settings via a deferred session and reflects the persisted mode.
	settings.sessionMode = cmp.Or(settings.liveMode(), row.Mode)
	return settings, err
}

// ZCode Protocol v1 session/setMode accepts native mode IDs. Preserve the
// planning and guarded modes as named by ZCode, with their specific behavior.
func zcodePermissionControl(mode string) provider.ComposerControl {
	choices := []provider.ComposerChoice{
		{ID: "build", Label: "请求批准", PermissionMode: provider.PermissionAsk},
		{ID: "edit", Label: "自动接受编辑", PermissionMode: provider.PermissionAcceptEdits},
		{ID: "guarded", Label: "自主模式", PermissionMode: provider.PermissionGuarded, Description: "遇到风险时询问"},
		{ID: "plan", Label: "计划模式", PermissionMode: provider.PermissionPlan, Description: "先检查代码并制定计划"},
		{ID: "yolo", Label: "完全访问", PermissionMode: provider.PermissionFull, FullAccess: true},
	}
	control := provider.ComposerControl{ID: "permission", Kind: "permission", Label: "权限", Selected: mode, SelectedLabel: mode, Choices: choices}
	for _, c := range choices {
		if c.ID == mode {
			control.SelectedLabel = c.Label
			control.SelectedPermission = c.PermissionMode
			break
		}
	}
	provider.NormalizePermissionControl(&control)
	return control
}
