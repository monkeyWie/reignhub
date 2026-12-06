package agents

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/monkeyWie/reignhub/pkg/codediff"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// Directory and history reads use the cold, forward-only endpoint. Only an
// explicit send resumes the original native session in a private executor.
func (p *Provider) refreshZCodeHistory(ctx context.Context, id string) error {
	p.mu.Lock()
	s := p.sessions[id]
	p.mu.Unlock()
	if s == nil {
		return errors.New("ZCode 会话不存在")
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	p.mu.Lock()
	probe, ok := p.probe.(*zcodeRuntime)
	updated, imported, native := s.Session.UpdatedAt, s.Imported && !s.sending, s.NativeID
	p.mu.Unlock()
	if !imported {
		return nil
	}
	if !ok {
		return provider.ErrUnavailable
	}
	turns, err := probe.history(ctx, native)
	if err != nil {
		return err
	}
	p.replaceHistory(id, turns)
	p.mu.Lock()
	if updated != s.Session.UpdatedAt {
		s.Imported = true
	}
	p.mu.Unlock()
	return p.persist(id)
}

type zcodeMessage struct {
	Info struct {
		MessageID, ParentMessageID, Role, Visibility, SessionID string
		Error                                                   *struct {
			Data struct{ Message, Code string }
		}
		Synthetic bool
		Semantics struct{ UIVisibility, TranscriptVisibility string }
		Time      struct{ Created, Completed int64 }
	}
	Parts []struct {
		Type, Text, CallID, Tool string
		State                    struct {
			Status   string
			Input    json.RawMessage
			Metadata struct{ Display zcodeDiff }
		}
		Synthetic, Ignored bool
	}
}

func (r *zcodeRuntime) history(ctx context.Context, id string) ([]provider.Turn, error) {
	const pageSize = 50
	turns := []provider.Turn{}
	byID := map[string]int{}
	seen := map[string]bool{}
	after := ""
	totalBytes := 0
	for {
		params := map[string]any{"sessionId": id, "direction": "forward", "limit": pageSize}
		if after != "" {
			params["afterMessageId"] = after
		}
		var page struct{ Messages *[]zcodeMessage }
		if err := r.client.Call(ctx, "session/messages", params, &page); err != nil {
			return nil, err
		}
		if page.Messages == nil || len(*page.Messages) > pageSize {
			return nil, errors.New("ZCode 返回了无效的历史分页")
		}
		for _, m := range *page.Messages {
			info := m.Info
			if info.MessageID == "" || info.SessionID != id || seen[info.MessageID] {
				return nil, errors.New("ZCode 历史消息游标无效")
			}
			seen[info.MessageID] = true
			after = info.MessageID
			if info.Synthetic || info.Visibility == "model-only" || info.Semantics.UIVisibility == "hidden" || info.Semantics.TranscriptVisibility == "hidden" || info.Role != "user" && info.Role != "assistant" {
				continue
			}
			var text strings.Builder
			var edits []provider.Item
			for _, part := range m.Parts {
				if part.Ignored || part.Synthetic {
					continue
				}
				if part.Type == "tool" && info.Role == "assistant" && part.State.Status == "completed" && part.CallID != "" {
					files := part.State.Metadata.Display.changes()
					if len(files) == 0 && zcodeToolKind(part.Tool) == "edit" {
						if path := editPath(part.State.Input); path != "" {
							files = []codediff.File{{Path: path, Unavailable: true}}
						}
					}
					if len(files) > 0 {
						for _, f := range files {
							totalBytes += len(f.Hunks) + len(f.Path)
						}
						edits = append(edits, toolItem(part.CallID, part.Tool, "completed", "edit", files))
					}
				}
				if part.Type == "text" {
					text.WriteString(part.Text)
				}
			}
			failed := info.Role == "assistant" && info.Error != nil
			if text.Len() == 0 && !failed && len(edits) == 0 {
				continue
			}
			totalBytes += text.Len()
			if totalBytes > 32<<20 {
				return nil, errors.New("ZCode 会话历史超过 32 MiB")
			}
			turnID, typ := info.MessageID, "userMessage"
			if info.Role == "assistant" {
				typ = "agentMessage"
				if info.ParentMessageID != "" {
					turnID = info.ParentMessageID
				}
			}
			n, ok := byID[turnID]
			if !ok {
				n = len(turns)
				byID[turnID] = n
				turns = append(turns, provider.Turn{ID: turnID, Status: "completed"})
			}
			turn := &turns[n]
			turn.Items = append(turn.Items, edits...)
			if text.Len() > 0 {
				turn.Items = append(turn.Items, provider.Item{ID: info.MessageID, Role: info.Role, Type: typ, Text: text.String(), TimestampMS: ptr(info.Time.Created)})
			}
			if failed {
				turn.Status = "failed"
				for _, reason := range []string{info.Error.Data.Code, info.Error.Data.Message} {
					if cause, ok := zcodeKnownError(reason).(*turnFailure); ok {
						turn.FailureCode = cause.code
						break
					}
				}
			}
			if info.Role == "user" {
				turn.RecencyAt = max(turn.RecencyAt, info.Time.Created)
			} else {
				turn.RecencyAt = max(turn.RecencyAt, info.Time.Completed)
			}
		}
		if len(*page.Messages) < pageSize {
			return turns, nil
		}
		if len(seen) >= 20000 {
			return nil, errors.New("ZCode 会话超过单次历史读取上限")
		}
	}
}
