package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
)

// This route belongs exclusively to the controller's draft store. Only a
// confirmed native ID can be used for session-scoped host operations.
const projectDraftProvider = "reignhub-draft"

type projectDraft struct {
	modelsLoading, modelsFailed                      bool
	PermissionControl                                string `json:",omitempty"`
	Permission                                       string `json:",omitempty"`
	permissionOptions                                Object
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
	row := Object{"deviceId": d.Target, "providerId": projectDraftProvider, "id": d.ID, "title": cmp.Or(d.Title, s.messages().NewSession()), "cwd": d.Path, "createdAt": d.CreatedAt, "projectKey": d.ProjectKey, "project": Object{"name": d.ProjectName}}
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
	d.PermissionControl, d.Permission, d.permissionOptions = "", "", nil
	s.model, s.modelBase, s.models, s.composerControls = "", "", nil, nil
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

// Discovery is bounded by the API. This context only ends with the draft.
func (s *State) loadProjectModels(d *projectDraft, refresh bool) {
	key := composerDestination{d.Target, d.Agent, d.Path}
	if !refresh {
		// A cached list is usable at once; a stale one refreshes on its own.
		if models, ok := s.draftModels.lookup(s.api, key); ok {
			s.applyProjectModels(d, models, nil)
			s.changed()
			return
		}
	}
	d.modelsLoading, d.modelsFailed = true, false
	s.changed()
	ctx, cancel := context.WithCancel(s.ctx)
	s.watchCancel = cancel
	agent, path := key.agent, key.path
	go func() {
		v, err := s.draftModels.read(ctx, s.api, key, refresh)
		s.cx.Post(func() {
			defer cancel()
			if ctx.Err() == context.Canceled || s.projectDraft(s.selected) != d || d.Agent != agent || d.Path != path {
				return
			}
			s.applyProjectModels(d, v, err)
			s.changed()
		})
	}()
}

// applyProjectModels shows a draft's list. A failed discovery keeps the
// previous list and only records the failure.
func (s *State) applyProjectModels(d *projectDraft, models []Object, err error) {
	d.modelsLoading, d.modelsFailed = false, err != nil
	if err != nil {
		return
	}
	s.models = models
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
func (s *State) projectComposerControls(d *projectDraft) []Object {
	var controls []Object
	if c := d.permissionOptions; c != nil {
		c = copyObject(c)
		if d.Permission != "" && d.PermissionControl == str(c, "id") {
			c["selected"], c["selectedLabel"], c["selectedPermission"] = d.Permission, "", ""
			for _, choice := range objects(c["choices"]) {
				if str(choice, "id") == d.Permission {
					c["selectedPermission"] = str(choice, "permissionMode")
					break
				}
			}
		} else if str(c, "selected") == "" && str(c, "selectedLabel") == "" {
			c["selectedLabel"] = s.messages().AgentDefault()
		}
		controls = append(controls, c)
	}
	for _, m := range s.models {
		if str(m, "id") != s.model {
			continue
		}
		if effort := object(m["effort"]); len(effort) != 0 {
			c := copyObject(effort)
			if d.Effort != "" {
				c["selected"] = d.Effort
			}
			controls = append(controls, c)
		}
		break
	}
	return controls
}

func (s *State) updateProjectEffort(d *projectDraft) {
	s.composerControls = s.projectComposerControls(d)
	s.composerControlsModel = s.model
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
	first := draftState{References: s.references(false), Text: s.draft.GetUntracked(), Model: s.model, Uploads: slices.Clone(s.uploads)}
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
				s.pollCatalogues()
				return
			}
			if s.key() == d.key() {
				s.failure = &sessionOperationError{cause: err, target: target, provider: projectDraftProvider, session: d.ID, method: "create"}
				s.error = err.Error()
			}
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
	if d.Effort != "" || d.Permission != "" {
		// Hold the draft's selected controls in memory and defer composer.settings
		// polling until first-settings confirms them on the new native session.
		pending := s.projectComposerControls(d)
		if visible && len(s.composerControls) > 0 {
			pending = slices.Clone(s.composerControls)
		}
		if s.pendingFirstSettings == nil {
			s.pendingFirstSettings = map[string][]Object{}
		}
		s.pendingFirstSettings[key] = pending
	}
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
	s.replaceDraftRoute(draft, session)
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
			if s.key() == key {
				s.failure = &sessionOperationError{cause: err, target: target, provider: agent, session: id, method: "prepare"}
				s.error = err.Error()
			}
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
	if d.Effort == "" && d.Permission == "" {
		upload()
		return
	}
	unconfirmed := s.messages().PermissionUnconfirmed()
	effort, permissionID, permission := d.Effort, d.PermissionControl, d.Permission
	s.runActionResult(s.ctx, "first-settings:"+key, false, func(ctx context.Context) (any, error) {
		configure := func(control, value string) error {
			params := Object{"control": control, "value": value, "model": first.Model}
			_, err := rpc(ctx, s.api, target, agent, id, "composer.configure", Object{"params": params})
			return err
		}
		if effort != "" {
			if err := configure("effort", effort); err != nil {
				return nil, err
			}
		}
		if permission != "" {
			if err := configure(permissionID, permission); err != nil {
				return nil, err
			}
			v, err := rpc(ctx, s.api, target, agent, id, "composer.settings", Object{"model": first.Model, "fresh": true})
			if err != nil {
				return nil, err
			}
			for _, c := range objects(v) {
				if str(c, "id") == permissionID && str(c, "selected") == permission {
					return v, nil
				}
			}
			return nil, errors.New(unconfirmed)
		}
		return nil, nil
	}, func(v any, err error) {
		delete(s.pendingFirstSettings, key)
		if s.pendingSends[key] != "prepare" {
			if s.key() == key {
				s.composerControlsRevision++
			}
			return
		}
		if err != nil {
			if s.key() == key {
				s.composerControls = s.loadSessionPermissions(target, agent, id)
				s.composerControlsModel = ""
				s.composerContentRevision++
				s.composerControlsRevision++
			}
			finish(err)
			for _, u := range first.Uploads {
				s.upload(u)
			}
			return
		}
		if controls := objects(v); len(controls) > 0 {
			s.saveSessionPermissions(target, agent, id, controls)
			if s.key() == key && s.model == first.Model {
				s.composerControls = controls
				s.composerControlsModel = first.Model
				s.composerContentRevision++
				s.rememberModelCaption(true)
			}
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
	body := first.submission()
	ids := make([]string, 0, len(first.Uploads))
	for _, u := range first.Uploads {
		ids = append(ids, u.ID)
	}
	extra := Object{"text": body.text, "attachments": ids}
	if first.Model != "" {
		extra["model"] = first.Model
	}
	var m *outgoingMessage
	if s.key() == key {
		m = s.queueOutgoingFor(body, first.Uploads, title, "send")
	} else {
		m = newOutgoingMessage(body, first.Model, first.Uploads)
		m.Anchors = []string{}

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
		return nil, errors.New(locales.Current().AgentProjectDirUnconfirmed())
	}
	return pr, nil
}

// A destination change keeps the unsent input local. Project IDs, extra
// roots and permission grants are scoped to the previous workspace.
func (s *State) retargetDraft(d *projectDraft, dest composerDestination) bool {
	if d == nil || s.projectDraft(s.selected) != d || s.destinationBusy(false) || dest.path == "" || !s.canCreateAt(dest.host, dest.agent) {
		return false
	}
	if d.Path == dest.path && d.Target == dest.host {
		return true
	}
	prev := s.draftSummary(d)
	next := &projectDraft{ID: d.ID, CreatedAt: d.CreatedAt, Title: d.Title, History: d.History, Target: dest.host, Agent: dest.agent, Path: dest.path}
	if d.Target == dest.host && d.Agent == dest.agent {
		next.Model, next.Effort = d.Model, d.Effort
	}
	for _, row := range s.workspace(dest.host).sessions {
		if str(row, "projectKey") != "" && projectDirectory(row).Key == projectPath(dest.path) {
			next.ProjectKey = str(row, "projectKey")
			break
		}
	}
	s.projectDrafts[d.ID] = next
	if !s.saveProjectDrafts() {
		s.projectDrafts[d.ID] = d
		return false
	}
	row := s.draftSummary(next)
	s.replaceDraftRoute(prev, row)
	if d.Target != dest.host {
		first := draftState{References: s.references(false), Text: s.draft.GetUntracked(), History: s.drafts[d.key()].History}
		for _, u := range s.uploads {
			first.Uploads = append(first.Uploads, &Upload{Name: u.Name, MIME: u.MIME, Data: u.Data, Status: "ready", Target: dest.host, Provider: projectDraftProvider, Session: d.ID})
		}
		s.drafts[next.key()] = first
		if s.draftWriter != nil {
			s.draftLoads[next.key()] = "ready"
			s.writeDraft(dest.host, projectDraftProvider, d.ID, first)
		}
		s.openSession(row, dest.host, nil)
		s.discardSessionDraft(d.Target, projectDraftProvider, d.ID)
	} else {
		s.selected = row
		s.model, s.modelBase, s.models, s.composerControls = next.Model, "", nil, nil
		s.composerContentRevision++
		s.startSessionWatch()
		s.persistDraft()
	}
	s.publishWorkspaces()
	s.warnUnsupportedDraftAttachment()
	s.changed()
	return true
}

func (s *State) replaceDraftRoute(draft, session Object) {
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
}
