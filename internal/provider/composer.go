package provider

import (
	"context"
	"errors"
	"strings"
)

// PermissionMode identifies comparable behavior across providers. Choice IDs
// stay opaque so native and custom modes round-trip unchanged.
type PermissionMode string

const (
	PermissionReadOnly    PermissionMode = "read-only"
	PermissionPlan        PermissionMode = "plan"
	PermissionAsk         PermissionMode = "ask"
	PermissionAcceptEdits PermissionMode = "accept-edits"
	PermissionAutoReview  PermissionMode = "auto"
	PermissionGuarded     PermissionMode = "guarded"
	PermissionFull        PermissionMode = "full"
)

// Inheritable reports whether this mode defines a guaranteed execution
// boundary that Agent Swarm may inherit or fall back to.
func (m PermissionMode) Inheritable() bool {
	switch m {
	case PermissionReadOnly, PermissionAsk, PermissionAcceptEdits, PermissionAutoReview, PermissionFull:
		return true
	}
	return false
}

// EffortLevel identifies comparable thinking intensity across providers.
// Choice IDs stay opaque so native and custom levels round-trip unchanged.
type EffortLevel string

const (
	EffortOff        EffortLevel = "off"
	EffortOn         EffortLevel = "on"
	EffortAuto       EffortLevel = "auto"
	EffortAdaptive   EffortLevel = "adaptive"
	EffortMinimal    EffortLevel = "minimal"
	EffortLow        EffortLevel = "low"
	EffortMedium     EffortLevel = "medium"
	EffortHigh       EffortLevel = "high"
	EffortXHigh      EffortLevel = "xhigh"
	EffortMax        EffortLevel = "max"
	EffortUltra      EffortLevel = "ultra"
	EffortPersistent EffortLevel = "persistent"
)

type ComposerChoice struct {
	PermissionMode PermissionMode `json:"permissionMode,omitempty"`
	EffortLevel    EffortLevel    `json:"effortLevel,omitempty"`
	ID             string         `json:"id"`
	Label          string         `json:"label"`
	Description    string         `json:"description,omitempty"`
	FullAccess     bool           `json:"fullAccess,omitempty"`
}

type ComposerControl struct {
	DuringTurn         bool             `json:"duringTurn,omitempty"`
	SelectedPermission PermissionMode   `json:"selectedPermission,omitempty"`
	SelectedEffort     EffortLevel      `json:"selectedEffort,omitempty"`
	Kind               string           `json:"kind,omitempty"`
	ID                 string           `json:"id"`
	Label              string           `json:"label"`
	Selected           string           `json:"selected,omitempty"`
	SelectedLabel      string           `json:"selectedLabel,omitempty"`
	Choices            []ComposerChoice `json:"choices"`
}

type ComposerChange struct {
	Control string `json:"control"`
	Value   string `json:"value"`
	Model   string `json:"model,omitempty"`
}

// ProjectPermissionProvider previews native choices before the first message.
type ProjectPermissionProvider interface {
	ProjectPermissions(context.Context, string) ([]ComposerControl, error)
}

type ComposerProvider interface {
	ComposerControls(context.Context, string, string) ([]ComposerControl, error)
	ConfigureComposer(context.Context, string, ComposerChange) error
}

func parseEffortToken(raw string) EffortLevel {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
		if idx := strings.LastIndex(s, pair[0]); idx > 0 && strings.HasSuffix(s, pair[1]) {
			s = strings.TrimSpace(s[:idx])
		}
	}
	switch s {
	case "关闭":
		return EffortOff
	case "开启":
		return EffortOn
	case "自动":
		return EffortAuto
	case "自适应":
		return EffortAdaptive
	case "最低":
		return EffortMinimal
	case "低":
		return EffortLow
	case "中", "中等":
		return EffortMedium
	case "高":
		return EffortHigh
	case "极高", "超高":
		return EffortXHigh
	case "最高", "最大":
		return EffortMax
	case "极致":
		return EffortUltra
	case "持续执行":
		return EffortPersistent
	}
	lower := strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(s))
	words := strings.Fields(lower)
	for len(words) > 1 {
		switch words[len(words)-1] {
		case "thinking", "effort", "reasoning", "mode", "level", "budget":
			words = words[:len(words)-1]
			continue
		}
		break
	}
	switch strings.Join(words, " ") {
	case "off", "none", "disabled", "disable", "no", "false", "0":
		return EffortOff
	case "on", "enabled", "enable", "true":
		return EffortOn
	case "auto", "automatic", "dynamic":
		return EffortAuto
	case "adaptive":
		return EffortAdaptive
	case "minimal", "min", "lowest":
		return EffortMinimal
	case "low":
		return EffortLow
	case "medium", "med", "mid", "moderate", "normal", "standard", "balanced":
		return EffortMedium
	case "high":
		return EffortHigh
	case "xhigh", "x high", "extrahigh", "extra high", "veryhigh", "very high":
		return EffortXHigh
	case "max", "maximum", "highest":
		return EffortMax
	case "ultra":
		return EffortUltra
	case "persistent":
		return EffortPersistent
	}
	return ""
}

// NormalizeEffortLevel maps a provider's native effort ID or label into the
// shared canonical EffortLevel. Unrecognized vendor-specific values return "".
func NormalizeEffortLevel(id, label string) EffortLevel {
	fromID := parseEffortToken(id)
	fromLabel := parseEffortToken(label)
	if (fromID == "" || fromID == EffortOn) && fromLabel != "" {
		return fromLabel
	}
	if fromID != "" {
		return fromID
	}
	return fromLabel
}

// EffortRank orders graded thinking levels from lowest to highest.
// Non-graded modes (on, auto, adaptive, persistent) and unknown values return -1.
func EffortRank(level EffortLevel) int {
	switch level {
	case EffortOff:
		return 0
	case EffortMinimal:
		return 1
	case EffortLow:
		return 2
	case EffortMedium:
		return 3
	case EffortHigh:
		return 4
	case EffortXHigh:
		return 5
	case EffortMax:
		return 6
	case EffortUltra:
		return 7
	}
	return -1
}

// SameEffort compares two effort identifiers or canonical levels.
func SameEffort(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	na, nb := NormalizeEffortLevel(a, ""), NormalizeEffortLevel(b, "")
	if na != "" && na == nb {
		return true
	}
	ra, rb := EffortRank(na), EffortRank(nb)
	return ra >= 0 && ra == rb
}

// SelectEffortChoice picks the requested choice or the closest lower graded
// level from a provider's live effort control. Native choice order varies;
// never infer an ordering for unrecognized vendor-specific IDs.
func SelectEffortChoice(c ComposerControl, requested string) ComposerChoice {
	// A provider may expose both a native ID and a synonym in the same list.
	// Honor the selected ID before considering equivalent or lower levels.
	for _, v := range c.Choices {
		if v.ID == requested {
			return v
		}
	}
	reqLevel := NormalizeEffortLevel(requested, "")
	limit := EffortRank(reqLevel)
	best := -1
	var choice ComposerChoice
	for _, v := range c.Choices {
		if strings.EqualFold(v.ID, requested) {
			return v
		}
		level := v.EffortLevel
		if level == "" {
			level = NormalizeEffortLevel(v.ID, v.Label)
		}
		if reqLevel != "" && level == reqLevel {
			return v
		}
		rank := EffortRank(level)
		if limit >= 0 && rank > best && rank <= limit {
			best, choice = rank, v
		}
	}
	return choice
}

// NormalizeEffortControl populates canonical EffortLevel metadata on an effort
// control and its choices while preserving native IDs for writes.
func NormalizeEffortControl(control *ComposerControl) {
	if control == nil {
		return
	}
	control.Kind = "effort"
	control.SelectedEffort = ""
	for i := range control.Choices {
		c := &control.Choices[i]
		if c.EffortLevel == "" {
			c.EffortLevel = NormalizeEffortLevel(c.ID, c.Label)
		}
		if control.Selected != "" && c.ID == control.Selected {
			control.SelectedEffort = c.EffortLevel
		}
	}
	if control.SelectedEffort == "" && control.Selected != "" {
		control.SelectedEffort = NormalizeEffortLevel(control.Selected, control.SelectedLabel)
	}
}

// NormalizePermissionControl ensures canonical PermissionMode and FullAccess
// fields stay consistent across the control and its choices.
func NormalizePermissionControl(control *ComposerControl) {
	if control == nil {
		return
	}
	control.Kind = "permission"
	for i := range control.Choices {
		c := &control.Choices[i]
		if c.PermissionMode == "" && c.FullAccess {
			c.PermissionMode = PermissionFull
		}
		if c.PermissionMode == PermissionFull {
			c.FullAccess = true
		}
		if control.Selected != "" && c.ID == control.Selected && c.PermissionMode != "" {
			control.SelectedPermission = c.PermissionMode
		}
	}
}

// ResolveComposerChange validates a composer write and translates canonical
// control/choice identifiers (PermissionMode or EffortLevel) back to the
// provider's native IDs. Exact native IDs always take precedence.
func ResolveComposerChange(controls []ComposerControl, change ComposerChange) (ComposerChange, error) {
	var matched *ComposerControl
	for i := range controls {
		if controls[i].ID == change.Control {
			matched = &controls[i]
			break
		}
	}
	if matched == nil && (change.Control == "permission" || change.Control == "effort") {
		for i := range controls {
			if controls[i].Kind == change.Control {
				if matched != nil {
					return ComposerChange{}, errors.New("此 Agent 存在多个同类设置，请刷新后重试")
				}
				matched = &controls[i]
			}
		}
	}
	if matched == nil {
		return ComposerChange{}, errors.New("此 Agent 或模型未提供所选设置，请刷新后重试")
	}
	for _, choice := range matched.Choices {
		if choice.ID != "" && choice.ID == change.Value {
			change.Control = matched.ID
			return change, nil
		}
	}
	if matched.Kind == "permission" {
		target := PermissionMode(change.Value)
		var resolved string
		for _, choice := range matched.Choices {
			if choice.ID != "" && choice.PermissionMode != "" && choice.PermissionMode == target {
				if resolved != "" && resolved != choice.ID {
					return ComposerChange{}, errors.New("此 Agent 或模型未提供所选设置，请刷新后重试")
				}
				resolved = choice.ID
			}
		}
		if resolved != "" {
			change.Control, change.Value = matched.ID, resolved
			return change, nil
		}
	}
	if matched.Kind == "effort" || matched.ID == "effort" {
		if target := NormalizeEffortLevel(change.Value, ""); target != "" {
			var resolved string
			for _, choice := range matched.Choices {
				level := choice.EffortLevel
				if level == "" {
					level = NormalizeEffortLevel(choice.ID, choice.Label)
				}
				if choice.ID != "" && level == target {
					if resolved != "" && resolved != choice.ID {
						return ComposerChange{}, errors.New("此 Agent 或模型未提供所选设置，请刷新后重试")
					}
					resolved = choice.ID
				}
			}
			if resolved != "" {
				change.Control, change.Value = matched.ID, resolved
				return change, nil
			}
		}
	}
	return ComposerChange{}, errors.New("此 Agent 或模型未提供所选设置，请刷新后重试")
}

func ValidateComposerChoice(controls []ComposerControl, change ComposerChange) error {
	_, err := ResolveComposerChange(controls, change)
	return err
}
