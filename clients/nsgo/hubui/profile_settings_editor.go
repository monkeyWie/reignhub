package hubui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// Model discovery belongs to this editor. Changing devices never edits the
// active conversation's model or transfers a selection to another Agent.
type profileForm struct {
	s                           *State
	cx                          *core.Scope
	l                           locales.Messages
	draft                       *core.Signal[swarm.Profile]
	targets                     *core.Signal[[]control.ComposerTarget]
	models                      *core.Signal[[]provider.Model]
	targetBusy, modelBusy       *core.Signal[bool]
	targetProblem, modelProblem *core.Signal[string]
	nameProblem, problem        *core.Signal[string]
	stopTargets, stopModels     context.CancelFunc
	pending                     func() bool
}

func (f *profileForm) target() (control.ComposerTarget, bool) {
	p := f.draft.Get()
	for _, t := range f.targets.Get() {
		if t.Device == p.Device && t.Agent == p.Agent && t.Agent != "" && !t.Offline {
			return t, true
		}
	}
	return control.ComposerTarget{}, false
}

func (f *profileForm) loadTargets() {
	if f.stopTargets != nil {
		f.stopTargets()
	}
	ctx, cancel := context.WithCancel(f.s.ctx)
	f.stopTargets = cancel
	f.targetBusy.Set(true)
	f.targetProblem.Set("")
	go func() {
		rows, err := swarmTargets(ctx, f.s.api)
		f.cx.Post(func() {
			defer cancel()
			if ctx.Err() != nil {
				return
			}
			f.targetBusy.Set(false)
			if err != nil {
				f.targetProblem.Set(f.l.ReferenceUnavailable())
				return
			}
			f.targets.Set(rows)
			p := f.draft.GetUntracked()
			if p.Agent == "" {
				f.selectDevice(p.Device)
				return
			}
			if _, ok := f.target(); ok {
				f.loadModels()
			} else {
				f.targetProblem.Set(f.l.SendAgent())
			}
		})
	}()
}

func (f *profileForm) selectDevice(device string) {
	p := f.draft.GetUntracked()
	var agent string
	for _, t := range f.targets.GetUntracked() {
		if t.Device == device && t.Agent != "" && !t.Offline {
			if agent == "" {
				agent = t.Agent
			}
			if t.Agent == p.Agent {
				agent = t.Agent
				break
			}
		}
	}
	f.selectAgent(device, agent)
}

func (f *profileForm) selectAgent(device, agent string) {
	p := f.draft.GetUntracked()
	if p.Agent != agent || p.Device != device {
		p.Model, p.ModelName, p.Effort = "", "", ""
		p.Agent, p.Device, p.AgentName, p.DeviceName = agent, device, "", ""
		f.models.Set(nil)
	}
	f.problem.Set("")
	f.targetProblem.Set("")
	f.draft.Set(p)
	if agent == "" {
		if f.stopModels != nil {
			f.stopModels()
		}
		f.modelBusy.Set(false)
		f.modelProblem.Set("")
		f.targetProblem.Set(f.l.NoCreateAgent())
		return
	}
	f.loadModels()
}

func (f *profileForm) loadModels() {
	if f.stopModels != nil {
		f.stopModels()
	}
	p := f.draft.GetUntracked()
	ctx, cancel := context.WithCancel(f.s.ctx)
	f.stopModels = cancel
	f.modelBusy.Set(true)
	f.modelProblem.Set("")
	go func() {
		rows, err := swarmModels(ctx, f.s.api, p.Device, p.Agent)
		f.cx.Post(func() {
			defer cancel()
			if ctx.Err() != nil {
				return
			}
			f.modelBusy.Set(false)
			if err != nil {
				f.modelProblem.Set(f.l.PickerModelLoadFailed())
				return
			}
			f.models.Set(rows)
			if p.Model != "" && !slices.ContainsFunc(rows, func(m provider.Model) bool { return m.ID == p.Model }) {
				f.modelProblem.Set(f.l.TurnModelMissing())
			}
		})
	}()
}

func (f *profileForm) selectModel(id string) {
	p := f.draft.GetUntracked()
	if p.Model != id {
		p.Model, p.ModelName, p.Effort = id, "", ""
		for _, m := range f.models.GetUntracked() {
			if m.ID == id {
				p.ModelName = m.DisplayName()
				break
			}
		}
		f.draft.Set(p)
		f.modelProblem.Set("")
		f.problem.Set("")
	}
}

func (f *profileForm) deviceOptions() []ui.Option[string] {
	opts := []ui.Option[string]{{Value: control.LocalTarget, Label: f.l.SwarmCurrentDevice()}}
	seen := map[string]bool{control.LocalTarget: true}
	for _, t := range f.targets.Get() {
		if t.Agent != "" && !seen[t.Device] {
			seen[t.Device] = true
			opts = append(opts, ui.Option[string]{Value: t.Device, Label: profileDeviceLabel(f.l, t.Device, t.Label), Disabled: func() bool { return t.Offline }})
		}
	}
	return opts
}
func (f *profileForm) agentOptions() []ui.Option[string] {
	p := f.draft.Get()
	var opts []ui.Option[string]
	for _, t := range f.targets.Get() {
		if t.Device == p.Device && t.Agent != "" && !t.Offline {
			opts = append(opts, ui.Option[string]{Value: t.Agent, Label: cmp.Or(t.Name, t.Agent), Leading: agentGlyph(f.cx, t.Agent, 16)})
		}
	}
	return opts
}
func (f *profileForm) modelOptions() []ui.Option[string] {
	opts := []ui.Option[string]{{Label: f.l.AgentDefault()}}
	for _, m := range f.models.Get() {
		if m.ID != "" {
			opts = append(opts, ui.Option[string]{Value: m.ID, Label: m.DisplayName()})
		}
	}
	return opts
}
func (f *profileForm) effortOptions() []ui.Option[string] {
	opts := []ui.Option[string]{{Label: f.l.EffortDefault()}}
	p := f.draft.Get()
	for _, m := range f.models.Get() {
		if m.Effort == nil || !(p.Model != "" && m.ID == p.Model || p.Model == "" && m.Default) {
			continue
		}
		for _, choice := range m.Effort.Choices {
			if choice.ID == "" {
				continue
			}
			opts = append(opts, ui.Option[string]{Value: choice.ID, Label: effortLabel(f.l, string(choice.EffortLevel), choice.ID, choice.Label)})
		}
		break
	}
	return opts
}

func (f *profileForm) fields(cx *core.Scope) core.Node {
	l := f.l
	text := func(id, title string, role bool) core.Node {
		value := func() string { p := f.draft.Get(); return choose(role, p.Role, p.Name) }
		change := func(v string) {
			p := f.draft.GetUntracked()
			if role {
				p.Role = v
			} else {
				p.Name = v
				f.nameProblem.Set("")
			}
			f.draft.Set(p)
			f.problem.Set("")
		}
		if role {
			return formField(cx, title, editorInput{TestID: id, Label: title, Value: value, OnChange: change, Multiline: true, Disabled: f.pending,
				Style: core.Style{Height: core.Pt(86), Padding: core.All(10), FontSize: 14, CornerRadius: 8, BorderWidth: 1},
				StyleFunc: func() core.Style {
					p := palette(cx)
					return textInputStyle(cx).Merge(core.Style{BorderColor: p.border, Focus: &core.Style{BorderColor: p.focus}})
				}})
		}
		return formField(cx, title, formInput{TestID: id, Label: title, Value: value, OnChange: change, Disabled: f.pending, Style: projectInputStyle(cx)})
	}
	style := core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), Height: core.Pt(40), CornerRadius: 8}
	pair := func(first, second core.Node) core.Node {
		child := func(node core.Node) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(126), MinWidth: core.Pt(0)}, Children: []core.Node{node}}
		}
		return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: []core.Node{child(first), child(second)}}
	}
	targetDisabled := func() bool { return f.pending() || f.targetBusy.Get() }
	device := ui.Select[string]{TestID: "profile-device", Label: l.ProjectDevice(), Style: style, OptionsFunc: f.deviceOptions, Disabled: targetDisabled, Value: func() string { return f.draft.Get().Device }, OnChange: f.selectDevice,
		PlaceholderFunc: func() string { p := f.draft.Get(); return profileDeviceLabel(l, p.Device, p.DeviceName) }}
	agent := ui.Select[string]{TestID: "profile-agent", Label: l.ChooseProjectAgent(), Style: style, OptionsFunc: f.agentOptions, Disabled: func() bool { return targetDisabled() || len(f.agentOptions()) == 0 }, Value: func() string { return f.draft.Get().Agent },
		PlaceholderFunc: func() string { p := f.draft.Get(); return cmp.Or(p.AgentName, p.Agent, l.ChooseProjectAgent()) },
		OnChange:        func(v string) { f.selectAgent(f.draft.GetUntracked().Device, v) }}
	modelDisabled := func() bool { return targetDisabled() || f.modelBusy.Get() || f.draft.Get().Agent == "" }
	model := ui.Select[string]{TestID: "profile-model", Label: l.SwarmModel(), Style: style, OptionsFunc: f.modelOptions, Disabled: modelDisabled, Value: func() string { return f.draft.Get().Model }, OnChange: f.selectModel,
		Searchable: true, SearchPlaceholder: l.PickerSearchModels(), Empty: l.PickerNoModels(), PlaceholderFunc: func() string {
			p := f.draft.Get()
			return (provider.Model{ID: p.Model, Name: p.ModelName}).DisplayName()
		}}
	effort := ui.Select[string]{TestID: "profile-effort", Label: l.ThinkingEffort(), Style: style, OptionsFunc: f.effortOptions,
		Disabled: func() bool { return modelDisabled() || len(f.effortOptions()) == 1 && f.draft.Get().Effort == "" }, Value: func() string { return f.draft.Get().Effort },
		PlaceholderFunc: func() string { v := f.draft.Get().Effort; return effortLabel(l, "", v, v) }, OnChange: func(v string) { p := f.draft.GetUntracked(); p.Effort = v; f.draft.Set(p); f.problem.Set("") }}
	status := func(key string, busy func() bool, problem func() string, retry func()) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if busy() {
				return row(f.s.loadingRing(key+"-loading", l.ReferenceLoading(), 14), label(cx, l.ReferenceLoading(), 12, true))
			}
			if problem() == "" {
				return nil
			}
			msg := label(cx, problem(), 13, true)
			msg.Style.FlexShrink = core.Shrink(1)
			return row(msg, button(cx, key+"-retry", l.NetworkRetry(), lucide.RefreshCw, "ghost", retry))
		})
	}
	return core.View{Style: core.Style{Gap: 14, Padding: core.All(3)}, Children: []core.Node{
		text("profile-name", l.SwarmName(), false),
		profileError(cx, f.nameProblem.Get),
		pair(formField(cx, l.ProjectDevice(), device), formField(cx, "Agent", agent)),
		status("profile-targets", f.targetBusy.Get, f.targetProblem.Get, f.loadTargets),
		pair(formField(cx, l.SwarmModel(), model), formField(cx, l.ThinkingEffort(), effort)),
		status("profile-models", f.modelBusy.Get, f.modelProblem.Get, f.loadModels),
		text("profile-role", l.SwarmRole(), true),
		profileError(cx, f.problem.Get),
	}}
}

func (s *State) profileEditor(cx *core.Scope, p swarm.Profile, title string, done func(*swarm.Profile)) core.Node {
	l := locales.For(cx)
	if p.Device == "" {
		p.Device = control.LocalTarget
	}
	key := "profile-write:" + p.ID
	f := &profileForm{s: s, cx: cx, l: l, draft: core.NewSignal(cx, p), targets: core.NewSignalFunc[[]control.ComposerTarget](cx, nil, nil), models: core.NewSignalFunc[[]provider.Model](cx, nil, nil),
		targetBusy: core.NewSignal(cx, false), modelBusy: core.NewSignal(cx, false), problem: core.NewSignal(cx, ""), nameProblem: core.NewSignal(cx, ""), targetProblem: core.NewSignal(cx, ""), modelProblem: core.NewSignal(cx, ""),
		pending: func() bool { return s.actionPending(key) }}
	mounted := true
	cx.Cleanup(func() {
		mounted = false
		if f.stopTargets != nil {
			f.stopTargets()
		}
		if f.stopModels != nil {
			f.stopModels()
		}
	})
	f.loadTargets()
	close := func() {
		if mounted {
			done(nil)
		}
	}
	save := busyButton(cx, "profile-save", l.SettingsAgentSave(), nil, "primary", f.pending, func() {
		p := f.draft.GetUntracked()
		p.Name, p.Role = strings.TrimSpace(p.Name), strings.TrimSpace(p.Role)
		t, ok := f.target()
		if utf8.RuneCountInString(p.Name) > 80 {
			f.nameProblem.Set(l.SwarmNameLimit())
			return
		}
		if len(p.Role) > 16<<10 {
			f.problem.Set(l.SwarmRoleLimit())
			return
		}
		if p.Name == "" {
			f.nameProblem.Set(l.SwarmInvalid())
			return
		}
		if !ok {
			f.problem.Set(l.SwarmInvalid())
			return
		}
		if p.Model != "" && f.modelProblem.GetUntracked() != "" {
			return
		}
		p.DeviceName, p.AgentName, p.Offline = t.Label, t.Name, false
		f.problem.Set("")
		s.runActionResult(s.ctx, key, false, func(ctx context.Context) (any, error) { return saveSwarmProfile(ctx, s.api, p) }, func(value any, err error) {
			if err != nil {
				msg := s.profileWriteError(l, err)
				if !mounted {
					s.showNotice(msg)
				} else if strings.Contains(err.Error(), swarm.ErrConflict.Error()) {
					f.nameProblem.Set(msg)
				} else {
					f.problem.Set(msg)
				}
				return
			}
			if page := s.profileSettingsState; page != nil {
				page.reload()
			}
			if mounted {
				result := value.(swarm.Profile)
				done(&result)
			}
		})
	}).(core.View)
	save.Disabled = func() bool {
		return f.pending() || f.targetBusy.Get() || f.draft.Get().Model != "" && (f.modelBusy.Get() || f.modelProblem.Get() != "")
	}
	form := f.fields(cx)
	if !ui.Touch(cx) {
		form = core.Scroll{TestID: "profile-editor-scroll", Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{form}}
	}
	return modalDialog(cx, ui.Dialog{TestID: "dialog-profile-editor", Title: title, Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	},
		Style: core.Style{Width: core.Pt(526)}, Children: []core.Node{form}, Footer: []core.Node{button(cx, "profile-cancel", l.CancelRemoval(), nil, "outline", close), save}}, close)
}
