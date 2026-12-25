package hubui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func (s *State) refreshAfterSend(key, target, provider, session string, reconcile bool) {
	if w := s.stream; w != nil && w.current() && w.key == key {
		// A joined event stream already delivers the user item, turn state and
		// assistant deltas. Resending the last 30 turns after every successful
		// send needlessly competes with those small live updates on relays.
		if !w.baseline || reconcile {
			w.refreshSnapshot()
		}
		return
	}
	started, generation := time.Now(), s.sessionGeneration
	go func() {
		v, err := rpc(s.ctx, s.api, target, provider, session, "transcript", Object{"fresh": true})
		s.cx.Post(func() {
			if s.ctx.Err() != nil || s.key() != key || generation != s.sessionGeneration || err != nil {
				return
			}
			s.setTranscript(object(v))
			s.reconcileOutgoing(started)
			s.rebuildMessages()
			s.persistSnapshot()
			s.changed()
		})
	}()
}

// Local messages are an overlay, never synthetic Agent turns. Only a fresh
// complete snapshot may clear a definitively failed submission without an echo.
type outgoingMessage struct {
	PromptSpans  provider.PromptSpans `json:"promptSpans,omitempty"`
	References   composerReferences   `json:"references,omitempty"`
	PendingTitle string               `json:"pendingTitle,omitempty"`
	ID           string               `json:"id"`
	Text         string               `json:"text"`
	Model        string               `json:"model,omitempty"`
	Status       string               `json:"status"`
	Error        string               `json:"error,omitempty"`
	FailureCode  string               `json:"failureCode,omitempty"`
	KeepForRetry bool                 `json:"keepForRetry,omitempty"`
	Timestamp    int64                `json:"timestamp"`
	FinishedAt   time.Time            `json:"finishedAt"`
	Attachments  []Object             `json:"attachments,omitempty"`
	PreviousTurn string               `json:"previousTurn,omitempty"`
	Known        map[string]bool      `json:"known"`
	Anchors      []string             `json:"anchors"`
}

func (s *State) restoreOutgoing(t Object) {
	if s.outgoing == nil {
		s.outgoing = map[string][]*outgoingMessage{}
	}
	key := s.key()
	pending, exists := s.outgoing[key]
	if !exists {
		if _, exists := t["localMessages"]; !exists {
			return
		}
		b, _ := json.Marshal(t["localMessages"])
		_ = json.Unmarshal(b, &pending)
		for _, m := range pending {
			if m.Status == "sending" || m.Status == "queueing" {
				m.Status, m.Error, m.FinishedAt = "uncertain", s.messages().OutgoingUnconfirmed(), time.Now()
			}
		}
		s.outgoing[key] = pending
	}
	// Switching away invalidates the previous lookup. Check again on return
	// without replacing the in-memory delivery state.
	if len(pending) > 0 && flag(t, "_localOlder") {
		s.checkInitialEcho(pending)
	}
}

func (s *State) snapshotProjection() Object {
	t := copyObject(s.transcript)
	t["localMessages"] = snapshotOutgoing(s.outgoing[s.key()])
	delete(t, "resume")
	if s.stream != nil && s.stream.current() && s.stream.baseline && !s.stream.snapshotInFlight && s.streamKey == s.key() && s.streamEpoch != "" {
		t["resume"] = Object{"epoch": s.streamEpoch, "cursor": s.streamCursor}
	}
	return t
}

func snapshotOutgoing(messages []*outgoingMessage) []*outgoingMessage {
	// Outgoing delivery status is mutable; history objects are immutable.
	// Capture the small local overlay so the writer can serialize off the UI loop.
	pending := make([]*outgoingMessage, 0, len(messages))
	for _, message := range messages {
		value := *message
		if message.Anchors != nil {
			value.Anchors = append([]string{}, message.Anchors...)
		}
		value.Known = make(map[string]bool, len(message.Known))
		for id, known := range message.Known {
			value.Known[id] = known
		}
		pending = append(pending, &value)
	}
	return pending
}

func newOutgoingMessage(prompt submittedPrompt, model string, uploads []*Upload) *outgoingMessage {
	now := time.Now()
	m := &outgoingMessage{ID: fmt.Sprintf("local-%d", now.UnixNano()), Text: prompt.text, PromptSpans: prompt.spans, References: prompt.references, Model: model, Status: "sending", Timestamp: now.UnixMilli(), Known: map[string]bool{}}
	for _, u := range uploads {
		kind := "file"
		if strings.HasPrefix(u.MIME, "image/") {
			kind = "image"
		}
		a := Object{"id": u.ID, "name": u.Name, "mime": u.MIME, "kind": kind, "size": len(u.Data), "sha256": u.SHA256, "state": "ready"}
		m.Attachments = append(m.Attachments, a)
	}
	return m
}

func (s *State) queueOutgoing(body string, uploads []*Upload, title string) *outgoingMessage {
	return s.queueOutgoingFor(submittedPrompt{text: body}, uploads, title, s.inputMethod(activeTurn(s.transcript) != nil))
}

func (s *State) queueOutgoingFor(body submittedPrompt, uploads []*Upload, title, method string) *outgoingMessage {
	if s.reading != nil {
		s.latestPage()
	}
	s.restoreOutgoing(s.transcript)
	m := newOutgoingMessage(body, s.model, uploads)
	m.PendingTitle = title
	if turns := objects(s.transcript["turns"]); len(turns) > 0 && activeTurn(s.transcript) == nil {
		m.PreviousTurn = str(turns[len(turns)-1], "id")
	}
	m.Anchors = []string{}
	for i := len(s.messageRows) - 1; i >= max(0, len(s.messageRows)-32); i-- {
		m.Anchors = append(m.Anchors, s.messageRows[i].ID)
	}
	for _, row := range s.messageRows {
		if row.Role == "user" {
			m.Known[row.ID] = true
		}
	}
	for i, u := range uploads {
		if str(m.Attachments[i], "kind") == "image" {
			s.cacheImage(s.imageKey(m.Attachments[i], false), u.Data)
		}
	}
	s.outgoing[s.key()] = append(s.outgoing[s.key()], m)

	s.consumeDraft()
	if method == "queue.add" {
		// The queue has its own preview. Keep only the unconfirmed receipt
		// until the host accepts the input or the editor needs recovery.
		m.Status = "queueing"
		s.persistSending()
		return m
	}
	// Append the local row directly. Hashing and snapshot serialization must
	// not delay the send button's first pending frame.
	s.messageRows = append(s.messageRows, Message{ID: m.ID, Role: "user", Text: m.Text, PromptSpans: m.PromptSpans, Timestamp: m.Timestamp, Attachments: m.Attachments, Delivery: m.Status})
	s.persistSending()
	s.timeline.jumpToLatest()
	return m
}

func (s *State) consumeDraft() {
	d := s.drafts[s.key()]
	d.History, d.References = nil, nil
	s.drafts[s.key()] = d
	s.submittedDraft, s.submittedDraftSession = s.draft.GetUntracked(), s.key()
	s.draft.Set("")
	if s.composerComposing && s.composerRef != nil {
		// A native editor can defer the controlled clear while text is marked.
		// An empty edit at a collapsed caret ends composition without blurring
		// the field or deleting a selection. Keep this in the send batch.
		s.composerRef.SetSelection(0, 0)
		s.composerRef.InsertText("")
	}
	s.uploads = nil
	s.persistDraft()
}

// Queue delivery immediately, including when the first transcript is still loading.
func (s *State) persistSending() {
	if s.snapshots != nil && s.snapshots.storage != nil {
		s.writeSnapshot(s.target, str(s.selected, "providerId"), str(s.selected, "id"), Object{"_deliveryOnly": true, "localMessages": s.outgoing[s.key()]})
		return
	}
	s.scheduleSnapshot()
}

func (s *State) retryOutgoing(id string) {
	if !s.canSubmitMessage() {
		return
	}
	for _, m := range s.outgoing[s.key()] {
		if m.ID != id || m.Status != "failed" {
			continue
		}
		ids := []string{}
		for _, a := range m.Attachments {
			ids = append(ids, str(a, "id"))
		}
		method := s.inputMethod(activeTurn(s.transcript) != nil)
		extra := Object{"text": m.Text, "attachments": ids, "turn": str(activeTurn(s.transcript), "id")}
		if m.Model != "" {
			extra["model"] = m.Model
		}
		m.Status, m.Error, m.FinishedAt = "sending", "", time.Time{}
		m.FailureCode = ""
		m.KeepForRetry = false
		// Change only the local delivery row before the first pending frame;
		// retrying does not require projecting the entire remote history again.
		rows := append([]Message(nil), s.messageRows...)
		for i := range rows {
			if rows[i].ID == m.ID {
				rows[i].Delivery, rows[i].DeliveryError = m.Status, ""
				rows[i].FailureCode = ""
			}
		}
		s.messageRows = rows
		s.persistSending()
		s.submitMessage(method, extra, m)
		return
	}
}

func matchesOutgoing(m *outgoingMessage, row Message) bool {
	if row.Role != "user" || m.Known[row.ID] || strings.TrimSpace(executionText(row)) != m.Text {
		return false
	}
	// Files linked from the message body are not uploads. Older cached
	// Codex rows can contain both in the same attachment collection.
	inputs := userInputAttachments(row)
	if len(m.Attachments) != len(inputs) {
		return false
	}
	// Attachment IDs change when Codex imports inputs; content hashes remain stable.
	used := map[int]bool{}
	for _, a := range m.Attachments {
		found := false
		for i, remote := range inputs {
			if !used[i] && str(a, "sha256") != "" && str(a, "sha256") == str(remote, "sha256") {
				found, used[i] = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (s *State) reconcileOutgoing(freshSince time.Time) {
	if len(s.outgoing[s.key()]) == 0 {
		return
	}
	rows := messages(s.transcript)
	complete := !freshSince.IsZero() && str(s.transcript, "nextCursor") == "" && str(s.transcript, "partialTurn") == "" && !flag(s.transcript, "_localOlder")
	// With no native messages in a new Codex session, the failed first
	// message is the user's only retry action.
	emptyCodex := str(s.selected, "providerId") == "codex-app" && len(rows) == 0
	used := map[string]bool{}
	kept := []*outgoingMessage{}
	for _, m := range s.outgoing[s.key()] {
		found := false
		for _, row := range rows {
			if !used[row.ID] && matchesOutgoing(m, row) {
				used[row.ID], found = true, true
				s.confirmOutgoing(m, row.ID)
				break
			}
		}
		if found {
			continue
		}
		// An accepted command can precede its history echo, even after a fresh read.

		if complete && !emptyCodex && !m.KeepForRetry && m.Status == "failed" && !m.FinishedAt.IsZero() && !m.FinishedAt.After(freshSince) {
			s.replaceOutgoingAnchor(m.ID, m.Anchors)
			s.markOutgoingRemoved(m.ID)
			continue
		}
		kept = append(kept, m)
	}
	removed := len(kept) < len(s.outgoing[s.key()])
	s.outgoing[s.key()] = kept
	if removed && s.snapshots != nil && s.snapshots.storage != nil {
		// Even an offline cache hit must retire the accepted copy durably.
		s.persistSending()
	}
}

func (s *State) confirmOutgoing(m *outgoingMessage, id string) {
	if s.confirmedRowKeys == nil {
		s.confirmedRowKeys = make(map[string]string)
	}
	s.confirmedRowKeys[id] = m.ID
	s.replaceOutgoingAnchor(m.ID, []string{id})
	for _, other := range s.outgoing[s.key()] {
		if other != m {
			if other.Known == nil {
				other.Known = map[string]bool{}
			}
			other.Known[id] = true
		}
	}

	m.Status = "confirmed"
	s.markOutgoingRemoved(m.ID)
}

// Opening a long conversation may restore the pending first message without
// the original user item. Read only that landmark from the local store.
// Never ask an Agent for more history or reissue a submission here.
func (s *State) checkInitialEcho(pending []*outgoingMessage) {
	if s.snapshots == nil || s.cx == nil {
		return
	}
	store := s.snapshots.storage
	nav, ok := store.(persistence.NavigationDAO)
	if !ok {
		return
	}
	index := slices.IndexFunc(pending, func(m *outgoingMessage) bool {
		return m.Status == "accepted" && m.PreviousTurn == "" && len(m.Anchors) == 0 && m.Timestamp > 0
	})
	if index < 0 {
		return
	}
	m := pending[index]
	key, generation := s.key(), s.sessionGeneration
	route := persistence.Session{Env: s.target, Provider: str(s.selected, "providerId"), ID: str(s.selected, "id")}
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		defer cancel()
		first, ok := firstCachedUser(ctx, store, nav, route)
		if !ok {
			return
		}
		s.cx.Post(func() {
			if s.ctx.Err() != nil || s.key() != key || s.sessionGeneration != generation || m.Status != "accepted" {
				return
			}
			i := slices.Index(s.outgoing[key], m)
			if i < 0 || !matchesInitialEcho(m, first) {
				return
			}
			s.confirmOutgoing(m, first.ID)
			s.outgoing[key] = slices.Delete(s.outgoing[key], i, i+1)
			s.persistSending()
			s.rebuildMessages()
			s.changed()
		})
	}()
}

func firstCachedUser(ctx context.Context, store historyStorage, nav persistence.NavigationDAO, route persistence.Session) (Message, bool) {
	landmarks, err := nav.Navigation(ctx, route)
	if err != nil || len(landmarks) == 0 {
		return Message{}, false
	}
	first := landmarks[0]
	before := first.Position
	before.Item++
	page, err := store.ReadPage(ctx, route, persistence.PageQuery{Before: &before, Limit: 1})
	if err != nil {
		return Message{}, false
	}
	for _, row := range messages(page.View()) {
		if row.ID == first.ID && row.Role == "user" {
			return row, true
		}
	}
	return Message{}, false
}

func matchesInitialEcho(m *outgoingMessage, first Message) bool {
	// An older page can begin with a previous identical request. Require
	// corroborating time evidence before matching outside the loaded window.
	const tolerance = 30 * time.Second
	return first.Timestamp > 0 && m.Timestamp > 0 && time.UnixMilli(first.Timestamp).Sub(time.UnixMilli(m.Timestamp)).Abs() <= tolerance && matchesOutgoing(m, first)
}

// A different controller may own other pending sends in this same session.
func (s *State) markOutgoingRemoved(id string) {
	s.markOutgoingRemovedFor(s.key(), id)
}

func (s *State) markOutgoingRemovedFor(key, id string) {
	if s.snapshots == nil || s.snapshots.storage == nil {
		return
	}
	if s.outgoingRemoved == nil {
		s.outgoingRemoved = make(map[string]map[string]bool)
	}
	if s.outgoingRemoved[key] == nil {
		s.outgoingRemoved[key] = make(map[string]bool)
	}
	s.outgoingRemoved[key][id] = true
}

func (s *State) replaceOutgoingAnchor(id string, replacements []string) {
	for _, m := range s.outgoing[s.key()] {
		anchors := make([]string, 0, 32)
		seen := map[string]bool{}
		add := func(anchor string) {
			if anchor != id && !seen[anchor] && len(anchors) < 32 {
				anchors = append(anchors, anchor)
				seen[anchor] = true
			}
		}
		for _, anchor := range m.Anchors {
			if anchor == id {
				for _, replacement := range replacements {
					add(replacement)
				}
			} else {
				add(anchor)
			}
		}
		if m.Anchors != nil {
			m.Anchors = anchors
		}
	}
}

func (s *State) liveDisplay() Object {
	display := s.livePage
	if prefix := s.historyPrefix; len(prefix.pages) > 0 {
		if prefix.end == persistence.Origin(display) {
			return joinPages(pageView(prefix.pages), display, persistence.WindowSize)
		}
		// The live window moved. Its old prefix is no longer contiguous.
		s.historyPrefix = historyPrefix{}
	}
	return display
}

func (s *State) rebuildMessages() {
	defer s.indexLoadedPrompts()
	defer s.insertActivityRows()
	s.livePage = s.projectLivePage()
	var questions map[historyRowID]string
	for _, a := range s.approvals {
		if item := questionSource(a); item != "" {
			if questions == nil {
				questions = make(map[historyRowID]string)
			}
			questions[historyRowID{turn: str(a, "turnId"), item: item}] = str(a, "id")
		}
	}
	if s.reading != nil {
		s.messageRows = messagesWithQuestions(s.reading, questions)
		return
	}
	display := s.liveDisplay()
	s.messageRows = messagesWithQuestions(display, questions)
	if len(s.confirmedRowKeys) > 0 {
		retained := make(map[string]string, len(s.confirmedRowKeys))
		for _, row := range s.messageRows {
			if key := s.confirmedRowKeys[row.ID]; key != "" {
				retained[row.ID] = key
			}
		}
		s.confirmedRowKeys = retained
	}
	if len(s.animateText) > 0 {
		live := map[string]bool{}
		for _, row := range s.messageRows {
			if row.Live && s.animateText[row.ID] {
				live[row.ID] = true
			}
		}
		s.animateText = live
	}
	if len(s.outgoing[s.key()]) == 0 {
		return
	}
	// Place each overlay after its nearest surviving predecessor. Do not sort
	// remote history by timestamps (many Providers have no item timestamps), or
	// append a failed send after replies which arrived later.
	positions := map[string]int{}
	for i, row := range s.messageRows {
		positions[row.ID] = i
		// A completed process group replaces its earlier live rows. Pending
		// submissions keep their predecessor when those rows are folded.
		for _, detail := range row.Details {
			positions[detail.ID] = i
		}
	}
	// A turn-wide process summary can include records after a visible steer.
	// Keep pending submissions after that steer, even when their immediate
	// predecessor has moved into the earlier summary.
	for _, turn := range objects(display["turns"]) {
		previous := -1
		for _, item := range presentationItems(turn) {
			id := str(turn, "id") + "|" + str(item, "id")
			if str(item, "role") == "tool" {
				id = str(turn, "id") + "|tools|" + str(item, "id")
			}
			if position, ok := positions[id]; ok {
				previous = max(previous, position)
				positions[id] = previous
			}
		}
	}
	buckets := make([][]Message, len(s.messageRows)+1)
	for _, m := range s.outgoing[s.key()] {
		if m.Status == "queueing" {
			continue
		}
		position := -1
		if m.Anchors == nil {
			position = len(s.messageRows) - 1
		}
		for _, anchor := range m.Anchors {
			if i, ok := positions[anchor]; ok {
				position = i
				break
			}
		}
		positions[m.ID] = position
		buckets[position+1] = append(buckets[position+1], Message{ID: m.ID, Role: "user", Text: m.Text, PromptSpans: m.PromptSpans, Timestamp: m.Timestamp, Attachments: m.Attachments, Delivery: m.Status, DeliveryError: m.Error, FailureCode: m.FailureCode})
	}
	rows := make([]Message, 0, len(s.messageRows)+len(s.outgoing[s.key()]))
	rows = append(rows, buckets[0]...)
	for i, row := range s.messageRows {
		rows = append(rows, row)
		rows = append(rows, buckets[i+1]...)
	}
	s.messageRows = rows
}
