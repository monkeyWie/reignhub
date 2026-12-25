package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

func (s *Server) savePlan(ctx context.Context, jobs []reservation) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, j := range jobs {
		if err = insertTask(ctx, tx, j.id, j.task); err != nil {
			return err
		}
		meta, err := json.Marshal(j.task.node)
		if err != nil {
			return err
		}
		input, err := json.Marshal(j.pending)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO delegation_nodes(task,metadata,pending) VALUES(?,?,?)", j.id, meta, input); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Only one transition can win against cancellation. Consume the pending
// input before any external write. An interrupted claim is never replayed.
func (s *Server) transition(ctx context.Context, id, from, to, problem string) bool {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE delegation_tasks SET state=? WHERE id=? AND state=? AND created>?", to, id, from, time.Now().Add(-taskLifetime).UnixMilli())
	if err != nil {
		return false
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return false
	}
	if _, err := tx.ExecContext(ctx, "UPDATE delegation_nodes SET pending=NULL,problem=? WHERE task=?", problem, id); err != nil {
		return false
	}
	if tx.Commit() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tasks[id]; ok && t.state == from {
		t.state, t.problem = to, problem
		s.tasks[id] = t
		s.signalLocked()
		return true
	}
	return false
}

func (s *Server) recordSession(ctx context.Context, id string, t task) error {
	if t.node == nil {
		return s.saveTask(ctx, id, t)
	}
	res, err := s.db.ExecContext(ctx, "UPDATE delegation_tasks SET session=?,digest=? WHERE id=? AND state='preparing' AND session=''", t.session, t.digest[:], id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("workflow reservation unavailable")
	}
	return nil
}

// A forgotten environment or a failed checkpoint must wake waiters instead
// of leaving a reservation running without a scheduler. No external write
// follows an unconfirmed local claim.
func (s *Server) failClaim(id, from string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tasks[id]; ok && t.state == from {
		t.state = "unsent"
		t.problem = "Workflow checkpoint unavailable. Inspect ReignHub before taking further action."
		s.tasks[id] = t
		s.signalLocked()
	}
}

func (s *Server) finishNode(ctx context.Context, id, from, to, problem string) {
	if !s.transition(ctx, id, from, to, problem) {
		s.failClaim(id, from)
	}
}
