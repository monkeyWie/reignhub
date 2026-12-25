package agentcli

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Link is local controller metadata. Never include task text or answers here.
type Link struct {
	Workflow      string   `json:"workflow,omitempty"`
	Node          string   `json:"node,omitempty"`
	DependsOn     []string `json:"dependsOn,omitempty"`
	Title         string   `json:"title,omitempty"`
	Order         int      `json:"order,omitempty"`
	ProfileName   string   `json:"profileName,omitempty"`
	Model         string   `json:"model,omitempty"`
	ModelName     string   `json:"modelName,omitempty"`
	Effort        string   `json:"effort,omitempty"`
	ID            string   `json:"id"`
	Target        string   `json:"target"`
	Agent         string   `json:"agent"`
	Session       string   `json:"session"`
	ParentAgent   string   `json:"parentAgent"`
	ParentSession string   `json:"parentSession"`
	ParentTurn    string   `json:"parentTurn"`
	State         string   `json:"state"`
	Active        bool     `json:"active"`
	Created       int64    `json:"created"`
}

// Snapshot is the complete Agent activity of this controller: Agent Swarm
// links and Device Link operations. Links are empty while Agent Swarm is off.
type Snapshot struct {
	History    string      `json:"history"`
	Heartbeat  bool        `json:"heartbeat,omitempty"`
	Revision   string      `json:"revision"`
	Links      []Link      `json:"links"`
	Operations []Operation `json:"operations"`
}

func (s *Server) signalLocked() {
	s.revision = device.Random()
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Server) removeLocked(id string) {
	if _, ok := s.tasks[id]; ok {
		delete(s.tasks, id)
		s.signalLocked()
	}
}

func (s *Server) update(id, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tasks[id]; ok && t.state != state {
		t.state = state
		s.tasks[id] = t
		s.signalLocked()
	}
}

// RunningParents projects only local parent IDs to the host directory.
// The task handles, child identities and results stay on the controller.
func (s *Server) RunningParents(agent string) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	running := make(map[string]bool)
	for _, t := range s.tasks {
		if t.parent.agent == agent && t.parent.session != "" && active(t.state) {
			running[t.parent.session] = true
		}
	}
	return running
}

// Watch returns immediately on first attachment, then sleeps until a change.
func (s *Server) Watch(ctx context.Context, revision string) (Snapshot, error) {
	return s.watch(ctx, revision, false)
}

// WatchLocal includes the resolved path for revealing a downloaded file.
// Only the in-process bridge can request it.
func (s *Server) WatchLocal(ctx context.Context, revision string) (Snapshot, error) {
	return s.watch(ctx, revision, true)
}

func (s *Server) watch(ctx context.Context, revision string, local bool) (Snapshot, error) {
	s.mu.Lock()
	if revision == s.revision {
		changed := s.changed
		s.mu.Unlock()
		// Renew a remote read before its 30s transport silence budget.
		var heartbeat <-chan time.Time
		if !local {
			timer := time.NewTimer(20 * time.Second)
			defer timer.Stop()
			heartbeat = timer.C
		}
		select {
		case <-heartbeat:
			return Snapshot{Revision: revision, Heartbeat: true}, nil
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-s.life.Done():
			return Snapshot{}, s.life.Err()
		case <-changed:
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	out := Snapshot{History: s.historyRevision, Revision: s.revision, Links: []Link{}, Operations: s.operationsLocked(local)}
	for id, t := range s.tasks {
		if t.session == "" && t.node == nil {
			continue
		}
		link := Link{
			ProfileName: t.profileName,
			ID:          id, Target: t.target, Agent: t.agent, Session: t.session, ParentAgent: t.parent.agent, ParentSession: t.parent.session, ParentTurn: t.parent.turn,
			State: t.state, Active: active(t.state), Created: t.created.UnixMilli(), Model: t.settings.Model, ModelName: t.settings.ModelName, Effort: t.settings.Effort,
		}
		if n := t.node; n != nil {
			link.Workflow, link.Node, link.Title, link.Order, link.DependsOn = n.Workflow, n.Key, n.Title, n.Order, slices.Clone(n.DependsOn)
		}
		out.Links = append(out.Links, link)
	}
	slices.SortFunc(out.Links, func(a, b Link) int {
		return cmp.Or(cmp.Compare(a.Created, b.Created), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func active(state string) bool {
	switch state {
	case "queued", "preparing", "inProgress", "running", "waiting", "submitted", "unconfirmed", "stopping", "needsApproval", "reconnecting":
		return true
	}
	return false
}

// Include reservations before a child session exists. No task or conversation
// identifiers leave the controller.
type activity struct {
	Running int `json:"running"`
	Waiters int `json:"waiters"`
}

func (s *Server) activityLocked() activity {
	a := activity{Waiters: len(s.waiters), Running: s.directCount}
	for _, t := range s.tasks {
		if active(t.state) {
			a.Running++
		}
	}
	return a
}

// PrepareQuit closes admission atomically with an idle check. A busy server
// stays fully operational while the user decides whether to quit.
func (s *Server) PrepareQuit() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activityLocked() != (activity{}) {
		return false
	}
	s.quitting = true
	return true
}

func (s *Server) wait(ctx context.Context, id string) response {
	for {
		s.mu.Lock()
		t, ok := s.tasks[id]
		changed := s.changed
		s.mu.Unlock()
		if !ok || time.Now().After(t.expiry) {
			return response{Error: "Unknown or expired task"}
		}
		if !active(t.state) || t.state == "needsApproval" {
			read, cancel := context.WithTimeout(ctx, timeout)
			reply := s.inspect(read, id, false)
			cancel()
			if r, ok := reply.Result.(taskResult); !ok || !active(r.State) || r.State == "needsApproval" {
				return reply
			}
			if !active(t.state) {
				// A terminal link has no monitor. Only resume waiting if
				// this task was actually recovered during the read.
				s.mu.Lock()
				current, present := s.tasks[id]
				s.mu.Unlock()
				if !present || current.state == t.state {
					return taskReadError(id, "Cannot confirm the final task state. Check the original task in ReignHub. Do not resubmit.")
				}
				continue
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return response{Error: "Wait cancelled."}
		}
	}
}

// follow takes the cursor before reading state so even an immediate completion
// is visible. Heartbeats only renew the blocking watch, never read history.
func (s *Server) follow(ctx context.Context, target, agent, session string, reconcile func(context.Context, bool) (done, retry bool), onDisconnect func()) {
	r := control.Request{Method: "watch", Provider: agent, Session: session, Lifecycle: true, Probe: true}
	first := true
	terminal := false
	delay := time.Second
	for ctx.Err() == nil {
		var batch provider.StreamBatch
		read, cancel := context.WithTimeout(ctx, timeout)
		err := s.call(read, target, r, &batch)
		cancel()
		if ctx.Err() != nil {
			return
		}
		retry := false
		if first || err == nil && (r.Probe || batch.Reset || len(batch.Events) > 0) {
			first = false
			for _, e := range batch.Events {
				if e.Kind == "turn" && e.SessionID == session && e.Status != "" && !active(e.Status) {
					terminal = true
				}
			}
			read, cancel = context.WithTimeout(ctx, timeout)
			var done bool
			done, retry = reconcile(read, terminal)
			cancel()
			if done {
				return
			}
		}
		if !retry && err == nil && batch.Epoch != "" && (r.Probe || batch.Reset || batch.Heartbeat || batch.Cursor > r.After) {
			r.Probe = false
			r.Epoch, r.After = batch.Epoch, batch.Cursor
			delay = time.Second
			continue
		}
		onDisconnect()
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
		r.Probe = true
	}
}

func (s *Server) expireTask(parent context.Context, id string, expiry time.Time) context.Context {
	ctx, stop := context.WithDeadline(parent, expiry)
	context.AfterFunc(ctx, func() {
		defer stop()
		if ctx.Err() == context.DeadlineExceeded {
			_, _ = s.db.ExecContext(s.life, "DELETE FROM delegation_tasks WHERE id=?", id)
		}
		s.mu.Lock()
		s.removeLocked(id)
		s.mu.Unlock()
	})

	return ctx
}

func (s *Server) monitor(id string, t task) {
	s.mu.Lock()
	parent := s.delegation
	_, present := s.tasks[id]
	s.mu.Unlock()
	if parent == nil || !present {
		return
	}
	ctx := s.expireTask(parent, id, t.expiry)
	if active(t.state) {
		s.followTask(ctx, id, t)
	}
}

// A fresh, fully matched single turn can disprove a previous takeover.
// Claim recovery once even when status and multiple waiters race.
func (s *Server) recoverChanged(ctx context.Context, id, state string) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	parent := s.delegation
	if !ok || t.state != "changed" || parent == nil || s.quitting {
		s.mu.Unlock()
		return
	}
	t.state = "reconnecting"
	s.tasks[id] = t
	s.signalLocked()
	s.mu.Unlock()

	if s.checkpoint(ctx, id, state) == nil {
		s.update(id, state)
		if !active(state) {
			return
		}
	}
	// The original expiry cleanup still owns the task.
	go func() {
		watch, cancel := context.WithDeadline(parent, t.expiry)
		defer cancel()
		s.followTask(watch, id, t)
	}()
}

func (s *Server) followTask(ctx context.Context, id string, t task) {
	observed := false
	s.follow(ctx, t.target, t.agent, t.session, func(read context.Context, terminal bool) (bool, bool) {
		reply := s.readTask(read, id, t, false)
		result, ok := reply.Result.(taskResult)
		// A completion event can precede the final transcript. Reuse the
		// read recovery path instead of waiting for a second completion.
		if !ok || terminal && active(result.State) && result.State != "needsApproval" {
			return false, true
		}
		if t.parent.session != "" && result.State != "changed" && result.State != "unconfirmed" {
			settings := sessionSettings{Model: result.Model, ModelName: t.settings.ModelName, Effort: result.Effort}
			if settings.Model != t.settings.Model {
				settings.ModelName = ""
			}
			// Read once on the first verified turn and once at completion.
			// Never inspect a later turn or poll the child while it works.
			if !observed || !active(result.State) {
				observed = true
				probe, cancel := context.WithTimeout(read, 2*time.Second)
				c, err := s.sessionControls(probe, t, settings.Model)
				cancel()
				if err == nil {
					if c.model.Selected != "" && settings.Model == "" {
						settings.Model = c.model.Selected
					}
					if name := modelDisplayName(c.model, settings.Model); name != "" {
						settings.ModelName = name
					}
					if level := observedEffort(c.effort); level != "" && (c.model.Selected == "" || c.model.Selected == settings.Model) {
						settings.Effort = level
					}
				}
			}
			if settings != t.settings {
				s.rememberSettings(read, id, settings)
				t.settings = settings
			}
		}
		if active(result.State) {
			s.update(id, result.State)
			return false, false
		}
		if err := s.checkpoint(read, id, result.State); err != nil {
			return false, true
		}
		s.update(id, result.State)
		return true, false
	}, func() { s.update(id, "reconnecting") })
}
