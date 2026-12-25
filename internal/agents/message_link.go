package agents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

// ResolveMessageLink handles a cached reply without trusting a controller to
// choose which local file to open. Only the owner's stored reply is parsed.
func (p *Provider) ResolveMessageLink(ctx context.Context, session, turn, item, source string) (*provider.Attachment, error) {
	if p.assets == nil {
		return nil, nil
	}
	p.mu.Lock()
	s := p.sessions[session]
	if s == nil || p.removed[session] || s.removing {
		p.mu.Unlock()
		return nil, nil
	}
	cwd := s.Session.CWD
	p.mu.Unlock()
	scope := assets.Scope(p.id, session)
	saved, err := p.assets.ByReference(scope, assets.MessageLinkRef(turn, item, source))
	if err != nil || saved != nil {
		if saved != nil {
			saved.Source = source
		}
		return saved, err
	}
	db, err := appdb.Open(p.path())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	key := p.historyKey(session)
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT value FROM messages WHERE env=? AND provider=? AND session=? AND turn=? AND item=?", key.Env, key.Provider, key.ID, turn, item).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var row provider.Item
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, err
	}
	if row.ID != item || row.Role != "assistant" || row.Type != "agentMessage" {
		return nil, nil
	}
	p.assets.ExportMessageLinks(ctx, scope, cwd, turn, &row, nil)
	for _, a := range row.Attachments {
		if a.Source == source {
			return &a, nil
		}
	}
	return nil, ctx.Err()
}
