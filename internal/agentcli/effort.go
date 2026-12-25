package agentcli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Session settings are observations, never the requested defaults.
type sessionSettings struct {
	Model     string
	ModelName string
	Effort    string
}

func sameEffort(a, b string) bool {
	return provider.SameEffort(a, b)
}

func selectEffort(c provider.ComposerControl, requested string, exact bool) string {
	choice := provider.SelectEffortChoice(c, requested)
	if exact && !sameEffort(choice.ID, requested) {
		level := choice.EffortLevel
		if level == "" {
			level = provider.NormalizeEffortLevel(choice.ID, choice.Label)
		}
		if !sameEffort(string(level), requested) {
			return ""
		}
	}
	return choice.ID
}

func modelDisplayName(c provider.ComposerControl, id string) string {
	if id == "" {
		return ""
	}
	for _, choice := range c.Choices {
		if choice.ID == id && choice.Label != "" && choice.Label != id {
			return choice.Label
		}
	}
	return ""
}

func observedEffort(c provider.ComposerControl) string {
	if c.SelectedEffort != "" {
		return string(c.SelectedEffort)
	}
	if level := provider.NormalizeEffortLevel(c.Selected, c.SelectedLabel); level != "" {
		return string(level)
	}
	return c.Selected
}

type sessionControls struct {
	model, effort provider.ComposerControl
	permission    provider.PermissionMode
}

func (s *Server) sessionControls(ctx context.Context, t task, model string) (sessionControls, error) {
	var controls []provider.ComposerControl
	var out sessionControls
	if err := s.call(ctx, t.target, control.Request{Method: "composer.settings", Provider: t.agent, Session: t.session, Model: model}, &controls); err != nil {
		return out, errors.New("Cannot verify the session settings. No prompt sent.")
	}
	for _, c := range controls {
		switch {
		case c.Kind == "permission":
			out.permission = c.SelectedPermission
		case c.ID == "model":
			out.model = c
		case c.ID == "effort" || c.Kind == "effort":
			if out.effort.ID != "" || c.ID == "" {
				return out, errors.New("Ambiguous effort controls. No prompt sent.")
			}
			out.effort = c
		}
	}
	return out, nil
}

func (s *Server) configureAndRead(ctx context.Context, t task, model string, change provider.ComposerChange) (sessionControls, error) {
	params, err := json.Marshal(change)
	if err != nil || s.call(ctx, t.target, control.Request{Method: "composer.configure", Provider: t.agent, Session: t.session, Params: params}, nil) != nil {
		return sessionControls{}, errors.New("Session setting update not confirmed. No prompt sent. Do not retry automatically.")
	}
	return s.sessionControls(ctx, t, model)
}

func (s *Server) applyEffort(ctx context.Context, t task, model, requested string, permission provider.PermissionMode) (sessionSettings, error) {
	c, err := s.sessionControls(ctx, t, model)
	if err != nil {
		return sessionSettings{}, err
	}
	// Pi, ZCode and ACP can expose the levels of the currently active model
	// even when the query names a different one. Select it before ranking.
	if model != "" && c.model.ID != "" && c.model.Selected != model {
		c, err = s.configureAndRead(ctx, t, model, provider.ComposerChange{Control: c.model.ID, Value: model})
		if err != nil {
			return sessionSettings{}, err
		}
		if c.model.Selected != model {
			return sessionSettings{}, errors.New("Could not confirm the requested model. No prompt sent.")
		}
	}
	activeModel := c.model.Selected
	// A saved profile pins its explicit effort. Only an ordinary --effort
	// argument permits choosing a lower level and reporting the fallback.
	exact := t.profileName != ""
	level := selectEffort(c.effort, requested, exact)
	confirmed := func() bool {
		return sameEffort(requested, c.effort.Selected) || sameEffort(requested, observedEffort(c.effort))
	}
	if exact && level == "" && !confirmed() {
		return sessionSettings{}, errors.New("The selected profile's effort is unavailable. Check the profile in Settings → Agent Swarm. No prompt sent.")
	}
	if level == "" && len(c.effort.Choices) > 0 && !confirmed() {
		return sessionSettings{}, errors.New("No compatible effort at or below the requested level. No prompt sent.")
	}
	if level != "" && c.effort.Selected != level {
		c, err = s.configureAndRead(ctx, t, model, provider.ComposerChange{Control: c.effort.ID, Value: level, Model: model})
		if err != nil {
			return sessionSettings{}, err
		}
		if c.effort.Selected != level || c.model.Selected != activeModel {
			return sessionSettings{}, errors.New("Could not confirm the chosen effort and model. No prompt sent.")
		}
	}
	if permission != "" && c.permission != permission {
		return sessionSettings{}, errors.New("Session permissions changed during effort setup. No prompt sent.")
	}
	if exact && !confirmed() {
		return sessionSettings{}, errors.New("Could not confirm the selected profile's effort. No prompt sent.")
	}
	return sessionSettings{Model: c.model.Selected, ModelName: modelDisplayName(c.model, cmp.Or(c.model.Selected, model)), Effort: observedEffort(c.effort)}, nil
}
