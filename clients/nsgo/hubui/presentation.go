package hubui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/messagecontent"
)

type Directory struct {
	Key, Path, Title string
}
type Message struct {
	PromptSpans             provider.PromptSpans
	ID, Role, Text, Turn    string
	FailureCode             string
	Delivery, DeliveryError string
	Live                    bool
	Timestamp               int64
	DurationMS              *int64
	Attachments             []Object
	Tools                   []Object
	Details                 []Message
}

func activeTurn(t Object) Object {
	turns := objects(t["turns"])
	if len(turns) > 0 && str(turns[len(turns)-1], "status") == "inProgress" {
		return turns[len(turns)-1]
	}
	return nil
}
func visibleTool(item Object) bool {
	switch str(item, "type") {
	case "functionCallOutput", "hookPrompt", "contextCompaction", "enteredReviewMode", "exitedReviewMode":
		return false
	}
	return str(item, "role") == "tool"
}

type activitySummary struct {
	title, kind string
	running     bool
}

func summarizeActivity(m Message) activitySummary {
	return summarizeActivityFor(locales.Current(), m)
}

func summarizeActivityFor(l locales.Messages, m Message) activitySummary {
	counts := map[string]int{}
	order := []string{}
	var running activitySummary
	for _, tool := range m.Tools {
		acts := objects(tool["activities"])
		live := m.Live && str(tool, "status") == "inProgress"
		if len(acts) == 0 {
			acts = []Object{{"kind": "tool"}}
		}
		for _, a := range acts {
			kind := str(a, "kind")
			if counts[kind] == 0 {
				order = append(order, kind)
			}
			counts[kind]++
			if live {
				title := str(a, "title")
				if kind == "command" || kind == "execute" || title == "" || len(title) > 120 || strings.ContainsAny(title, "\r\n\u2028\u2029") {
					title = activityTypeFor(l, kind).label
				}
				running = activitySummary{title: l.ActivityRunningTitle(title), kind: kind, running: true}
			}
		}
	}
	if running.running {
		return running
	}
	parts := []string{}
	for _, kind := range order {
		parts = append(parts, fmt.Sprintf("%s %d", activityTypeFor(l, kind).label, counts[kind]))
	}
	kind := "tool"
	if len(order) == 1 {
		kind = order[0]
	} else if len(order) > 1 {
		kind = "group"
	}
	return activitySummary{title: strings.Join(parts, " · "), kind: kind}
}

func messageHasContent(item Object) bool {
	return strings.TrimSpace(str(item, "text")) != "" || len(objects(item["attachments"])) > 0
}

func terminalTurn(turn Object) bool {
	switch str(turn, "status") {
	case "completed", "failed", "interrupted":
		return true
	}
	return false
}

func foldsWork(turn Object) bool {
	if terminalTurn(turn) {
		for _, item := range objects(turn["items"]) {
			if str(item, "role") == "assistant" && str(item, "phase") != "commentary" && messageHasContent(item) {
				return true
			}
		}
	}
	return false
}

// Expand private in-memory process fragments in chronological order. Ordinary
// live and provider rows use their original slice without allocating.
func presentationItems(turn Object) []Object {
	items := objects(turn["items"])
	var expanded []Object
	for i, item := range items {
		if group, ok := item["_historyProcess"].([]Object); ok {
			if expanded == nil {
				expanded = append(make([]Object, 0, len(items)), items[:i]...)
			}
			expanded = append(expanded, group...)
		} else if expanded != nil {
			expanded = append(expanded, item)
		}
	}
	if expanded != nil {
		return expanded
	}
	return items
}

func messages(t Object) []Message {
	return messagesWithQuestions(t, nil)
}

func messagesWithQuestions(t Object, questions map[historyRowID]string) []Message {
	out := []Message{}
	active := str(activeTurn(t), "id")
	turns := objects(t["turns"])
	for _, turn := range turns {
		id := str(turn, "id")
		live := id != "" && id == active
		// Only fold explicit process messages after a terminal turn has a
		// visible answer. Unknown phases and incomplete history remain readable.
		fold := foldsWork(turn)
		// A tool-only failure can be the only evidence of actions already taken.
		foldTools := str(turn, "status") == "failed" || str(turn, "status") == "interrupted"
		var details []Message
		workRow, workGroups := -1, 0
		flushDetails := func() {
			if len(details) > 0 {
				if workRow < 0 {
					workRow = len(out)
					workGroups++
					out = append(out, Message{ID: id + "|work|" + details[0].ID, Role: "work", Turn: id})
				}
				out[workRow].Details = append(out[workRow].Details, details...)
				details = nil
			}
		}
		tools := []Object{}
		var integrationGroup bool
		flush := func(current bool) {
			if len(tools) > 0 {
				m := Message{ID: id + "|tools|" + str(tools[0], "id"), Role: "activity", Turn: id, Live: current, Tools: tools}
				if fold || (foldTools && !integrationGroup) {
					details = append(details, m)
				} else {
					out = append(out, m)
				}
				tools = nil
			}
		}
		items := presentationItems(turn)
		for i, item := range items {
			if key := questions[historyRowID{turn: id, item: str(item, "id")}]; key != "" {
				flush(false)
				flushDetails()
				workRow = -1
				out = append(out, Message{ID: "approval:" + key, Role: "question", Turn: id})
			}
			role := str(item, "role")
			if str(item, "type") == "contextCompaction" {
				flush(false)
				flushDetails()
				workRow = -1
				out = append(out, Message{ID: id + "|" + str(item, "id"), Role: "compaction", Turn: id})
				continue
			}
			if visibleTool(item) {
				// An integration run can move between applications. Changing
				// the target only updates its heading, never its row identity.
				integration := toolIntegration(item).kind != ""
				if len(tools) > 0 && integrationGroup != integration {
					flush(false)
				}
				if !live && !fold && !foldTools && !integration {
					continue
				}
				integrationGroup = integration
				tools = append(tools, item)
				continue
			}
			if role != "user" && role != "assistant" {
				continue
			}
			body := str(item, "text")
			attachments := objects(item["attachments"])
			if strings.TrimSpace(body) == "" && len(attachments) == 0 {
				continue
			}
			flush(false)
			if role == "assistant" && str(item, "phase") == "commentary" && len(attachments) == 0 && messagecontent.BrowserCompletion(body, live && i == len(items)-1) {
				continue
			}
			m := Message{ID: id + "|" + str(item, "id"), Role: role, Text: body, PromptSpans: messageSpans(item), Turn: id, Live: live && role == "assistant", Timestamp: number(item, "timestampMs"), Attachments: attachments}
			if fold && role == "assistant" && str(item, "phase") == "commentary" {
				details = append(details, m)
				continue
			}
			// One disclosure belongs to the turn. Steers remain visible in
			// order without acquiring their own process summary underneath.
			flushDetails()
			out = append(out, m)
		}
		// Only the activity group at the live tail represents the current work.
		// Earlier groups stop animating as soon as a later message arrives.
		flush(live)
		flushDetails()
		if str(turn, "status") == "failed" {
			out = append(out, Message{ID: "turn-failure:" + id, Role: "turnFailure", Turn: id, FailureCode: str(turn, "failureCode")})
		}
		if workRow >= 0 && workGroups == 1 && turn["durationMs"] != nil && number(turn, "durationMs") >= 0 {
			out[workRow].DurationMS = new(number(turn, "durationMs"))
		}
	}
	return out
}

var attachmentHeader = regexp.MustCompile(`(?m)^## [^\n]+?: (.+)$`)
var attachmentLink = regexp.MustCompile(`\]\(<([^>]+)>\)`)

func messageSpans(item Object) provider.PromptSpans {
	if item["promptSpans"] == nil || str(item, "role") != "user" {
		return nil
	}
	if spans, ok := item["promptSpans"].(provider.PromptSpans); ok {
		return spans
	}
	var spans provider.PromptSpans
	for _, v := range objects(item["promptSpans"]) {
		spans = append(spans, provider.PromptSpan{Start: int(number(v, "start")), End: int(number(v, "end")), Label: str(v, "label")})
	}
	return spans
}

func displayText(m Message) string {
	body := executionText(m)
	if m.Role == "user" {
		return m.PromptSpans.PlainText(body)
	}
	return body
}

// Delivery receipts compare the Agent input, never the shortened labels.
func executionText(m Message) string {
	body := m.Text
	if m.Role == "assistant" {
		return messagecontent.AssistantText(body, m.Live)
	}
	if m.Role != "user" || len(m.Attachments) == 0 {
		return body
	}
	return userMessageBody(m, nil)
}

// A verified input list takes precedence when a file is also linked in
// the visible prompt. Exclude those sources from link-only candidates.
func userMessageBody(m Message, candidates map[string]bool) string {
	body := m.Text
	// Older cached transcripts may contain a provider's synthetic image marker.
	// Remove only trailing markers backed by actual image attachments.
	for _, a := range m.Attachments {
		if str(a, "kind") == "image" {
			trimmed := strings.TrimSpace(body)
			for _, marker := range []string{"[localImage]", "[image]"} {
				if strings.HasSuffix(trimmed, marker) {
					body = strings.TrimSpace(strings.TrimSuffix(trimmed, marker))
					break
				}
			}
		}
	}
	sources := map[string]bool{}
	for _, a := range m.Attachments {
		sources[str(a, "source")] = true
	}
	const marker = "## My request:"
	if i := strings.Index(body, marker); i >= 0 && strings.HasPrefix(strings.TrimSpace(body), "# Files mentioned by the user:") {
		entries := attachmentHeader.FindAllStringSubmatch(body[:i], -1)
		valid := len(entries) > 0
		for _, e := range entries {
			valid = valid && sources[strings.TrimSpace(e[1])]
		}
		if valid {
			for _, e := range entries {
				delete(candidates, strings.TrimSpace(e[1]))
			}
			body = strings.TrimSpace(body[i+len(marker):])
		}
	}
	for _, upload := range []string{
		"ReignHub 上传的附件（已保存在本机，可按需读取）：",
		"Agent Hub 上传的附件（已保存在本机，可按需读取）：",
		"RAS 上传的附件（已保存在本机，可按需读取）：",
	} {
		if i := strings.Index(body, upload); i >= 0 {
			entries := attachmentLink.FindAllStringSubmatch(body[i:], -1)
			valid := len(entries) > 0
			for _, e := range entries {
				valid = valid && sources[e[1]]
			}
			if valid {
				for _, e := range entries {
					delete(candidates, e[1])
				}
				body = strings.TrimSpace(body[:i])
			}
		}
	}
	return body
}

func messageCopyText(m Message) string {
	if m.Role == "user" && len(m.PromptSpans) > 0 {
		request, _ := splitHistoryPrompt(strings.TrimRight(displayText(m), " \r\n\t"))
		return request
	}
	return messagePreviewText(m)
}

func messagePreviewText(m Message) string {
	text := displayText(m)
	if m.Role == "user" {
		return messagecontent.PlainText(messagecontent.Parse(text))
	}
	if m.Role == "assistant" {
		return messagecontent.AssistantPreview(text)
	}
	return text
}

// Retain one position per turn, with the last received value winning. Besides
// normal history reads, this repairs snapshots written with duplicated tails.
// Always return a new slice: published history belongs to the cache writer too.
func uniqueTurns(turns []Object) []Object {
	out := make([]Object, 0, len(turns))
	indices := make(map[string]int, len(turns))
	for _, turn := range turns {
		id := str(turn, "id")
		if i, ok := indices[id]; id != "" && ok {
			out[i] = turn
			continue
		}
		indices[id] = len(out)
		out = append(out, turn)
	}
	return out
}

func historyItemIndex(items []Object, id string) int {
	if id == "" {
		return -1
	}
	return slices.IndexFunc(items, func(item Object) bool { return str(item, "id") == id })
}

func mergeLatest(old, latest Object) Object {
	return mergeHistory(old, latest, true)
}

func mergeHistory(old, latest Object, keepLiveTail bool) Object {
	out := copyObject(latest)
	if queue, ok := latest["queue"].(Object); ok && queue != nil {
		out["queue"] = mergeMessageQueue(object(old["queue"]), queue)
	}
	previous, next := uniqueTurns(objects(old["turns"])), uniqueTurns(objects(latest["turns"]))
	// A recovered connection can first return its last persisted snapshot.
	// Preserve the live tail until a newer/final snapshot actually supersedes it.
	if keepLiveTail && activeTurn(old) != nil {
		if len(next) == 0 {
			out["turns"], out["nextCursor"] = previous, old["nextCursor"]
			return out
		}
		for i, turn := range previous {
			if str(turn, "id") == str(next[len(next)-1], "id") && i < len(previous)-1 {
				// A refreshed prefix can reorder known turns. Appending the whole
				// old suffix repeats those turns and can double it on each refresh.
				seen := make(map[string]bool, len(next))
				for _, turn := range next {
					seen[str(turn, "id")] = true
				}
				for _, turn := range previous[i+1:] {
					if id := str(turn, "id"); !seen[id] {
						seen[id] = true
						next = append(next, turn)
					}
				}
				break
			}
		}
	}
	byID := map[string]Object{}
	for _, turn := range previous {
		byID[str(turn, "id")] = turn
	}
	// Join a partial first turn only across a known item boundary in the
	// same epoch. Otherwise the incoming cursor owns the gap.
	partial := str(latest, "partialTurn")
	sameEpoch := str(old, "streamEpoch") == str(latest, "streamEpoch")
	joinedPartial := false
	if partial != "" && len(next) > 0 && str(next[0], "id") == partial && sameEpoch {
		prior := objects(byID[partial]["items"])
		items := objects(next[0]["items"])
		if len(items) > 0 {
			if j := historyItemIndex(prior, str(items[0], "id")); j >= 0 {
				first := copyObject(next[0])
				first["items"] = append(append([]Object{}, prior[:j]...), items...)
				next[0] = first
				out["nextCursor"], out["partialTurn"] = old["nextCursor"], old["partialTurn"]
				joinedPartial = true
			}
		}
	}
	for i, turn := range next {
		prior := byID[str(turn, "id")]
		// A status-only snapshot can follow a terminal error notification.
		if str(turn, "status") == "failed" && str(prior, "status") == "failed" && str(turn, "failureCode") == "" && str(prior, "failureCode") != "" {
			turn = copyObject(turn)
			turn["failureCode"] = prior["failureCode"]
			turn["quotaGroup"] = prior["quotaGroup"]
			next[i] = turn
		}
		if str(turn, "id") == partial && !joinedPartial {
			continue
		}
		if prior == nil || str(turn, "status") != "inProgress" {
			continue // A final snapshot is authoritative, including corrected text.
		}
		if str(prior, "status") != "inProgress" {
			// A current snapshot can correct a persisted terminal status or
			// describe a resumed turn. The stream reconciles its boundary and
			// replays newer events before merging; old status is not a veto.
			continue
		}
		merged := copyObject(turn)
		items := append([]Object{}, objects(prior["items"])...)
		if flag(old, "_localOlder") && len(previous) > 0 && str(previous[0], "id") == str(turn, "id") && len(items) > 0 {
			incoming := objects(turn["items"])
			for j, item := range incoming {
				if str(item, "id") == str(items[0], "id") {
					items = append(append([]Object{}, incoming[:j]...), items...)
					break
				}
			}
		}
		indices := map[string]int{}
		for j, item := range items {
			indices[str(item, "id")] = j
		}
		for _, item := range objects(turn["items"]) {
			j, exists := indices[str(item, "id")]
			if !exists {
				indices[str(item, "id")] = len(items)
				items = append(items, item)
				continue
			}
			value := copyObject(item)
			if text := str(items[j], "text"); strings.HasPrefix(text, str(item, "text")) {
				value["text"] = text
			}
			if str(items[j], "status") == "completed" && str(item, "status") == "inProgress" {
				value["status"] = "completed"
			}
			items[j] = value
		}
		merged["items"] = items
		next[i] = merged
	}
	out["turns"] = next
	anchor := -1
	if len(next) > 0 {
		for i, t := range previous {
			if str(t, "id") == str(next[0], "id") {
				anchor = i
				break
			}
		}
	}
	// The retained prefix carries a source cursor. A fresh replay epoch
	// can have a different owner or pagination base.
	oldEpoch, newEpoch := str(old, "streamEpoch"), str(latest, "streamEpoch")
	if anchor > 0 && (partial == "" || joinedPartial) && (oldEpoch == "" || newEpoch == "" || oldEpoch == newEpoch) {
		seen := map[string]bool{}
		for _, t := range next {
			seen[str(t, "id")] = true
		}
		kept := []Object{}
		for _, t := range previous[:anchor] {
			if !seen[str(t, "id")] {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			return out
		}
		out["turns"] = append(kept, next...)
		out["nextCursor"], out["partialTurn"] = old["nextCursor"], old["partialTurn"]
		if partial == "" && str(old, "partialTurn") == str(next[0], "id") {
			delete(out, "partialTurn")
		}
	}
	return out
}

// Event offsets are UTF-16, matching Codex and the shared event protocol.
// Snapshots can already contain an event; overlap must be idempotent.
func applyEvents(source Object, events []Object) (Object, bool) {
	if len(events) == 0 {
		return source, false
	}
	// Copy only the paths changed by this batch. Serializing the entire history
	// for every live delta blocks the UI loop on large conversations.
	out := copyObject(source)
	recency := number(object(source["session"]), "recencyAt")
	turns := append([]Object(nil), objects(source["turns"])...)
	indices := make(map[string]int, len(turns))
	for i, turn := range turns {
		indices[str(turn, "id")] = i
	}
	editable := map[string]bool{}
	reset := false
	for _, e := range events {
		kind := str(e, "kind")
		if kind == "snapshot" {
			reset = true
			continue
		}
		if kind == "queue" {
			if queue, ok := e["queue"].(Object); ok && queue != nil {
				out["queue"] = mergeMessageQueue(object(out["queue"]), queue)
			}
			continue
		}
		id := str(e, "turnId")
		if id == "" {
			continue
		}
		i, exists := indices[id]
		if !exists {
			i = len(turns)
			indices[id] = i
			turns = append(turns, Object{"id": id, "status": "inProgress", "items": []Object{}})
		}
		if !editable[id] {
			turns[i] = copyObject(turns[i])
			turns[i]["items"] = append([]Object(nil), objects(turns[i]["items"])...)
			editable[id] = true
		}
		turn := turns[i]
		terminal := str(turn, "status") == "completed" || str(turn, "status") == "failed" || str(turn, "status") == "interrupted"
		if kind == "turn" {
			// Explicit lifecycle events are ordered by the subscription cursor.
			// They may reopen a turn; item/text events alone must not do so.
			turn["status"] = e["status"]
			if str(e, "status") != "failed" {
				delete(turn, "failureCode")
				delete(turn, "quotaGroup")
			} else if code := str(e, "failureCode"); code != "" {
				turn["failureCode"] = code
				turn["quotaGroup"] = e["quotaGroup"]
			}
			turn["recencyAt"] = max(number(turn, "recencyAt"), number(e, "recencyAt"))
			recency = max(recency, number(turn, "recencyAt"))
			if e["durationMs"] != nil && number(e, "durationMs") >= 0 {
				turn["durationMs"] = e["durationMs"]
			} else if terminal && str(e, "status") == "inProgress" {
				delete(turn, "durationMs")
			}
			if str(e, "status") != "inProgress" {
				reset = true
			}
			continue
		}
		items := objects(turn["items"])
		index := -1
		for i, v := range items {
			if str(v, "id") == str(e, "itemId") {
				index = i
				break
			}
		}
		old := Object{}
		if index >= 0 {
			old = items[index]
		}
		next := copyObject(old)
		switch kind {
		case "item":
			if incoming := object(e["item"]); str(incoming, "type") == "turnDiff" || str(incoming, "role") == "tool" {
				delete(next, "fileChanges")
			}
			if terminal && str(object(e["item"]), "status") == "inProgress" {
				continue
			}
			for k, v := range object(e["item"]) {
				next[k] = v
			}
			partial := str(next, "status") == "" || str(next, "status") == "inProgress"
			if !terminal && partial && str(old, "phase") == str(next, "phase") && strings.HasPrefix(str(old, "text"), str(next, "text")) {
				next["text"] = old["text"]
			}
			if str(old, "status") == "completed" && str(next, "status") == "inProgress" {
				next["status"] = old["status"]
			}
		case "summary":
			if terminal {
				continue
			}
			next["id"] = e["itemId"]
			next["role"] = "reasoning"
			next["reasoningSummary"] = e["summary"]
		case "text":
			if terminal {
				continue
			}
			s, d := utf16.Encode([]rune(str(old, "text"))), utf16.Encode([]rune(str(e, "delta")))
			offset := int(number(e, "offset"))
			if offset < 0 || offset > len(s) {
				reset = true
				continue
			}
			overlap := min(len(s)-offset, len(d))
			if fmt.Sprint(s[offset:offset+overlap]) != fmt.Sprint(d[:overlap]) {
				reset = true
				continue
			}
			next["id"] = e["itemId"]
			if str(next, "role") == "" {
				next["role"] = "assistant"
			}
			next["text"] = string(utf16.Decode(append(s, d[overlap:]...)))
		default:
			continue
		}
		if str(next, "role") == "user" && str(next, "status") != "failed" && str(next, "status") != "rejected" {
			recency = max(recency, number(next, "timestampMs"))
		}
		if index < 0 {
			items = append(items, next)
		} else {
			items[index] = next
		}
		turn["items"] = items
	}
	out["turns"] = turns
	if recency > number(object(source["session"]), "recencyAt") {
		summary := copyObject(object(source["session"]))
		summary["recencyAt"] = recency
		out["session"] = summary
	}
	return out, reset
}
