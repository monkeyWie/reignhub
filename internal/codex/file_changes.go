package codex

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/internal/assets"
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
	return files
}

func (p *Provider) offloadItemDiffs(sessionID string, item *provider.Item) {
	if item == nil || len(item.FileChanges) == 0 {
		return
	}
	item.FileChanges = p.assets.OffloadDiffs(assets.Scope("codex-app", sessionID), item.FileChanges)
}

func (p *Provider) offloadTurnDiffs(sessionID string, t *provider.Turn) {
	if t == nil {
		return
	}
	for i := range t.Items {
		p.offloadItemDiffs(sessionID, &t.Items[i])
	}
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
	files = p.assets.OffloadDiffs(assets.Scope("codex-app", e.ThreadID), files)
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

func (p *Provider) appendTurnDiff(session string, t *provider.Turn, fullRaw map[string]any) {
	s := p.stream()
	s.mu.Lock()
	for _, d := range s.diffs {
		if d.turn == t.ID && d.session == session {
			s.mu.Unlock()
			t.Items = append(t.Items, d.item)
			return
		}
	}
	s.mu.Unlock()
	if t.Status == "inProgress" {
		return
	}
	// Completed turns can span hundreds of items and later be windowed by
	// remote paging (50 items) or controller cache tails (150 items). Place a
	// single complete summary at the tail so the reported file and line counts
	// stay identical across cache reads, live snapshots, and remote pages.
	var files []codediff.File
	if fullRaw != nil {
		files = extractCompletedTurnFileChanges(fullRaw)
		if len(files) > 0 {
			files = p.assets.OffloadDiffs(assets.Scope("codex-app", session), files)
		}
	} else {
		for _, item := range t.Items {
			if item.Type == "turnDiff" {
				return
			}
			if item.Status == "completed" && len(item.FileChanges) > 0 {
				files = append(files, item.FileChanges...)
			}
		}
	}
	if len(files) == 0 {
		return
	}
	t.Items = append(t.Items, provider.Item{
		Role:        "system",
		Type:        "turnDiff",
		ID:          "reignhub:turn-diff:" + t.ID,
		Status:      "completed",
		FileChanges: files,
	})
}

func extractCompletedTurnFileChanges(turn map[string]any) []codediff.File {
	var files []codediff.File
	for _, rawItem := range array(turn["items"]) {
		m := object(rawItem)
		if m == nil || stringValue(m["type"]) != "fileChange" || stringValue(m["status"]) != "completed" {
			continue
		}
		rawChanges, err := json.Marshal(m["changes"])
		if err != nil {
			continue
		}
		var changes []nativeFileChange
		if json.Unmarshal(rawChanges, &changes) != nil {
			continue
		}
		files = append(files, codexFileChanges(changes)...)
	}
	return files
}
