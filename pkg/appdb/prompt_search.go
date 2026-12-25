package appdb

import (
	"context"
	"database/sql"
	"encoding/json"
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

// IndexPrompts receives only the message IDs loaded by the controller. Resolve
// those IDs against durable user anchors so pending sends and unseen history
// cannot enter the index. Tokenization runs outside the SQLite write lock.
func (h *Handle) IndexPrompts(ctx context.Context, k persistence.Session, ids []string) error {
	if !k.Valid() || k.Env == "@managed" {
		return nil
	}
	for len(ids) > 0 {
		n := min(len(ids), 48)
		if err := h.indexLoaded(ctx, k, ids[:n]); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}

func (h *Handle) indexLoaded(ctx context.Context, k persistence.Session, ids []string) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := h.QueryContext(ctx, `WITH scope AS (SELECT CASE WHEN ?='local' AND EXISTS(SELECT 1 FROM history_heads WHERE env='@managed' AND provider=? AND session=?) THEN '@managed' ELSE ? END AS env)
 SELECT a.env,a.turn,a.item,json_extract(CAST(m.value AS TEXT),'$.text')
 FROM message_anchors a JOIN scope USING(env) JOIN messages m USING(env,provider,session,turn,item)
 LEFT JOIN loaded_prompt_docs d USING(env,provider,session,turn,item)
 WHERE a.provider=? AND a.session=? AND a.row_id IN (SELECT value FROM json_each(?)) AND d.id IS NULL
 ORDER BY a.position`, k.Env, k.Provider, k.ID, k.Env, k.Provider, k.ID, string(raw))
	if err != nil {
		return err
	}
	type doc struct{ env, turn, item, body, tokens string }
	var batch []doc
	for rows.Next() {
		var d doc
		var body sql.NullString
		if err = rows.Scan(&d.env, &d.turn, &d.item, &body); err != nil {
			rows.Close()
			return err
		}
		if strings.TrimSpace(body.String) == "" {
			continue
		}
		d.body = body.String
		d.tokens = promptTokens(d.body)
		batch = append(batch, d)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(batch) == 0 {
		return err
	}
	tx, err := h.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range batch {
		// Verify the snapshot again in the write transaction. A deleted or edited
		// row, or an overlapping page already indexed elsewhere, is a no-op.
		result, err := tx.ExecContext(ctx, `INSERT INTO loaded_prompt_docs(env,provider,session,turn,item)
   SELECT env,provider,session,turn,item FROM messages JOIN message_anchors USING(env,provider,session,turn,item)
   WHERE env=? AND provider=? AND session=? AND turn=? AND item=? AND json_extract(CAST(value AS TEXT),'$.text')=?
   ON CONFLICT DO NOTHING`, d.env, k.Provider, k.ID, d.turn, d.item, d.body)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO loaded_prompt_fts(rowid,tokens) VALUES(last_insert_rowid(),?)`, d.tokens); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (h *Handle) SearchPrompts(ctx context.Context, q persistence.PromptQuery) ([]persistence.PromptHit, error) {
	query := strings.ToLower(persistence.PromptText(q.Text))
	if query == "" || len(q.Sessions) == 0 || q.Limit < 1 {
		return nil, nil
	}
	// Rank only identities and positions. In particular, loading an older page
	// gives it newer database IDs but does not make its prompts more recent.
	scope, err := json.Marshal(q.Sessions)
	if err != nil {
		return nil, err
	}
	rows, err := h.QueryContext(ctx, `WITH scope AS MATERIALIZED (
 SELECT DISTINCT json_extract(value,'$.Env') env,json_extract(value,'$.Provider') provider,json_extract(value,'$.ID') session FROM json_each(?)
 ), candidates AS (
 SELECT d.id,d.env,d.provider,d.session,t.position tp,a.position ip,a.row_id
 FROM loaded_prompt_fts JOIN loaded_prompt_docs d ON d.id=loaded_prompt_fts.rowid
 JOIN message_anchors a USING(env,provider,session,turn,item)
 JOIN turns t USING(env,provider,session,turn)
 JOIN scope s ON s.env=CASE WHEN d.env='@managed' THEN 'local' ELSE d.env END AND s.provider=d.provider AND s.session=d.session
 WHERE loaded_prompt_fts MATCH ? AND (d.env!='local' OR NOT EXISTS
 (SELECT 1 FROM history_heads h WHERE h.env='@managed' AND h.provider=d.provider AND h.session=d.session))
 ), ranked AS (
 SELECT *,row_number() OVER (g ORDER BY tp DESC,ip DESC,id DESC) rn,
 count(*) OVER g n,max(id) OVER g recent FROM candidates WINDOW g AS (PARTITION BY env,provider,session)
 ), page AS MATERIALIZED (
 SELECT * FROM ranked WHERE rn=1 OR ?=0 ORDER BY recent DESC,rn LIMIT ?
 )
 SELECT p.env,p.provider,p.session,p.row_id,p.tp,p.ip,p.n,json_extract(CAST(m.value AS TEXT),'$.text')
 FROM page p JOIN loaded_prompt_docs d ON d.id=p.id
 JOIN messages m ON (m.env,m.provider,m.session,m.turn,m.item)=(d.env,d.provider,d.session,d.turn,d.item)
 ORDER BY p.recent DESC,p.rn`, string(scope), `"`+promptTokens(query)+`"`, q.Group, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []persistence.PromptHit
	for rows.Next() {
		var hit persistence.PromptHit
		var text string
		if err := rows.Scan(&hit.Env, &hit.Provider, &hit.Session.ID, &hit.Landmark.ID, &hit.Position.Turn, &hit.Position.Item, &hit.Matches, &text); err != nil {
			return nil, err
		}
		if hit.Env == "@managed" {
			hit.Env = "local"
		}
		hit.Preview = persistence.PromptExcerpt(text, query)
		if hit.Preview != "" {
			hits = append(hits, hit)
		}
	}
	return hits, rows.Err()
}
