package agents

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/codediff"
)

// Pi's native RPC is LF-delimited JSON; JSON strings containing U+2028/U+2029
// are data, not line separators. One reader handles replies and streaming events.
type piRuntime struct {
	host            *Provider
	permissionToken string
	permissionReady atomic.Bool
	permissionMode  provider.PermissionMode
	localID         string
	process         *process
	mu              sync.Mutex
	writeMu         sync.Mutex
	pending         map[string]chan map[string]json.RawMessage
	models          []provider.Model
	native          string
	previewFile     string
	done            chan struct{}
	settled         chan struct{}
	promptCancel    context.CancelFunc
	promptContext   context.Context
	failure         error
	directory       map[string]piDirectoryEntry // owned by the serialized discovery pass
}

const piApprovalExtension = `export default function (pi) {
 const token = process.env.REIGNHUB_PI_TOOL_GATE;
 const readTools = new Set(["read", "grep", "find", "ls"]);
 pi.on("session_start", (_event, ctx) => ctx.ui.notify(token, "info"));
 pi.on("tool_call", async (event, ctx) => {
  if (readTools.has(event.toolName)) {
   const tool = pi.getAllTools?.().find(t => t.name === event.toolName);
   if (tool?.sourceInfo?.path === "builtin:" + event.toolName) return;
  }
  const allowed = await ctx.ui.confirm(token + ":" + event.toolName, JSON.stringify(event.input), {signal:ctx.signal});
  if (!allowed) return {block:true, reason:"Declined in ReignHub"};
 });
}`

func newPi(ctx context.Context, p *Provider, id string, preview bool) (runtimeAgent, error) {
	if err := Validate(p.id, p.def); err != nil {
		return nil, err
	}
	dir := filepath.Join(p.dir, "pi", p.id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	extension := filepath.Join(dir, "reignhub-permissions.mjs")
	// Install before spawning any process that can load this module.
	p.piExtensionMu.Lock()
	existing, _ := os.ReadFile(extension)
	var installErr error
	if string(existing) != piApprovalExtension {
		installErr = os.WriteFile(extension, []byte(piApprovalExtension), 0600)
	}
	p.piExtensionMu.Unlock()
	if installErr != nil {
		return nil, installErr
	}
	cwd := ""
	native := filepath.Join(dir, "probe.jsonl")
	if id != "" {
		p.mu.Lock()
		s := p.sessions[id]
		if s != nil {
			cwd = s.Session.CWD
			native = s.NativeID
		}
		p.mu.Unlock()
		if native != "" && id == discoveredID(p.id, native) {
			if info, err := os.Stat(native); err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("Pi 会话文件已移除或暂时无法读取")
			}
		}
		if native == "" {
			native = filepath.Join(dir, id+".jsonl")
		}
	}
	// Isolate probe history and keep all real sessions durably resumable in Pi.
	extra := []string{"--mode", "rpc", "--extension", extension}
	if context := projectDirectoryContext(p.additionalDirectories(id)); context != "" {
		extra = append(extra, "--append-system-prompt", context)
	}
	previewFile := ""
	if id != "" {
		file := native
		if preview {
			var err error
			previewFile, err = piPreviewFile(ctx, native)
			if err != nil {
				return nil, err
			}
			file = previewFile
		}
		extra = append(extra, "--session", file)
	} else {
		extra = append(extra, "--no-session")
	}
	def := p.sessionDefinition(id)
	token := device.Random()
	def.Env["REIGNHUB_PI_TOOL_GATE"] = token
	proc, err := spawn(p.life, def, extra, cwd)
	if err != nil {
		if previewFile != "" {
			os.Remove(previewFile)
		}
		return nil, err
	}
	r := &piRuntime{host: p, permissionToken: token, localID: id, process: proc, previewFile: previewFile, pending: map[string]chan map[string]json.RawMessage{}, native: native, done: make(chan struct{})}
	if err := r.loadPermission(); err != nil {
		r.Close()
		return nil, err
	}
	go r.read()
	data, err := r.request(ctx, map[string]any{"type": "get_available_models"})
	if err != nil {
		r.Close()
		return nil, err
	}
	var models struct {
		Models []struct {
			ID, Name, Provider string
			Input              []string
			Reasoning          bool
			ThinkingLevelMap   map[string]*string
		}
	}
	if err := json.Unmarshal(data, &models); err != nil {
		r.Close()
		return nil, err
	}
	for _, m := range models.Models {
		encoded, _ := json.Marshal(map[string]string{"provider": m.Provider, "id": m.ID})
		model := provider.Model{ID: string(encoded), Name: cmp.Or(m.Name, m.ID), ImageInput: slices.Contains(m.Input, "image")}
		if m.Reasoning {
			model.Effort = piModelEffort(m.ThinkingLevelMap)
		}
		r.models = append(r.models, model)
	}
	return r, nil
}

// Pi's model catalogue uses an explicit null to disable a level. The two
// extended levels require a mapping, while the standard levels default on.
func piModelEffort(levels map[string]*string) *provider.ComposerControl {
	control := &provider.ComposerControl{ID: "effort", Kind: "effort", Label: "推理级别"}
	for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		mapped, specified := levels[level]
		if specified && mapped == nil || !specified && (level == "xhigh" || level == "max") {
			continue
		}
		control.Choices = append(control.Choices, provider.ComposerChoice{ID: level, Label: level})
	}
	if len(control.Choices) <= 1 {
		return nil
	}
	provider.NormalizeEffortControl(control)
	return control
}
func decodeValue(v any, out any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
func (r *piRuntime) Alive() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}
func (r *piRuntime) Capabilities() provider.Capabilities {
	return provider.Capabilities{ComposerSettings: true, MaxAttachmentBytes: 20 << 20, Streaming: true, History: true, Create: true, Send: true, Steer: true, QueueInput: true, Interrupt: true, Approvals: true, ImageInput: true}
}
func (r *piRuntime) Open(ctx context.Context, cwd, native string) (string, error) {
	if native != "" && native != r.native {
		return "", errors.New("Pi 会话路径不匹配")
	}
	if _, err := r.request(ctx, map[string]any{"type": "get_state"}); err != nil {
		return "", err
	}
	if native != "" {
		// Pi already resumed this file at startup. Reimporting a managed
		// transcript on each reopen replaces live turn IDs and drops tool rows.
		r.host.mu.Lock()
		s := r.host.sessions[r.localID]
		haveManagedHistory := s != nil && r.localID != discoveredID(r.host.id, native) &&
			s.start+len(s.Turns) > 0 && s.Session.Status != "interrupted"
		r.host.mu.Unlock()
		if haveManagedHistory {
			return r.native, nil
		}
		data, err := r.request(ctx, map[string]any{"type": "get_messages"})
		if err != nil {
			return "", err
		}
		var result struct{ Messages []piStoredMessage }
		if err := json.Unmarshal(data, &result); err != nil || result.Messages == nil {
			return "", errors.New("Pi 返回的会话历史无效")
		}
		turns := piHistory(result.Messages)
		if len(turns) > 0 || r.localID == discoveredID(r.host.id, native) {
			if err := r.host.retainImportedInputs(ctx, r.localID, turns); err != nil {
				return "", err
			}
			r.host.replaceHistory(r.localID, turns)
		}
	}
	return r.native, nil
}
func piHistory(messages []piStoredMessage) []provider.Turn {
	turns := []provider.Turn{}
	paths := map[string]string{}
	for _, m := range messages {
		if m.Role == "user" {
			clear(paths)
		}
		if m.Role == "assistant" {
			var calls []struct {
				Type, ID, Name string
				Arguments      json.RawMessage
			}
			if json.Unmarshal(m.Content, &calls) == nil {
				for _, call := range calls {
					if path := piEditPath(call.Name, call.Arguments); call.Type == "toolCall" && path != "" {
						paths[call.ID] = path
					}
				}
			}
		}
		if m.Role == "toolResult" && len(turns) > 0 {
			path := paths[m.ToolCallID]
			delete(paths, m.ToolCallID)
			if !m.IsError && path != "" {
				t := &turns[len(turns)-1]
				item := toolItem(m.ToolCallID, m.ToolName, "completed", "edit", piFileResult(path, m.Details))
				if m.Timestamp > 0 {
					item.TimestampMS = ptr(m.Timestamp)
				}
				upsertTool(t, item)
			}
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.Role == "user" {
			turns = append(turns, provider.Turn{ID: fmt.Sprintf("pi-%d", len(turns)), Status: "completed", Items: []provider.Item{}})
		}
		if len(turns) == 0 {
			continue
		}
		t := &turns[len(turns)-1]
		if m.Role == "assistant" {
			// A retry may supersede an earlier failure. Error-only messages
			// have no text but still determine the outcome of the turn.
			t.Status, t.FailureCode = "completed", ""
			switch m.StopReason {
			case "error":
				t.Status, t.FailureCode = "failed", piFailureCode(m.Provider, m.ErrorMessage)
			case "aborted":
				t.Status = "interrupted"
			}
		}
		text := m.text()
		if m.Role == "assistant" && text == "" {
			continue
		}
		typ := "agentMessage"
		if m.Role == "user" {
			typ = "userMessage"
		}
		item := provider.Item{ID: fmt.Sprintf("%s-%d", t.ID, len(t.Items)), Role: m.Role, Type: typ, Text: text}
		if m.Timestamp > 0 {
			item.TimestampMS = ptr(m.Timestamp)
		}
		t.Items = append(t.Items, item)
	}
	return turns
}
func (r *piRuntime) Models() []provider.Model {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]provider.Model{}, r.models...)
}
func (r *piRuntime) write(v any) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return json.NewEncoder(r.process.in).Encode(v)
}
func (r *piRuntime) request(ctx context.Context, v map[string]any) (json.RawMessage, error) {
	id := device.Random()[:16]
	v["id"] = id
	ch := make(chan map[string]json.RawMessage, 1)
	r.mu.Lock()
	r.pending[id] = ch
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	if err := r.write(v); err != nil {
		return nil, err
	}
	select {
	case msg := <-ch:
		var ok bool
		_ = json.Unmarshal(msg["success"], &ok)
		if !ok {
			var message string
			_ = json.Unmarshal(msg["error"], &message)
			return nil, piFailure("", message)
		}
		return msg["data"], nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.done:
		return nil, errors.New("Pi RPC 进程已退出")
	}
}
func (r *piRuntime) Prompt(ctx context.Context, text string, files []provider.Attachment, paths []string, model string) error {
	if !r.permissionReady.Load() {
		return errors.New("Pi 工具权限扩展尚未就绪")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.settled = make(chan struct{}, 1)
	settled := r.settled
	r.promptCancel = cancel
	r.promptContext = ctx
	r.failure = nil
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.settled = nil; r.promptCancel = nil; r.mu.Unlock() }()
	if model != "" {
		var chosen piModel
		if json.Unmarshal([]byte(model), &chosen) != nil || chosen.Provider == "" || chosen.ID == "" {
			return errors.New("Pi 模型标识无效")
		}
		state, err := r.state(ctx)
		if err != nil {
			return err
		}
		if chosen != state.Model {
			if _, err := r.request(ctx, map[string]any{"type": "set_model", "provider": chosen.Provider, "modelId": chosen.ID}); err != nil {
				return err
			}
		}
	}
	input := map[string]any{"type": "prompt", "message": text}
	images := []map[string]string{}
	for i, a := range files {
		if a.Kind != "image" {
			return errors.New("Pi 仅支持图片附件")
		}
		if i >= len(paths) {
			return errors.New("附件路径不存在")
		}
		data, err := os.ReadFile(paths[i])
		if err != nil {
			return err
		}
		if len(data) > 20<<20 {
			return errors.New("图片超过 20 MiB")
		}
		images = append(images, map[string]string{"type": "image", "mimeType": a.MIME, "data": base64.StdEncoding.EncodeToString(data)})
	}
	if len(images) > 0 {
		input["images"] = images
	}
	data, err := r.request(ctx, input)
	if err != nil {
		return err
	}
	var response struct{ Disposition string }
	_ = json.Unmarshal(data, &response)
	if response.Disposition == "handled" {
		return nil
	}
	select {
	case <-settled:
		r.mu.Lock()
		err = r.failure
		r.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return errors.New("Pi 在回复完成前退出")
	}
}
func (r *piRuntime) Cancel(ctx context.Context) error {
	_, err := r.request(ctx, map[string]any{"type": "abort"})
	r.mu.Lock()
	cancel := r.promptCancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return err
}
func (r *piRuntime) Steer(ctx context.Context, text string) error {
	_, err := r.request(ctx, map[string]any{"type": "steer", "message": text})
	return err
}
func (r *piRuntime) Close() error {
	err := r.process.Close()
	if r.previewFile != "" {
		if removeErr := os.Remove(r.previewFile); !os.IsNotExist(removeErr) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}
func (r *piRuntime) read() {
	defer close(r.done)
	reader := bufio.NewScanner(r.process.out)
	reader.Buffer(make([]byte, 64<<10), 32<<20)
	var timestamp int64
	var streamedItem string
	paths := map[string]string{}
	for reader.Scan() {
		var msg map[string]json.RawMessage
		if json.Unmarshal(reader.Bytes(), &msg) != nil {
			continue
		}
		var typ, id string
		_ = json.Unmarshal(msg["type"], &typ)
		_ = json.Unmarshal(msg["id"], &id)
		if typ == "response" {
			r.mu.Lock()
			ch := r.pending[id]
			r.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}
		switch typ {
		case "message_start":
			var m struct {
				Role      string
				Timestamp int64
			}
			_ = json.Unmarshal(msg["message"], &m)
			if m.Role == "assistant" {
				timestamp, streamedItem = m.Timestamp, ""
			}
		case "message_update":
			var e struct{ Type, Delta string }
			_ = json.Unmarshal(msg["assistantMessageEvent"], &e)
			if e.Type == "text_delta" && e.Delta != "" {
				if timestamp <= 0 {
					timestamp = time.Now().UnixMilli()
				}
				streamedItem = r.host.appendText(r.localID, e.Delta, timestamp, streamedItem == "")
			}
		case "message_end":
			var m struct {
				Role, Provider, StopReason, ErrorMessage string
				Timestamp                                int64
			}
			_ = json.Unmarshal(msg["message"], &m)
			if m.Role == "assistant" {
				r.host.finishPiTimestamp(r.localID, streamedItem, m.Timestamp)
				timestamp, streamedItem = 0, ""
				var failure error
				if m.StopReason == "error" {
					failure = piFailure(m.Provider, m.ErrorMessage)
				}
				r.mu.Lock()
				r.failure = failure
				r.mu.Unlock()
			}
		case "tool_execution_start", "tool_execution_end":
			var toolID, name string
			_ = json.Unmarshal(msg["toolCallId"], &toolID)
			_ = json.Unmarshal(msg["toolName"], &name)
			status := "in_progress"
			var changes []codediff.File
			if typ == "tool_execution_start" {
				if path := piEditPath(name, msg["args"]); path != "" {
					paths[toolID] = path
				}
			}
			if typ == "tool_execution_end" {
				status = "completed"
				var failed bool
				_ = json.Unmarshal(msg["isError"], &failed)
				if failed {
					status = "failed"
				} else if path := paths[toolID]; path != "" {
					var res struct{ Details json.RawMessage }
					_ = json.Unmarshal(msg["result"], &res)
					changes = piFileResult(path, res.Details)
				}
				delete(paths, toolID)
			}
			kind := "tool"
			switch name {
			case "read":
				kind = "read"
			case "ls":
				kind = "list"
			case "grep", "find":
				kind = "search"
			case "bash":
				kind = "command"
			case "edit", "write":
				kind = "edit"
			}
			r.host.updateTool(r.localID, toolItem(toolID, name, status, kind, changes))
		// Pi can emit agent_end before an automatic retry. Only the
		// session-level settlement confirms the final attempt's result.
		case "agent_settled":
			clear(paths)
			timestamp, streamedItem = 0, ""
			var aborted bool
			_ = json.Unmarshal(msg["aborted"], &aborted)
			r.mu.Lock()
			if aborted {
				r.failure = context.Canceled
			}
			if r.settled != nil {
				select {
				case r.settled <- struct{}{}:
				default:
				}
			}
			r.mu.Unlock()
		case "extension_ui_request":
			var method, message string
			_ = json.Unmarshal(msg["method"], &method)
			if method == "notify" {
				_ = json.Unmarshal(msg["message"], &message)
				if message == r.permissionToken {
					r.permissionReady.Store(true)
				}
			} else {
				go r.dialog(msg)
			}
		}
	}
}
func (r *piRuntime) dialog(msg map[string]json.RawMessage) {
	var id, method, title, message string
	_ = json.Unmarshal(msg["id"], &id)
	_ = json.Unmarshal(msg["method"], &method)
	_ = json.Unmarshal(msg["title"], &title)
	_ = json.Unmarshal(msg["message"], &message)
	if id == "" {
		return
	}
	if method != "confirm" && method != "select" && method != "input" && method != "editor" {
		return
	}
	// Only the managed tool hook can consume the session policy. Ordinary
	// confirmations from other extensions still go to the user.
	if tool, managed := strings.CutPrefix(title, r.permissionToken+":"); method == "confirm" && managed {
		r.mu.Lock()
		mode := r.permissionMode
		r.mu.Unlock()
		if mode != provider.PermissionAsk || !r.permissionReady.Load() {
			_ = r.write(map[string]any{"type": "extension_ui_response", "id": id, "confirmed": r.permissionReady.Load() && mode == provider.PermissionFull})
			return
		}
		title = "Allow " + tool + "?"
	}
	ctx, cancel := context.WithCancel(r.host.life)
	defer cancel()
	r.mu.Lock()
	promptContext := r.promptContext
	r.mu.Unlock()
	if promptContext != nil {
		stop := context.AfterFunc(promptContext, cancel)
		defer stop()
	}
	dialogDone := ctx.Done()
	go func() {
		select {
		case <-r.done:
			cancel()
		case <-dialogDone:
		}
	}()
	var timeout float64
	_ = json.Unmarshal(msg["timeout"], &timeout)
	if timeout > 0 {
		var deadlineCancel context.CancelFunc
		ctx, deadlineCancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
		defer deadlineCancel()
	}
	response := map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true}
	options := []permissionOption{}
	if method == "confirm" {
		options = []permissionOption{{ID: "yes", Name: "允许一次", Kind: "allow_once"}, {ID: "no", Name: "拒绝", Kind: "reject_once"}}
	} else if method == "select" {
		var values []string
		_ = json.Unmarshal(msg["options"], &values)
		for i, v := range values {
			options = append(options, permissionOption{ID: fmt.Sprint(i), Name: v})
		}
	}
	if method == "input" || method == "editor" {
		initial := ""
		_ = json.Unmarshal(msg["prefill"], &initial)
		choice, err := r.host.requestPermission(ctx, r.localID, title+"\n"+message, nil, &initial)
		if err == nil {
			delete(response, "cancelled")
			response["value"] = choice
		}
	}
	if len(options) > 0 {
		choice, err := r.host.permission(ctx, r.localID, title+"\n"+message, options)
		if err == nil {
			delete(response, "cancelled")
			if method == "confirm" {
				response["confirmed"] = choice == "yes"
			} else {
				for _, o := range options {
					if choice == o.ID {
						response["value"] = o.Name
					}
				}
			}
		}
	}
	_ = r.write(response)
}
