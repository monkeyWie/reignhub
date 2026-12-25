package agentcli

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Commit the link before the first send. Restart can only read the existing
// session, never repeat a submission whose outcome is unknown.
func (s *Server) saveTask(ctx context.Context, id string, t task) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertTask(ctx, tx, id, t); err != nil {
		return err
	}
	return tx.Commit()
}

func insertTask(ctx context.Context, tx *sql.Tx, id string, t task) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO delegation_tasks
		(id,env,agent,session,parent_agent,parent_session,parent_turn,digest,created,state,delivery)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, id, t.target, t.agent, t.session, t.parent.agent,
		t.parent.session, t.parent.turn, t.digest[:], t.created.UnixMilli(), t.state, "wait")
	// Keep the submitted name even after the profile is edited or removed.
	if err == nil && t.profileName != "" {
		_, err = tx.ExecContext(ctx, "INSERT INTO delegation_profile_names(task,name) VALUES(?,?)", id, t.profileName)
	}
	return err
}

func (s *Server) restore() error {
	ctx, cancel := context.WithTimeout(s.life, 5*time.Second)
	defer cancel()
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM delegation_tasks WHERE created<=?", now.Add(-taskLifetime).UnixMilli()); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE delegation_tasks SET state='unsent' WHERE state='preparing' AND id IN (SELECT task FROM delegation_nodes)`); err != nil {
		return err
	}
	var queued []reservation
	rows, err := s.db.QueryContext(ctx, `SELECT id,env,agent,session,parent_agent,parent_session,parent_turn,
		digest,created,state,COALESCE(model,''),COALESCE(delegation_model_names.name,''),COALESCE(effort,''),COALESCE(previous_turn,''),COALESCE(delegation_profile_names.name,''),delegation_nodes.metadata,delegation_nodes.pending,COALESCE(delegation_nodes.problem,'')
		FROM delegation_tasks
		LEFT JOIN delegation_settings ON delegation_settings.task=id
		LEFT JOIN delegation_model_names ON delegation_model_names.task=id
		LEFT JOIN delegation_continuations ON delegation_continuations.task=id
		LEFT JOIN delegation_profile_names ON delegation_profile_names.task=id
		LEFT JOIN delegation_nodes ON delegation_nodes.task=id
 ORDER BY created DESC LIMIT 256`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t task
		var id string
		var ms int64
		var digest, metadata, pending []byte
		if err := rows.Scan(&id, &t.target, &t.agent, &t.session, &t.parent.agent, &t.parent.session, &t.parent.turn,
			&digest, &ms, &t.state, &t.settings.Model, &t.settings.ModelName, &t.settings.Effort, &t.previousTurn, &t.profileName, &metadata, &pending, &t.problem); err != nil {
			return err
		}
		t.created = time.UnixMilli(ms)
		t.expiry = t.created.Add(taskLifetime)
		// A restored handle must have the same shape as a new task ID.
		key, err := hex.DecodeString(id)
		if err != nil || len(key) != 32 || len(digest) != len(t.digest) || t.created.After(now) || t.session == "" && metadata == nil {
			continue
		}
		copy(t.digest[:], digest)
		if metadata != nil {
			var n nodeMeta
			if err := json.Unmarshal(metadata, &n); err != nil {
				return err
			}
			t.node = &n
		}
		if t.state == "queued" && t.node != nil {
			var p pendingNode
			if err := json.Unmarshal(pending, &p); err != nil {
				return err
			}
			if len(p.Args) < 4 || p.Args[1] != t.target || p.Args[2] != t.agent || !(request{Args: p.Args, Prompt: p.Prompt}).valid() {
				return errors.New("invalid pending node")
			}
			queued = append(queued, reservation{id, t, p})
		} else if active(t.state) {
			t.state = "reconnecting"
		}
		s.tasks[id] = t
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Observers can update the map as soon as they start.
	s.mu.Lock()
	for id, t := range s.tasks {
		if t.state != "queued" {
			go s.monitor(id, t)
		}
	}
	for _, j := range queued {
		go s.schedule(s.delegation, j, nil)
	}
	s.mu.Unlock()
	return nil
}

// Publish completion only after persisting it for a reconnecting waiter.
func (s *Server) checkpoint(ctx context.Context, id, state string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE delegation_tasks SET state=? WHERE id=?", state, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("delegation checkpoint unavailable")
	}
	return nil
}

// Display metadata is optional. A failed cache write must not resubmit or
// invalidate a task whose execution was already confirmed.
func (s *Server) rememberSettings(ctx context.Context, id string, v sessionSettings) {
	if v == (sessionSettings{}) {
		return
	}
	_, _ = s.db.ExecContext(ctx, `INSERT INTO delegation_settings(task,model,effort) VALUES(?,?,?)
	ON CONFLICT(task) DO UPDATE SET model=excluded.model, effort=excluded.effort`, id, v.Model, v.Effort)
	if v.ModelName != "" {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO delegation_model_names(task,name) VALUES(?,?)
		ON CONFLICT(task) DO UPDATE SET name=excluded.name`, id, v.ModelName)
	} else {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM delegation_model_names WHERE task=?", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tasks[id]; ok && t.settings != v {
		t.settings = v
		s.tasks[id] = t
		s.signalLocked()
	}
}
