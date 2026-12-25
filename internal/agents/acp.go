package agents

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/codediff"
)

type acpRuntime struct {
	account         provider.Usage
	host            *Provider
	localID         string
	fullAccess      bool
	basePermission  *provider.ComposerControl
	process         *process
	conn            *acp.ClientSideConnection
	init            acp.InitializeResponse
	mu              sync.Mutex
	native          acp.SessionId
	modes           *acp.SessionModeState
	config          []acp.SessionConfigOption
	replaying       bool
	replay          []provider.Turn
	replayDiffs     map[int]*acpTurnDiffTracker
	diffMu          sync.Mutex
	turnDiffs       acpTurnDiffTracker
	promptCancel    context.CancelFunc
	approvalContext context.Context
}

func newACP(ctx context.Context, p *Provider, id string) (runtimeAgent, error) {
	rt, err := newACPWithOptions(ctx, p, id, false)
	if err != nil {
		return nil, err
	}
	return rt, nil
}

func newACPWithOptions(ctx context.Context, p *Provider, id string, fullAccess bool) (*acpRuntime, error) {
	cwd := ""
	p.mu.Lock()
	if s := p.sessions[id]; s != nil {
		cwd = s.Session.CWD
	}
	p.mu.Unlock()
	var extra []string
	if fullAccess {
		flag := p.fullAccessFlag(ctx)
		if flag == "" {
			return nil, errors.New("当前 Agent 版本不支持完全访问启动参数")
		}
		extra = append(extra, flag)
	}
	proc, err := spawn(p.life, p.sessionDefinition(id), extra, cwd)
	if err != nil {
		return nil, err
	}
	r := &acpRuntime{host: p, localID: id, fullAccess: fullAccess, process: proc}
	r.conn = acp.NewClientSideConnection(r, proc.in, proc.out)
	r.conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	// Agents execute their own file and terminal tools. Do not claim client-side
	// FS/terminal capabilities that would silently bypass their permission model.
	r.init, err = r.conn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber, ClientInfo: &acp.Implementation{Name: "reignhub", Version: "1"}})
	if err == nil && r.init.ProtocolVersion != acp.ProtocolVersionNumber {
		err = fmt.Errorf("ACP 协议版本不兼容: %d", r.init.ProtocolVersion)
	}
	if err != nil {
		proc.Close()
		return nil, r.mapRequestError(err, provider.Usage{})
	}
	return r, nil
}
func (r *acpRuntime) Alive() bool {
	select {
	case <-r.conn.Done():
		return false
	default:
		return true
	}
}
func (r *acpRuntime) Capabilities() provider.Capabilities {
	return provider.Capabilities{Usage: r.host.standardAgyCLI() || r.host.id == "claude-code" && r.init.AgentCapabilities.Meta["authStatus"] != nil, SessionDelete: r.init.AgentCapabilities.SessionCapabilities.Delete != nil, ComposerSettings: true, MaxAttachmentBytes: 20 << 20, Streaming: true, History: true, Create: true, Send: true, QueueInput: true, Interrupt: true, Approvals: true, ImageInput: r.init.AgentCapabilities.PromptCapabilities.Image, FileInput: r.init.AgentCapabilities.PromptCapabilities.EmbeddedContext}
}

func (r *acpRuntime) deleteSession(ctx context.Context, native string) error {
	if r.init.AgentCapabilities.SessionCapabilities.Delete == nil || native == "" {
		return errors.New("此 Agent 不支持删除原会话")
	}
	_, err := r.conn.UnstableDeleteSession(ctx, acp.UnstableDeleteSessionRequest{SessionId: acp.SessionId(native)})
	var rejected *acp.RequestError
	// The SDK also maps transport loss and malformed replies to -32603.
	if err != nil && (!errors.As(err, &rejected) || rejected.Code == -32603) {
		return &removalOutcomeUnknown{err}
	}
	return err
}
func (r *acpRuntime) Open(ctx context.Context, cwd, native string) (string, error) {
	var directories []string
	if r.init.AgentCapabilities.SessionCapabilities.AdditionalDirectories != nil {
		directories = r.host.additionalDirectories(r.localID)
	}
	var modes *acp.SessionModeState
	var options []acp.SessionConfigOption
	if native != "" {
		if !r.init.AgentCapabilities.LoadSession {
			return "", errors.New("此 Agent 不支持恢复已有会话，请新建会话")
		}
		r.mu.Lock()
		r.native = acp.SessionId(native)
		r.replaying = true
		r.replayDiffs = map[int]*acpTurnDiffTracker{}
		r.mu.Unlock()
		resp, err := r.conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: acp.SessionId(native), Cwd: cwd, AdditionalDirectories: directories, McpServers: []acp.McpServer{}})
		r.mu.Lock()
		r.replaying = false
		replay := r.replay
		replayDiffs := r.replayDiffs
		r.replay = nil
		r.replayDiffs = nil
		r.mu.Unlock()
		if err != nil {
			return "", r.mapRequestError(err, provider.Usage{})
		}
		options = resp.ConfigOptions
		modes = resp.Modes
		if len(replay) > 0 {
			if err := r.host.retainReplayIDs(ctx, r.localID, replay); err != nil {
				return "", err
			}
			finalizeReplayDiffs(replay, replayDiffs, func(files []codediff.File) []codediff.File {
				return r.host.offloadDiffs(r.localID, files)
			})
			r.host.replaceHistory(r.localID, replay)
		}
	} else {
		resp, err := r.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, AdditionalDirectories: directories, McpServers: []acp.McpServer{}})
		if err != nil {
			return "", r.mapRequestError(err, provider.Usage{})
		}
		native = string(resp.SessionId)
		r.mu.Lock()
		r.native = resp.SessionId
		r.mu.Unlock()
		options = resp.ConfigOptions
		modes = resp.Modes
	}
	r.mu.Lock()
	if options != nil {
		r.config = options
	}
	if modes != nil {
		r.modes = modes
	}
	r.mu.Unlock()
	return native, nil
}
func (r *acpRuntime) Models() []provider.Model {
	r.mu.Lock()
	defer r.mu.Unlock()
	return acpModels(r.config)
}
func acpModels(options []acp.SessionConfigOption) []provider.Model {
	out := []provider.Model{}
	for _, o := range options {
		v := o.Select
		if v == nil || !(string(v.Id) == "model" || v.Category != nil && string(*v.Category) == "model") {
			continue
		}
		for _, choice := range selectChoices(v, "", "model") {
			out = append(out, provider.Model{ID: choice.ID, Name: choice.Label, Default: choice.ID == string(v.CurrentValue)})
		}
	}
	return out
}
func (r *acpRuntime) Prompt(ctx context.Context, text string, attachments []provider.Attachment, paths []string, model string) error {
	approvalContext, cancel := context.WithCancel(ctx)
	defer cancel()
	r.diffMu.Lock()
	r.turnDiffs = acpTurnDiffTracker{}
	r.diffMu.Unlock()
	r.mu.Lock()
	native := r.native
	r.promptCancel = cancel
	r.approvalContext = approvalContext
	account := r.account
	options := append([]acp.SessionConfigOption{}, r.config...)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.promptCancel = nil
		r.mu.Unlock()
		r.diffMu.Lock()
		r.turnDiffs = acpTurnDiffTracker{}
		r.diffMu.Unlock()
	}()
	if model != "" {
		found := false
		for _, o := range options {
			v := o.Select
			if v == nil || !(string(v.Id) == "model" || v.Category != nil && string(*v.Category) == "model") {
				continue
			}
			for _, m := range acpModels([]acp.SessionConfigOption{o}) {
				if m.ID == model {
					found = true
				}
			}
			if found && string(v.CurrentValue) == model {
				break
			}
			if found {
				resp, err := r.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: native, ConfigId: v.Id, Value: acp.SessionConfigValueId(model)}})
				if err != nil {
					return r.mapRequestError(err, provider.Usage{})
				}
				r.mu.Lock()
				r.config = resp.ConfigOptions
				r.mu.Unlock()
				break
			}
		}
		if !found {
			return errors.New("Agent 未提供所选模型")
		}
	}
	content := []acp.ContentBlock{acp.TextBlock(text)}
	if r.init.AgentCapabilities.SessionCapabilities.AdditionalDirectories == nil {
		if context := projectDirectoryContext(r.host.additionalDirectories(r.localID)); context != "" {
			content = append(content, acp.TextBlock(context))
		}
	}
	for i, a := range attachments {
		if i >= len(paths) {
			return errors.New("附件路径不存在")
		}
		data, err := os.ReadFile(paths[i])
		if err != nil {
			return err
		}
		if len(data) > 20<<20 {
			return errors.New("附件超过 20 MiB")
		}
		if a.Kind == "image" {
			if !r.init.AgentCapabilities.PromptCapabilities.Image {
				return errors.New("此 Agent 不支持图片输入")
			}
			content = append(content, acp.ContentBlock{Image: &acp.ContentBlockImage{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: a.MIME}})
		} else {
			if !r.init.AgentCapabilities.PromptCapabilities.EmbeddedContext {
				return errors.New("此 Agent 不支持文件输入")
			}
			resource := acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{Uri: "reignhub://attachment/" + a.ID, MimeType: &a.MIME, Blob: base64.StdEncoding.EncodeToString(data)}}
			if utf8.Valid(data) && (strings.HasPrefix(a.MIME, "text/") || a.MIME == "application/json") {
				resource = acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: "reignhub://attachment/" + a.ID, MimeType: &a.MIME, Text: string(data)}}
			}
			content = append(content, acp.ContentBlock{Resource: &acp.ContentBlockResource{Type: "resource", Resource: resource}})
		}
	}
	resp, err := r.conn.Prompt(ctx, acp.PromptRequest{SessionId: native, Prompt: content})
	if err == nil && resp.StopReason == "cancelled" {
		return context.Canceled
	}
	return r.mapRequestError(err, account)
}
func (r *acpRuntime) Cancel(ctx context.Context) error {
	r.mu.Lock()
	native := r.native
	cancel := r.promptCancel
	r.mu.Unlock()
	err := r.conn.Cancel(ctx, acp.CancelNotification{SessionId: native})
	if cancel != nil {
		cancel()
	}
	return err
}
func (r *acpRuntime) Steer(context.Context, string) error {
	return errors.New("ACP 不支持在生成中追加消息，请等待或停止生成")
}
func (r *acpRuntime) Close() error {
	if r == nil || r.process == nil {
		return nil
	}
	return r.process.Close()
}
func (r *acpRuntime) Discover(ctx context.Context) ([]nativeSession, error) {
	if !r.init.AgentCapabilities.LoadSession || r.init.AgentCapabilities.SessionCapabilities.List == nil {
		return nil, nil
	}
	var out []nativeSession
	cursor := ""
	seen := map[string]bool{}
	for len(out) < 10000 {
		req := acp.ListSessionsRequest{}
		if cursor != "" {
			req.Cursor = &cursor
		}
		resp, err := r.conn.ListSessions(ctx, req)
		if err != nil {
			return nil, err
		}
		for _, s := range resp.Sessions {
			title := "Agent 会话"
			if s.Title != nil && *s.Title != "" {
				title = *s.Title
			}
			updated := int64(0)
			if s.UpdatedAt != nil {
				if t, err := time.Parse(time.RFC3339Nano, *s.UpdatedAt); err == nil {
					updated = t.UnixMilli()
				}
			}
			out = append(out, nativeSession{ID: string(s.SessionId), CWD: s.Cwd, Title: title, UpdatedAt: updated})
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" || seen[*resp.NextCursor] {
			break
		}
		cursor = *resp.NextCursor
		seen[cursor] = true
	}
	return out, nil
}
func (r *acpRuntime) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	r.mu.Lock()
	valid := req.SessionId == r.native && r.localID != ""
	approvalContext := r.approvalContext
	r.mu.Unlock()
	cancelled := acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}
	if !valid {
		return cancelled, nil
	}
	options := []permissionOption{}
	for _, o := range req.Options {
		options = append(options, permissionOption{ID: string(o.OptionId), Name: o.Name, Kind: string(o.Kind)})
	}
	title := "Agent 请求授权"
	if req.ToolCall.Title != nil {
		title = *req.ToolCall.Title
	}
	if approvalContext != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(approvalContext, cancel)
		defer stop()
	}
	choice, err := r.host.permission(ctx, r.localID, title, options)
	if err != nil {
		return cancelled, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: acp.PermissionOptionId(choice)}}}, nil
}
func (r *acpRuntime) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	r.mu.Lock()
	if n.SessionId != r.native {
		r.mu.Unlock()
		return nil
	}
	u := n.Update
	if u.CurrentModeUpdate != nil && r.modes != nil {
		r.modes.CurrentModeId = u.CurrentModeUpdate.CurrentModeId
	}
	if u.ConfigOptionUpdate != nil {
		r.config = u.ConfigOptionUpdate.ConfigOptions
	}
	if r.replaying {
		r.replay = appendReplayWithDiffs(r.replay, u, r.replayDiffs)
		r.mu.Unlock()
		return nil
	}
	account := r.account
	r.mu.Unlock()
	if u.UsageUpdate != nil {
		r.observeUsage(account, u.UsageUpdate.Meta["_claude/rateLimit"])
	}
	if u.CurrentModeUpdate != nil || u.ConfigOptionUpdate != nil {
		r.host.log.Publish(provider.StreamEvent{Kind: "composerSettings", SessionID: r.localID})
	}
	if u.AgentMessageChunk != nil {
		r.host.text(r.localID, acpContentText(u.AgentMessageChunk.Content))
	}
	if item, diffs, ok := acpToolUpdate(u); ok {
		r.host.updateTool(r.localID, item)
		r.diffMu.Lock()
		changed := r.turnDiffs.observe(item.ID, item.Status, diffs)
		var files []codediff.File
		if changed {
			files = r.turnDiffs.compute(func(files []codediff.File) []codediff.File {
				return r.host.offloadDiffs(r.localID, files)
			})
		}
		r.diffMu.Unlock()
		if changed {
			r.host.updateTurnDiff(r.localID, files)
		}
	}
	if u.SessionInfoUpdate != nil {
		r.host.metadata(r.localID, u.SessionInfoUpdate.Title, u.SessionInfoUpdate.UpdatedAt)
	}
	return nil
}

func acpToolUpdate(u acp.SessionUpdate) (provider.Item, []acpRawDiff, bool) {
	var id, title, status, kind string
	var content []acp.ToolCallContent
	if t := u.ToolCall; t != nil {
		id, title, status, kind, content = string(t.ToolCallId), t.Title, string(t.Status), string(t.Kind), t.Content
	} else if t := u.ToolCallUpdate; t != nil {
		id, content = string(t.ToolCallId), t.Content
		if t.Title != nil {
			title = *t.Title
		}
		if t.Status != nil {
			status = string(*t.Status)
		}
		if t.Kind != nil {
			kind = string(*t.Kind)
		}
	} else {
		return provider.Item{}, nil, false
	}
	var diffs []acpRawDiff
	if content != nil {
		diffs = []acpRawDiff{}
		for _, c := range content {
			if d := c.Diff; d != nil && codediff.ValidPath(d.Path) {
				old := ""
				if d.OldText != nil {
					old = *d.OldText
				}
				diffs = append(diffs, acpRawDiff{path: d.Path, oldText: old, newText: d.NewText})
			}
		}
	}
	return toolItem(id, title, status, kind, nil), diffs, id != ""
}

func acpToolItem(u acp.SessionUpdate) (provider.Item, bool) {
	item, diffs, ok := acpToolUpdate(u)
	if !ok {
		return provider.Item{}, false
	}
	if diffs != nil {
		files := make([]codediff.File, 0, len(diffs))
		for _, d := range diffs {
			files = append(files, codediff.Compare(d.path, d.oldText, d.newText))
		}
		item.FileChanges = codediff.Bounded(files)
	}
	return item, true
}

func appendReplay(turns []provider.Turn, u acp.SessionUpdate) []provider.Turn {
	return appendReplayWithDiffs(turns, u, nil)
}

func appendReplayWithDiffs(turns []provider.Turn, u acp.SessionUpdate, trackers map[int]*acpTurnDiffTracker) []provider.Turn {
	if trackers != nil {
		if item, diffs, ok := acpToolUpdate(u); ok {
			if len(turns) > 0 {
				idx := len(turns) - 1
				upsertTool(&turns[idx], item)
				tracker := trackers[idx]
				if tracker == nil {
					tracker = &acpTurnDiffTracker{}
					trackers[idx] = tracker
				}
				tracker.observe(item.ID, item.Status, diffs)
			}
			return turns
		}
	} else if item, ok := acpToolItem(u); ok {
		if len(turns) > 0 {
			upsertTool(&turns[len(turns)-1], item)
		}
		return turns
	}
	role, text, attachment := "", "", false
	if u.UserMessageChunk != nil {
		role = "user"
		text, attachment = acpUserContentText(u.UserMessageChunk.Content)
	}
	if u.AgentMessageChunk != nil {
		role = "assistant"
		text = acpContentText(u.AgentMessageChunk.Content)
	}
	if role == "" || (text == "" && !attachment) {
		return turns
	}
	if len(turns) == 0 || role == "user" && len(turns[len(turns)-1].Items) > 0 && turns[len(turns)-1].Items[len(turns[len(turns)-1].Items)-1].Role != "user" {
		turns = append(turns, provider.Turn{ID: fmt.Sprintf("replay-%d", len(turns)), Status: "completed", Items: []provider.Item{}})
	}
	t := &turns[len(turns)-1]
	if len(t.Items) == 0 || t.Items[len(t.Items)-1].Role != role {
		typ := "agentMessage"
		if role == "user" {
			typ = "userMessage"
		}
		t.Items = append(t.Items, provider.Item{ID: fmt.Sprintf("%s-%d", t.ID, len(t.Items)), Role: role, Type: typ})
	}
	t.Items[len(t.Items)-1].Text += text
	return turns
}

func finalizeReplayDiffs(turns []provider.Turn, trackers map[int]*acpTurnDiffTracker, offload func([]codediff.File) []codediff.File) {
	for idx, tracker := range trackers {
		if idx < 0 || idx >= len(turns) || tracker == nil {
			continue
		}
		files := tracker.compute(offload)
		if len(files) == 0 {
			continue
		}
		turns[idx].Items = append(turns[idx].Items, provider.Item{
			ID:          "reignhub:turn-diff:" + turns[idx].ID,
			Role:        "system",
			Type:        "turnDiff",
			Status:      "completed",
			FileChanges: files,
		})
	}
}

// These services are intentionally not advertised during initialize.
func (r *acpRuntime) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound("fs/read_text_file")
}
func (r *acpRuntime) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound("fs/write_text_file")
}
func (r *acpRuntime) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
}
func (r *acpRuntime) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
}
func (r *acpRuntime) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
}
func (r *acpRuntime) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
}
func (r *acpRuntime) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
}

func acpUserContentText(c acp.ContentBlock) (string, bool) {
	switch {
	case c.Text != nil:
		return c.Text.Text, false
	case c.Image != nil, c.Audio != nil:
		return "", true
	case c.ResourceLink != nil:
		return "\n" + c.ResourceLink.Name + ": " + c.ResourceLink.Uri + "\n", false
	case c.Resource != nil:
		if b := c.Resource.Resource.BlobResourceContents; b != nil && strings.HasPrefix(b.Uri, "reignhub://attachment/") {
			return "", true
		}
		if t := c.Resource.Resource.TextResourceContents; t != nil {
			if strings.HasPrefix(t.Uri, "reignhub://attachment/") {
				return "", true
			}
			return t.Text, false
		}
		return "", true
	}
	return "", false
}

func acpContentText(c acp.ContentBlock) string {
	switch {
	case c.Text != nil:
		return c.Text.Text
	case c.Image != nil:
		return "\n[Image output]\n"
	case c.Audio != nil:
		return "\n[Audio output]\n"
	case c.ResourceLink != nil:
		return "\n" + c.ResourceLink.Name + ": " + c.ResourceLink.Uri + "\n"
	case c.Resource != nil:
		if t := c.Resource.Resource.TextResourceContents; t != nil {
			return t.Text
		}
		return "\n[File output]\n"
	}
	return ""
}
