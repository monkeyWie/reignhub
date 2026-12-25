package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

const taskLifetime = 24 * time.Hour

type task struct {
	node                   *nodeMeta
	problem                string
	profileName            string
	previousTurn           string
	settings               sessionSettings
	parent                 origin
	state                  string
	created                time.Time
	target, agent, session string
	digest                 [32]byte
	expiry                 time.Time
}
type taskResult struct {
	Problem          string                  `json:"problem,omitempty"`
	RequestedEffort  string                  `json:"requestedEffort,omitempty"`
	Effort           string                  `json:"effort,omitempty"`
	EffortFallback   bool                    `json:"effortFallback,omitempty"`
	Model            string                  `json:"model,omitempty"`
	ID               string                  `json:"task"`
	State            string                  `json:"state"`
	Notification     string                  `json:"notification,omitempty"`
	ParentPermission provider.PermissionMode `json:"parentPermission,omitempty"`
	Permission       provider.PermissionMode `json:"inheritedPermission,omitempty"`
	Answer           string                  `json:"answer,omitempty"`
	Attachments      []provider.Attachment   `json:"attachments,omitempty"`
}
type choice struct {
	Efforts  []string `json:"efforts,omitempty"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Platform string   `json:"platform,omitempty"`
}

func (s *Server) call(ctx context.Context, target string, r control.Request, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Fresh = true
	if !control.ReadOnly(r.Method) {
		r.ID = "delegate/" + device.Random()
	}
	v, e := s.hub.Call(ctx, target, r)
	if e != nil || out == nil {
		return e
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, out)
}

func (s *Server) dispatch(ctx context.Context, r request) response {
	a := r.Args
	failed := response{Error: "Cannot reach this target. Check its connection and Agent in ReignHub."}
	switch a[0] {
	case "discover":
		return s.discover(ctx)
	case "plan":
		return s.plan(ctx, r)
	case "run":
		if a[1] == "--profile" {
			return s.quickRun(ctx, r)
		}
	case "activity":
		s.mu.Lock()
		defer s.mu.Unlock()
		return response{Result: s.activityLocked()}
	case "devices":
		rows, err := s.hub.List()
		if err != nil {
			return failed
		}
		devices := []choice{}
		for _, row := range rows {
			if row["connected"] != true {
				continue
			}
			id, _ := row["id"].(string)
			name, _ := row["name"].(string)
			platform, _ := row["platform"].(string)
			devices = append(devices, choice{ID: id, Name: name, Platform: platform})
		}
		return response{Result: devices}
	case "retry", "followup":
		return s.continueTask(ctx, r)
	case "status", "cancel":
		return s.inspect(ctx, a[1], a[0] == "cancel")
	}
	var agents []provider.Status
	if s.call(ctx, a[1], control.Request{Method: "providers"}, &agents) != nil {
		return failed
	}
	choices := []choice{}
	var destination *provider.Status
	for _, agent := range agents {
		caps := agent.Capabilities
		if !agent.Enabled || !agent.Ready() || !caps.Create || !caps.Send {
			continue
		}
		choices = append(choices, choice{ID: agent.ID, Name: agent.Name})
		if len(a) > 2 && agent.ID == a[2] {
			destination = &agent
		}
	}
	if a[0] == "agents" {
		return response{Result: choices}
	}
	if destination == nil {
		return failed
	}
	if a[0] == "models" {
		models, err := s.models(ctx, a[1], a[2], "", "")
		if err != nil {
			return response{Error: err.Error()}
		}
		options := make([]choice, 0, len(models))
		for _, m := range models {
			if m.ID != "" {
				option := choice{ID: m.ID, Name: m.DisplayName()}
				if m.Effort != nil {
					for _, level := range m.Effort.Choices {
						if level.ID != "" {
							option.Efforts = append(option.Efforts, level.ID)
						}
					}
				}
				options = append(options, option)
			}
		}
		return response{Result: options}
	}
	if a[0] == "match" {
		return s.match(ctx, r)
	}
	if a[0] == "run" && isWorkspaceSelector(a[3]) {
		return s.start(ctx, a[1], a[2], provider.CreateOptions{}, r)
	}
	var projects []provider.Project
	if destination.Capabilities.ProjectCreate && destination.Capabilities.ProjectList {
		if s.call(ctx, a[1], control.Request{Method: "projects", Provider: a[2]}, &projects) != nil {
			return failed
		}
	}
	choices = []choice{
		{ID: currentProject, Name: "Current workspace (remote requires one exact Git match)"},
		{ID: deviceWorkspace, Name: "Device verification independent of project code"},
	}
	for _, p := range projects {
		if p.ID == "" || isWorkspaceSelector(p.ID) {
			continue
		}
		choices = append(choices, choice{ID: p.ID, Name: p.Name})
		if a[0] == "run" && p.ID == a[3] {
			return s.start(ctx, a[1], a[2], provider.CreateOptions{ProjectID: p.ID, CWD: p.Root}, r)
		}
	}
	if a[0] == "projects" {
		return response{Result: choices}
	}
	return response{Error: "Select a registered project from agent projects."}
}

func (s *Server) start(ctx context.Context, target, agent string, options provider.CreateOptions, r request) response {
	opts, valid := delegation.ParseRun(r.Args)
	if !valid {
		return response{Error: "Invalid run options. See ReignHub agent --help."}
	}
	parent, source := s.parent(ctx, r)
	var parentMode provider.PermissionMode
	if r.Origin != "" || r.Thread != "" || isWorkspaceSelector(r.Args[3]) || opts.Profile != "" {
		if parent.session == "" {
			return response{Error: "Cannot verify the originating Agent session. No task created. Run ReignHub directly in the active session using the literal device, Agent and project IDs."}
		}
		var err error
		parentMode, err = s.parentPermission(ctx, parent)
		if err != nil {
			return response{Error: err.Error()}
		}
	}
	return s.startVerified(ctx, target, agent, options, r, parent, source, parentMode)
}

func (s *Server) startVerified(ctx context.Context, target, agent string, options provider.CreateOptions, r request, parent origin, source provider.Session, parentMode provider.PermissionMode) response {
	if source.Delegated {
		return response{Error: "A delegated session cannot start another child."}
	}
	return s.startChild(ctx, target, agent, options, r, parent, source, parentMode, "")
}

func (s *Server) startChild(ctx context.Context, target, agent string, options provider.CreateOptions, r request, parent origin, source provider.Session, parentMode provider.PermissionMode, id string) response {
	prompt := r.Prompt
	opts, ok := delegation.ParseRun(r.Args)
	if !ok {
		return response{Error: "Invalid Agent options."}
	}
	var profileName, childProfile string
	digest := sha256.Sum256([]byte(strings.TrimSpace(prompt)))
	if opts.Profile != "" {
		p, expected, err := s.resolveProfile(ctx, opts.Profile, prompt)
		if err != nil || p.Device != target || p.Agent != agent {
			return response{Error: "Cannot verify the selected profile for this device and Agent. Select it again in ReignHub. No task created."}
		}
		profileName, opts.Model, opts.Effort = p.Name, p.Model, p.Effort
		digest = expected
		if local, owner, _ := swarm.SplitRoute(opts.Profile); owner != "" {
			childProfile = local
		}
		if p.Role != "" {
			// Match the same input that the child sees. Keep role text off
			// the command line, parent link and task database.
			prompt = p.Prompt(prompt)
			if len(prompt) > promptLimit {
				return response{Error: "The task and profile instructions exceed 64 KiB. Shorten the task. No task created."}
			}
		}
	}
	now := time.Now()
	s.mu.Lock()
	if s.quitting || s.delegation == nil || ctx.Err() != nil || s.life.Err() != nil {
		s.mu.Unlock()
		return response{Error: "ReignHub is shutting down. No task created."}
	}
	var t task
	if id == "" {
		if !s.canReserveLocked(map[string]int{target: 1}) {
			s.mu.Unlock()
			return response{Error: "Agent Swarm task limit reached."}
		}
		id = device.Random()
		t = task{parent: parent, created: now, target: target, agent: agent, profileName: profileName, expiry: now.Add(taskLifetime)}
	} else {
		t, ok = s.tasks[id]
		if !ok || t.node == nil || t.state != "preparing" {
			s.mu.Unlock()
			return response{Error: "Workflow node is no longer reserved."}
		}
	}
	t.digest = digest
	if t.node == nil {
		t.state = "submitted"
		s.tasks[id] = t
	}
	s.mu.Unlock()
	abort := func(message string) response {
		if t.node == nil {
			s.mu.Lock()
			s.removeLocked(id)
			s.mu.Unlock()
		}
		return response{Error: message}
	}
	create, err := s.delegationCreate(ctx, target, agent, r.Args[3], parent.agent, source, options)
	if err != nil {
		return abort(err.Error())
	}
	var model, modelName string
	if opts.Model != "" {
		models, err := s.models(ctx, target, agent, create.Options.CWD, "")
		if err != nil {
			return abort(err.Error())
		}
		model, err = resolveModel(models, opts.Model)
		if opts.Profile != "" && model != opts.Model {
			return abort("The selected profile's model is unavailable. Check the profile in Settings → Agent Swarm. No task created.")
		}
		if err != nil {
			return abort(err.Error())
		}
		for _, m := range models {
			if m.ID == model {
				if name := m.DisplayName(); name != "" && name != model {
					modelName = name
				}
				break
			}
		}
		// Matched checkouts resolve their paths on the host. Their first
		// turn carries the same explicit model as all other workspace types.
		if create.Method == "create" {
			create.Options.Model = model
		}
	}
	create.Delegated = parent.session != ""
	var session provider.Session
	if err := s.call(ctx, target, create, &session); err != nil || session.ID == "" {
		return abort(creationFailure(err))
	}
	t.session = session.ID
	result := taskResult{ID: id, State: "submitted", Notification: "wait", ParentPermission: parentMode, Model: model}
	setup := parent.session != "" || model != "" || opts.Effort != ""
	if setup {
		if parent.agent == agent && target == control.LocalTarget && t.session == parent.session {
			return abort("Target returned the originating conversation. No prompt sent.")
		}
		// Record the child before setup. A restart during permission negotiation
		// must preserve sidebar placement without following an empty session.
		t.state = "unsent"
	}
	if err := s.recordSession(ctx, id, t); err != nil {
		return abort("Could not save the Agent Swarm task in ReignHub. No prompt sent.")
	}
	if setup {
		t.state = "preparing"
	}
	s.mu.Lock()
	if _, ok := s.tasks[id]; !ok {
		s.mu.Unlock()
		_, _ = s.db.ExecContext(s.life, "DELETE FROM delegation_tasks WHERE id=?", id)
		return response{Error: "Agent Swarm was disabled. No prompt sent."}
	}
	s.tasks[id] = t
	s.signalLocked()
	s.mu.Unlock()
	if setup {
		if parent.session != "" {
			result.Permission, err = s.inheritPermission(ctx, t, parentMode)
		}
		if err == nil && model != "" {
			err = s.checkSessionModel(ctx, t, model)
		}
		if err == nil && opts.Effort != "" {
			result.RequestedEffort = opts.Effort
			t.settings, err = s.applyEffort(ctx, t, model, opts.Effort, result.Permission)
			if t.settings.Model == "" && (model == "" || session.Model == model) {
				t.settings.Model = session.Model
			}
			if t.settings.ModelName == "" && t.settings.Model == model {
				t.settings.ModelName = modelName
			}
			result.Effort = t.settings.Effort
			result.EffortFallback = opts.Profile == "" && !sameEffort(opts.Effort, result.Effort)
		} else if err == nil && model != "" {
			t.settings.Model, t.settings.ModelName = model, modelName
		}
		if err == nil && s.checkpoint(ctx, id, "submitted") != nil {
			err = errors.New("Could not save the Agent Swarm task in ReignHub. No prompt sent.")
		}
		if err != nil {
			if t.node == nil {
				t.state = "unsent"
				s.update(id, t.state)
				go s.monitor(id, t)
			}
			return response{Error: err.Error()}
		}
		t.state = "submitted"
		s.rememberSettings(ctx, id, t.settings)
		s.update(id, t.state)
	}
	return s.submit(ctx, t, result, prompt, create.Delegated, childProfile)
}
func (s *Server) submit(ctx context.Context, t task, result taskResult, prompt string, delegated bool, childProfile string) response {
	id := result.ID
	var problem string
	if s.call(ctx, t.target, control.Request{Method: "send", ChildProfile: childProfile, Delegated: delegated, Session: t.session, Provider: t.agent, Text: prompt, Model: result.Model, Turn: t.previousTurn}, nil) != nil {
		result.State = "unconfirmed"
		s.update(id, result.State)
		problem = "Submission not confirmed. Check status. Do not resend."
	}
	if t.node != nil && t.previousTurn == "" {
		// schedule owns the expiry timer from admission through completion.
		s.mu.Lock()
		life := s.delegation
		_, present := s.tasks[id]
		s.mu.Unlock()
		if life != nil && present {
			go func() {
				watch, stop := context.WithDeadline(life, t.expiry)
				defer stop()
				s.followTask(watch, id, t)
			}()
		}
	} else {
		go s.monitor(id, t)
	}
	return response{Result: result, Error: problem}
}

func (s *Server) inspect(ctx context.Context, id string, cancel bool) response {
	s.mu.Lock()
	t, ok := s.tasks[id]
	s.mu.Unlock()
	if ok && t.node != nil && time.Now().Before(t.expiry) && (t.session == "" || t.state == "preparing" || t.state == "unsent") {
		return s.inspectNode(ctx, id, t, cancel)
	}
	if !ok || t.session == "" || time.Now().After(t.expiry) {
		return response{Error: "Unknown or expired task"}
	}
	reply := s.readTask(ctx, id, t, cancel)
	result, verified := reply.Result.(taskResult)
	if !cancel && t.state == "changed" && verified && reply.Error == "" && result.State != "unconfirmed" {
		s.recoverChanged(ctx, id, result.State)
	}
	return reply
}

func (s *Server) readTask(ctx context.Context, id string, t task, cancel bool) response {
	return s.readTurn(ctx, id, t, cancel, nil)
}

type turnBoundary struct {
	id   string
	busy bool
}

func (s *Server) readTurn(ctx context.Context, id string, t task, cancel bool, boundary *turnBoundary) response {
	if t.state == "unsent" || t.state == "preparing" {
		return response{Error: "No prompt sent for this task."}
	}
	req := control.Request{Method: "transcript", Provider: t.agent, Session: t.session, RecentTurns: 2, HistoryItems: 100}
	var snapshot provider.Transcript
	if s.call(ctx, t.target, req, &snapshot) != nil {
		return response{Error: "Cannot read this task. Check the connection."}
	}
	if len(snapshot.Turns) == 0 {
		return response{Result: taskResult{ID: id, State: "unconfirmed"}}
	}
	// A long turn may span several pages. A continuation must also prove
	// that its immediate predecessor is the last verified delegated turn.
	if t.previousTurn != "" && snapshot.Turns[len(snapshot.Turns)-1].ID == t.previousTurn {
		return response{Result: taskResult{ID: id, State: "unconfirmed"}}
	}
	for pages := 1; pages < 10 && len(snapshot.Turns) == 1 && snapshot.NextCursor != "" && (snapshot.PartialTurn == snapshot.Turns[0].ID || t.previousTurn != ""); pages++ {
		var previous provider.Transcript
		req.Cursor, req.RecentTurns = snapshot.NextCursor, 0
		if s.call(ctx, t.target, req, &previous) != nil {
			return response{Error: "Cannot read this task. Check the connection."}
		}
		n := len(previous.Turns)
		if n == 0 || previous.Session.ID != "" && previous.Session.ID != t.session || previous.NextCursor == req.Cursor {
			break
		}
		if snapshot.PartialTurn != "" {
			if previous.Turns[n-1].ID != snapshot.PartialTurn {
				break
			}
			snapshot.Turns[0].Items = append(previous.Turns[n-1].Items, snapshot.Turns[0].Items...)
			previous.Turns = previous.Turns[:n-1]
		}
		snapshot.Turns = append(previous.Turns, snapshot.Turns...)
		snapshot.PartialTurn, snapshot.NextCursor = previous.PartialTurn, previous.NextCursor
	}
	turn, err := t.match(snapshot)
	if errors.Is(err, errInputPending) {
		// A turn can be visible before its first user item. Keep the
		// subscription, but grant no access to its output or interrupt.
		if state := snapshot.Turns[len(snapshot.Turns)-1].Status; state != "" && !active(state) {
			// A completed turn may have no more lifecycle events. Treat its
			// missing input as a failed read so the monitor can reconnect.
			return response{Error: "Cannot verify the final task input yet. Use the original task ID. Do not resubmit."}
		}
		return response{Result: taskResult{ID: id, State: "unconfirmed"}}
	}
	if err != nil {
		return response{Result: taskResult{ID: id, State: "changed"}, Error: err.Error()}
	}
	if boundary != nil {
		boundary.id = turn.ID
		boundary.busy = snapshot.Session.ID != t.session || snapshot.Session.ActiveTurnID != "" || snapshot.Queue != nil && (snapshot.Queue.State != "ready" || len(snapshot.Queue.Messages) > 0)
	}
	result := taskResult{ID: id, State: turn.Status, Model: snapshot.Session.Model, Effort: t.settings.Effort}
	if result.Model == "" {
		result.Model = t.settings.Model
	} else if result.Model != t.settings.Model {
		result.Effort = ""
	}
	if active(turn.Status) && snapshot.Session.Status == "interrupted" && snapshot.Session.ActiveTurnID == "" {
		// A host restart can leave an older in-progress turn in history.
		result.State = "interrupted"
		return response{Result: result}
	}
	switch turn.Status {
	case "completed":
		result.Attachments = taskOutputs(turn)
		for _, item := range turn.Items {
			if item.Role == "assistant" && item.Type == "agentMessage" && item.Text != "" {
				result.Answer = item.Text
			}
		}
		if t.agent == "antigravity" && strings.TrimSpace(result.Answer) == "⚠ There was a network issue connecting to the server, please try again." {
			result.State = "failed"
		}
	case "inProgress", "running", "waiting":
		if cancel {
			req = control.Request{Method: "interrupt", Provider: t.agent, Session: t.session, Turn: turn.ID}
			if s.call(ctx, t.target, req, nil) != nil {
				return response{Error: "Stop not confirmed. Check the task in ReignHub."}
			}
			result.State = "stopping"
		} else {
			req = control.Request{Method: "approvals", Provider: t.agent, Session: t.session}
			var approvals []provider.Approval
			if s.call(ctx, t.target, req, &approvals) == nil && len(approvals) > 0 {
				result.State = "needsApproval"
			}
		}
	}
	return response{Result: result}
}

var errInputPending = errors.New("task input not yet available")

// A task handle must never grant access to a later exchange in the same chat.
func (t task) match(snapshot provider.Transcript) (provider.Turn, error) {
	if t.previousTurn != "" {
		n := len(snapshot.Turns)
		if n < 2 || snapshot.Turns[n-2].ID != t.previousTurn || snapshot.Turns[n-1].ID == t.previousTurn || snapshot.PartialTurn == snapshot.Turns[n-1].ID {
			return provider.Turn{}, errors.New("The conversation changed. Inspect it in ReignHub.")
		}
		snapshot.Turns = snapshot.Turns[n-1:]
		snapshot.NextCursor, snapshot.PartialTurn = "", ""
	}
	if len(snapshot.Turns) != 1 || snapshot.NextCursor != "" || snapshot.PartialTurn != "" || (snapshot.Session.ID != "" && snapshot.Session.ID != t.session) {
		return provider.Turn{}, errors.New("The conversation changed. Inspect it in ReignHub.")
	}
	turn := snapshot.Turns[0]
	var input string
	users := 0
	for _, item := range turn.Items {
		if item.Role == "user" {
			users++
			input = strings.TrimSpace(item.Text)
		}
	}
	if users > 1 || input != "" && sha256.Sum256([]byte(input)) != t.digest {
		return provider.Turn{}, errors.New("Task input changed. Inspect it in ReignHub.")
	}
	if input == "" || turn.ID == "" || turn.Status == "" {
		return provider.Turn{}, errInputPending
	}
	return turn, nil
}

// Resolve a qualified reference only through this desktop's own pairing.
// The owner applies its role on the first delegated send.
func (s *Server) resolveProfile(ctx context.Context, ref, prompt string) (swarm.Profile, [32]byte, error) {
	local, owner, ok := swarm.SplitRoute(ref)
	if !ok {
		return swarm.Profile{}, [32]byte{}, swarm.ErrInvalid
	}
	if owner == "" {
		p, err := swarm.Resolve(ctx, s.db, local)
		return p, sha256.Sum256([]byte(strings.TrimSpace(p.Prompt(prompt)))), err
	}
	peer, check, err := control.CheckPeerProfile(ctx, s.hub, ref, prompt)
	if err != nil {
		return swarm.Profile{}, [32]byte{}, err
	}
	t := check.Target
	return swarm.Profile{Device: peer, Agent: t.Agent, Name: t.Name, Model: t.Model, Effort: t.Effort}, check.Digest, nil
}
