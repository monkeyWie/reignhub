package agents

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func (p *Provider) historyKey(id string) persistence.Session {
	return persistence.Session{Env: "@managed", Provider: p.id, ID: id}
}
func (p *Provider) restoreDirectory(ctx context.Context) error {
	db, err := appdb.Open(p.path())
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT h.session,h.revision,h.metadata,r.session IS NOT NULL, p.definition FROM history_heads h LEFT JOIN agent_projects p ON p.provider=h.provider AND p.id=json_extract(h.metadata,'$.session.project.id') LEFT JOIN removed_sessions r ON r.provider=h.provider AND r.session=h.session WHERE h.env='@managed' AND h.provider=?`, p.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.removed = map[string]bool{}
	for rows.Next() {
		var id, revision string
		var raw, project []byte
		var removed bool
		if err := rows.Scan(&id, &revision, &raw, &removed, &project); err != nil {
			return err
		}
		if removed {
			p.removed[id] = true
		}
		if p.sessions[id] != nil {
			continue
		}
		var ref struct {
			sessionRef
			NextTurn int
		}
		if err = json.Unmarshal(raw, &ref); err != nil {
			return err
		}
		s := &session{Named: ref.Named, NativeID: ref.NativeID, Imported: ref.Imported, acpSettings: ref.ACPSettings, persisted: true, revision: revision, start: ref.NextTurn}
		s.Session = ref.Session
		s.pending, s.paused = ref.Pending, len(ref.Pending) > 0
		if len(project) > 0 {
			if err := json.Unmarshal(project, &s.Session.Project); err != nil {
				return err
			}
		}
		if s.Session.ActiveTurnID != "" {
			if p.def.Protocol == "acp" {
				s.Session.Status = "failed"
			} else {
				s.Session.Status = "interrupted"
			}
			s.Session.ActiveTurnID = ""
		}
		// A native reply may have committed just before the host stopped.
		if p.def.Protocol == "zcode" && s.NativeID != "" && s.Session.Status == "interrupted" && s.start == 1 {
			s.Imported = true
		}
		p.sessions[id] = s
	}
	return rows.Err()
}
func (s *session) mark(turn, item int) {
	if s.dirty == nil {
		s.dirty = map[int]map[int]bool{}
	}
	if s.dirty[turn] == nil {
		s.dirty[turn] = map[int]bool{}
	}
	s.dirty[turn][item] = true
}
func fields(v any) (persistence.Object, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out persistence.Object
	err = json.Unmarshal(raw, &out)
	return out, err
}

// Called with p.mu held. Only dirty item bodies cross the encoding boundary.
func (p *Provider) historyPatch(s *session) (persistence.HistoryPatch, error) {
	meta, err := fields(sessionRef{Pending: s.pending, Named: s.Named, Session: s.Session, NativeID: s.NativeID, Imported: s.Imported, ACPSettings: s.acpSettings})
	if err != nil {
		return persistence.HistoryPatch{}, err
	}
	meta["nextTurn"] = s.start + len(s.Turns)
	meta["streamEpoch"], meta["streamCursor"] = p.log.Position()
	patch := persistence.HistoryPatch{Base: s.revision, Revision: persistence.Revision(), Head: meta, Replace: s.replace}
	for n, items := range s.dirty {
		turn := s.Turns[n]
		turn.Items = nil
		header, err := fields(turn)
		if err != nil {
			return patch, err
		}
		delete(header, "items")
		if items[-1] || s.replace || !s.persisted || items[0] {
			patch.Turns = append(patch.Turns, persistence.Row{Turn: turn.ID, Position: s.start + n, Value: header})
		}
		for i := range items {
			if i < 0 {
				continue
			}
			item := s.Turns[n].Items[i]
			body, err := fields(item)
			if err != nil {
				return patch, err
			}
			patch.Messages = append(patch.Messages, persistence.Row{Turn: turn.ID, Item: item.ID, Position: i, Value: body})
		}
	}
	return patch, nil
}
func (p *Provider) persist(id string) error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	return p.persistLocked(id)
}

func (p *Provider) persistLocked(id string) error {
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || s.Turns == nil || p.removed[id] {
		p.mu.Unlock()
		return nil
	}
	patch, err := p.historyPatch(s)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	dirty := s.dirty
	s.dirty = nil
	s.replace = false
	p.mu.Unlock()
	db, err := appdb.Open(p.path())
	if err == nil {
		err = db.ApplyHistory(context.Background(), p.historyKey(id), patch)
		db.Close()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if !s.replace {
			for n, items := range dirty {
				for i := range items {
					s.mark(n, i)
				}
			}
			s.replace = patch.Replace
		}
		return err
	}
	s.persisted = true
	s.revision = patch.Revision
	if !s.sending && len(s.dirty) == 0 && !s.replace {
		s.start += len(s.Turns)
		s.Turns = nil
	}
	return nil
}

type storedReplayTurn struct {
	pos   int
	id    string
	turn  provider.Turn
	items []provider.Item
}

// ACP loadSession supplies message chunks without native turn IDs,
// timestamps, durations or failure status. Align replayed turns with stored
// history to retain verified turn IDs, user/assistant timestamps, durations,
// tool activity and non-completed terminal status (failed / interrupted).
func (p *Provider) retainReplayIDs(ctx context.Context, id string, replay []provider.Turn) error {
	if len(replay) == 0 {
		return nil
	}
	if p.standardAgyCLI() {
		agyQuotaHistory(replay)
	}
	p.mu.Lock()
	sessionStatus := ""
	if s := p.sessions[id]; s != nil {
		sessionStatus = s.Session.Status
	}
	p.mu.Unlock()

	db, err := appdb.Open(p.path())
	if err != nil {
		return err
	}
	defer db.Close()
	k := p.historyKey(id)
	rows, err := db.QueryContext(ctx, `SELECT position,turn,metadata
 FROM turns
 WHERE env=? AND provider=? AND session=?
 ORDER BY position`, k.Env, k.Provider, k.ID)
	if err != nil {
		return err
	}
	var prior []storedReplayTurn
	for rows.Next() {
		var pos int
		var turnID string
		var raw []byte
		if err := rows.Scan(&pos, &turnID, &raw); err != nil {
			rows.Close()
			return err
		}
		var header provider.Turn
		_ = json.Unmarshal(raw, &header)
		header.ID = turnID
		prior = append(prior, storedReplayTurn{pos: pos, id: turnID, turn: header})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for j := range prior {
		msgRows, err := db.QueryContext(ctx, `SELECT value FROM messages
 WHERE env=? AND provider=? AND session=? AND turn=?
 ORDER BY position`, k.Env, k.Provider, k.ID, prior[j].id)
		if err != nil {
			return err
		}
		for msgRows.Next() {
			var raw []byte
			if err := msgRows.Scan(&raw); err != nil {
				msgRows.Close()
				return err
			}
			var item provider.Item
			if json.Unmarshal(raw, &item) == nil {
				prior[j].items = append(prior[j].items, item)
			}
		}
		err = msgRows.Err()
		msgRows.Close()
		if err != nil {
			return err
		}
		if p.standardAgyCLI() && prior[j].turn.Status == "completed" {
			prior[j].turn.Items = prior[j].items
			agyQuotaTail(&prior[j].turn)
			prior[j].turn.Items = nil
		}
	}

	applyStoredTurn := func(dst *provider.Turn, src storedReplayTurn, keepID bool, isLastReplay bool, isLastPrior bool) {
		if keepID {
			dst.ID = src.id
		}
		if dst.RecencyAt == 0 {
			dst.RecencyAt = src.turn.RecencyAt
		}
		items := dst.Items
		storedItems := src.items
		if len(items) > 0 && len(storedItems) > 0 && items[0].Role == "user" && storedItems[0].Role == "user" {
			if items[0].TimestampMS == nil && storedItems[0].TimestampMS != nil {
				items[0].TimestampMS = storedItems[0].TimestampMS
			}
			if len(items[0].Attachments) == 0 && len(storedItems[0].Attachments) > 0 {
				items[0].Attachments = storedItems[0].Attachments
			}
			// Restore clean user text if replay added synthetic attachment/context markers.
			if storedItems[0].Text != "" && items[0].Text != storedItems[0].Text &&
				canonicalReplayUserText(storedItems[0].Text) == strings.TrimSpace(strings.ReplaceAll(storedItems[0].Text, "\r\n", "\n")) &&
				sameReplayedUserInput(storedItems[0], items[0]) {
				items[0].Text = storedItems[0].Text
			}
			if keepID && items[0].Text == storedItems[0].Text {
				items[0].PromptSpans = storedItems[0].PromptSpans
			}
		}

		storedReply, hasStoredReply := lastAssistantMessage(storedItems)
		replayReplyIdx := lastAssistantIndex(items)
		hasReplayReply := replayReplyIdx >= 0
		sameReply, exactReply := assistantRepliesMatch(items, storedItems)
		noNewReply := sameReply || (!hasStoredReply && !hasReplayReply)

		switch src.turn.Status {
		case "failed", "interrupted":
			if noNewReply {
				dst.Status = src.turn.Status
				if dst.FailureCode == "" {
					dst.FailureCode = src.turn.FailureCode
				}
			}
		case "inProgress":
			if noNewReply {
				if isLastPrior && sessionStatus == "failed" {
					dst.Status = "failed"
					if dst.FailureCode == "" && src.turn.FailureCode == "" {
						dst.FailureCode = "hostRestarted"
					}
				} else {
					dst.Status = "interrupted"
				}
				if dst.FailureCode == "" {
					dst.FailureCode = src.turn.FailureCode
				}
			}
		}
		if isLastReplay && dst.Status == "completed" && !hasReplayReply && (sessionStatus == "failed" || sessionStatus == "interrupted") {
			dst.Status = sessionStatus
		}

		if noNewReply {
			if dst.QuotaGroup == "" && src.turn.FailureCode == provider.UsageLimitExceeded {
				dst.QuotaGroup = src.turn.QuotaGroup
			}
			if dst.DurationMS == nil {
				dst.DurationMS = src.turn.DurationMS
			}
			if dst.FailureCode == "" {
				dst.FailureCode = src.turn.FailureCode
			}
			preferStoredItems := false
			if hasStoredReply && sameReply {
				if !hasToolItems(items) && (hasToolItems(storedItems) || !exactReply) {
					preferStoredItems = true
				} else if countToolItems(storedItems) > countToolItems(items) ||
					(!exactReply && countAssistantItems(storedItems) > countAssistantItems(items)) {
					preferStoredItems = true
				}
			} else if !hasStoredReply && !hasReplayReply && (hasToolItems(storedItems) || hasErrorItems(storedItems)) {
				if countToolItems(storedItems) >= countToolItems(items) {
					preferStoredItems = true
				}
			}
			if preferStoredItems {
				copied := append([]provider.Item(nil), storedItems...)
				if len(items) > 0 && len(copied) > 0 && items[0].Role == "user" && copied[0].Role == "user" && !sameReplayedUserInput(copied[0], items[0]) {
					copied[0].Text = items[0].Text
					copied[0].PromptSpans = nil
				}
				dst.Items = copied
				return
			}
			if hasStoredReply && sameReply {
				retainAssistantTimestamps(items, storedItems, storedReply)
			}
			if dst.Status == "failed" && !hasErrorItems(items) {
				for _, item := range storedItems {
					if item.Role == "system" && item.Type == "error" {
						dst.Items = append(dst.Items, item)
					}
				}
			}
		}
	}

	// Pass 1: align the verified turn prefix (preserving turn IDs).
	// Allow collapsing consecutive user-only stored turns merged by ACP replay
	// and skipping uncommitted/non-replied prior turns without crossing a
	// genuinely changed user prompt.
	i, j := 0, 0
	for i < len(replay) && j < len(prior) {
		items := replay[i].Items
		if len(items) == 0 || items[0].Role != "user" {
			break
		}
		if len(prior[j].items) > 0 && sameReplayedUserInput(prior[j].items[0], items[0]) {
			applyStoredTurn(&replay[i], prior[j], true, i == len(replay)-1, j == len(prior)-1)
			i++
			j++
			continue
		}
		// Check whether ACP replay concatenated prior[j..j+k-1] because the
		// earlier user turns had no replayed assistant reply in between.
		if k := matchMergedPriorUserTurns(prior[j:], items[0]); k >= 2 {
			target := prior[j+k-1]
			if len(target.items) > 0 && target.items[0].TimestampMS == nil && len(prior[j].items) > 0 {
				target.items[0].TimestampMS = prior[j].items[0].TimestampMS
			}
			applyStoredTurn(&replay[i], target, true, i == len(replay)-1, j+k-1 == len(prior)-1)
			i++
			j += k
			continue
		}
		// Check whether an interrupted/uncommitted stored turn (with no
		// assistant reply) was omitted by native ACP history.
		if skipped := skipUnrepliedPriorTurn(prior[j:], items[0]); skipped > 0 {
			j += skipped
			applyStoredTurn(&replay[i], prior[j], true, i == len(replay)-1, j == len(prior)-1)
			i++
			j++
			continue
		}
		break
	}

	// Pass 2: if an earlier turn diverged (e.g. legacy replay formatting drift),
	// never cross its turn ID boundary, but still recover timestamps, durations,
	// tools and trailing failure status for subsequent turns whose user input
	// AND non-empty assistant reply (or trailing uncompleted turn) match in order.
	for ; i < len(replay) && j < len(prior); i++ {
		items := replay[i].Items
		if len(items) == 0 || items[0].Role != "user" {
			continue
		}
		isLastReplay := i == len(replay)-1
		hasReplayReply := lastAssistantIndex(items) >= 0
		matched := -1
		for m := j; m < len(prior); m++ {
			if len(prior[m].items) == 0 || !sameReplayedUserInput(prior[m].items[0], items[0]) {
				continue
			}
			sameReply, _ := assistantRepliesMatch(items, prior[m].items)
			if sameReply {
				matched = m
				break
			}
			if isLastReplay && m == len(prior)-1 && !hasReplayReply && lastAssistantIndex(prior[m].items) < 0 &&
				(prior[m].turn.Status == "failed" || prior[m].turn.Status == "interrupted" || prior[m].turn.Status == "inProgress" ||
					sessionStatus == "failed" || sessionStatus == "interrupted") {
				matched = m
				break
			}
		}
		if matched >= 0 {
			applyStoredTurn(&replay[i], prior[matched], false, isLastReplay, matched == len(prior)-1)
			j = matched + 1
		}
	}

	// Final safety net: if the session itself ended failed/interrupted and the
	// last replayed turn still has no assistant reply, never mark it completed.
	if last := len(replay) - 1; last >= 0 && replay[last].Status == "completed" &&
		(sessionStatus == "failed" || sessionStatus == "interrupted") &&
		lastAssistantIndex(replay[last].Items) < 0 {
		replay[last].Status = sessionStatus
	}
	return nil
}

func canonicalReplayUserText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	if idx := strings.Index(s, "Additional directories selected for this project: ["); idx >= 0 {
		s = s[:idx]
	}
	for _, marker := range []string{"\n[Image output]\n", "\n[File output]\n", "\n[Audio output]\n", "[Image output]", "[File output]", "[Audio output]"} {
		s = strings.ReplaceAll(s, marker, "")
	}
	return strings.TrimSpace(s)
}

func isAttachmentSuffix(suffix string) bool {
	for line := range strings.Lines(strings.ReplaceAll(suffix, "\r\n", "\n")) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[Attachment:") ||
			strings.HasPrefix(trimmed, "[Image") ||
			strings.HasPrefix(trimmed, "[File") ||
			strings.HasPrefix(trimmed, "[Audio") ||
			strings.HasPrefix(trimmed, "- [Attachment:") {
			continue
		}
		return false
	}
	return true
}

func sameReplayedUserInput(stored, replayed provider.Item) bool {
	if stored.Role != "user" || replayed.Role != "user" {
		return false
	}
	if stored.Text == replayed.Text {
		return stored.Text != "" || len(stored.Attachments) > 0
	}
	cs := canonicalReplayUserText(stored.Text)
	cr := canonicalReplayUserText(replayed.Text)
	if cs != "" && cs == cr {
		return true
	}
	if cs == "" && cr == "" && len(stored.Attachments) > 0 {
		return true
	}
	if cs != "" && strings.HasPrefix(cr, cs) && isAttachmentSuffix(cr[len(cs):]) {
		return true
	}
	if cr != "" && strings.HasPrefix(cs, cr) && isAttachmentSuffix(cs[len(cr):]) {
		return true
	}
	return false
}

func compactText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func matchMergedPriorUserTurns(prior []storedReplayTurn, replayed provider.Item) int {
	if replayed.Role != "user" || len(prior) < 2 {
		return 0
	}
	target := compactText(canonicalReplayUserText(replayed.Text))
	if target == "" {
		return 0
	}
	var acc strings.Builder
	for k := range prior {
		if len(prior[k].items) == 0 || prior[k].items[0].Role != "user" {
			break
		}
		part := compactText(canonicalReplayUserText(prior[k].items[0].Text))
		if part == "" {
			break
		}
		acc.WriteString(part)
		cur := acc.String()
		if !strings.HasPrefix(target, cur) {
			break
		}
		if k >= 1 && cur == target {
			return k + 1
		}
		if lastAssistantIndex(prior[k].items) >= 0 {
			break
		}
	}
	return 0
}

func skipUnrepliedPriorTurn(prior []storedReplayTurn, replayed provider.Item) int {
	for k := 0; k < len(prior)-1; k++ {
		if lastAssistantIndex(prior[k].items) >= 0 || prior[k].turn.Status == "completed" {
			return 0
		}
		if len(prior[k+1].items) > 0 && sameReplayedUserInput(prior[k+1].items[0], replayed) {
			return k + 1
		}
	}
	return 0
}

func joinedAssistantText(items []provider.Item) string {
	var b strings.Builder
	for _, item := range items {
		if item.Role == "assistant" && item.Type == "agentMessage" {
			b.WriteString(item.Text)
		}
	}
	return b.String()
}

func assistantRepliesMatch(replay, stored []provider.Item) (matched bool, exact bool) {
	storedReply, hasStored := lastAssistantMessage(stored)
	replayReplyIdx := lastAssistantIndex(replay)
	if !hasStored || replayReplyIdx < 0 {
		return false, false
	}
	rText := replay[replayReplyIdx].Text
	sText := storedReply.Text
	if rText == sText {
		return true, true
	}
	rn := strings.TrimSpace(strings.ReplaceAll(rText, "\r\n", "\n"))
	sn := strings.TrimSpace(strings.ReplaceAll(sText, "\r\n", "\n"))
	if rn != "" && rn == sn {
		return true, true
	}
	rJoin := joinedAssistantText(replay)
	sJoin := joinedAssistantText(stored)
	if rJoin != "" && rJoin == sJoin {
		return true, false
	}
	rc := compactText(rJoin)
	sc := compactText(sJoin)
	if rc != "" && rc == sc {
		return true, false
	}
	return false, false
}

func lastAssistantIndex(items []provider.Item) int {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role == "assistant" && items[i].Type == "agentMessage" {
			return i
		}
	}
	return -1
}

func lastAssistantMessage(items []provider.Item) (provider.Item, bool) {
	if i := lastAssistantIndex(items); i >= 0 {
		return items[i], true
	}
	return provider.Item{}, false
}

func hasToolItems(items []provider.Item) bool {
	return countToolItems(items) > 0
}

func countToolItems(items []provider.Item) int {
	n := 0
	for _, item := range items {
		if item.Role == "tool" {
			n++
		}
	}
	return n
}

func countAssistantItems(items []provider.Item) int {
	n := 0
	for _, item := range items {
		if item.Role == "assistant" && item.Type == "agentMessage" {
			n++
		}
	}
	return n
}

func hasErrorItems(items []provider.Item) bool {
	for _, item := range items {
		if item.Role == "system" && item.Type == "error" {
			return true
		}
	}
	return false
}

func retainAssistantTimestamps(replay, stored []provider.Item, storedReply provider.Item) {
	var storedAssistant []provider.Item
	for _, item := range stored {
		if item.Role == "assistant" && item.Type == "agentMessage" && item.TimestampMS != nil {
			storedAssistant = append(storedAssistant, item)
		}
	}
	if len(storedAssistant) == 0 {
		return
	}
	used := 0
	for i := range replay {
		if replay[i].Role != "assistant" || replay[i].Type != "agentMessage" || replay[i].TimestampMS != nil {
			continue
		}
		rn := strings.TrimSpace(strings.ReplaceAll(replay[i].Text, "\r\n", "\n"))
		for j := used; j < len(storedAssistant); j++ {
			sn := strings.TrimSpace(strings.ReplaceAll(storedAssistant[j].Text, "\r\n", "\n"))
			if storedAssistant[j].Text == replay[i].Text || (rn != "" && rn == sn) {
				replay[i].TimestampMS = storedAssistant[j].TimestampMS
				used = j + 1
				break
			}
		}
	}
	if last := lastAssistantIndex(replay); last >= 0 && replay[last].TimestampMS == nil && storedReply.TimestampMS != nil {
		replay[last].TimestampMS = storedReply.TimestampMS
	}
}

// Pi and ZCode assign new IDs on native import. Only restore picker
// metadata on an exact match at the same turn position in this session.
// ZCode also needs the original session-scoped uploads.
func (p *Provider) retainImportedInputs(ctx context.Context, id string, turns []provider.Turn) error {
	if len(turns) == 0 {
		return nil
	}
	db, err := appdb.Open(p.path())
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT t.position,m.value FROM messages m JOIN turns t USING(env,provider,session,turn)
 WHERE m.env='@managed' AND m.provider=? AND m.session=? AND m.position=0
 AND (json_array_length(CAST(m.value AS TEXT),'$.attachments')>0 OR json_array_length(CAST(m.value AS TEXT),'$.promptSpans')>0)`, p.id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pos int
		var raw []byte
		if err := rows.Scan(&pos, &raw); err != nil {
			return err
		}
		if pos < 0 || pos >= len(turns) {
			continue
		}
		var prior provider.Item
		if err := json.Unmarshal(raw, &prior); err != nil {
			return err
		}
		if prior.Role != "user" {
			continue
		}
		for j, item := range turns[pos].Items {
			if item.Role != "user" {
				continue
			}
			if item.Text == prior.Text {
				turns[pos].Items[j].PromptSpans = prior.PromptSpans
			}
			if p.def.Protocol == "zcode" && len(item.Attachments) == 0 && (item.Text == prior.Text || item.Text == zcodeAttachmentOnly && prior.Text == "") {
				turns[pos].Items[j].Text = prior.Text
				turns[pos].Items[j].Attachments = prior.Attachments
			}
			break
		}
	}
	return rows.Err()
}
