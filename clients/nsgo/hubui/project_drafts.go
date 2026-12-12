package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
)

// This route belongs exclusively to the controller's draft store. Only a
// confirmed native ID can be used for session-scoped host operations.
const projectDraftProvider = "reignhub-draft"

type projectDraft struct {
	Title                                            string         `json:",omitempty"`
	History                                          *switchHistory `json:",omitempty"`
	ID, Target, Agent, Path, Model, Effort           string
	ProjectKey, ProjectName, ProjectID, ProjectAgent string
	ProjectRoots                                     []string
	NativeProjects                                   map[string]string `json:",omitempty"`
	CreatedAt                                        int64
	Creating                                         bool
}

func (d *projectDraft) key() string { return d.Target + "|" + projectDraftProvider + "|" + d.ID }

func (s *State) projectDraft(row Object) *projectDraft {
	if str(row, "providerId") != projectDraftProvider {
		return nil
	}
	d := s.projectDrafts[str(row, "id")]
	if d != nil && d.Target == str(row, "deviceId") {
		return d
	}
	return nil
}
func (s *State) sessionAgent(row Object) string {
	if d := s.projectDraft(row); d != nil {
		return d.Agent
	}
	return str(row, "providerId")
}
func (s *State) bindingProject() bool { return s.pendingSend() == "prepare" }

func (s *State) loadProjectDrafts() {
	s.projectDrafts = map[string]*projectDraft{}
	raw, ok := s.cx.Storage().GetItem("new-session-drafts")
	if ok {
		_ = json.Unmarshal([]byte(raw), &s.projectDrafts)
	}
	if s.projectDrafts == nil {
		s.projectDrafts = map[string]*projectDraft{}
	}
}
func (s *State) saveProjectDrafts() bool {
	raw, err := json.Marshal(s.projectDrafts)
	if err == nil {
		err = s.cx.Storage().SetItem("new-session-drafts", string(raw))
	}
	if err != nil {
		s.error = err.Error()
		s.changed()
		return false
	}
	return true
}
func (d *projectDraft) nativeProjectID() string {
	if len(d.NativeProjects) > 0 {
		return d.NativeProjects[d.Agent]
	}
	if d.ProjectAgent == d.Agent {
		return d.ProjectID
	}
	return ""
}

func (s *State) draftSummary(d *projectDraft) Object {
	row := Object{"deviceId": d.Target, "providerId": projectDraftProvider, "id": d.ID, "title": cmp.Or(d.Title, locales.For(s.cx).NewSession()), "cwd": d.Path, "createdAt": d.CreatedAt, "projectKey": d.ProjectKey, "project": Object{"name": d.ProjectName}}
	if d.ProjectID != "" && d.ProjectAgent != "" {
		row["projectAssigned"], row["draftAgent"] = true, d.ProjectAgent
		row["project"] = Object{"id": d.ProjectID, "name": d.ProjectName, "root": d.Path, "roots": d.ProjectRoots, "origin": Object{"provider": d.ProjectAgent, "id": d.ProjectID}}
		return row
	}
	if d.ProjectID != "" || len(d.NativeProjects) > 0 {
		if id := d.nativeProjectID(); id != "" {
			row["projectAssigned"], row["draftAgent"] = true, d.Agent
			row["project"] = Object{"id": id, "name": d.ProjectName, "roots": d.ProjectRoots}
		} else {
			delete(row, "project")
		}
	}
	return row
}
func (s *State) appendProjectDrafts(rows []Object) []Object {
	for _, id := range slices.Sorted(maps.Keys(s.projectDrafts)) {
		d := s.projectDrafts[id]
		if d != nil && slices.ContainsFunc(s.devices, func(host Object) bool { return str(host, "id") == d.Target }) {
			rows = append(rows, s.draftSummary(d))
		}
	}
	return rows
}
func (s *State) newProjectDraft(loc projectLocation, roots ...string) Object {
	d := &projectDraft{ID: device.Random(), Target: loc.Target, Agent: loc.Provider, Path: loc.Path, Model: loc.Model, Effort: loc.Effort, CreatedAt: time.Now().UnixMilli()}
	d.ProjectName, d.ProjectKey, d.History = loc.Title, loc.RepositoryKey, loc.History
	d.ProjectAgent, d.ProjectID = loc.Owner, loc.OwnerID
	d.ProjectRoots = roots
	d.NativeProjects = loc.NativeProjects
	if d.ProjectKey == "" {
		for _, row := range s.workspace(loc.Target).sessions {
			if str(row, "projectKey") != "" && projectDirectory(row).Key == projectPath(loc.Path) {
				d.ProjectKey = str(row, "projectKey")
				break
			}
		}
	}
	s.projectDrafts[d.ID] = d
	if !s.saveProjectDrafts() {
		delete(s.projectDrafts, d.ID)
		return nil
	}
	if s.draftLoads != nil {
		s.draftLoads[d.key()] = "ready"
	}
	s.publishWorkspaces()
	return s.draftSummary(d)
}
func (s *State) selectProjectAgent(d *projectDraft, agent string) {
	if s.projectDraft(s.selected) != d || d.Agent == agent || d.Creating || !s.canCreateAt(d.Target, agent) {
		return
	}
	d.Agent, d.Model, d.Effort = agent, "", ""
	s.model, s.modelBase, s.models, s.composerControls = "", "", nil, nil
	s.composerControlsResolved = false
	s.saveProjectDrafts()
	if d.ProjectID != "" || len(d.NativeProjects) > 0 {
		s.selected = s.draftSummary(d)
	}
	s.publishWorkspaces()
	s.catalogueVersion++
	s.startSessionWatch()
	s.warnUnsupportedDraftAttachment()
	s.changed()
}

func (s *State) warnUnsupportedDraftAttachment() {
	for _, u := range s.uploads {
		if reason := attachmentLimitError(s.agentCapabilities(), u.MIME, u.Data); reason != "" {
			s.showNotice(reason)
			break
		}
	}
}
func (s *State) loadProjectModels(d *projectDraft) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	s.watchCancel = cancel
	target, agent, path := d.Target, d.Agent, d.Path
	go func() {
		v, err := rpc(ctx, s.api, target, agent, "", "models", Object{"fresh": true, "options": Object{"cwd": path}})
		s.cx.Post(func() {
			defer cancel()
			if ctx.Err() == context.Canceled || s.projectDraft(s.selected) != d || d.Agent != agent {
				return
			}
			if err == nil {
				s.models = objects(v)
				s.model = d.Model
				if s.model == "" {
					for _, m := range s.models {
						if flag(m, "default") {
							s.model = str(m, "id")
							break
						}
					}
				}
				s.updateProjectEffort(d)
			}
			s.changed()
		})
	}()
}
func (s *State) updateProjectEffort(d *projectDraft) {
	s.composerControls = nil
	s.composerControlsResolved = true
	s.composerControlsModel = s.model
	for _, m := range s.models {
		if str(m, "id") != s.model {
			continue
		}
		if effort := object(m["effort"]); len(effort) != 0 {
			c := copyObject(effort)
			if d.Effort != "" {
				c["selected"] = d.Effort
			}
			s.composerControls = []Object{c}
		}
		break
	}
	s.composerContentRevision++
}

func (s *State) bindProjectDraft(d *projectDraft) {
	if d.Creating || s.bindingProject() {
		return
	}
	d.Creating = true
	if !s.saveProjectDrafts() {
		d.Creating = false
		return
	}
	if s.pendingSends == nil {
		s.pendingSends = map[string]string{}
	}
	s.pendingSends[d.key()] = "prepare"
	first := draftState{Text: s.draft.GetUntracked(), Model: s.model, Uploads: slices.Clone(s.uploads)}
	target, agent := d.Target, d.Agent
	owner, projectID := d.ProjectAgent, d.ProjectID
	options := Object{"cwd": d.Path, "model": d.Model}
	if id := d.nativeProjectID(); id != "" {
		options["projectId"] = id
	}
	s.runActionResult(s.ctx, "bind:"+d.key(), true, func(ctx context.Context) (any, error) {
		if owner != "" && projectID != "" {
			project, err := syncProject(ctx, s.api, target, agent, owner, projectID)
			if err != nil {
				return nil, &projectSyncError{err}
			}
			options["cwd"], options["projectId"] = str(project, "root"), str(project, "id")
		}
		return rpc(ctx, s.api, target, agent, "", "create", Object{"options": options})
	}, func(v any, err error) {
		delete(s.pendingSends, d.key())
		if s.projectDrafts[d.ID] != d {
			return
		}
		session := copyObject(object(v))
		if err != nil || str(session, "providerId") != agent || str(session, "id") == "" || str(options, "projectId") != "" && assignedProjectID(session) != str(options, "projectId") {
			var syncError *projectSyncError
			unknown := !errors.As(err, &syncError) && (err == nil || control.OutcomeUnknown(err) || transportError(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled))
			d.Creating = unknown
			s.saveProjectDrafts()
			if unknown {
				err = errors.New(locales.For(s.cx).CreationUnconfirmed())
				s.pollCatalogues()
			}
			s.failure = &sessionOperationError{cause: err, target: target, provider: projectDraftProvider, session: d.ID, method: "create"}
			s.error = err.Error()
			return
		}
		session["deviceId"] = target
		s.startFirstMessage(d, session, first)
	})
}

// Hand off only this draft. Uploads and setting changes can finish while the
// user is in a different conversation, and must never read that editor.
func (s *State) startFirstMessage(d *projectDraft, session Object, first draftState) {
	target, agent, id := d.Target, d.Agent, str(session, "id")
	key := target + "|" + agent + "|" + id
	if panel := s.terminalPanels[d.key()]; panel != nil {
		s.terminalPanels[key] = panel
		delete(s.terminalPanels, d.key())
	}
	visible := s.key() == d.key() && s.cancelEntry == nil
	for i, u := range first.Uploads {
		first.Uploads[i] = &Upload{Name: u.Name, MIME: u.MIME, Data: u.Data, Target: target, Provider: agent, Session: id, Status: "queued"}
	}
	first.History = d.History
	first.ModelBase = str(session, "model")
	s.drafts[key] = first
	if s.draftWriter != nil {
		s.draftLoads[key] = "ready"
		s.writeDraft(target, agent, id, first)
	}
	s.pendingSends[key] = "prepare"
	if agent == "codex-app" {
		if s.firstCodexTurns == nil {
			s.firstCodexTurns = make(map[string]time.Time)
		}
		now := time.Now()
		maps.DeleteFunc(s.firstCodexTurns, func(_ string, deadline time.Time) bool {
			return !deadline.IsZero() && !deadline.After(now)
		})
		s.firstCodexTurns[key] = time.Time{}
	}
	draft := s.draftSummary(d)
	for i, route := range s.navigation.routes {
		if sameDestination(route.session, draft) {
			s.navigation.routes[i].session = session
		}
	}
	oldIdentity := sessionIdentity(draft)
	if rank := s.pinned[oldIdentity]; rank != 0 {
		delete(s.pinned, oldIdentity)
		s.pinned[sessionIdentity(session)] = rank
		s.saveSidebarPreferences()
	}
	s.cancelTargetCatalogue(target)
	s.applyEnvironmentPage(target, agent, []Object{session}, false)
	if visible {
		s.cancelSessionEntry()
		s.openSession(session, target, nil)
	}
	s.discardSessionDraft(target, projectDraftProvider, d.ID)
	delete(s.projectDrafts, d.ID)
	s.saveProjectDrafts()
	s.publishWorkspaces()

	finish := func(err error) {
		if s.pendingSends[key] != "prepare" {
			return
		}
		delete(s.pendingSends, key)
		if err != nil {
			s.releaseFirstCodexHistory(key)
			s.error = err.Error()
			s.changed()
			return
		}
		s.sendFirstMessage(session, first, d.Title)
	}
	upload := func() {
		if s.pendingSends[key] != "prepare" {
			return
		}
		left := len(first.Uploads)
		if left == 0 {
			finish(nil)
			return
		}
		var failure error
		for _, u := range first.Uploads {
			u.finished = func(err error) {
				left--
				if err != nil {
					failure = err
				}
				if left == 0 {
					finish(failure)
				}
			}
			s.upload(u)
		}
	}
	if d.Effort == "" {
		upload()
		return
	}
	params := Object{"control": "effort", "value": d.Effort, "model": first.Model}
	s.runActionResult(s.ctx, "first-effort:"+key, false, func(ctx context.Context) (any, error) {
		return rpc(ctx, s.api, target, agent, id, "composer.configure", Object{"params": params})
	}, func(_ any, err error) {
		if s.pendingSends[key] != "prepare" {
			return
		}
		if err != nil {
			finish(err)
			for _, u := range first.Uploads {
				s.upload(u)
			}
			return
		}
		if s.key() == key {
			s.composerControlsRevision++
		}
		upload()
	})
}

// The UI loop releases waiting history readers on the first live turn or when
// the submission settles, including a failure during attachment preparation.
func (s *State) releaseFirstCodexHistory(key string) {
	if deadline, ok := s.firstCodexTurns[key]; ok && deadline.IsZero() {
		s.firstCodexTurns[key] = time.Now().Add(15 * time.Second)
		if w := s.stream; w != nil && w.key == key && w.current() {
			w.startSnapshot()
		}
	}
}

func (s *State) sendFirstMessage(session Object, first draftState, title string) {
	target, agent, id := str(session, "deviceId"), str(session, "providerId"), str(session, "id")
	key := target + "|" + agent + "|" + id
	body := first.History.prompt(strings.TrimSpace(first.Text))
	ids := make([]string, 0, len(first.Uploads))
	for _, u := range first.Uploads {
		ids = append(ids, u.ID)
	}
	extra := Object{"text": body, "attachments": ids}
	if first.Model != "" {
		extra["model"] = first.Model
	}
	var m *outgoingMessage
	if s.key() == key {
		m = s.queueOutgoing(body, first.Uploads, title)
	} else {
		m = newOutgoingMessage(body, first.Model, first.Uploads)
		m.PendingTitle = title
		if s.outgoing == nil {
			s.outgoing = map[string][]*outgoingMessage{}
		}
		s.outgoing[key] = append(s.outgoing[key], m)
		delete(s.drafts, key)
		if s.draftWriter != nil {
			s.writeDraft(target, agent, id, draftState{})
		}
		s.writeSnapshot(target, agent, id, Object{"_deliveryOnly": true, "localMessages": s.outgoing[key]})
	}
	s.submitToSession(session, target, "send", extra, m, nil)
}

type projectSyncError struct{ error }

func syncProject(ctx context.Context, api API, target, agent, owner, id string) (Object, error) {
	method := "project.sync"
	if agent == owner {
		method = "project.read"
	}
	v, err := rpc(ctx, api, target, agent, "", method, Object{"params": Object{"provider": owner, "id": id}, "fresh": true})
	if err != nil {
		return nil, err
	}
	pr := object(v)
	if str(pr, "id") == "" || str(pr, "root") == "" {
		return nil, errors.New("Agent 未确认项目目录")
	}
	return pr, nil
}
