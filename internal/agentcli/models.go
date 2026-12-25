package agentcli

import (
	"context"
	"errors"
	"strings"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

func (s *Server) models(ctx context.Context, target, agent, cwd, session string) ([]provider.Model, error) {
	var models []provider.Model
	r := control.Request{Method: "models", Provider: agent, Session: session, Options: provider.CreateOptions{CWD: cwd}}
	err := s.call(ctx, target, r, &models)
	// Some Agents publish their catalogue only in a workspace. Use the
	// destination's own workspace for discovery, never the parent's local path.
	if err == nil && len(models) == 0 && cwd == "" && session == "" {
		var folder workspace.Folder
		err = s.call(ctx, target, control.Request{Method: "directory.workspace", Provider: agent}, &folder)
		if err == nil && folder.Path != "" {
			r.Options.CWD = folder.Path
			err = s.call(ctx, target, r, &models)
		}
	}
	if err != nil || len(models) == 0 {
		return nil, errors.New("Cannot verify available models for this Agent. No prompt sent. Do not substitute another model.")
	}
	return models, nil
}

// Provider IDs can be opaque JSON pairs. Keep them intact and never guess
// between two providers advertising the same display name.
func resolveModel(models []provider.Model, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	var match string
	ambiguous := false
	for _, m := range models {
		if m.ID == "" {
			continue
		}
		if m.ID == requested {
			return m.ID, nil
		}
		if strings.EqualFold(m.DisplayName(), requested) || (!strings.HasPrefix(m.ID, "{") && strings.EqualFold(m.ID, requested)) {
			if match != "" && match != m.ID {
				ambiguous = true
			}
			match = m.ID
		}
	}
	if ambiguous {
		return "", errors.New("Multiple models match. No task created. Ask the user to choose an exact ID from agent models DEVICE AGENT.")
	}
	if match == "" {
		return "", errors.New("Requested model is unavailable. No task created. Use agent models DEVICE AGENT to show available choices. Do not substitute another model.")
	}
	return match, nil
}

func (s *Server) checkSessionModel(ctx context.Context, t task, id string) error {
	models, err := s.models(ctx, t.target, t.agent, "", t.session)
	if err != nil {
		return err
	}
	for _, m := range models {
		if m.ID == id {
			return nil
		}
	}
	return errors.New("The new session does not offer the requested model. No prompt sent. Do not substitute another model.")
}
