package agentcli

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
)

// The activity log never controls execution. A failed write must not change
// the reported result or cause a command to be submitted a second time.
// The parent resolver finishes its write before finishOperation can run.
func (s *Server) saveOperation(op Operation) {
	ctx, cancel := context.WithTimeout(s.life, time.Second)
	defer cancel()
	raw, err := json.Marshal(op)
	if err != nil {
		return
	}
	if op.Finished == 0 {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO device_operations(id,env,finished,seq,summary) VALUES(?,?,0,?,?)`, op.ID, op.Target, op.Order, raw)
		return
	}
	// A session or device may have been removed during execution.
	_, _ = s.db.ExecContext(ctx, `UPDATE device_operations SET finished=?,summary=? WHERE id=?`, op.Finished, raw, op.ID)
}

func (s *Server) restoreOperations() error {
	ctx, cancel := context.WithTimeout(s.life, 3*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `UPDATE device_operations SET finished=? WHERE finished=0`, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.historyRevision = device.Random()
	s.signalLocked()
	return s.db.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM device_operations").Scan(&s.operationOrder)
}

type OperationPage struct {
	Operations []Operation `json:"operations"`
	Next       string      `json:"next,omitempty"`
}

const operationPageSize = 64

func (s *Server) OperationHistory(ctx context.Context, agent, session, cursor string, local bool) (OperationPage, error) {
	before := int64(1<<63 - 1)
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return OperationPage{}, err
		}
		before = n
	}
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(read, `SELECT finished,summary FROM device_operations
	WHERE json_extract(CAST(summary AS TEXT),'$.parentAgent')=? AND json_extract(CAST(summary AS TEXT),'$.parentSession')=?
	AND finished>0 AND seq<? ORDER BY seq DESC LIMIT ?`, agent, session, before, operationPageSize+1)
	if err != nil {
		return OperationPage{}, err
	}
	defer rows.Close()
	page := OperationPage{Operations: []Operation{}}
	for rows.Next() {
		if len(page.Operations) == operationPageSize {
			page.Next = strconv.FormatUint(page.Operations[operationPageSize-1].Order, 10)
			break
		}
		var raw []byte
		var finished int64
		if err := rows.Scan(&finished, &raw); err != nil {
			return OperationPage{}, err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return OperationPage{}, err
		}
		if op.State == "running" {
			op.State = "unconfirmed"
			op.Finished = finished
		}
		if !local {
			op.Path = ""
		}
		page.Operations = append(page.Operations, op)
	}
	return page, rows.Err()
}
