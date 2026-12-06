package agents

import (
	"context"
	"encoding/json"
	"errors"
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

type zcodeModelSettings struct {
	sessionMode string // set only for an existing session
	Available   []struct {
		Ref                  zcodeModelRef
		Label, ProviderLabel string
		DisabledReason       string
		Reasoning            struct{ DefaultLevel string }
	}
	Current, LastUsed zcodeSelection
}

type zcodeSnapshot struct {
	Protocol struct {
		Name    string
		Version int
	}
	Session  struct{ SessionID, Mode, SessionKind, Status string }
	Settings struct{ Model zcodeModelSettings }
	Messages []struct {
		Info struct {
			Role  string
			Model zcodeSelection
		}
	}
}

func (s zcodeModelSettings) models() []provider.Model {
	var out []provider.Model
	for _, m := range s.Available {
		id := m.Ref.id()
		// The runtime lists models the account cannot use together with a reason.
		if id == "" || m.DisabledReason != "" {
			continue
		}
		label := m.Label
		if label == "" {
			label = m.Ref.ModelID
		}
		if m.ProviderLabel != "" {
			label += " · " + m.ProviderLabel
		}
		out = append(out, provider.Model{ID: id, Name: label, Default: s.Current.zcodeModelRef == m.Ref})
	}
	return out
}

func (s zcodeModelSettings) controls() []provider.ComposerControl {
	model := provider.ComposerControl{ID: "model", Label: "模型"}
	for _, m := range s.models() {
		model.Choices = append(model.Choices, provider.ComposerChoice{ID: m.ID, Label: m.Name})
		if m.Default {
			model.Selected = m.ID
		}
	}
	var controls []provider.ComposerControl
	if len(model.Choices) > 0 {
		controls = append(controls, model)
	}
	if s.sessionMode != "" {
		controls = append(controls, zcodePermissionControl(s.sessionMode))
	}
	return controls
}

func (r *zcodeRuntime) modelSettings() zcodeModelSettings {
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
		if err := provider.ValidateComposerChoice(controls, change); err != nil {
			return err
		}
		var snapshot zcodeSnapshot
		if err := r.client.Call(ctx, "session/setMode", map[string]string{"sessionId": r.native, "mode": change.Value}, &snapshot); err != nil {
			return err
		}
		if snapshot.Session.SessionID != r.native || snapshot.Session.Mode != change.Value {
			return errors.New("ZCode 未确认权限选择，请刷新会话")
		}
		r.mu.Lock()
		r.mode = snapshot.Session.Mode
		r.mu.Unlock()
		return nil
	}
	if change.Control != "model" {
		return errors.New("ZCode 未提供此设置")
	}
	settings := r.modelSettings()
	for _, entry := range settings.Available {
		if change.Value == "" || entry.Ref.id() != change.Value || entry.DisabledReason != "" {
			continue
		}
		if entry.Ref == settings.Current.zcodeModelRef {
			return nil
		}
		selected := zcodeSelection{zcodeModelRef: entry.Ref}
		if level := entry.Reasoning.DefaultLevel; level != "" {
			selected.Options = &zcodeModelOptions{ReasoningLevel: level}
		}
		var snapshot zcodeSnapshot
		if err := r.client.Call(ctx, "session/setModel", map[string]any{"sessionId": r.native, "model": selected}, &snapshot); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("ZCode 未确认模型选择，请刷新会话")
		}
		if snapshot.Session.SessionID != r.native || snapshot.Settings.Model.Current.zcodeModelRef != entry.Ref {
			return errors.New("ZCode 未确认模型选择，请刷新会话")
		}
		r.mu.Lock()
		// Some setModel replies confirm only the selection. An explicit empty
		// list withdraws the catalogue, but an omitted list does not.
		if snapshot.Settings.Model.Available == nil {
			snapshot.Settings.Model.Available = settings.Available
		}
		r.settings = snapshot.Settings.Model
		r.standalone = r.useStandalone(entry.Ref.ProviderID)
		r.mu.Unlock()
		return nil
	}
	return errZCodeModelMissing
}

// ZCode Protocol exposes workspace availability on a session snapshot. A
// deferred session stays out of native history. Its dedicated process owns
// teardown even when the create reply is lost or the controller disconnects.
func (r *zcodeRuntime) workspaceModels(ctx context.Context, cwd string) (zcodeModelSettings, error) {
	var empty zcodeModelSettings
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
	if cwd == r.catalogCWD && account == r.catalogAccount && time.Since(r.catalogAt) < 15*time.Second {
		return r.catalog, nil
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
	r.catalogCWD, r.catalogAccount, r.catalogAt, r.catalog = cwd, account, time.Now(), snap.Settings.Model
	return r.catalog, nil
}

func (p *Provider) zcodeSessionModels(ctx context.Context, id string) (zcodeModelSettings, error) {
	var empty zcodeModelSettings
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
		return probe.workspaceModels(ctx, cwd)
	}
	row, err := probe.lookup(ctx, native)
	if err != nil || row.writeAccess() != provider.WriteAllowed {
		return empty, err
	}
	settings, err := probe.workspaceModels(ctx, cwd)
	settings.Current = row.Model
	settings.sessionMode = row.Mode
	return settings, err
}

// ZCode Protocol v1 session/setMode accepts native mode IDs. Preserve the
// planning and guarded modes as named by ZCode, with their specific behavior.
func zcodePermissionControl(mode string) provider.ComposerControl {
	choices := []provider.ComposerChoice{
		{ID: "build", Label: "请求批准", PermissionMode: provider.PermissionAsk},
		{ID: "edit", Label: "自动接受编辑", PermissionMode: provider.PermissionAcceptEdits},
		{ID: "guarded", Label: "自主模式", Description: "遇到风险时询问"},
		{ID: "plan", Label: "计划模式", Description: "先检查代码并制定计划"},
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
	return control
}
