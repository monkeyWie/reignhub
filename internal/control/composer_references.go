package control

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

// Device is relative to the host handling the turn. An empty Agent identifies
// a Device Link destination, never a request to start a child session.
type ComposerTarget struct {
	Device    string `json:"device"`
	Label     string `json:"label"`
	Agent     string `json:"agent,omitempty"`
	Name      string `json:"name,omitempty"`
	Offline   bool   `json:"offline,omitempty"`
	Profile   string `json:"profile,omitempty"`
	AgentName string `json:"agentName,omitempty"`
	Model     string `json:"model,omitempty"`
	ModelName string `json:"modelName,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// ProfileTarget is the only projection exposed to paired controllers and drafts.
// The issuing desktop resolves private instructions just before dispatch.
func ProfileTarget(p swarm.Profile) ComposerTarget {
	return ComposerTarget{Device: p.Device, Label: p.DeviceName, Agent: p.Agent, Name: p.Name, Offline: p.Offline,
		Profile: p.Ref(), AgentName: p.AgentName, Model: p.Model, ModelName: p.ModelName, Effort: p.Effort}
}

// SetComposerTargets binds discovery to the desktop executing the turn.
func (d *Dispatcher) SetComposerTargets(list func(context.Context) ([]ComposerTarget, error)) {
	d.delegationMu.Lock()
	d.composerTargets = list
	d.delegationMu.Unlock()
}

func (d *Dispatcher) SetProfileTargets(list func(context.Context) ([]ComposerTarget, error)) {
	d.delegationMu.Lock()
	d.profileTargets = list
	d.delegationMu.Unlock()
}

// SetDelegationSkill registers the execution host's own managed Skill.
// Neither the controller nor a saved draft provides the filesystem path.
func (d *Dispatcher) SetDelegationSkill(resolve func() string) {
	d.delegationMu.Lock()
	d.delegationSkill = resolve
	d.delegationMu.Unlock()
}

// Only explicit composer selections request a Skill. Leave all interpretation
// of the user's text, including typed or pasted # labels, to the Agent.
func (d *Dispatcher) delegationSkillContext(ctx context.Context, r Request) context.Context {
	if len(r.Targets) == 0 || r.Delegated || (r.Method != "send" && r.Method != "steer" && r.Method != "queue.add") {
		return ctx
	}
	d.delegationMu.RLock()
	resolve, swarm := d.delegationSkill, d.delegation
	d.delegationMu.RUnlock()
	if resolve == nil {
		return ctx
	}
	for _, target := range r.Targets {
		if target.Agent != "" && swarm || target.Agent == "" && target.Device != LocalTarget {
			return delegation.WithSkill(ctx, resolve)
		}
	}
	return ctx
}

func (d *Dispatcher) profiles(ctx context.Context) ([]ComposerTarget, error) {
	d.delegationMu.RLock()
	list, enabled := d.profileTargets, d.delegation
	d.delegationMu.RUnlock()
	if !enabled || list == nil {
		return nil, nil
	}
	return list(ctx)
}

func (d *Dispatcher) verifyProfiles(ctx context.Context, targets []ComposerTarget) error {
	if !slices.ContainsFunc(targets, func(t ComposerTarget) bool { return t.Profile != "" }) {
		return nil
	}
	list, err := d.profiles(ctx)
	if err != nil {
		return err
	}
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, t := range targets {
		if _, owner, ok := swarm.SplitRoute(t.Profile); ok && owner != "" {
			_, check, err := CheckPeerProfile(read, d.profilesAccess().Network, t.Profile, "")
			if err == nil && check.Target == t {
				continue
			}
		} else if t.Profile == "" || slices.Contains(list, t) {
			continue
		}
		return fmt.Errorf("Agent 预设已更改或设备离线，请重新选择")
	}
	return nil
}

func ComposerAgents(device, label string, agents []provider.Status) []ComposerTarget {
	rows := []ComposerTarget{}
	for _, a := range agents {
		if a.ID != "" && a.Enabled && a.Ready() && a.Capabilities.Create && a.Capabilities.Send {
			rows = append(rows, ComposerTarget{Device: device, Label: label, Agent: a.ID, Name: a.Name})
		}
	}
	return rows
}

type ComposerFiles struct {
	Items     []workspace.FileReference `json:"items"`
	Truncated bool                      `json:"truncated,omitempty"`
}

func validComposerWorkspace(r Request) bool {
	cwd := r.Options.CWD
	return len(cwd) <= 8192 && filepath.IsAbs(cwd) && !strings.ContainsRune(cwd, 0) &&
		len(r.Session) <= 512 && !strings.ContainsRune(r.Session, 0)
}

func validComposerSelection(r Request) bool {
	if len(r.Targets)+len(r.Resources) > 64 {
		return false
	}
	for _, t := range r.Targets {
		if t.Profile != "" && (!swarm.ValidRoute(t.Profile) || t.Agent == "" || t.Name == "") ||
			len(t.AgentName) > 512 || len(t.Model) > 4096 || len(t.ModelName) > 512 || len(t.Effort) > 128 {
			return false
		}
		if t.Offline || t.Device == "" || len(t.Device) > 4096 || len(t.Agent) > 256 || len(t.Label) > 512 || len(t.Name) > 512 {
			return false
		}
	}
	if !r.PromptSpans.Valid(r.Text) {
		return false
	}
	for _, span := range r.PromptSpans {
		if span.Label[0] == '@' {
			continue
		}
		route, _ := span.Route(r.Text)
		if !slices.ContainsFunc(r.Targets, func(t ComposerTarget) bool {
			return route.Agent == t.Agent && route.Device == t.Device && route.Profile == t.Profile && (t.Profile == "" || span.Label == "#"+t.Name)
		}) {
			return false
		}
	}
	for _, item := range r.Resources {
		if item.Name == "" || len(item.Name) > 256 || len(item.Server) > 256 || len(item.Path) > 4096 ||
			(item.Kind != "skill" && item.Kind != "mcp" && item.Kind != "tool") {
			return false
		}
	}
	return true
}

func composerResources(ctx context.Context, p provider.Provider, r Request) ([]provider.ComposerResource, error) {
	l, ok := p.(provider.ResourceLister)
	if !ok {
		return []provider.ComposerResource{}, nil
	}
	read, cancel := context.WithTimeout(ctx, projectReadTimeout)
	defer cancel()
	cwd := filepath.Clean(r.Options.CWD)
	if r.Session != "" {
		// A draft can choose a project. Once the conversation exists, only
		// its execution directory may determine which skills are available.
		reader, ok := p.(provider.SessionDirectoryReader)
		if !ok {
			return nil, provider.ErrUnavailable
		}
		actual, err := reader.SessionDirectory(read, r.Session)
		if err != nil {
			return nil, err
		}
		if !workspace.SameProjectRoot(cwd, filepath.Clean(actual)) {
			return nil, fmt.Errorf("会话工作目录已变更，请重新选择技能或工具")
		}
		cwd = actual
	}
	if read.Err() != nil {
		return nil, read.Err()
	}
	items, err := l.ComposerResources(provider.WithResourceSession(read, r.Session), cwd)
	if read.Err() != nil {
		return nil, read.Err()
	}
	if items == nil && err == nil {
		items = []provider.ComposerResource{}
	}
	return items, err
}

func composerFiles(ctx context.Context, r Request) (ComposerFiles, error) {
	if len(r.Text) > 512 || strings.ContainsRune(r.Text, 0) {
		return ComposerFiles{}, fmt.Errorf("无效的文件搜索内容")
	}
	rows, more, err := workspace.SearchReferences(ctx, r.Options.CWD, r.Text)
	return ComposerFiles{Items: rows, Truncated: more}, err
}

// Only host-discovered resources may become structured provider inputs.
// Do not let a saved draft or a paired controller supply arbitrary skill paths.
func verifiedResources(ctx context.Context, p provider.Provider, r Request) (context.Context, error) {
	if r.Session == "" || !validComposerWorkspace(r) {
		return ctx, fmt.Errorf("无效的技能或工具引用")
	}
	available, err := composerResources(ctx, p, r)
	if err != nil {
		return ctx, err
	}
	for _, it := range r.Resources {
		if !slices.Contains(available, it) {
			return ctx, fmt.Errorf("技能或工具已不可用，请重新选择")
		}
	}
	return provider.WithComposerResources(ctx, r.Resources), nil
}
