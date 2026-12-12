package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func messageLinkRef(turn, item, source string) string { return turn + "/" + item + "/link/" + source }

// A controller can retain the text of an older reply without its exports.
// Use the original turn as the authority even when it is outside the live page.
func (p *Provider) ResolveMessageLink(ctx context.Context, session, turn, item, source string) (*provider.Attachment, error) {
	saved, err := p.assets.ByReference(assets.Scope(p.providerID(), session), messageLinkRef(turn, item, source))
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
		return nil, errors.New("无法确认图片所属的会话")
	}
	params := map[string]any{"threadId": session, "turnId": turn, "sortDirection": "asc", "limit": 50}
	var evidence []json.RawMessage
	bytes := 0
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
			var header struct{ ID, Type string }
			if err := json.Unmarshal(entry.Item, &header); err != nil {
				return nil, err
			}
			if header.ID != item && header.Type != "commandExecution" && header.Type != "fileChange" && header.Type != "imageView" {
				continue
			}
			bytes += len(entry.Item)
			if bytes > 32<<20 {
				return nil, errors.New("这轮对话的附件记录过大")
			}
			evidence = append(evidence, entry.Item)
			if header.ID == item {
				// Normalize just the requested row. Earlier tools are evidence for
				// the existing exporter and do not produce new visible attachments.
				row := normalizeTurn(rawJSON(map[string]any{"id": turn, "items": []json.RawMessage{entry.Item}}))
				p.attachments(ctx, session, metadata.Thread.Cwd, &row, rawJSON(map[string]any{"items": evidence}))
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
