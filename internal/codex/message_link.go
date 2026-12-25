package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// A controller can retain the text of an older reply without its exports.
// Use the original turn as the authority even when it is outside the live page.
func (p *Provider) ResolveMessageLink(ctx context.Context, session, turn, item, source string) (*provider.Attachment, error) {
	scope := assets.Scope(p.providerID(), session)
	saved, err := p.assets.ByReference(scope, assets.MessageLinkRef(turn, item, source))
	if err != nil || saved != nil {
		if saved != nil {
			saved.Source = source
		}
		return saved, err
	}

	var metadata struct{ Thread thread }
	if err := p.call(ctx, "thread/read", map[string]any{"threadId": session}, &metadata); err != nil {
		return nil, err
	}
	if metadata.Thread.ID != session {
		return nil, errors.New("无法确认附件所属的会话")
	}
	params := map[string]any{"threadId": session, "turnId": turn, "sortDirection": "asc", "limit": 50}
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page struct {
			Data []struct {
				TurnID string
				Item   json.RawMessage
			}
			NextCursor string
		}
		if err := p.call(ctx, "thread/items/list", params, &page); err != nil {
			return nil, err
		}
		for _, entry := range page.Data {
			if entry.TurnID != turn {
				return nil, errors.New("消息记录与请求的对话轮次不匹配")
			}
			var header struct{ ID string }
			if err := json.Unmarshal(entry.Item, &header); err != nil {
				return nil, err
			}
			if header.ID == item {
				raw := rawJSON(map[string]any{"id": turn, "items": []json.RawMessage{entry.Item}})
				row := normalizeTurn(raw)
				if len(row.Items) == 1 && row.Items[0].Role == "user" {
					reserved := func(path string) (string, bool) { return visualizationThreadRoot(session, path) }
					return p.assets.ResolveUserLink(ctx, scope, metadata.Thread.Cwd, turn, row.Items[0], source, reserved)
				}
				p.attachments(ctx, session, metadata.Thread.Cwd, &row, raw)
				for _, record := range row.Items {
					for _, a := range record.Attachments {
						if a.Source == source {
							return &a, nil
						}
					}
				}
				return nil, ctx.Err()
			}
		}
		if page.NextCursor == "" {
			return nil, nil
		}
		if seen[page.NextCursor] || len(seen) >= 256 {
			return nil, errors.New("无法继续读取此轮对话的附件记录")
		}
		seen[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
}
