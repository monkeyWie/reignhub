package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/control"
)

// A single statement enforces both the host queue bound and session removal
// fence, even when independent controllers schedule concurrently.
func (d *DB) ReserveQuota(ctx context.Context, j control.QuotaJob) error {
	payload, err := json.Marshal(j.Send)
	if err != nil || len(payload) > 1<<20 {
		return errors.New("待发送的消息过大")
	}
	result, err := d.ExecContext(ctx, `INSERT INTO quota_sends(id,command,provider,session,peer,grant_id,account_key,resets_at,next_at,status,preview,model,payload)
	SELECT ?,?,?,?,?,?,?,?,?,'waiting',?,?,?
	WHERE (SELECT count(*) FROM quota_sends)<128
	AND NOT EXISTS(SELECT 1 FROM removed_sessions WHERE provider=? AND session=?)
	ON CONFLICT(id) DO NOTHING`, j.ID, j.Send.ID, j.Provider, j.Session, j.Peer, j.Grant, j.AccountKey,
		j.ResetsAt, j.ResetsAt, j.Send.QuotaPreview(), j.Send.Model, payload, j.Provider, j.Session)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("无法添加定时发送，请检查会话和已有预约")
	}
	return nil
}

const quotaScopeWhere = "provider=? AND session=? AND (?='' OR (peer=? AND grant_id=?))"

func (d *DB) ListQuota(ctx context.Context, scope control.QuotaScope) ([]control.QuotaItem, error) {
	rows, err := d.QueryContext(ctx, `SELECT id,resets_at,status,preview,model
	FROM quota_sends WHERE `+quotaScopeWhere+" ORDER BY resets_at,rowid", scope.Provider, scope.Session, scope.Peer, scope.Peer, scope.Grant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []control.QuotaItem{}
	for rows.Next() {
		var item control.QuotaItem
		if err := rows.Scan(&item.ID, &item.ResetsAt, &item.Status, &item.Text, &item.Model); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (d *DB) CancelQuota(ctx context.Context, scope control.QuotaScope, id string) error {
	result, err := d.ExecContext(ctx, "DELETE FROM quota_sends WHERE id=? AND status!='sending' AND "+quotaScopeWhere, id, scope.Provider, scope.Session, scope.Peer, scope.Peer, scope.Grant)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("定时发送正在执行或已移除，请刷新后检查")
	}
	return nil
}

// A crash between dispatch and deleting a job must not resend it. The receipt
// can prove successful completion, otherwise leave an explicit warning.
func (d *DB) RecoverQuota(ctx context.Context) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `DELETE FROM quota_sends WHERE status='sending' AND EXISTS(
	SELECT 1 FROM command_receipts WHERE id=quota_sends.command AND state='done' AND
	json_extract(CAST(response AS TEXT),'$.id')=quota_sends.command AND
	json_extract(CAST(response AS TEXT),'$.error') IS NULL)`)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE quota_sends SET status='uncertain' WHERE status='sending'"); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) UpcomingQuota(ctx context.Context) ([]control.QuotaDue, error) {
	rows, err := d.QueryContext(ctx, `SELECT command,provider,session,next_at FROM quota_sends WHERE status='waiting' ORDER BY next_at,rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []control.QuotaDue
	for rows.Next() {
		var item control.QuotaDue
		if err := rows.Scan(&item.Command, &item.Provider, &item.Session, &item.Next); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (d *DB) LoadQuota(ctx context.Context, command string) (control.QuotaJob, error) {
	var j control.QuotaJob
	var payload []byte
	err := d.QueryRowContext(ctx, `SELECT id,provider,session,peer,grant_id,account_key,resets_at,attempts,payload FROM quota_sends
	WHERE command=? AND status='waiting'`, command).Scan(&j.ID, &j.Provider, &j.Session, &j.Peer, &j.Grant, &j.AccountKey, &j.ResetsAt, &j.Attempts, &payload)
	if err != nil {
		return j, err
	}
	if json.Unmarshal(payload, &j.Send) != nil || j.Send.Method != "send" || j.Send.ID != command || j.Send.Provider != j.Provider || j.Send.Session != j.Session {
		return j, errors.New("无法核对定时发送记录")
	}
	return j, nil
}

func (d *DB) UpdateQuota(ctx context.Context, command, from, to string, next int64) error {
	stmt := "UPDATE quota_sends SET status=? WHERE command=? AND status=?"
	args := []any{to, command, from}
	switch to {
	case "":
		stmt = "DELETE FROM quota_sends WHERE command=? AND status=?"
		args = []any{command, from}
	case "waiting":
		stmt = "UPDATE quota_sends SET status='waiting',attempts=attempts+1,next_at=? WHERE command=? AND status=?"
		args = []any{next, command, from}
	case "sending":
		stmt += " AND NOT EXISTS(SELECT 1 FROM removed_sessions r WHERE r.provider=quota_sends.provider AND r.session=quota_sends.session)"
	}
	result, err := d.ExecContext(ctx, stmt, args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("定时发送已取消或状态已变化")
	}
	return nil
}
