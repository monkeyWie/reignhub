package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
)

const resumeInstruction = "Continue the interrupted task in this conversation. Check existing work and current state first. Complete only the remaining work and verification. Never replay an operation with an unknown outcome. Preserve the original scope and constraints."

func (s *Server) continueTask(ctx context.Context, r request) response {
	old := r.Args[1]
	parent, _ := s.parent(ctx, r)
	s.mu.Lock()
	t, ok := s.tasks[old]
	if !ok || parent.session == "" || parent.session != t.parent.session || parent.agent != t.parent.agent || time.Now().After(t.expiry) || s.quitting || s.delegation == nil {
		s.mu.Unlock()
		return response{Error: "Continuation requires the original active parent and a valid task."}
	}
	if t.node != nil && (t.session == "" || t.state == "unsent") {
		s.mu.Unlock()
		return response{Error: "This workflow node has no submitted turn to continue."}
	}
	running := 0
	for _, v := range s.tasks {
		if t.node != nil && v.node != nil && t.node.Workflow == v.node.Workflow && active(v.state) {
			s.mu.Unlock()
			return response{Error: "Wait for this workflow to settle before continuing one of its sessions."}
		}
		if v.target == t.target && active(v.state) {
			running++
		}
	}
	if active(t.state) || running >= 12 || t.state == "changed" {
		s.mu.Unlock()
		return response{Error: "Task busy or taken over. Check status before continuing."}
	}
	reserved := t
	reserved.state = "preparing"
	s.tasks[old] = reserved
	s.signalLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if v, ok := s.tasks[old]; ok && v.state == "preparing" {
			s.tasks[old] = t
			s.signalLocked()
		}
	}()
	var boundary turnBoundary
	reply := s.readTurn(ctx, old, t, false, &boundary)
	last, ok := reply.Result.(taskResult)
	if !ok || reply.Error != "" || boundary.id == "" || boundary.busy || (last.State != "failed" && last.State != "interrupted" && !(r.Args[0] == "followup" && last.State == "completed")) {
		return response{Error: "Cannot continue this turn. Retry requires a verified failure or interruption. Use followup for completed work."}
	}
	mode, err := s.parentPermission(ctx, parent)
	if err != nil {
		return response{Error: err.Error()}
	}
	next := t
	// A continuation remains in its original graph. It cannot release
	// previously blocked descendants or replay completed nodes.
	if t.node == nil {
		next.parent = parent
	}
	next.previousTurn = boundary.id
	permission, err := s.inheritPermission(ctx, next, mode)
	if err != nil {
		return response{Error: err.Error()}
	}
	if t.settings.Effort != "" {
		observed, err := s.applyEffort(ctx, next, t.settings.Model, t.settings.Effort, permission)
		if err != nil {
			return response{Error: err.Error()}
		}
		if !sameEffort(observed.Effort, t.settings.Effort) {
			return response{Error: "Cannot restore original effort. No prompt sent."}
		}
	}
	// Loading an Agent to verify settings may reconcile native history.
	// Check the refreshed input again before consuming the old handle.
	var current turnBoundary
	checked := s.readTurn(ctx, old, t, false, &current)
	confirmed, ok := checked.Result.(taskResult)
	if !ok || checked.Error != "" || current.busy || current.id == "" || confirmed.State != last.State || current.id != boundary.id {
		return response{Error: "Child history changed during setup. Check status. No prompt sent."}
	}
	prompt := r.Prompt
	if r.Args[0] == "retry" {
		prompt = resumeInstruction
	}
	next.digest = sha256.Sum256([]byte(strings.TrimSpace(prompt)))
	next.state = "submitted"
	next.created = time.Now()
	next.expiry = next.created.Add(taskLifetime)
	id := device.Random()
	if err := s.replaceTask(ctx, old, id, next); err != nil {
		return response{Error: "Cannot reserve continuation. No prompt sent."}
	}
	s.mu.Lock()
	if _, ok := s.tasks[old]; !ok || s.quitting || ctx.Err() != nil || s.delegation == nil {
		s.mu.Unlock()
		_, _ = s.db.ExecContext(s.life, "DELETE FROM delegation_tasks WHERE id=?", id)
		return response{Error: "Continuation cancelled before submission."}
	}
	delete(s.tasks, old)
	s.tasks[id] = next
	s.signalLocked()
	s.mu.Unlock()
	result := taskResult{ID: id, State: next.state, Notification: "wait", Model: next.settings.Model, Effort: next.settings.Effort, ParentPermission: mode, Permission: permission}
	return s.submit(ctx, next, result, prompt, true, "")
}

// Consume the previous handle and persist the new turn boundary before sending.
// An unknown write outcome can only resume observation, never another send.
func (s *Server) replaceTask(ctx context.Context, old, id string, t task) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "DELETE FROM delegation_tasks WHERE id=? AND created>?", old, time.Now().Add(-taskLifetime).UnixMilli())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("task unavailable")
	}
	if err := insertTask(ctx, tx, id, t); err != nil {
		return err
	}
	if t.node != nil {
		meta, err := json.Marshal(t.node)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO delegation_nodes(task,metadata) VALUES(?,?)", id, meta); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO delegation_continuations(task,previous_turn) VALUES(?,?)", id, t.previousTurn); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO delegation_settings(task,model,effort) VALUES(?,?,?)", id, t.settings.Model, t.settings.Effort); err != nil {
		return err
	}
	if t.settings.ModelName != "" {
		if _, err = tx.ExecContext(ctx, "INSERT INTO delegation_model_names(task,name) VALUES(?,?)", id, t.settings.ModelName); err != nil {
			return err
		}
	}
	return tx.Commit()
}
