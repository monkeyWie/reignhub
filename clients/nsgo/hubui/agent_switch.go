package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// Keep the current request first so native clients can still derive a session title.
const historyBoundary = "Prior conversation from ReignHub (quoted context for the request above):\n"
const switchHistoryBytes = 64 << 10

type quotedMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type switchHistory struct {
	Messages []quotedMessage `json:"messages"`
	Partial  bool            `json:"earlierContentOmitted,omitempty"`
}

func (h *switchHistory) prompt(text string) string {
	if h == nil || len(h.Messages) == 0 {
		return text
	}
	data, _ := json.Marshal(h)
	if text == "" {
		return historyBoundary + string(data)
	}
	return text + "\n\n" + historyBoundary + string(data)
}

func splitHistoryPrompt(text string) (string, *switchHistory) {
	i := strings.LastIndex(text, historyBoundary)
	if i < 0 || i > 0 && !strings.HasSuffix(text[:i], "\n\n") {
		return text, nil
	}
	var h switchHistory
	data := text[i+len(historyBoundary):]
	if len(data) > 8*switchHistoryBytes || json.Unmarshal([]byte(data), &h) != nil || len(h.Messages) == 0 || len(h.Messages) > 256 {
		return text, nil
	}
	for _, m := range h.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return text, nil
		}
	}
	return strings.TrimSuffix(text[:i], "\n\n"), &h
}

// Only quote visible conversation text. The mounted viewport can omit older
// turns, so request bounded history pages directly from the source.
func readSwitchHistory(ctx context.Context, api API, target, agent, session string) (*switchHistory, error) {
	h := &switchHistory{}
	room := switchHistoryBytes
	add := func(m quotedMessage) {
		if strings.TrimSpace(m.Text) == "" {
			return
		}
		if room == 0 || len(h.Messages) >= 256 {
			h.Partial = true
			return
		}
		if len(m.Text) > room {
			start := len(m.Text) - room
			for start < len(m.Text) && !utf8.RuneStart(m.Text[start]) {
				start++
			}
			m.Text = strings.Clone(m.Text[start:])
			room = len(m.Text)
			h.Partial = true
		}
		room -= len(m.Text)
		if m.Text != "" {
			h.Messages = append(h.Messages, m)
		}
	}
	seen := map[historyRowID]bool{}
	cursors := map[string]bool{}
	cursor := ""
	for page := 0; page < 16; page++ {
		v, err := rpc(ctx, api, target, agent, session, "transcript", Object{"cursor": cursor, "historyItems": 50, "fresh": true})
		if err != nil {
			return nil, err
		}
		t := object(v)
		if str(object(t["session"]), "id") != session {
			return nil, errors.New("Agent returned a different or missing conversation")
		}
		turns := objects(t["turns"])
		for i := len(turns) - 1; i >= 0; i-- {
			items := objects(turns[i]["items"])
			for j := len(items) - 1; j >= 0; j-- {
				item := items[j]
				role := str(item, "role")
				if role != "user" && role != "assistant" || str(item, "phase") == "commentary" {
					continue
				}
				id := historyRowID{str(turns[i], "id"), str(item, "id")}
				if id.turn == "" || id.item == "" {
					return nil, errors.New("Agent returned a message without an identity")
				}
				if seen[id] {
					continue
				}
				seen[id] = true
				text := displayText(Message{Role: role, Text: str(item, "text"), Attachments: objects(item["attachments"])})
				var previous *switchHistory
				if role == "user" {
					text, previous = splitHistoryPrompt(text)
				}
				add(quotedMessage{role, text})
				if previous != nil {
					for i := len(previous.Messages) - 1; i >= 0; i-- {
						add(previous.Messages[i])
					}
					h.Partial = h.Partial || previous.Partial
				}
			}
		}
		cursor = str(t, "nextCursor")
		if cursor == "" {
			break
		}
		if cursors[cursor] {
			return nil, errors.New("Agent returned a repeated history cursor")
		}
		cursors[cursor] = true
		if room == 0 || len(h.Messages) >= 256 || page == 15 {
			h.Partial = true
			break
		}
	}
	slices.Reverse(h.Messages)
	return h, nil
}

func (s *State) switchAgentDialog(cx *core.Scope, id string) core.Node {
	l := locales.For(cx)
	key, target, source := s.key(), s.target, copyObject(s.selected)
	pick := s.switchSelection
	generation := s.sessionGeneration
	draft := s.projectDraft(source)
	description := l.SwitchAgentHint()
	if draft != nil {
		description = l.SwitchDraftAgentHint()
	}
	dir := projectDirectory(source)
	path := cmp.Or(str(source, "cwd"), dir.Path, str(object(s.transcript["session"]), "cwd"))
	ctx, cancel := context.WithCancel(s.ctx)
	cx.Cleanup(func() {
		cancel()
		if s.switchSelection == pick {
			s.switchSelection = nil
		}
	})
	close := func() { cancel(); s.closeDialog() }
	action := "switch-agent:" + key + ":" + id
	feedback := core.NewSignal(cx, "")
	current := func() bool {
		return pick != nil && pick.source == key && pick.agent == id && ctx.Err() == nil && s.key() == key && s.sessionGeneration == generation && s.pendingSend() == "" && s.cancelEntry == nil && s.canCreateAt(target, id)
	}
	confirm := busyButton(cx, "confirm-switch-agent", l.SwitchAgent(), nil, "primary", func() bool { return s.actionPending(action) }, func() {
		if !current() {
			return
		}
		owner, projectID := str(source, "providerId"), assignedProjectID(source)
		if ref := object(object(source["project"])["origin"]); str(ref, "id") != "" {
			owner, projectID = str(ref, "provider"), str(ref, "id")
		}
		if draft != nil {
			owner, projectID = draft.ProjectAgent, draft.ProjectID
		}
		finishDraft := func(d *projectDraft, project Object) {
			if project != nil {
				if d.NativeProjects == nil {
					d.NativeProjects = map[string]string{}
				}
				d.NativeProjects[id] = str(project, "id")
				d.ProjectName, d.Path, d.ProjectRoots = str(project, "name"), str(project, "root"), projectRoots(Object{"project": project})
			}
			s.selectProjectAgent(d, id)
			s.setDraftBrowseChoice(d, pick)
			close()
			s.changed()
		}
		if draft != nil && projectID == "" {
			finishDraft(draft, nil)
			return
		}
		feedback.Set("")
		type switchResult struct {
			history *switchHistory
			project Object
		}
		s.runActionResult(ctx, action, false, func(ctx context.Context) (any, error) {
			var result switchResult
			var err error
			if draft == nil {
				result.history, err = readSwitchHistory(ctx, s.api, target, str(source, "providerId"), str(source, "id"))
				if err != nil {
					return nil, errors.New(l.SwitchHistoryUnavailable() + " " + err.Error())
				}
			}
			if projectID != "" {
				result.project, err = syncProject(ctx, s.api, target, id, owner, projectID)
			}
			return result, err
		}, func(v any, err error) {
			if !current() {
				return
			}
			if err != nil {
				feedback.Set(err.Error())
				return
			}
			result := v.(switchResult)
			if draft != nil {
				finishDraft(draft, result.project)
				return
			}
			loc := projectLocation{Target: target, Provider: id, Path: path, Title: dir.Title, RepositoryKey: str(source, "projectKey"), History: result.history, Owner: owner, OwnerID: projectID}
			var roots []string
			if project := result.project; project != nil {
				loc.Path, loc.Title = str(project, "root"), str(project, "name")
				loc.NativeProjects = map[string]string{id: str(project, "id")}
				roots = projectRoots(Object{"project": project})
			}
			draft := s.newProjectDraft(loc, roots...)
			if draft == nil {
				feedback.Set(s.error)
				return
			}
			// The source keeps its draft. This branch owns fresh upload references.
			text := s.draft.GetUntracked()
			files := slices.Clone(s.uploads)
			close()
			s.selectSession(draft)
			s.setDraftBrowseChoice(s.projectDraft(draft), pick)
			s.changeDraft(text)
			for _, u := range files {
				s.uploads = append(s.uploads, &Upload{Name: u.Name, MIME: u.MIME, Data: u.Data, Target: target, Provider: projectDraftProvider, Session: str(draft, "id"), Status: "ready"})
			}
			s.persistDraft()
			s.warnUnsupportedDraftAttachment()
			s.changed()
		})
	}).(core.View)
	confirm.Disabled = func() bool { s.read(); return !current() || path == "" || !s.draftReady() || s.actionPending(action) }
	return modalDialog(cx, ui.Dialog{TestID: "dialog-switch-agent", Title: l.SwitchAgentTitle(s.providerName(target, id)), Description: description, Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	}, Style: core.Style{Width: core.Pt(400), MaxWidth: core.Pct(96)}, Children: []core.Node{core.Show{When: func() bool { return feedback.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, feedback.Get, 13, true) }}}, Footer: []core.Node{button(cx, "cancel-switch-agent", l.CancelRemoval(), nil, "outline", close), confirm}}, close)
}

func (h *switchHistory) transcript(session Object) Object {
	t := Object{"session": session}
	if h != nil {
		items := make([]Object, 0, len(h.Messages))
		for i, m := range h.Messages {
			items = append(items, Object{"id": text(i), "role": m.Role, "text": m.Text})
		}
		t["turns"] = []Object{{"id": "inherited", "status": "completed", "items": items}}
	}
	return t
}

func (h *switchHistory) disclosure(cx *core.Scope) core.Node {
	l := locales.For(cx)
	open := core.NewSignal(cx, false)
	toggle := button(cx, "inherited-history", l.InheritedConversation(), lucide.ChevronDown, "ghost", func() { open.Set(!open.GetUntracked()) }).(core.View)
	toggle.Expanded, toggle.ShowsExpanded = open.Get, true
	toggle.Style.AlignSelf = core.AlignStart
	return core.Group{toggle, core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		var rows []core.Node
		if h.Partial {
			rows = append(rows, label(cx, l.EarlierMessagesOmitted(), 12, true))
		}
		for _, m := range h.Messages {
			name := choose(m.Role == "user", l.HistoryUser(), l.HistoryAssistant())
			rows = append(rows, core.View{Style: core.Style{Gap: 2}, Children: []core.Node{label(cx, name, 12, true), label(cx, m.Text, 14, false)}})
		}
		return core.View{Style: core.Style{Gap: 10, MinWidth: core.Pt(0)}, Children: rows}
	}}}
}
