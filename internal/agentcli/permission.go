package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Always read the owning session. Neither CLI input, UI selection nor the
// host's default for new conversations establishes the originating policy.
func (s *Server) permissionControl(ctx context.Context, target, agent, session string) (provider.ComposerControl, bool) {
	var controls []provider.ComposerControl
	if s.call(ctx, target, control.Request{Method: "composer.settings", Provider: agent, Session: session}, &controls) != nil {
		return provider.ComposerControl{}, false
	}
	var permission provider.ComposerControl
	for _, c := range controls {
		if c.Kind != "permission" {
			continue
		}
		if permission.ID != "" || c.ID == "" {
			return provider.ComposerControl{}, false
		}
		permission = c
	}
	return permission, permission.ID != ""
}

// Automatic review and automatic edits authorize different actions. Either
// can follow full access, but neither can safely substitute for the other.
func permissionCandidates(parent provider.PermissionMode) []provider.PermissionMode {
	switch parent {
	case provider.PermissionFull:
		return []provider.PermissionMode{parent, provider.PermissionAutoReview, provider.PermissionAcceptEdits, provider.PermissionAsk, provider.PermissionReadOnly}
	case provider.PermissionAutoReview, provider.PermissionAcceptEdits:
		return []provider.PermissionMode{parent, provider.PermissionAsk, provider.PermissionReadOnly}
	case provider.PermissionAsk:
		return []provider.PermissionMode{parent, provider.PermissionReadOnly}
	case provider.PermissionReadOnly:
		return []provider.PermissionMode{parent}
	}
	return nil
}

func (s *Server) parentPermission(ctx context.Context, p origin) (provider.PermissionMode, error) {
	c, ok := s.permissionControl(ctx, control.LocalTarget, p.agent, p.session)
	if ok && len(permissionCandidates(c.SelectedPermission)) > 0 {
		return c.SelectedPermission, nil
	}
	return "", errors.New("Cannot determine the parent session's permission mode. No task created. Check its permissions in ReignHub.")
}

// Choose from the target's live settings before attempting a write. An
// ambiguous native choice cannot be selected, but a lower mode may be clear.
func selectPermission(c provider.ComposerControl, parent provider.PermissionMode) (provider.PermissionMode, provider.ComposerChange) {
	for _, mode := range permissionCandidates(parent) {
		if c.SelectedPermission == mode {
			return mode, provider.ComposerChange{}
		}
		var value string
		for _, choice := range c.Choices {
			if !choice.PermissionMode.Inheritable() || choice.PermissionMode != mode || choice.ID == "" || choice.FullAccess && mode != provider.PermissionFull {
				continue
			}
			if value != "" && value != choice.ID {
				value = ""
				break
			}
			value = choice.ID
		}
		if value != "" {
			return mode, provider.ComposerChange{Control: c.ID, Value: value}
		}
	}
	return "", provider.ComposerChange{}
}

func (s *Server) inheritPermission(ctx context.Context, t task, parent provider.PermissionMode) (provider.PermissionMode, error) {
	c, ok := s.permissionControl(ctx, t.target, t.agent, t.session)
	if !ok {
		return "", errors.New("Cannot read permissions for the new session. No prompt sent.")
	}
	mode, change := selectPermission(c, parent)
	if mode == "" {
		return "", fmt.Errorf("The target has no compatible permission at or below %q. No prompt sent.", parent)
	}
	if change.Value == "" {
		return mode, nil
	}
	params, err := json.Marshal(change)
	if err != nil {
		return "", err
	}
	if s.call(ctx, t.target, control.Request{Method: "composer.configure", Provider: t.agent, Session: t.session, Params: params}, nil) != nil {
		return "", errors.New("Permission change not confirmed. No prompt sent. Check the new session in ReignHub. Do not retry automatically.")
	}
	current, ok := s.permissionControl(ctx, t.target, t.agent, t.session)
	if !ok || current.SelectedPermission != mode {
		return "", errors.New("Cannot verify inherited permissions. No prompt sent. Check the new session in ReignHub.")
	}
	return mode, nil
}
