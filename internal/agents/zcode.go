package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
	"github.com/monkeyWie/reignhub/pkg/codediff"
)

func zcodeCLI() config.Agent {
	return config.Agent{Name: "ZCode", Protocol: "zcode", Command: "zcode", Args: []string{"app-server"}}
}

// One private executor handles one ReignHub turn. A stop is repeated because
// the runtime ignores one that lands before the turn holds its prompt lock.
const (
	zcodeHandshakeTimeout = 30 * time.Second
	zcodeSendTimeout      = 30 * time.Second
	zcodeStopInterval     = 500 * time.Millisecond
	zcodeStopAttempts     = 10
)

// zcodeAccountAuth answers the asks a hosted app-server directs at its host
// around an account-model request. ZCode Desktop fills this role for the agents
// it owns; without one, subscription models are listed but cannot run here.
// Errors are fixed, non-sensitive sentences: the runtime repeats them as the
// turn's error.
type zcodeAccountAuth interface {
	requestAuth(context.Context, zcodeRuntimeHeadersAsk) (zcodeRequestAuth, error)
	cipher(context.Context, string, string) (string, error)
}

type zcodeRuntime struct {
	host           *Provider
	localID        string
	client         *rpc.Client
	mu             sync.Mutex
	native         string
	turnDone       chan error
	authFailure    error // why request credentials were refused for this turn
	cancelled      bool
	turnCtx        context.Context
	standalone     bool
	newSession     bool
	mode, cwd      string
	stopStandalone context.CancelFunc
	settings       zcodeSettings
	catalogSlot    chan struct{}
	catalogCWD     string
	catalogAccount string
	catalogAt      time.Time
	catalog        zcodeSettings
	account        string // fingerprint of the overlay this process last received
	memory         bool
	v4             bool
	// 0 sends every preference, 1 drops the one runtimes before 4.0 reject and
	// 2 is the reply every runtime accepts.
	preferencesLevel int
}

func newZCode(ctx context.Context, p *Provider, id string) (*zcodeRuntime, error) {
	cmd, err := agentCommand(p.life, p.sessionDefinition(id), nil, "")
	if err != nil {
		return nil, err
	}
	r := &zcodeRuntime{host: p, localID: id, catalogSlot: make(chan struct{}, 1), memory: zcodeMemoryEnabled(zcodeDataDir(p.def))}
	client, err := rpc.StartStdio(cmd, r.observe)
	if err != nil {
		return nil, err
	}
	r.client = client
	ctx, cancel := context.WithTimeout(ctx, zcodeHandshakeTimeout)
	defer cancel()
	var response struct{ Sessions *[]json.RawMessage }
	if err = client.Call(ctx, "session/list", map[string]int{"limit": 1}, &response); err != nil || response.Sessions == nil {
		client.Close()
		if err == nil {
			err = errors.New("ZCode 未返回会话目录")
		}
		return nil, err
	}
	// Prefer the v4 command gateway when available (enables mid-turn guide/steer)
	// and fall back cleanly to v1 session/* on older runtimes.
	r.v4 = r.probeV4(ctx)
	// Each process owns its provider registry. Discovery is best effort: models
	// that need no account stay usable when the overlay cannot be pushed.
	_ = r.pushAccountConfig(ctx)
	return r, nil
}

func (r *zcodeRuntime) probeV4(ctx context.Context) bool {
	var response struct {
		Clock *struct {
			InstanceID string `json:"instanceId"`
		} `json:"clock"`
	}
	params := map[string]any{
		"commands": []map[string]any{{"sessionId": nil, "commandId": "reignhub-v4-probe"}},
		"clock":    true,
	}
	err := r.client.Call(ctx, "v4/commands/query", params, &response)
	return err == nil && response.Clock != nil && response.Clock.InstanceID != ""
}

func (r *zcodeRuntime) supportsV4() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.v4
}

func (r *zcodeRuntime) disableV4() {
	r.mu.Lock()
	r.v4 = false
	r.mu.Unlock()
}

func (r *zcodeRuntime) Close() error { return r.client.Close() }
func (r *zcodeRuntime) Alive() bool  { return r.client.Alive() }
func (r *zcodeRuntime) Capabilities() provider.Capabilities {
	return provider.Capabilities{Steer: r.supportsV4(), QueueInput: true, ImageInput: true, FileInput: true, Usage: r.host != nil && r.host.zcodeLogin != nil, ComposerSettings: true, History: true, Create: true, Send: true, Streaming: true, Interrupt: true, Approvals: true}
}

type zcodeV4Ack struct {
	CommandID  string `json:"commandId"`
	Status     string `json:"status"`
	ReasonCode string `json:"reasonCode"`
	Message    string `json:"message"`
	Result     *struct {
		Type     string `json:"type"`
		Delivery string `json:"delivery"`
		InputID  string `json:"inputId"`
	} `json:"result"`
}

func (r *zcodeRuntime) callV4Command(ctx context.Context, sessionID, cmdType string, payload map[string]any) (zcodeV4Ack, error) {
	var ack zcodeV4Ack
	params := map[string]any{
		"commandId": device.Random()[:16],
		"clientId":  "reignhub",
		"sessionId": sessionID,
		"type":      cmdType,
		"payload":   payload,
		"issuedAt":  time.Now().UnixMilli(),
	}
	err := r.client.Call(ctx, "v4/command", params, &ack)
	return ack, err
}

func zcodeMethodNotFound(err error) bool {
	var refused *rpc.Error
	return errors.As(err, &refused) && refused.Code == -32601
}

func (r *zcodeRuntime) Steer(ctx context.Context, text string) error {
	r.mu.Lock()
	v4, standalone, id, active := r.v4, r.standalone, r.native, r.turnDone != nil
	r.mu.Unlock()
	if !v4 || standalone {
		return errors.New("请等待 ZCode 完成当前回复")
	}
	if id == "" || !active {
		return provider.ErrTurnChanged
	}
	steerCtx, cancel := context.WithTimeout(ctx, zcodeSendTimeout)
	ack, err := r.callV4Command(steerCtx, id, "sendText", map[string]any{
		"text":              text,
		"requestedDelivery": "guide",
	})
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if zcodeMethodNotFound(err) {
			r.disableV4()
			return errors.New("当前 ZCode 版本不支持生成中插话")
		}
		return r.sendFailure(err)
	}
	if ack.Status == "" {
		return errZCodeSendUnconfirmed
	}
	if ack.Status != "accepted" {
		msg := strings.ToLower(ack.Message)
		if ack.ReasonCode == "activePrompt" || strings.Contains(msg, "no_active_turn") || strings.Contains(msg, "turn_not_steerable") {
			return provider.ErrTurnChanged
		}
		if known := ack.rejection(); known != nil {
			return known
		}
		return errors.New("ZCode 未接受插话消息")
	}
	return nil
}

func (r *zcodeRuntime) Open(ctx context.Context, cwd, native string) (string, error) {
	if native != "" {
		// Resuming activates a conversation in this process. The access decision
		// that locks the directory and the composer keeps read-only ones untouched.
		row, err := r.lookup(ctx, native)
		if err != nil {
			return "", err
		}
		if row.writeAccess() == provider.WriteReadOnly {
			return "", provider.ErrSessionReadOnly
		}
	}
	method := "session/create"
	params := map[string]any{"workspace": map[string]string{"workspaceKey": cwd, "workspacePath": cwd}}
	if dirs := r.host.additionalDirectories(r.localID); len(dirs) > 0 {
		params["additionalDirectories"] = dirs
	}
	if native != "" {
		method = "session/resume"
		params["sessionId"] = native
	} else {
		params["persistence"] = "deferred"
	}
	var snapshot zcodeSnapshot
	if err := r.create(ctx, method, params, &snapshot); err != nil {
		return "", err
	}
	id := snapshot.Session.SessionID
	if id == "" || native != "" && native != id || snapshot.Protocol.Name != "ZCode Protocol" || snapshot.Protocol.Version != 1 {
		return "", errors.New("ZCode 会话协议不匹配")
	}
	if native != "" {
		state := zcodeSummary{SessionKind: snapshot.Session.SessionKind, Status: snapshot.Session.Status}
		if state.writeAccess() != provider.WriteAllowed {
			return "", provider.ErrSessionReadOnly
		}
	}
	r.mu.Lock()
	r.native = id
	r.newSession = native == ""
	r.settings = snapshot.Settings
	current := r.settings.Model.Current.ProviderID
	if current == "" {
		current = snapshot.Settings.Model.LastUsed.ProviderID
	}
	if current == "" {
		for i := len(snapshot.Messages) - 1; i >= 0; i-- {
			m := snapshot.Messages[i].Info
			if m.Role == "user" && m.Model.ProviderID != "" {
				current = m.Model.ProviderID
				break
			}
		}
	}
	r.standalone = r.useStandalone(current)
	r.cwd, r.mode = cwd, snapshot.Settings.liveMode()
	r.mu.Unlock()
	params = map[string]any{"sessionId": id, "deliveryKind": "desktop-continuous"}
	if err := r.client.Call(ctx, "session/subscribe", params, nil); err != nil {
		return "", err
	}
	if native == "" {
		return "", nil
	} // ZCode persists a new session on its first input.
	return id, nil
}

// create resumes or creates a conversation with the preference set this runtime
// accepts. Runtimes before 4.0 reject the newer keys at the handshake, where
// nothing was resumed or persisted, so the call is repeated with an older set.
func (r *zcodeRuntime) create(ctx context.Context, method string, params map[string]any, snapshot *zcodeSnapshot) error {
	for {
		err := r.client.Call(ctx, method, params, snapshot)
		if !zcodeUnrecognizedPreference(err) {
			return err
		}
		r.mu.Lock()
		narrower := r.preferencesLevel < 2
		if narrower {
			r.preferencesLevel++
		}
		r.mu.Unlock()
		if !narrower {
			return err
		}
	}
}

// useStandalone selects the executor for a provider. The bundled CLI resolves
// account models through its own login. A host that answers the runtime's asks
// keeps every model on the ZCode Protocol, where permissions and questions
// reach the controller.
func (r *zcodeRuntime) useStandalone(providerID string) bool {
	return zcodeBundledCLI(r.host.def) && r.host.zcodeAuth == nil && (providerID == "" || strings.HasPrefix(providerID, "account:"))
}

func (r *zcodeRuntime) bindNewSession(id string) error {
	r.host.mu.Lock()
	s := r.host.sessions[r.localID]
	if s == nil || (s.NativeID != "" && s.NativeID != id) {
		r.host.mu.Unlock()
		return errors.New("ZCode 会话标识已改变")
	}
	s.NativeID = id
	r.host.mu.Unlock()
	return r.host.persist(r.localID)
}

// ZCode receives paths verified by the host's session-scoped input store.
type zcodeAttachment struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type zcodeV4Attachment struct {
	Ref      string `json:"ref"`
	FileName string `json:"fileName"`
	MIME     string `json:"mime"`
	Bytes    int64  `json:"bytes"`
}

func zcodeAttachments(paths []string) []zcodeAttachment {
	out := make([]zcodeAttachment, 0, len(paths))
	for _, path := range paths {
		kind := "file"
		switch strings.ToLower(filepath.Ext(path)) {
		case ".gif", ".jpeg", ".jpg", ".png", ".webp":
			kind = "image"
		case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi":
			kind = "video"
		case ".pdf":
			kind = "pdf"
		}
		out = append(out, zcodeAttachment{Type: kind, Path: path})
	}
	return out
}

func zcodeAttachmentMIME(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	}
	if typ := mime.TypeByExtension(filepath.Ext(path)); typ != "" {
		if semi := strings.IndexByte(typ, ';'); semi >= 0 {
			typ = strings.TrimSpace(typ[:semi])
		}
		if typ != "" {
			return typ
		}
	}
	return "application/octet-stream"
}

func zcodeV4Attachments(files []provider.Attachment, paths []string) []zcodeV4Attachment {
	out := make([]zcodeV4Attachment, 0, len(paths))
	for i, path := range paths {
		var name, mimeType string
		var size int64
		if i < len(files) {
			name, mimeType, size = strings.TrimSpace(files[i].Name), strings.TrimSpace(files[i].MIME), files[i].Size
		}
		if name == "" {
			name = filepath.Base(path)
		}
		if mimeType == "" {
			mimeType = zcodeAttachmentMIME(path)
		}
		if size <= 0 {
			if info, err := os.Stat(path); err == nil {
				size = info.Size()
			}
		}
		out = append(out, zcodeV4Attachment{Ref: path, FileName: name, MIME: mimeType, Bytes: size})
	}
	return out
}

// The standalone runtime requires nonempty prompt text. A neutral marker
// lets both native writers retain a user turn for an attachment-only prompt.
const zcodeAttachmentOnly = "📎"

func (r *zcodeRuntime) Prompt(ctx context.Context, text string, files []provider.Attachment, paths []string, model string) error {
	if len(files) > 0 && strings.TrimSpace(text) == "" {
		text = zcodeAttachmentOnly
	}
	if len(files) != len(paths) {
		return errors.New("ZCode 附件未就绪")
	}
	if model != "" {
		if err := r.configure(ctx, provider.ComposerChange{Control: "model", Value: model}); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	done := make(chan error, 1)
	r.turnDone = done
	r.turnCtx = ctx
	r.authFailure = nil
	standalone := r.standalone
	if standalone {
		r.stopStandalone = cancel
	}
	if r.cancelled {
		cancel()
	}
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.turnDone = nil; r.turnCtx = nil; r.stopStandalone = nil; r.mu.Unlock() }()
	if standalone {
		return r.standalonePrompt(ctx, text, paths)
	}
	return r.hostedPrompt(ctx, text, files, paths, done)
}

// hostedPrompt submits once on the original conversation and waits for its
// terminal event. A lost acknowledgement is never retried: the prompt may
// already be running, and a second submission would duplicate the user's turn.
func (r *zcodeRuntime) hostedPrompt(ctx context.Context, text string, files []provider.Attachment, paths []string, done <-chan error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.mu.Lock()
	id, newSession, useV4 := r.native, r.newSession, r.v4
	r.mu.Unlock()
	if newSession {
		if err := r.bindNewSession(id); err != nil {
			return err
		}
	}
	if err := r.submitHostedPrompt(ctx, id, text, files, paths, useV4); err != nil {
		return err
	}
	ticker := time.NewTicker(zcodeStopInterval)
	defer ticker.Stop()
	for stops := 0; ; {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-r.client.Done():
			// The read loop delivers the last event before publishing EOF.
			select {
			case err := <-done:
				return err
			default:
				return errZCodeReplyDisconnected
			}
		case <-ticker.C:
			r.mu.Lock()
			cancelled := r.cancelled
			r.mu.Unlock()
			if !cancelled {
				continue
			}
			if stops++; stops > zcodeStopAttempts {
				// The turn outlived repeated stops. Closing this owned executor ends it.
				return context.Canceled
			}
			stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = r.stopTurn(stopCtx, id)
			cancel()
		}
	}
}

func (r *zcodeRuntime) submitHostedPrompt(ctx context.Context, id, text string, files []provider.Attachment, paths []string, useV4 bool) error {
	if useV4 {
		payload := map[string]any{"text": text, "requestedDelivery": "startNow"}
		if len(paths) > 0 {
			payload["attachments"] = zcodeV4Attachments(files, paths)
		}
		sendCtx, cancel := context.WithTimeout(ctx, zcodeSendTimeout)
		ack, err := r.callV4Command(sendCtx, id, "sendText", payload)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			if ack.Status == "" {
				return errZCodeSendUnconfirmed
			}
			if ack.Status != "accepted" {
				return r.v4CommandFailure(ack)
			}
			return nil
		}
		if !zcodeMethodNotFound(err) {
			return r.sendFailure(err)
		}
		// Method not found confirms v4/command is unavailable on this runtime
		// and nothing ran, so falling back to v1 session/send cannot duplicate.
		r.disableV4()
	}
	sendCtx, cancel := context.WithTimeout(ctx, zcodeSendTimeout)
	var ack struct{ Accepted *bool }
	params := map[string]any{"sessionId": id, "content": text}
	if len(paths) > 0 {
		params["attachments"] = zcodeAttachments(paths)
	}
	err := r.client.Call(sendCtx, "session/send", params, &ack)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return r.sendFailure(err)
	}
	if ack.Accepted == nil {
		return errZCodeSendUnconfirmed
	}
	if !*ack.Accepted {
		return errors.New("ZCode 未接受消息")
	}
	return nil
}

func (r *zcodeRuntime) v4CommandFailure(ack zcodeV4Ack) error {
	if ack.ReasonCode == "activePrompt" || strings.Contains(strings.ToLower(ack.Message), "already running") {
		return errZCodeSessionBusy
	}
	if known := ack.rejection(); known != nil {
		return known
	}
	return errZCodeTurnFailed
}

func (ack zcodeV4Ack) rejection() error {
	if known := zcodeKnownError(ack.ReasonCode); known != nil {
		return known
	}
	return zcodeKnownError(ack.Message)
}

func (r *zcodeRuntime) stopTurn(ctx context.Context, id string) error {
	if r.supportsV4() {
		_, err := r.callV4Command(ctx, id, "stop", map[string]any{})
		if err == nil || !zcodeMethodNotFound(err) {
			return err
		}
		r.disableV4()
	}
	return r.client.Call(ctx, "session/stop", map[string]string{"sessionId": id}, nil)
}

// sendFailure separates a refusal the runtime delivered from a submission with
// no answer. Only the former is known not to have reached the conversation.
func (r *zcodeRuntime) sendFailure(err error) error {
	var refused *rpc.Error
	if !errors.As(err, &refused) {
		return errZCodeSendUnconfirmed
	}
	if refused.Code == -32010 || strings.Contains(strings.ToLower(refused.Message), "already running") {
		return errZCodeSessionBusy
	}
	if known := zcodeKnownError(refused.Message); known != nil {
		return known
	}
	return errZCodeTurnFailed
}

func (r *zcodeRuntime) Cancel(ctx context.Context) error {
	r.mu.Lock()
	id := r.native
	r.cancelled = true
	standalone, stop := r.standalone, r.stopStandalone
	r.mu.Unlock()
	if standalone {
		if stop != nil {
			stop()
		}
		return nil
	}
	if id == "" {
		return nil
	}
	return r.stopTurn(ctx, id)
}

func (r *zcodeRuntime) observe(m rpc.Message, reply func(context.Context, any) error) {
	if len(m.ID) > 0 {
		r.serve(m.Method, m.Params, reply)
		return
	}
	r.consume(m)
}

// consume projects the subscribed event stream onto the open ReignHub turn.
func (r *zcodeRuntime) consume(m rpc.Message) {
	r.mu.Lock()
	id, done, cancelled := r.native, r.turnDone, r.cancelled
	r.mu.Unlock()
	if m.Method != "session/event" && m.Method != "state.updated" {
		return
	}
	var event struct {
		SessionID, Type, Reason string
		Payload                 zcodeEventPayload
		Patch                   struct{ Permission struct{ Mode string } }
	}
	if json.Unmarshal(m.Params, &event) != nil || event.SessionID != id || id == "" {
		return
	}
	if m.Method == "state.updated" && event.Patch.Permission.Mode != "" {
		r.mu.Lock()
		changed := r.mode != event.Patch.Permission.Mode
		r.mode = event.Patch.Permission.Mode
		r.mu.Unlock()
		if changed {
			r.host.log.Publish(provider.StreamEvent{Kind: "composerSettings", SessionID: r.localID})
		}
	}
	if done == nil {
		return
	}
	terminal := func(err error) {
		if cancelled {
			err = context.Canceled
		}
		if err == errZCodeTurnFailed {
			// The runtime words a refused credential its own way; the
			// refusal itself is the more precise outcome.
			r.mu.Lock()
			err = cmp.Or(r.authFailure, err)
			r.mu.Unlock()
		}
		select {
		case done <- err:
		default: // A later terminal notification for the same turn changes nothing.
		}
	}
	switch {
	case m.Method == "state.updated" && (event.Reason == "prompt_completed" || event.Reason == "prompt_failed"):
		var err error
		if event.Reason == "prompt_failed" {
			err = event.Payload.failure()
		}
		terminal(err)
	case m.Method != "session/event":
	case event.Type == "model.streaming" && event.Payload.Kind == "text_delta":
		r.host.text(r.localID, event.Payload.Delta)
	case event.Type == "tool.updated":
		r.tool(event.Payload)
	case event.Type == "turn.failed":
		terminal(event.Payload.failure())
	case event.Type == "turn.completed":
		var err error
		switch event.Payload.ResultType {
		case "cancelled":
			err = context.Canceled
		case "", "success":
		default:
			err = errZCodeTurnFailed
		}
		terminal(err)
	}
}

// tool reports a tool's lifecycle, not its output. A nested sub-agent's calls
// stay behind the card of the agent that owns them.
func (r *zcodeRuntime) tool(p zcodeEventPayload) {
	if p.ToolCallID == "" || p.Source == "subagent" {
		return
	}
	var title, status, kind string
	switch p.Kind {
	case "scheduled":
		title, kind, status = zcodeToolTitle(p.ToolName, p.Input), zcodeToolKind(p.ToolName), "inProgress"
	case "started":
		status = "inProgress"
	case "result":
		status = "completed"
	case "error":
		status = "failed"
	default:
		return // progress and batch frames carry output, not lifecycle
	}
	var changes []codediff.File
	if p.Kind == "scheduled" && kind == "edit" {
		if path := editPath(p.Input); path != "" {
			changes = []codediff.File{{Path: path, Unavailable: true}}
		}
	}
	if p.Kind == "result" {
		changes = p.Result.Display.changes()
	}
	r.host.updateTool(r.localID, toolItem(p.ToolCallID, title, status, kind, changes))
}

// zcodeToolKind maps a native tool onto the activity the shared UI names.
func zcodeToolKind(name string) string {
	switch name {
	case "Read":
		return "read"
	case "Glob":
		return "list"
	case "Grep":
		return "search"
	case "Bash", "KillShell":
		return "command"
	case "Write", "Edit", "ApplyPatch", "NotebookEdit":
		return "edit"
	case "WebFetch", "WebSearch", "web_search":
		return "web"
	case "Agent", "Task":
		return "agent"
	}
	return "tool"
}

// zcodeToolTitle names a call by the input a reader recognizes. Tool output and
// unread inputs are never copied into the conversation.
func zcodeToolTitle(name string, input json.RawMessage) string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields)
	var keys []string
	switch name {
	case "Read", "Write", "Edit", "ApplyPatch", "NotebookEdit":
		keys = []string{"file_path", "path"}
	case "Bash":
		keys = []string{"command"}
	case "Grep", "Glob":
		keys = []string{"pattern", "path"}
	case "WebFetch":
		keys = []string{"url"}
	case "WebSearch", "web_search":
		keys = []string{"query"}
	case "Agent", "Task", "Skill":
		keys = []string{"description", "skill", "prompt"}
	}
	var detail string
	for _, key := range keys {
		var value string
		if json.Unmarshal(fields[key], &value) == nil && strings.TrimSpace(value) != "" {
			detail = strings.Join(strings.Fields(value), " ")
			break
		}
	}
	if detail == "" {
		return name
	}
	if runes := []rune(detail); len(runes) > 120 {
		detail = string(runes[:120]) + "…"
	}
	return name + ": " + detail
}

type zcodeSummary struct {
	SessionID, SessionKind, Title, Status, Mode string
	Model                                       zcodeSelection
	CreatedAt, UpdatedAt                        int64
	Workspace                                   struct{ WorkspacePath, RemoteSessionID, WorkspaceIdentity string }
}

// writeAccess is the one decision whether ReignHub may submit to a native
// conversation. Directory rows, probes, sends and settings changes all read it,
// so the list, the composer and the send guard cannot disagree. The directory
// probe stays read-only: a registration in another process says nothing about
// whether its conversation can safely be continued here.
func (s zcodeSummary) writeAccess() provider.WriteAccess {
	switch s.SessionKind {
	case "interactive", "fork": // conversations the user drives
	default:
		return provider.WriteReadOnly
	}
	switch s.Status {
	case "idle", "completed", "error":
		return provider.WriteAllowed
	}
	// running, waiting, paused and any status this build does not recognize
	return provider.WriteReadOnly
}

func (r *zcodeRuntime) SessionWriteAccess(ctx context.Context, id string) (provider.WriteAccess, error) {
	row, err := r.lookup(ctx, id)
	if err != nil {
		return provider.WriteUnconfirmed, err
	}
	return row.writeAccess(), nil
}

func (r *zcodeRuntime) lookup(ctx context.Context, id string) (zcodeSummary, error) {
	var result struct{ Sessions []zcodeSummary }
	if err := r.client.Call(ctx, "session/list", map[string]any{"sessionIds": []string{id}}, &result); err != nil {
		return zcodeSummary{}, err
	}
	for _, row := range result.Sessions {
		if row.SessionID == id {
			return row, nil
		}
	}
	return zcodeSummary{}, errors.New("ZCode 原会话不可用")
}

func (r *zcodeRuntime) Discover(ctx context.Context) ([]nativeSession, error) {
	// The overlay is best effort here as well: without a known provider table
	// the conversations stay listable and only account models go missing.
	_ = r.pushAccountConfig(ctx)
	const maxDirectory = 20000
	var result struct{ Sessions []zcodeSummary }
	if err := r.client.Call(ctx, "session/list", map[string]int{"limit": maxDirectory + 1}, &result); err != nil {
		return nil, err
	}
	if len(result.Sessions) > maxDirectory {
		return nil, fmt.Errorf("ZCode 会话超过 %d 个", maxDirectory)
	}
	var out []nativeSession
	for _, s := range result.Sessions {
		if s.SessionID == "" || (s.SessionKind != "interactive" && s.SessionKind != "fork") || s.Workspace.RemoteSessionID != "" || strings.HasPrefix(s.Workspace.WorkspaceIdentity, "remote:") {
			continue
		}
		out = append(out, nativeSession{ID: s.SessionID, WriteAccess: s.writeAccess(), CWD: s.Workspace.WorkspacePath, Title: s.Title, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt})
	}
	return out, nil
}
