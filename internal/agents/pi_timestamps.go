package agents

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

// Older Pi adapters persisted streamed text without its native message time.
// Only repair exact, unambiguous matches within the original session. Keep the
// existing turn/item IDs, tool rows, and user delivery history.
func (p *Provider) restorePiTimestamps() {
	ctx := p.life
	db, err := appdb.Open(p.path())
	if err != nil {
		return
	}
	defer db.Close()
	for _, id := range p.sessionIDs() {
		if ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		s := p.sessions[id]
		var native string
		if s != nil && !p.removed[id] {
			native = s.NativeID
		}
		p.mu.Unlock()
		if native != "" {
			// A foreground checkpoint can race discovery of a legacy page.
			if err := p.repairPiTimestamps(ctx, db, id, native); errors.Is(err, persistence.ErrConflict) {
				_ = p.repairPiTimestamps(ctx, db, id, native)
			}
		}
	}
}

func (p *Provider) repairPiTimestamps(ctx context.Context, db *appdb.Handle, id, native string) error {
	var head []byte
	patch := persistence.HistoryPatch{Revision: persistence.Revision()}
	key := p.historyKey(id)
	if err := db.QueryRowContext(ctx, "SELECT revision,metadata FROM history_heads WHERE env=? AND provider=? AND session=?", key.Env, key.Provider, id).Scan(&patch.Base, &head); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT turn,item,position,value FROM messages WHERE env=? AND provider=? AND session=?
		AND json_extract(value,'$.role')='assistant' AND coalesce(json_extract(value,'$.timestampMs'),0)=0`, key.Env, key.Provider, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	pending := make(map[[32]byte]persistence.Row)
	for rows.Next() {
		var row persistence.Row
		var raw []byte
		if err := rows.Scan(&row.Turn, &row.Item, &row.Position, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &row.Value); err != nil {
			return err
		}
		body, _ := row.Value["text"].(string)
		if body == "" {
			continue
		}
		hash := sha256.Sum256([]byte(body))
		if _, exists := pending[hash]; exists {
			row = persistence.Row{}
		}
		pending[hash] = row
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}

	f, err := os.Open(native)
	if err != nil {
		return err
	}
	defer f.Close()
	// The same 32 MiB record limit as the live Pi reader. An incomplete scan
	// cannot establish uniqueness, so do not commit a partial result.
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64<<10), 32<<20)
	times := make(map[[32]byte]int64)
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var entry struct {
			Type, Timestamp string
			Message         piStoredMessage
		}
		if err := json.Unmarshal(scan.Bytes(), &entry); err != nil {
			return err
		}
		if entry.Type != "message" || entry.Message.Role != "assistant" {
			continue
		}
		hash := sha256.Sum256([]byte(entry.Message.text()))
		if pending[hash].Value == nil {
			continue
		}
		stamp := entry.Message.Timestamp
		if stamp <= 0 {
			if t, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
				stamp = t.UnixMilli()
			}
		}
		if _, seen := times[hash]; seen {
			stamp = 0
		}
		times[hash] = stamp
	}
	if err := scan.Err(); err != nil {
		return err
	}
	for hash, stamp := range times {
		if stamp > 0 {
			row := pending[hash]
			row.Value["timestampMs"] = stamp
			patch.Messages = append(patch.Messages, row)
		}
	}
	if len(patch.Messages) == 0 {
		return nil
	}
	if err := json.Unmarshal(head, &patch.Head); err != nil {
		return err
	}

	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	s := p.sessions[id]
	stale := s.revision != patch.Base
	skip := p.removed[id] || s.removing || p.closed
	p.mu.Unlock()
	if skip {
		return nil
	}
	if stale {
		return persistence.ErrConflict
	}
	if err := db.ApplyHistory(ctx, key, patch); err != nil {
		return err
	}
	p.mu.Lock()
	s.revision = patch.Revision
	for _, t := range s.Turns {
		for i := range t.Items {
			item := &t.Items[i]
			if item.Role == "assistant" && item.TimestampMS == nil {
				hash := sha256.Sum256([]byte(item.Text))
				if row := pending[hash]; times[hash] > 0 && row.Turn == t.ID && row.Item == item.ID {
					item.TimestampMS = ptr(times[hash])
				}
			}
		}
	}
	p.mu.Unlock()
	p.log.Publish(provider.StreamEvent{Kind: "snapshot", SessionID: id})
	return nil
}
