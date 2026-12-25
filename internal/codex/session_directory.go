package codex

import (
	"context"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func (p *Provider) SessionDirectory(ctx context.Context, id string) (string, error) {
	if !safeThreadID(id) {
		return "", provider.ErrUnavailable
	}
	var metadata struct{ Thread struct{ ID, Cwd string } }
	if err := p.call(ctx, "thread/read", map[string]any{"threadId": id}, &metadata); err != nil {
		return "", err
	}
	if metadata.Thread.ID != id {
		return "", provider.ErrUnavailable
	}
	return metadata.Thread.Cwd, nil
}
