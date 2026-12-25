package agents

import (
	"context"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func (p *Provider) SessionDirectory(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if !p.enabled || p.closed || s == nil || s.Session.ID != id || p.removed[id] || s.removing || s.nativeMissing {
		return "", provider.ErrUnavailable
	}
	return s.Session.CWD, nil
}
