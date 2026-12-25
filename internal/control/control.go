// Package control is the transport-independent application API.
package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/terminal"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

type Request struct {
	scheduled    *QuotaJob
	ChildProfile string                      `json:"childProfile,omitempty"`
	PromptSpans  provider.PromptSpans        `json:"promptSpans,omitempty"`
	Targets      []ComposerTarget            `json:"targets,omitempty"`
	Resources    []provider.ComposerResource `json:"resources,omitempty"`
	Delegated    bool                        `json:"delegated,omitempty"`
	ReceiptOwner string                      `json:"-"`
	Cancel       string                      `json:"cancel,omitempty"`
	Progress     bool                        `json:"progress,omitempty"`
	Lifecycle    bool                        `json:"lifecycle,omitempty"`
	Probe        bool                        `json:"probe,omitempty"`
	Fresh        bool                        `json:"fresh,omitempty"`
	Params       json.RawMessage             `json:"params,omitempty"`
	Epoch        string                      `json:"epoch,omitempty"`
	After        int64                       `json:"after,omitempty"`
	ID           string                      `json:"id"`
	Revision     string                      `json:"revision,omitempty"`
	Method       string                      `json:"method"`
	Provider     string                      `json:"provider,omitempty"`
	Session      string                      `json:"session,omitempty"`
	Cursor       string                      `json:"cursor,omitempty"`
	Text         string                      `json:"text,omitempty"`
	Attachments  []string                    `json:"attachments,omitempty"`
	Model        string                      `json:"model,omitempty"`
	HistoryItems int                         `json:"historyItems,omitempty"`
	RecentTurns  int                         `json:"recentTurns,omitempty"`
	Turn         string                      `json:"turn,omitempty"`
	Approval     string                      `json:"approval,omitempty"`
	Options      provider.CreateOptions      `json:"options,omitempty"`
	Decision     provider.Decision           `json:"decision,omitempty"`
}

type Response struct {
	Code        string          `json:"code,omitempty"`
	Sequence    uint32          `json:"sequence,omitempty"`
	Partial     bool            `json:"partial,omitempty"`
	ID          string          `json:"id"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       string          `json:"error,omitempty"`
	Revision    string          `json:"revision,omitempty"`
	NotModified bool            `json:"notModified,omitempty"`
}

type Caller interface {
	Call(context.Context, Request, any) error
	Path() string
	Close() error
}

// LocalTarget identifies the in-process environment. It never enters pairing,
// discovery or the encrypted transport; it implements the same Caller contract.
const LocalTarget = "local"

type PeerStatus struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}
type HostFeatures struct {
	WebPreview       bool   `json:"webPreview,omitempty"`
	Terminal         bool   `json:"terminal,omitempty"`
	DeviceLink       bool   `json:"deviceLink,omitempty"`
	TerminalProfiles bool   `json:"terminalProfiles,omitempty"`
	Delegation       bool   `json:"delegation,omitempty"`
	Platform         string `json:"platform,omitempty"`
}

type NetworkStatus struct {
	HostFeatures
	State  string       `json:"state"`
	Relay  string       `json:"relay,omitempty"`
	Detail string       `json:"detail,omitempty"`
	Peers  []PeerStatus `json:"peers"`
}
type Dispatcher struct {
	Directory interface {
		SetDelegated(context.Context, string, string, bool) error
		Sessions(context.Context, provider.Provider, string, string) (provider.SessionPage, error)
	}
	Preview               *webpreview.Host
	Terminals             *terminal.Manager
	RemotePreviewAllowed  func() bool
	DeviceLinkAllowed     func() bool
	RemoteTerminalAllowed func() bool
	Assets                interface {
		Handle(context.Context, string, string, provider.AttachmentParams) (any, error)
		Input(scope, id string) (provider.Attachment, string, error)
	}
	mutations        mutationQueues
	Execute          func(Request, func() Response) Response
	QuotaGrant       func(peer string) string
	quota            *quotaScheduler
	Providers        map[string]provider.Provider
	ProviderEnabled  func(string) bool
	Network          func() NetworkStatus
	Local            func(context.Context, Request) (any, error)
	Sync             func(context.Context, provider.Provider, Request) (any, error)
	delegationMu     sync.RWMutex
	delegation       bool
	operationHistory func(context.Context, string, string, string, bool) (any, error)
	activityWatch    func(context.Context, string) (any, error)
	profileAccess    ProfileAccess
	composerTargets  func(context.Context) ([]ComposerTarget, error)
	profileTargets   func(context.Context) ([]ComposerTarget, error)
	delegationSkill  func() string
}

func (d *Dispatcher) HostFeatures() HostFeatures {
	d.delegationMu.RLock()
	delegation := d.delegation
	d.delegationMu.RUnlock()
	return HostFeatures{WebPreview: d.Preview != nil, Platform: runtime.GOOS, Terminal: d.Terminals != nil, DeviceLink: d.Terminals != nil && d.DeviceLinkAllowed != nil, TerminalProfiles: d.Terminals != nil && terminal.SupportsProfiles, Delegation: delegation}
}

func (d *Dispatcher) SetOperationHistory(read func(context.Context, string, string, string, bool) (any, error)) {
	d.delegationMu.Lock()
	defer d.delegationMu.Unlock()
	d.operationHistory = read
}

// SetActivityWatch publishes the host-owned Agent activity stream (Agent Swarm
// links and Device Link operations) to paired controllers. The setters are
// synchronized because network status and incoming RPCs can run while the
// local connection preference changes.
func (d *Dispatcher) SetActivityWatch(watch func(context.Context, string) (any, error)) {
	d.delegationMu.Lock()
	d.activityWatch = watch
	d.delegationMu.Unlock()
}

// SetDelegationEnabled advertises Agent Swarm independently of the activity
// stream, which also carries Device Link operations while Agent Swarm is off.
func (d *Dispatcher) SetDelegationEnabled(enabled bool) {
	d.delegationMu.Lock()
	d.delegation = enabled
	d.delegationMu.Unlock()
}

func (d *Dispatcher) Handle(ctx context.Context, r Request) Response {
	result, err := d.dispatch(ctx, r)
	if err == nil && d.Directory != nil {
		result, err = d.recordSessionRole(ctx, r, result)
	}
	if err == nil && strings.HasPrefix(r.Method, "deviceLink.") {
		err = d.checkDeviceLink(ctx)
	}
	if err == nil && strings.HasPrefix(r.Method, "terminal.") {
		if _, remote := ctx.Value(remoteIdentityKey{}).(string); remote && (d.RemoteTerminalAllowed == nil || !d.RemoteTerminalAllowed()) {
			err = &ResponseError{Code: "TERMINAL_DENIED", Message: "请在被控设备的「设置 → 连接」中开启远程终端"}
		}
	}
	out := Response{ID: r.ID}
	if err != nil {
		out.Error = err.Error()
		out.Code = ErrorCode(err)
		return out
	}
	out.Result, err = json.Marshal(workspace.Result(result))
	if err != nil {
		out.Error = err.Error()
	}
	if err == nil && ConditionalRead(r.Method) {
		digest := sha256.Sum256(out.Result)
		out.Revision = fmt.Sprintf("%x", digest)
		if r.Revision == out.Revision {
			out.NotModified = true
			out.Result = nil
		}
	}
	return out
}

// A child keeps its directory role for the lifetime of the session. Additional
// input may invalidate a task's result without changing the session's origin.
func (d *Dispatcher) recordSessionRole(ctx context.Context, r Request, result any) (any, error) {
	switch r.Method {
	case "create", "session.createMatched":
		if !r.Delegated {
			return result, nil
		}
		child, ok := result.(provider.Session)
		if !ok || child.ID == "" || d.Directory.SetDelegated(ctx, r.Provider, child.ID, true) != nil {
			return nil, &ResponseError{Code: WriteOutcomeUnknown, Message: "子会话标记未确认，请检查目标设备"}
		}
		child.Delegated = true
		return child, nil
	case "session.detach", "session.delete":
		if d.Directory.SetDelegated(ctx, r.Provider, r.Session, false) != nil {
			return nil, &ResponseError{Code: WriteOutcomeUnknown, Message: "会话目录更新未确认，请刷新后检查"}
		}
	}
	return result, nil
}

func (d *Dispatcher) HandleRemote(ctx context.Context, r Request) Response {
	if _, ok := ctx.Value(remoteIdentityKey{}).(string); !ok {
		ctx = WithRemoteIdentity(ctx, "")
	}
	if (strings.HasPrefix(r.Method, "host.") && r.Method != AgentActivityWatch) || strings.HasPrefix(r.Method, "client.") {
		return Response{ID: r.ID, Error: "此操作仅允许在本机执行"}
	}
	return d.HandleRequest(ctx, r)
}

// HandleRequest applies the same command ordering and receipt semantics to
// local and remote callers. Remote authorization is checked before this layer.
func (d *Dispatcher) HandleRequest(ctx context.Context, r Request) Response {
	if strings.HasPrefix(r.Method, "host.") || strings.HasPrefix(r.Method, "client.") || strings.HasPrefix(r.Method, "terminal.") || strings.HasPrefix(r.Method, "deviceLink.") || strings.HasPrefix(r.Method, "preview.") {
		return d.Handle(ctx, r)
	}
	if d.Execute != nil && !ReadOnly(r.Method) && r.Method != "watch" && r.Method != "network" && !strings.HasPrefix(r.Method, "attachment.") {
		release, err := d.mutations.acquire(ctx, mutationKey{r.Provider, r.Session})
		if err != nil {
			return Response{ID: r.ID, Error: err.Error()}
		}
		defer release()
		r.ReceiptOwner = "local"
		if peer, ok := ctx.Value(remoteIdentityKey{}).(string); ok {
			r.ReceiptOwner = "remote:" + peer
		}
		if r.scheduled != nil {
			if err := d.beginScheduledSend(ctx, r.scheduled); err != nil {
				return Response{ID: r.ID, Error: err.Error()}
			}
		}
		return d.Execute(r, func() Response { return d.Handle(ctx, r) })
	}
	return d.Handle(ctx, r)
}
func watch(ctx context.Context, p provider.Provider, r Request) (provider.StreamBatch, error) {
	stream, ok := p.(provider.StreamingProvider)
	var read func(context.Context, string, string, int64) (provider.StreamBatch, error)
	if ok {
		read = stream.Watch
	}
	if probe, ok := p.(provider.StreamProber); r.Probe && ok {
		read = probe.Probe
	}
	if read == nil {
		return provider.StreamBatch{}, fmt.Errorf("此 Agent 暂不支持实时订阅")
	}
	if r.Lifecycle {
		if r.Turn != "" {
			return provider.StreamBatch{}, fmt.Errorf("不能同时指定会话和单轮事件过滤")
		}
		ctx = provider.WithLifecycle(ctx)
	} else if r.Turn != "" {
		ctx = provider.WithWatchedTurn(ctx, r.Turn)
	}
	batch, err := read(ctx, r.Session, r.Epoch, r.After)
	if err == nil && (r.Turn != "" || r.Lifecycle) {
		// Enforce the wire projection for external providers as well. Their
		// watch implementation may deliver a broader set of events.
		events := make([]provider.StreamEvent, 0)
		for _, e := range batch.Events {
			if e.SessionID == r.Session && ((r.Lifecycle && (e.Kind == "turn" || e.Kind == "approval")) || (!r.Lifecycle && e.Kind == "turn" && e.TurnID == r.Turn)) {
				events = append(events, provider.StreamEvent{ID: e.ID, SessionID: r.Session, Kind: e.Kind, TurnID: e.TurnID, Status: e.Status})
			}
		}
		batch.Events = events
	}
	return batch, err
}

func (d *Dispatcher) dispatch(ctx context.Context, r Request) (any, error) {
	switch r.Method {
	case "composer.profileRoutes":
		return d.profileRoutes(r.Params)
	case "composer.profileCheck":
		return d.checkProfile(ctx, r)
	case "composer.files", "composer.targets", "composer.agents", "composer.profiles", "composer.resources":
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, projectReadTimeout)
		defer cancel()
	case "send", "steer", "queue.add":
		if !validComposerSelection(r) {
			return nil, fmt.Errorf("无效的输入引用，请重新选择")
		}
		if err := d.verifyProfiles(ctx, r.Targets); err != nil {
			return nil, err
		}
		ctx = provider.WithPromptSpans(ctx, r.PromptSpans)
		ctx = d.delegationSkillContext(ctx, r)
	}
	if r.Method == OperationHistory {
		d.delegationMu.RLock()
		read := d.operationHistory
		d.delegationMu.RUnlock()
		if read == nil || r.Provider == "" || r.Session == "" || len(r.Provider) > 256 || len(r.Session) > 512 || len(r.Cursor) > 20 {
			return nil, fmt.Errorf("本机 Agent 连接不可用")
		}
		_, remote := ctx.Value(remoteIdentityKey{}).(string)
		return read(ctx, r.Provider, r.Session, r.Cursor, !remote)
	}
	if r.Method == AgentActivityWatch {
		d.delegationMu.RLock()
		watch := d.activityWatch
		d.delegationMu.RUnlock()
		if watch == nil {
			return nil, fmt.Errorf("本机 Agent 连接不可用")
		}
		return watch(ctx, r.Revision)
	}
	if r.Method == "host.attachment.path" {
		if d.Assets == nil {
			return nil, fmt.Errorf("附件服务不可用")
		}
		var params provider.AttachmentParams
		if r.Provider == "" || r.Session == "" || json.Unmarshal(r.Params, &params) != nil || params.ID == "" {
			return nil, fmt.Errorf("无效附件参数")
		}
		_, path, err := d.Assets.Input(r.Provider+"\x00"+r.Session, params.ID)
		return path, err
	}
	if strings.HasPrefix(r.Method, "preview.") || r.Method == "host.preview.share" || r.Method == "host.preview.unshare" {
		return d.webPreview(ctx, r)
	}
	if strings.HasPrefix(r.Method, "deviceLink.") {
		return d.deviceLink(ctx, r)
	}
	if strings.HasPrefix(r.Method, "terminal.") {
		return d.terminal(ctx, r)
	}
	if strings.HasPrefix(r.Method, "host.") || strings.HasPrefix(r.Method, "client.") {
		if d.Local == nil {
			return nil, fmt.Errorf("本机接口不可用")
		}
		return d.Local(ctx, r)
	}
	if r.Method == "network" {
		status := NetworkStatus{State: "disabled", Peers: []PeerStatus{}}
		if d.Network != nil {
			status = d.Network()
		}
		status.HostFeatures = d.HostFeatures()
		return status, nil
	}
	if r.Method == "composer.targets" {
		d.delegationMu.RLock()
		list := d.composerTargets
		d.delegationMu.RUnlock()
		if list != nil {
			return list(ctx)
		}
	}
	if r.Method == "providers" || r.Method == "composer.targets" || r.Method == "composer.agents" || r.Method == "composer.profiles" {
		if r.Method != "providers" && !d.HostFeatures().Delegation {
			return []ComposerTarget{}, nil
		}
		statuses := []provider.Status{}
		for id, p := range d.Providers {
			s := p.Status(ctx)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.Enabled = d.ProviderEnabled == nil || d.ProviderEnabled(id)
			if !s.Enabled && s.State != "unsupported" {
				s.State, s.Detail = "disabled", "已关闭"
			}
			s.Controllable = s.Ready()
			statuses = append(statuses, s)
		}
		sort.Slice(statuses, func(i, j int) bool {
			a, b := statuses[i].ID, statuses[j].ID
			if order := provider.CompareDefaultOrder(a, b); order != 0 {
				return order < 0
			}
			return a < b
		})
		if r.Method != "providers" {
			agents := ComposerAgents(LocalTarget, "", statuses)
			// A peer probe is always one hop, even across mutual pairings.
			if r.Method == "composer.agents" {
				return agents, nil
			}
			profiles, err := d.profiles(ctx)
			if err != nil {
				return nil, err
			}
			for i, t := range profiles {
				if t.Device == LocalTarget && !slices.ContainsFunc(agents, func(a ComposerTarget) bool { return a.Agent == t.Agent }) {
					profiles[i].Offline = true
				}
			}
			if r.Method == "composer.profiles" {
				return profiles, nil
			}
			return append(profiles, agents...), nil
		}
		return statuses, nil
	}
	p := d.Providers[r.Provider]
	if r.Method == "quota.list" || r.Method == "quota.cancel" {
		return d.manageQuota(ctx, r)
	}
	if p == nil {
		return nil, fmt.Errorf("unknown provider %q", r.Provider)
	}
	if d.ProviderEnabled != nil && !d.ProviderEnabled(r.Provider) {
		return nil, fmt.Errorf("此 Agent 已在本机关闭")
	}
	if r.Method == "watch" {
		return watch(ctx, p, r)
	}
	if r.Method == "attachment.resolve" {
		var ref struct{ Item, Source string }
		if json.Unmarshal(r.Params, &ref) != nil || r.Session == "" || r.Turn == "" || ref.Item == "" || ref.Source == "" ||
			len(r.Session) > 512 || len(r.Turn) > 512 || len(ref.Item) > 512 || len(ref.Source) > 8192 ||
			strings.ContainsAny(r.Turn+ref.Item, "/\x00") || strings.ContainsRune(r.Session+ref.Source, 0) {
			return nil, fmt.Errorf("无效的消息附件引用")
		}
		if resolver, ok := p.(provider.MessageLinkResolver); ok {
			resolveCtx, cancel := context.WithTimeout(ctx, attachmentResolveTimeout)
			defer cancel()
			return resolver.ResolveMessageLink(resolveCtx, r.Session, r.Turn, ref.Item, ref.Source)
		}
		return nil, nil
	}
	if strings.HasPrefix(r.Method, "attachment.") {
		if d.Assets == nil {
			return nil, fmt.Errorf("附件服务不可用")
		}
		if r.Method != "attachment.read" {
			if _, ok := p.(provider.AttachmentSender); !ok {
				return nil, fmt.Errorf("此 Agent 暂不支持附件")
			}
		}
		var params provider.AttachmentParams
		if err := json.Unmarshal(r.Params, &params); err != nil {
			return nil, fmt.Errorf("无效附件参数")
		}
		return d.Assets.Handle(ctx, r.Provider+"\x00"+r.Session, r.Method, params)
	}
	status := p.Status(ctx)
	waiter, canWait := p.(provider.ReadyWaiter)
	switch r.Method {
	case "create", "session.createMatched", "composer.configure", "send", "steer", "queue.add":
		if canWait && status.State == "detected" {
			wait, cancel := context.WithTimeout(ctx, 10*time.Second)
			waiter.WaitReady(wait)
			cancel()
			if d.ProviderEnabled != nil && !d.ProviderEnabled(r.Provider) {
				return nil, fmt.Errorf("此 Agent 已在本机关闭")
			}
			if ctx.Err() != nil {
				return nil, fmt.Errorf("等待 Agent 连接已结束，操作尚未提交")
			}
			status = p.Status(ctx)
		}
	}
	if !status.Ready() {
		return nil, fmt.Errorf("Agent 尚未就绪: %s", status.Detail)
	}
	if len(r.Resources) != 0 && (r.Method == "send" || r.Method == "steer" || r.Method == "queue.add") {
		var err error
		ctx, err = verifiedResources(ctx, p, r)
		if err != nil {
			return nil, err
		}
	}
	switch r.Method {
	case "quota.schedule":
		return d.scheduleQuota(ctx, r, p, status)
	case "composer.files", "composer.resources":
		if !validComposerWorkspace(r) || (r.Session == "" && !status.Capabilities.Create) {
			return nil, fmt.Errorf("请选择项目目录")
		}
		if r.Method == "composer.files" {
			return composerFiles(ctx, r)
		}
		return composerResources(ctx, p, r)
	case "usage":
		reader, ok := p.(provider.UsageReader)
		if !ok || !status.Capabilities.Usage {
			return nil, provider.ErrUnavailable
		}
		var options provider.UsageRequest
		if len(r.Params) != 0 && json.Unmarshal(r.Params, &options) != nil {
			return nil, provider.ErrUnavailable
		}
		read, cancel := context.WithTimeout(ctx, usageReadTimeout)
		defer cancel()
		return reader.Usage(read, options)
	case "project.read":
		manager, ok := p.(provider.ProjectManager)
		var params struct{ ID string }
		if !ok || !status.Capabilities.ProjectManage || json.Unmarshal(r.Params, &params) != nil || params.ID == "" {
			return nil, fmt.Errorf("无法读取所选项目")
		}
		read, cancel := context.WithTimeout(ctx, projectReadTimeout)
		defer cancel()
		return manager.ReadProject(read, params.ID)
	case "project.save", "project.sync":
		return d.writeProject(ctx, p, r)
	case "projects":
		if projects, ok := p.(provider.ProjectLister); ok {
			read, cancel := context.WithTimeout(ctx, projectReadTimeout)
			defer cancel()
			return projects.Projects(read)
		}
		return nil, fmt.Errorf("此 Agent 不支持项目目录")
	case "directory.list", "directory.create", "directory.workspace":
		if !status.Capabilities.Create {
			return nil, fmt.Errorf("此 Agent 不支持新建会话")
		}
		if r.Method == "directory.workspace" {
			return workspace.EnsureDefaultFolder()
		}
		var params struct {
			Path, Name string
			Complete   bool
		}
		if err := json.Unmarshal(r.Params, &params); err != nil {
			return nil, err
		}
		if r.Method == "directory.list" {
			read, cancel := context.WithTimeout(ctx, directoryListTimeout)
			defer cancel()
			if params.Complete {
				return workspace.CompleteFolder(read, params.Path, r.Cursor)
			}
			return workspace.ListFolders(read, params.Path, r.Cursor)
		}
		return workspace.CreateFolder(params.Path, params.Name)
	case "session.rename":
		renamer, ok := p.(provider.SessionRenamer)
		if !ok || !status.Capabilities.SessionRename {
			return nil, fmt.Errorf("此 Agent 不支持重命名")
		}
		title := strings.TrimSpace(r.Text)
		if r.Session == "" || title == "" || utf8.RuneCountInString(title) > 200 || strings.ContainsFunc(title, unicode.IsControl) {
			return nil, fmt.Errorf("请输入 1 至 200 个字符的会话名称")
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		return nil, renamer.RenameSession(action, r.Session, title)
	case "session.fork":
		forker, ok := p.(provider.SessionForker)
		if !ok || strings.TrimSpace(r.Session) == "" {
			return nil, fmt.Errorf("此会话不支持创建分支")
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		return forker.ForkSession(action, r.Session)
	case "session.detach", "session.delete":
		remover, ok := p.(provider.SessionRemover)
		if !ok || !status.Capabilities.SessionDetach {
			return nil, fmt.Errorf("此 Agent 暂不支持移除会话")
		}
		opts := provider.RemovalOptions{DeleteOriginal: r.Method == "session.delete"}
		if opts.DeleteOriginal && !status.Capabilities.SessionDelete {
			return nil, fmt.Errorf("此 Agent 不支持删除原会话")
		}
		if strings.TrimSpace(r.Session) == "" {
			return nil, fmt.Errorf("请选择要移除的会话")
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		return nil, remover.RemoveSession(action, r.Session, opts)
	case "sync":
		if d.Sync == nil {
			return nil, fmt.Errorf("同步不可用")
		}
		return d.Sync(ctx, p, r)
	case "sessions":
		if d.Directory != nil {
			return d.Directory.Sessions(ctx, p, r.Provider, r.Cursor)
		}
		return p.Sessions(ctx, r.Cursor)
	case "turn.status":
		var state provider.Turn
		if status, ok := p.(provider.TurnStatusProvider); ok {
			var err error
			state, err = status.TurnStatus(ctx, r.Session, r.Turn)
			if err != nil {
				return nil, err
			}
		} else {
			transcript, err := p.Transcript(ctx, r.Session, "")
			if err != nil {
				return nil, err
			}
			for _, turn := range transcript.Turns {
				if turn.ID == r.Turn {
					state = turn
					break
				}
			}
		}
		// Never transfer history, tool output or attachments for task polling.
		return provider.Turn{ID: r.Turn, Status: state.Status}, nil
	case "transcript":
		if r.HistoryItems != 0 {
			if r.HistoryItems < 1 || r.HistoryItems > 100 {
				return nil, fmt.Errorf("无效的消息分页大小")
			}
			ctx = provider.WithHistoryItems(ctx, r.HistoryItems)
		}
		if r.RecentTurns != 0 {
			if r.Cursor != "" || r.RecentTurns < 1 || r.RecentTurns > 30 {
				return nil, fmt.Errorf("无效的最近对话轮数")
			}
			ctx = provider.WithRecentTurns(ctx, r.RecentTurns)
		}
		if !r.Progress {
			return p.Transcript(ctx, r.Session, r.Cursor)
		}
		parent, observed := ctx, false
		ctx = provider.WithTranscriptObserver(ctx, func(fragment provider.Transcript) error {
			observed = true
			return provider.ObserveTranscript(parent, fragment)
		})
		transcript, err := p.Transcript(ctx, r.Session, r.Cursor)
		if err == nil && !observed {
			for _, turn := range transcript.Turns {
				if err = provider.EmitTranscriptTurn(ctx, transcript, turn); err != nil {
					break
				}
			}
		}
		return transcript, err
	case "project.match", "session.createMatched":
		if !status.Capabilities.Create || r.Options != (provider.CreateOptions{}) {
			return nil, fmt.Errorf("无效的项目匹配请求")
		}
		return d.matchWorkspace(ctx, p, r)
	case "create":
		if r.Options.ProjectID != "" && !status.Capabilities.ProjectCreate {
			return nil, fmt.Errorf("此 Agent 不支持在原生项目中创建会话")
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		return p.Create(action, r.Options)
	case "send":
		if r.ChildProfile != "" {
			profile, input, err := d.localProfileInput(ctx, r)
			if err != nil || !r.Delegated || r.Turn != "" || r.Session == "" || len(r.Attachments) != 0 || len(r.Targets) != 0 || len(r.Resources) != 0 || profile.Agent != r.Provider || profile.Model != r.Model {
				return nil, fmt.Errorf("Agent 预设已更改或设备离线，请重新选择")
			}
			r.Text = input
		}
		if r.scheduled != nil {
			if err := d.checkQuotaGrant(ctx, r.scheduled); err != nil {
				return nil, err
			}
		}
		if r.Delegated && r.Turn != "" {
			history, err := p.Transcript(provider.WithHistoryItems(provider.WithRecentTurns(ctx, 1), 100), r.Session, "")
			if err != nil {
				return nil, err
			}
			if history.Session.ID != r.Session || history.Session.ActiveTurnID != "" || len(history.Turns) == 0 || history.Turns[len(history.Turns)-1].ID != r.Turn || history.Queue != nil && (len(history.Queue.Messages) > 0 || history.Queue.State != "ready") {
				return nil, fmt.Errorf("子会话已变更，无法继续")
			}
		}
		if len(r.Attachments) > 0 {
			if sender, ok := p.(provider.AttachmentSender); ok {
				return nil, sender.SendAttachments(ctx, r.Session, r.Text, r.Model, r.Attachments)
			}
			return nil, fmt.Errorf("此 Agent 暂不支持附件")
		}
		if r.Model != "" {
			if models, ok := p.(provider.ModelProvider); ok {
				return nil, models.SendWithModel(ctx, r.Session, r.Text, r.Model)
			}
			return nil, fmt.Errorf("此 Agent 暂不支持模型切换")
		}
		return nil, p.Send(ctx, r.Session, r.Text)
	case "composer.settings", "composer.configure":
		// Settings discovery and updates own their bound across local and remote hosts.
		ctx, cancel := context.WithTimeout(ctx, composerControlTimeout)
		defer cancel()
		if r.Method == "composer.settings" && r.Session == "" && r.Options.CWD != "" && status.Capabilities.Create {
			if projects, ok := p.(provider.ProjectPermissionProvider); ok {
				return projects.ProjectPermissions(ctx, r.Options.CWD)
			}
			return []provider.ComposerControl{}, nil
		}
		agent, ok := p.(provider.ComposerProvider)
		if !ok || r.Session == "" {
			return nil, fmt.Errorf("此会话不支持修改 Agent 设置")
		}
		if r.Method == "composer.settings" {
			return agent.ComposerControls(ctx, r.Session, r.Model)
		}
		var change provider.ComposerChange
		if json.Unmarshal(r.Params, &change) != nil || change.Value == "" || len(change.Value) > 2048 {
			return nil, fmt.Errorf("无效的会话设置")
		}
		return nil, agent.ConfigureComposer(ctx, r.Session, change)
	case "models":
		// Discovery owns its bound for every Agent, device and controller.
		// Antigravity lists models with a network-backed CLI call; 6-12 s is routine.
		ctx, cancel := context.WithTimeout(ctx, modelDiscoveryTimeout)
		defer cancel()
		if r.Session == "" && r.Options.CWD != "" {
			if models, ok := p.(provider.ProjectModelProvider); ok {
				return models.ProjectModels(ctx, r.Options.CWD)
			}
		}
		if models, ok := p.(provider.SessionModelProvider); ok && r.Session != "" {
			return models.SessionModels(ctx, r.Session)
		}
		if models, ok := p.(provider.ModelProvider); ok {
			return models.Models(ctx)
		}
		return []provider.Model{}, nil
	case "queue.add", "queue.remove", "queue.resume":
		q, ok := p.(provider.InputQueue)
		if !ok || !status.Capabilities.QueueInput || r.Session == "" {
			return nil, fmt.Errorf("此会话不支持消息排队")
		}
		if r.Method == "queue.add" {
			return nil, q.Enqueue(ctx, r.Session, r.Turn, r.Text, r.Attachments)
		}
		var opts struct{ ID string }
		if json.Unmarshal(r.Params, &opts) != nil || opts.ID == "" {
			return nil, fmt.Errorf("请选择待发送消息")
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		if r.Method == "queue.remove" {
			return nil, q.RemoveQueued(action, r.Session, opts.ID)
		}
		return nil, q.ResumeQueue(action, r.Session, opts.ID)
	case "steer":
		if len(r.Attachments) > 0 {
			if sender, ok := p.(provider.AttachmentSender); ok {
				return nil, sender.SteerAttachments(ctx, r.Session, r.Turn, r.Text, r.Attachments)
			}
			return nil, fmt.Errorf("此 Agent 暂不支持附件")
		}
		return nil, p.Steer(ctx, r.Session, r.Turn, r.Text)
	case "interrupt":
		return nil, p.Interrupt(ctx, r.Session, r.Turn)
	case "approvals":
		if scoped, ok := p.(provider.SessionApprovalProvider); ok && r.Session != "" {
			return scoped.SessionApprovals(ctx, r.Session)
		}
		approvals := p.Approvals()
		if r.Session == "" {
			return approvals, nil
		}
		filtered := []provider.Approval{}
		for _, a := range approvals {
			if a.SessionID == r.Session {
				filtered = append(filtered, a)
			}
		}
		return filtered, nil
	case "decide":
		if r.Session != "" {
			found := false
			for _, a := range p.Approvals() {
				if a.ID == r.Approval && a.SessionID == r.Session {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("请求已处理、已过期或不属于此会话")
			}
		}
		action, cancel := context.WithTimeout(ctx, sessionActionTimeout)
		defer cancel()
		return nil, p.Decide(action, r.Approval, r.Decision)
	default:
		return nil, fmt.Errorf("unknown method %q", r.Method)
	}
}

// Bounded API calls enforce their own deadlines for both in-process local
// hosts and remote controllers so UI callers only track view cancellation.
const (
	modelDiscoveryTimeout    = 30 * time.Second
	usageReadTimeout         = 30 * time.Second
	composerControlTimeout   = 30 * time.Second
	attachmentResolveTimeout = 30 * time.Second
	projectReadTimeout       = 15 * time.Second
	projectWriteTimeout      = 30 * time.Second
	directoryListTimeout     = 15 * time.Second
	sessionActionTimeout     = 30 * time.Second
)

const OperationHistory = "deviceOperations.list"
const AgentActivityWatch = "host.agentActivity.watch"

// Activity watches carry the listener's own cursor in Revision. A conditional
// snapshot digest would replace that cursor and prevent long polling.
func ConditionalRead(method string) bool {
	return ReadOnly(method) && method != AgentActivityWatch
}

func ReadOnly(method string) bool {
	switch method {
	case "quota.list":
		return true
	case "providers", "usage", "projects", "project.read", "project.match", "directory.list", "network", "sessions", "transcript", "approvals", "sync", "models", "composer.settings", "composer.files", "composer.targets", "composer.agents", "composer.profiles", "composer.resources", "composer.profileCheck", "composer.profileRoutes", "turn.status", "attachment.resolve", OperationHistory, AgentActivityWatch:
		return true
	}
	return false
}
