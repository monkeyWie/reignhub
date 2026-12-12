package appdb

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/pkg/persistence"
)

// One positional token per Unicode character. Hex makes punctuation and
// spaces literal and prevents any user input from entering FTS syntax.
func promptTokens(text string) string {
	var tokens []byte
	for _, r := range strings.ToLower(persistence.PromptText(text)) {
		tokens = strconv.AppendInt(tokens, int64(r), 16)
		tokens = append(tokens, ' ')
	}
	return string(tokens)
}

// Bootstrap only the row references, never a second copy of the transcripts.
// New references are queued by the anchor writer. Each completed batch is
// durable even when typing cancels a long initial search.
func (h *Handle) indexPrompts(ctx context.Context) error {
	var last int64
	for {
		rows, err := h.QueryContext(ctx, `SELECT d.id, json_extract(CAST(m.value AS TEXT),'$.text')
			FROM prompt_docs d JOIN messages m USING(env,provider,session,turn,item)
			WHERE d.pending=1 AND d.id>? ORDER BY d.id LIMIT 64`, last)
		if err != nil {
			return err
		}
		type doc struct {
			id           int64
			text, tokens string
		}
		var batch []doc
		size := 0
		for rows.Next() {
			var text sql.NullString
			if err = rows.Scan(&last, &text); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, doc{last, text.String, promptTokens(text.String)})
			size += len(text.String)
			if size >= 256<<10 {
				break
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil || len(batch) == 0 {
			return err
		}
		tx, err := h.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, d := range batch {
			// A concurrent edit or deletion between the snapshot and this
			// transaction must not publish an index for the wrong message.
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE prompt_docs SET pending=0 WHERE id=? AND pending=1 AND
				(SELECT coalesce(json_extract(CAST(m.value AS TEXT),'$.text'),'') FROM messages m
				WHERE (m.env,m.provider,m.session,m.turn,m.item)=(prompt_docs.env,prompt_docs.provider,prompt_docs.session,prompt_docs.turn,prompt_docs.item))=?`, d.id, d.text)
			if err != nil {
				break
			}
			var count int64
			if count, err = result.RowsAffected(); err != nil {
				break
			}
			if count == 0 {
				continue
			}
			if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO prompt_fts(rowid,tokens) VALUES(?,?)", d.id, d.tokens); err != nil {
				break
			}
		}
		if err != nil {
			tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
}

func (h *Handle) SearchPrompts(ctx context.Context, sessions []persistence.Session, query string, limit int) ([]persistence.PromptHit, error) {
	query = strings.ToLower(persistence.PromptText(query))
	if query == "" || len(sessions) == 0 || limit < 1 {
		return nil, nil
	}
	if err := h.indexPrompts(ctx); err != nil {
		return nil, err
	}
	allowed := make(map[persistence.Session]bool, len(sessions))
	for _, k := range sessions {
		allowed[k] = true
	}
	rows, err := h.QueryContext(ctx, `SELECT d.env,d.provider,d.session,a.row_id,t.position,a.position,
		json_extract(CAST(m.value AS TEXT),'$.text')
		FROM prompt_fts JOIN prompt_docs d ON d.id=prompt_fts.rowid
		JOIN message_anchors a USING(env,provider,session,turn,item)
		JOIN turns t USING(env,provider,session,turn)
		JOIN messages m USING(env,provider,session,turn,item)
		WHERE prompt_fts MATCH ? AND d.pending=0 AND (d.env!='local' OR NOT EXISTS
		 (SELECT 1 FROM history_heads h WHERE h.env='@managed' AND h.provider=d.provider AND h.session=d.session))
		ORDER BY prompt_fts.rowid DESC`, `"`+promptTokens(query)+`"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []persistence.PromptHit
	for rows.Next() {
		var hit persistence.PromptHit
		var text string
		if err := rows.Scan(&hit.Env, &hit.Provider, &hit.Session.ID, &hit.Landmark.ID, &hit.Position.Turn, &hit.Position.Item, &text); err != nil {
			return nil, err
		}
		if hit.Env == "@managed" {
			hit.Env = "local"
		}
		if !allowed[hit.Session] {
			continue
		}
		hit.Preview = persistence.PromptExcerpt(text, query)
		if hit.Preview != "" {
			hits = append(hits, hit)
		}
		if len(hits) == limit {
			break
		}
	}
	return hits, rows.Err()
}
