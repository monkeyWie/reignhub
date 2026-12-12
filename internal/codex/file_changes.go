package codex

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/codediff"
)

type nativeFileChange struct {
	Path, Diff string
	Kind       nativeChangeKind
}

type nativeChangeKind struct {
	Type string
	Move string `json:"move_path"`
}

func codexFileChanges(changes []nativeFileChange) []codediff.File {
	var files []codediff.File
	for _, c := range changes {
		if !codediff.ValidPath(c.Path) {
			continue
		}
		var f codediff.File
		switch c.Kind.Type {
		case "add":
			f = codediff.Compare(c.Path, "", c.Diff)
		case "delete":
			f = codediff.Compare(c.Path, c.Diff, "")
		default:
			body := c.Diff
			if c.Kind.Move != "" {
				body = strings.TrimSuffix(body, "\n\nMoved to: "+c.Kind.Move)
			}
			f = codediff.Unified(c.Path, body)
			if codediff.ValidPath(c.Kind.Move) {
				f.From, f.Path = c.Path, c.Kind.Move
				if body == "" {
					f.Unavailable = false
				}
			}
		}
		files = append(files, f)
	}
	return codediff.Bounded(files)
}

type turnPatch struct {
	session, turn string
	item          provider.Item
}

// Codex reports cumulative net changes separately from historical edit items.
// Keep recent snapshots available to controllers joining a running host.
func (p *Provider) observeTurnDiff(raw json.RawMessage) {
	var e struct{ ThreadID, TurnID, Diff string }
	if json.Unmarshal(raw, &e) != nil || e.ThreadID == "" || e.TurnID == "" {
		return
	}
	files := codediff.GitFiles(e.Diff)
	if len(files) == 0 && strings.TrimSpace(e.Diff) != "" {
		return
	}
	item := provider.Item{Role: "system", Type: "turnDiff", ID: "reignhub:turn-diff:" + e.TurnID, Status: "completed", FileChanges: files}
	s := p.stream()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diffs = slices.DeleteFunc(s.diffs, func(v turnPatch) bool { return v.session == e.ThreadID && v.turn == e.TurnID })
	s.diffs = append(s.diffs, turnPatch{e.ThreadID, e.TurnID, item})
	if len(s.diffs) > 16 {
		s.diffs = slices.Delete(s.diffs, 0, 1)
	}
	s.log.Publish(provider.StreamEvent{Kind: "item", SessionID: e.ThreadID, TurnID: e.TurnID, ItemID: item.ID, Item: &item})
}

func (p *Provider) appendTurnDiff(session string, t *provider.Turn) {
	s := p.stream()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.diffs {
		if d.turn == t.ID && d.session == session {
			t.Items = append(t.Items, d.item)
			return
		}
	}
}
