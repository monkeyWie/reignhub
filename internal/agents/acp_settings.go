package agents

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

const acpFullAccessChoiceID = "reignhub:full-access"

var agyDangerouslySkipPermissions = regexp.MustCompile(`(?m)^[ \t]+--dangerously-skip-permissions\b`)

func agyFullChoice() provider.ComposerChoice {
	return provider.ComposerChoice{ID: acpFullAccessChoiceID, Label: "完全访问", PermissionMode: provider.PermissionFull, FullAccess: true}
}

type acpSavedSettings struct {
	Model             string                    `json:"model,omitempty"`
	Effort            string                    `json:"effort,omitempty"`
	EffortLevel       provider.EffortLevel      `json:"effortLevel,omitempty"`
	PermissionControl string                    `json:"permissionControl,omitempty"`
	Permission        string                    `json:"permission,omitempty"`
	PermissionMode    provider.PermissionMode   `json:"permissionMode,omitempty"`
	FullAccess        bool                      `json:"fullAccess,omitempty"`
	BasePermission    *provider.ComposerControl `json:"basePermission,omitempty"`
}

func cloneACPSettings(s *acpSavedSettings) *acpSavedSettings {
	if s == nil {
		return nil
	}
	copy := *s
	copy.BasePermission = cloneControl(s.BasePermission)
	return &copy
}

func cloneControl(c *provider.ComposerControl) *provider.ComposerControl {
	if c == nil {
		return nil
	}
	out := *c
	out.Choices = slices.Clone(c.Choices)
	return &out
}

func findComposerControl(controls []provider.ComposerControl, id, kind string) *provider.ComposerControl {
	if id != "" {
		for i := range controls {
			if controls[i].ID == id {
				return &controls[i]
			}
		}
	}
	if kind != "" {
		for i := range controls {
			if controls[i].Kind == kind {
				return &controls[i]
			}
		}
	}
	return nil
}

func findComposerChoice(control *provider.ComposerControl, id string) (provider.ComposerChoice, bool) {
	if control == nil {
		return provider.ComposerChoice{}, false
	}
	for _, c := range control.Choices {
		if c.ID == id {
			return c, true
		}
	}
	return provider.ComposerChoice{}, false
}

// fullAccessFlag checks whether this standard CLI advertises a launch flag for
// auto-approving tool permissions. Only unmodified built-in CLI presets are
// inspected; arbitrary user wrappers are never reinterpreted.
func (p *Provider) fullAccessFlag(ctx context.Context) string {
	if !p.standardAgyCLI() {
		return ""
	}
	p.mu.Lock()
	checked, flag := p.agyFullAccessChecked, p.agyFullAccessFlag
	p.mu.Unlock()
	if checked {
		return flag
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	help, err := p.agyCommand(probeCtx, "acp", "--help")
	if err != nil || probeCtx.Err() != nil {
		return ""
	}
	if agyDangerouslySkipPermissions.Match(help) {
		flag = "--dangerously-skip-permissions"
	}
	p.mu.Lock()
	p.agyFullAccessChecked = true
	p.agyFullAccessFlag = flag
	p.mu.Unlock()
	return flag
}

func (r *acpRuntime) restoreModelAndEffort(ctx context.Context, saved *acpSavedSettings) {
	if saved == nil {
		return
	}
	if saved.Model != "" {
		if controls, err := r.controls(ctx, ""); err == nil {
			if current := findComposerControl(controls, "model", ""); current != nil && current.Selected != saved.Model {
				if resolved, err := provider.ResolveComposerChange(controls, provider.ComposerChange{Control: "model", Value: saved.Model}); err == nil {
					_ = r.configure(ctx, resolved)
				}
			}
		}
	}
	if saved.Effort != "" || saved.EffortLevel != "" {
		if controls, err := r.controls(ctx, ""); err == nil {
			if current := findComposerControl(controls, "effort", "effort"); current != nil {
				want := cmp.Or(saved.Effort, string(saved.EffortLevel))
				already := current.Selected == want || (saved.EffortLevel != "" && current.SelectedEffort == saved.EffortLevel)
				if !already {
					resolved, err := provider.ResolveComposerChange(controls, provider.ComposerChange{Control: current.ID, Value: want})
					if err != nil && saved.EffortLevel != "" {
						resolved, err = provider.ResolveComposerChange(controls, provider.ComposerChange{Control: current.ID, Value: string(saved.EffortLevel)})
					}
					if err == nil {
						_ = r.configure(ctx, resolved)
					}
				}
			}
		}
	}
}

func (r *acpRuntime) restoreSettings(ctx context.Context, saved *acpSavedSettings, write bool) error {
	if saved == nil {
		return nil
	}
	r.restoreModelAndEffort(ctx, saved)
	if !r.fullAccess && (saved.Permission != "" || saved.PermissionMode != "") && saved.Permission != acpFullAccessChoiceID {
		controls, err := r.controls(ctx, "")
		if err != nil {
			return nil
		}
		current := findComposerControl(controls, saved.PermissionControl, "permission")
		if current == nil {
			return nil
		}
		want := cmp.Or(saved.Permission, string(saved.PermissionMode))
		already := current.Selected == want || (saved.PermissionMode != "" && current.SelectedPermission == saved.PermissionMode)
		if !already {
			resolved, err := provider.ResolveComposerChange(controls, provider.ComposerChange{Control: current.ID, Value: want})
			if err != nil && saved.PermissionMode != "" {
				resolved, err = provider.ResolveComposerChange(controls, provider.ComposerChange{Control: current.ID, Value: string(saved.PermissionMode)})
			}
			if err == nil {
				if err := r.configure(ctx, resolved); err != nil && write && saved.PermissionMode == provider.PermissionReadOnly {
					return err
				}
			}
		}
	}
	return nil
}

func (p *Provider) recordACPSettingLocked(s *session, controls []provider.ComposerControl, resolved provider.ComposerChange) {
	if s.acpSettings == nil {
		s.acpSettings = &acpSavedSettings{}
	}
	ctrl := findComposerControl(controls, resolved.Control, "")
	if ctrl == nil {
		return
	}
	choice, _ := findComposerChoice(ctrl, resolved.Value)
	switch {
	case ctrl.ID == "model":
		if s.acpSettings.Model != resolved.Value {
			s.acpSettings.Effort = ""
			s.acpSettings.EffortLevel = ""
		}
		s.acpSettings.Model = resolved.Value
	case ctrl.ID == "effort" || ctrl.Kind == "effort":
		s.acpSettings.Effort = resolved.Value
		s.acpSettings.EffortLevel = cmp.Or(choice.EffortLevel, provider.NormalizeEffortLevel(choice.ID, choice.Label))
		if modelCtrl := findComposerControl(controls, "model", ""); modelCtrl != nil && modelCtrl.Selected != "" {
			s.acpSettings.Model = modelCtrl.Selected
		}
	case ctrl.Kind == "permission":
		s.acpSettings.PermissionControl = ctrl.ID
		s.acpSettings.Permission = resolved.Value
		s.acpSettings.PermissionMode = choice.PermissionMode
		s.acpSettings.FullAccess = resolved.Value == acpFullAccessChoiceID
	}
}

func (p *Provider) switchACPFullAccess(ctx context.Context, id string, oldRT *acpRuntime, enteringFull bool, oldControls []provider.ComposerControl, resolved provider.ComposerChange, choice provider.ComposerChoice) error {
	if err := p.persist(id); err != nil {
		return err
	}
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || p.removed[id] || s.removing || p.closed {
		p.mu.Unlock()
		return errors.New("会话已移除")
	}
	sessionLock := &s.runtimeMu
	p.mu.Unlock()

	sessionLock.Lock()
	defer sessionLock.Unlock()

	p.mu.Lock()
	s = p.sessions[id]
	if s == nil || s.runtime != oldRT || p.removed[id] || s.removing || p.closed {
		p.mu.Unlock()
		return errors.New("请等待当前操作完成后再修改设置")
	}
	cwd, native := s.Session.CWD, s.NativeID
	hasTurns := s.start > 0 || len(s.Turns) > 0 || s.Imported
	desired := cloneACPSettings(s.acpSettings)
	p.mu.Unlock()

	if desired == nil {
		desired = &acpSavedSettings{}
	}
	if desired.Model == "" {
		if mc := findComposerControl(oldControls, "model", ""); mc != nil {
			desired.Model = mc.Selected
		}
	}
	if desired.Effort == "" && desired.EffortLevel == "" {
		if ec := findComposerControl(oldControls, "effort", "effort"); ec != nil {
			desired.Effort = ec.Selected
			desired.EffortLevel = ec.SelectedEffort
		}
	}

	newRT, err := newACPWithOptions(ctx, p, id, enteringFull)
	if err != nil {
		return err
	}
	var basePerm *provider.ComposerControl
	if enteringFull {
		oldRT.mu.Lock()
		basePerm = cloneControl(oldRT.basePermission)
		oldRT.mu.Unlock()
		if basePerm == nil {
			if pc := findComposerControl(oldControls, resolved.Control, "permission"); pc != nil {
				basePerm = cloneControl(pc)
			}
		}
		if basePerm == nil {
			basePerm = cloneControl(desired.BasePermission)
		}
		newRT.mu.Lock()
		newRT.basePermission = cloneControl(basePerm)
		newRT.mu.Unlock()
	}

	openedNative, err := newRT.Open(ctx, cwd, native)
	if err != nil && !hasTurns && native != "" {
		// Some ACP runtimes defer creating session storage until the first turn.
		// On a brand-new empty session, opening a fresh native session preserves
		// all composer settings without losing any messages.
		openedNative, err = newRT.Open(ctx, cwd, "")
	}
	if err != nil {
		_ = newRT.Close()
		return err
	}
	newRT.restoreModelAndEffort(ctx, desired)
	if !enteringFull {
		newControls, err := newRT.controls(ctx, "")
		if err != nil {
			_ = newRT.Close()
			return err
		}
		target := provider.ComposerChange{Control: resolved.Control, Value: resolved.Value}
		nextResolved, err := provider.ResolveComposerChange(newControls, target)
		if err != nil && choice.PermissionMode != "" {
			nextResolved, err = provider.ResolveComposerChange(newControls, provider.ComposerChange{Control: "permission", Value: string(choice.PermissionMode)})
		}
		if err != nil {
			_ = newRT.Close()
			return err
		}
		if err := newRT.configure(ctx, nextResolved); err != nil {
			_ = newRT.Close()
			return err
		}
		resolved = nextResolved
	}

	p.mu.Lock()
	if p.sessions[id] != s || s.runtime != oldRT || p.removed[id] || s.removing || p.closed {
		p.mu.Unlock()
		_ = newRT.Close()
		return errors.New("会话状态已变化，请重试")
	}
	s.runtime = newRT
	s.NativeID = openedNative
	desired.PermissionControl = resolved.Control
	desired.Permission = resolved.Value
	desired.PermissionMode = choice.PermissionMode
	desired.FullAccess = enteringFull
	if enteringFull {
		desired.BasePermission = cloneControl(basePerm)
	} else {
		desired.BasePermission = nil
	}
	s.acpSettings = desired
	if desired.Model != "" {
		s.Session.Model = desired.Model
	}
	if s.Turns == nil {
		s.Turns = []provider.Turn{}
	}
	p.mu.Unlock()

	_ = oldRT.Close()
	p.log.Publish(provider.StreamEvent{Kind: "composerSettings", SessionID: id})
	return p.persist(id)
}
