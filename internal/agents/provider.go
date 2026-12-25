// Package agents adapts local agent runtimes into ReignHub's common provider API.
// Agent protocols stay on the host; controllers only receive presentation events.
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/codediff"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

type runtimeAgent interface {
	controls(context.Context, string) ([]provider.ComposerControl, error)
	configure(context.Context, provider.ComposerChange) error
	Open(context.Context, string, string) (string, error)
	Prompt(context.Context, string, []provider.Attachment, []string, string) error
	Cancel(context.Context) error
	Steer(context.Context, string) error
	Models() []provider.Model
	Close() error
	Alive() bool
	Capabilities() provider.Capabilities
}
type session struct {
	pending           []queuedInput
	paused, preparing bool
	Named             bool
	provider.Transcript
	NativeID      string `json:"nativeId"`
	Imported      bool   `json:"imported,omitempty"`
	nativeMissing bool
	runtimeMu     sync.Mutex
	persisted     bool
	revision      string
	start         int
	replace       bool
	dirty         map[int]map[int]bool
	timer         *time.Timer
	runtime       runtimeAgent
	opening       bool
	configuring   bool
	sending       bool
	removing      bool
	turn          string
	turnStarted   time.Time
	assistant     string
	acpSettings   *acpSavedSettings
}
type sessionRef struct {
	Pending     []queuedInput     `json:"pendingInputs,omitempty"`
	Named       bool              `json:"named,omitempty"`
	Session     provider.Session  `json:"session"`
	NativeID    string            `json:"nativeId"`
	Imported    bool              `json:"imported,omitempty"`
	ACPSettings *acpSavedSettings `json:"acpSettings,omitempty"`
}
type pendingApproval struct {
	approval provider.Approval
	options  []permissionOption
	answer   chan string
	answered bool
	input    bool
	// A question form waits for one decision instead of a single option.
	questions []provider.Question
	allowSkip bool
	decision  chan provider.Decision
}
type permissionOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type Provider struct {
	zcodeUsageAccount    zcodeUsageAccount
	usageCache           provider.UsageCache
	agyLookup            agyLookup
	agyFullAccessChecked bool
	agyFullAccessFlag    string
	usage                provider.Usage
	id                   string
	def                  config.Agent
	dir                  string
	assets               *assets.Store
	life                 context.Context
	cancel               context.CancelFunc
	mu                   sync.Mutex
	startMu              sync.Mutex
	persistMu            sync.Mutex
	piExtensionMu        sync.Mutex
	removed              map[string]bool
	probe                runtimeAgent
	caps                 provider.Capabilities
	zcodeAuth            zcodeAccountAuth
	zcodeLogin           *zcodeDesktopAuth
	loginAttempt         *zcodeLoginAttempt
	loginState           string
	discoverMu           sync.Mutex
	discovered           time.Time
	enabled, closed      bool
	lastError            string
	sessions             map[string]*session
	approvals            map[string]*pendingApproval
	log                  *provider.EventLog
}

func New(ctx context.Context, id string, def config.Agent, dir string, files *assets.Store) *Provider {
	life, cancel := context.WithCancel(ctx)
	return &Provider{id: id, def: def, dir: dir, assets: files, life: life, cancel: cancel, sessions: map[string]*session{}, approvals: map[string]*pendingApproval{}, log: provider.NewEventLog()}
}
func (p *Provider) path() string { return appdb.Path(p.dir) }
func (p *Provider) Status(context.Context) provider.Status {
	path, _ := resolveAgentExecutable(p.def)
	needsAuthorization := path != "" && p.zcodeLogin != nil && !p.zcodeLogin.authorized()
	p.mu.Lock()
	defer p.mu.Unlock()
	s := provider.Status{UsageRevision: p.usageCache.Revision(), ID: p.id, Name: p.def.Name, State: "unavailable", Installed: path != "", InstallPath: path, Capabilities: p.caps, LastError: p.lastError, Detail: "未安装"}
	s.NeedsAuthorization = needsAuthorization
	if path != "" && p.zcodeLogin != nil {
		s.AuthorizationState = p.loginState
	}
	if s.Name == "" {
		s.Name = p.id
	}
	if path != "" {
		s.Detail = "正在连接"
		if p.lastError != "" {
			s.Detail = "需要配置"
		}
	}
	if p.enabled && !p.closed && p.probe != nil && p.probe.Alive() {
		s.State = "ready"
		s.Detail = "已就绪"
		s.Running = true
		s.Controllable = true
	}
	return s
}

func (p *Provider) AutoConnect(ctx context.Context) error {
	s := p.Status(ctx)
	if s.Ready() || !s.Installed {
		return nil
	}
	return p.Start(ctx)
}
func (p *Provider) Start(ctx context.Context) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("Agent 已关闭")
	}
	if p.enabled && p.probe != nil && p.probe.Alive() {
		p.mu.Unlock()
		return nil
	}
	oldProbe := p.probe
	p.probe = nil
	p.mu.Unlock()
	if oldProbe != nil {
		_ = oldProbe.Close()
	}
	if _, err := resolveAgentExecutable(p.def); err != nil {
		return err
	}
	// Validate initialization before presenting the provider as ready. This probe
	// never starts a conversation or requests model output.
	rt, err := p.newRuntime(ctx, "")
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.lastError = err.Error()
		return err
	}
	if err := p.restoreDirectory(ctx); err != nil {
		_ = rt.Close()
		return err
	}
	p.probe = rt
	p.caps = rt.Capabilities()
	p.caps.ProjectManage, p.caps.ProjectList, p.caps.ProjectCreate = true, true, true
	p.caps.SessionDetach = true
	p.caps.SessionRename = true
	p.enabled = true
	p.lastError = ""
	return nil
}
func (p *Provider) Close() error {
	p.cancel()
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.cancel()
	p.mu.Lock()
	p.closed = true
	runtimes := []runtimeAgent{}
	if p.probe != nil {
		runtimes = append(runtimes, p.probe)
		p.probe = nil
	}
	for _, s := range p.sessions {
		if s.timer != nil {
			s.timer.Stop()
			s.timer = nil
		}
		if s.runtime != nil {
			runtimes = append(runtimes, s.runtime)
			s.runtime = nil
		}
		shutdownStatus := "interrupted"
		if p.def.Protocol == "acp" {
			shutdownStatus = "failed"
		}
		s.sending = false
		s.turn = ""
		if s.Session.ActiveTurnID != "" {
			s.Session.Status = shutdownStatus
			s.Session.ActiveTurnID = ""
		}
		for i := range s.Turns {
			if s.Turns[i].Status == "inProgress" {
				s.Turns[i].Status = shutdownStatus
				if p.def.Protocol == "acp" {
					s.Turns[i].FailureCode = "hostRestarted"
				}
				s.mark(i, -1)
			}
		}
	}
	p.mu.Unlock()
	var err error
	for _, rt := range runtimes {
		err = errors.Join(err, rt.Close())
	}
	for _, s := range p.sessionIDs() {
		err = errors.Join(err, p.persist(s))
	}
	return err
}
func (p *Provider) sessionIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := []string{}
	for id := range p.sessions {
		ids = append(ids, id)
	}
	return ids
}
func (p *Provider) ready() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled || p.closed {
		return provider.ErrUnavailable
	}
	return nil
}
func (p *Provider) Sessions(ctx context.Context, cursor string) (provider.SessionPage, error) {
	if err := p.ready(); err != nil {
		return provider.SessionPage{}, err
	}
	if cursor == "" {
		if err := p.discoverOnce(ctx); err != nil {
			return provider.SessionPage{}, err
		}
	}
	p.mu.Lock()
	rows := []provider.Session{}
	for _, s := range p.sessions {
		// A pending removal can still fail. Only report absence after it commits.
		if p.removed[s.Session.ID] || s.nativeMissing || s.opening && !s.persisted {
			continue
		}
		rows = append(rows, s.Session)
	}
	p.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UpdatedAt == rows[j].UpdatedAt {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].UpdatedAt > rows[j].UpdatedAt
	})
	start := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 || n > len(rows) {
			return provider.SessionPage{}, errors.New("会话分页游标无效")
		}
		start = n
	}
	end := min(start+100, len(rows))
	page := provider.SessionPage{Sessions: rows[start:end]}
	if end < len(rows) {
		page.NextCursor = strconv.Itoa(end)
	}
	return page, nil
}
func (p *Provider) load(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || p.removed[id] || s.removing {
		return errors.New("会话不存在或已移除")
	}
	if s.Turns != nil {
		return nil
	}
	s.Turns = []provider.Turn{}
	return nil
}
func (p *Provider) Transcript(ctx context.Context, id, cursor string) (provider.Transcript, error) {
	if err := p.load(id); err != nil {
		return provider.Transcript{}, err
	}
	p.mu.Lock()
	s0 := p.sessions[id]
	needsHistory := s0.Imported && len(s0.Turns) == 0
	nativeHistory := p.def.Protocol == "zcode"
	p.mu.Unlock()
	if needsHistory && nativeHistory {
		if err := p.refreshZCodeHistory(ctx, id); err != nil {
			return provider.Transcript{}, err
		}
	} else if needsHistory {
		if _, err := p.ensureRuntime(ctx, id); err != nil {
			return provider.Transcript{}, err
		}
	}
	if err := p.persist(id); err != nil {
		return provider.Transcript{}, err
	}
	db, err := appdb.Open(p.path())
	if err != nil {
		return provider.Transcript{}, err
	}
	defer db.Close()
	q := persistence.PageQuery{Limit: provider.HistoryItems(ctx)}
	if cursor != "" {
		var c persistence.PageCursor
		if _, err = fmt.Sscanf(cursor, "%d/%d", &c.Turn, &c.Item); err != nil {
			return provider.Transcript{}, errors.New("消息分页游标无效")
		}
		q.Before = &c
	}
	page, err := db.ReadPage(ctx, p.historyKey(id), q)
	if err != nil {
		return provider.Transcript{}, err
	}
	var t provider.Transcript
	raw, err := json.Marshal(page.Transcript)
	if err == nil {
		err = json.Unmarshal(raw, &t)
	}
	if err != nil {
		return provider.Transcript{}, err
	}
	if p.standardAgyCLI() {
		turns := t.Turns
		if q.Before != nil && page.End.Turn == q.Before.Turn && len(turns) > 0 {
			turns = turns[:len(turns)-1]
		}
		agyQuotaHistory(turns)
		if cursor == "" && len(turns) > 0 && turns[len(turns)-1].QuotaGroup != "" && t.Session.Status == "completed" {
			t.Session.Status = "failed"
		}
	}
	p.mu.Lock()
	if p.caps.QueueInput {
		t.Queue = s0.inputQueue()
	}
	p.mu.Unlock()
	// Export only the visible replies, outside the session lock. The persisted
	// Agent history remains the source of the message, not the exported copy.
	for i := range t.Turns {
		turn := &t.Turns[i]
		for j := range turn.Items {
			if item := &turn.Items[j]; item.Role == "assistant" {
				p.assets.ExportMessageLinks(ctx, assets.Scope(p.id, id), t.Session.CWD, turn.ID, item, nil)
			}
		}
	}
	if c := page.Before; c != nil {
		t.NextCursor = fmt.Sprintf("%d/%d", c.Turn, c.Item)
		if c.Item > 0 && len(t.Turns) > 0 {
			t.PartialTurn = t.Turns[0].ID
		}
	}
	return t, nil
}
func (p *Provider) Create(ctx context.Context, o provider.CreateOptions) (provider.Session, error) {
	return p.create(ctx, o, nil)
}

func (p *Provider) CreateWorkspace(ctx context.Context, roots []string) (provider.Session, error) {
	if len(roots) == 0 {
		return provider.Session{}, provider.ErrUnavailable
	}
	return p.create(ctx, provider.CreateOptions{CWD: roots[0]}, &provider.Project{Root: roots[0], Roots: roots})
}

func (p *Provider) create(ctx context.Context, o provider.CreateOptions, project *provider.Project) (provider.Session, error) {
	if err := p.ready(); err != nil {
		return provider.Session{}, err
	}
	cwd, err := filepath.Abs(o.CWD)
	if err != nil || strings.TrimSpace(o.CWD) == "" {
		return provider.Session{}, errors.New("请选择工作目录")
	}
	if o.ProjectID != "" {
		saved, err := p.ReadProject(ctx, o.ProjectID)
		if err != nil {
			return provider.Session{}, err
		}
		if cwd != saved.Root {
			return provider.Session{}, errors.New("项目主目录已更改，请重新选择项目")
		}
		project = &saved
	}
	id := device.Random()[:24]
	now := time.Now().UnixMilli()
	s := &session{Transcript: provider.Transcript{Session: provider.Session{ID: id, ProviderID: p.id, Project: project, ProjectAssigned: o.ProjectID != "", Title: "新会话", CWD: cwd, Model: o.Model, SourceKind: "custom", CreatedAt: now, UpdatedAt: now}, Turns: []provider.Turn{}}, opening: true}
	p.mu.Lock()
	p.sessions[id] = s
	p.mu.Unlock()
	rt, err := p.newRuntime(ctx, id)
	native := ""
	if err == nil {
		native, err = rt.Open(ctx, cwd, "")
		if err == nil && o.Model != "" && (p.def.Protocol == "zcode" || p.def.Protocol == "pi" || p.standardAgyCLI()) {
			err = rt.configure(ctx, provider.ComposerChange{Control: "model", Value: o.Model})
		}
	}
	p.mu.Lock()
	s.opening = false
	if err == nil {
		s.runtime = rt
		s.NativeID = native
		if p.def.Protocol == "acp" && o.Model != "" {
			s.acpSettings = &acpSavedSettings{Model: o.Model}
		}
	} else {
		delete(p.sessions, id)
	}
	info := s.Session
	p.mu.Unlock()
	if err != nil {
		if rt != nil {
			rt.Close()
		}
		return provider.Session{}, err
	}
	if err = p.persist(id); err != nil {
		_ = rt.Close()
		p.mu.Lock()
		delete(p.sessions, id)
		p.mu.Unlock()
		return provider.Session{}, err
	}
	return info, nil
}
func (p *Provider) ensureRuntime(ctx context.Context, id string) (runtimeAgent, error) {
	return p.sessionRuntime(ctx, id, false)
}

func (p *Provider) sessionRuntime(ctx context.Context, id string, write bool) (runtimeAgent, error) {
	if err := p.ready(); err != nil {
		return nil, err
	}
	if err := p.load(id); err != nil {
		return nil, err
	}
	p.mu.Lock()
	sessionLock := &p.sessions[id].runtimeMu
	p.mu.Unlock()
	sessionLock.Lock()
	defer sessionLock.Unlock()
	p.mu.Lock()
	s := p.sessions[id]
	if p.removed[id] || s.removing {
		p.mu.Unlock()
		return nil, errors.New("会话已移除")
	}
	externalPi := p.def.Protocol == "pi" && id == discoveredID(p.id, s.NativeID)
	currentPi, _ := s.runtime.(*piRuntime)
	needsOriginal := write && currentPi != nil && currentPi.previewFile != ""
	refreshPi := externalPi && (s.Imported || needsOriginal) && !s.sending && !s.configuring
	if s.nativeMissing {
		p.mu.Unlock()
		return nil, errors.New("会话已从原生目录移除")
	}
	if s.runtime != nil && s.runtime.Alive() && !refreshPi {
		rt := s.runtime
		p.mu.Unlock()
		return rt, nil
	}
	if s.opening {
		p.mu.Unlock()
		return nil, errors.New("会话正在恢复")
	}
	s.opening = true
	stale := s.runtime
	s.runtime = nil
	cwd, native := s.Session.CWD, s.NativeID
	savedACP := cloneACPSettings(s.acpSettings)
	p.mu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}
	if p.def.Protocol == "acp" {
		_ = p.persist(id)
	}
	var rt runtimeAgent
	var err error
	if externalPi && !write {
		rt, err = newPi(ctx, p, id, true)
	} else if p.def.Protocol == "acp" {
		wantFull := savedACP != nil && savedACP.FullAccess && p.fullAccessFlag(ctx) != ""
		var acpRT *acpRuntime
		acpRT, err = newACPWithOptions(ctx, p, id, wantFull)
		if err == nil {
			if wantFull && savedACP != nil && savedACP.BasePermission != nil {
				acpRT.basePermission = cloneControl(savedACP.BasePermission)
			}
			rt = acpRT
		}
	} else {
		rt, err = p.newRuntime(ctx, id)
	}
	if err == nil {
		_, err = rt.Open(ctx, cwd, native)
	}
	if err == nil {
		if acpRT, ok := rt.(*acpRuntime); ok && savedACP != nil {
			err = acpRT.restoreSettings(ctx, savedACP, write)
		}
	}
	p.mu.Lock()
	s.opening = false
	if err == nil {
		s.runtime = rt
	}
	p.mu.Unlock()
	if err != nil {
		if rt != nil {
			rt.Close()
		}
		return nil, err
	}
	return rt, nil
}
func (p *Provider) Send(ctx context.Context, id, text string) error {
	return p.SendWithModel(ctx, id, text, "")
}
func (p *Provider) SendWithModel(ctx context.Context, id, text, model string) error {
	return p.SendAttachments(ctx, id, text, model, nil)
}
func (p *Provider) SendAttachments(ctx context.Context, id, text, model string, ids []string) error {
	return p.sendAttachments(ctx, id, text, model, ids, "")
}

func (p *Provider) inputFiles(id string, ids []string) ([]provider.Attachment, []string, error) {
	attachments := []provider.Attachment{}
	paths := []string{}
	for _, aid := range ids {
		if p.assets == nil {
			return nil, nil, errors.New("附件存储不可用")
		}
		a, path, err := p.assets.Input(assets.Scope(p.id, id), aid)
		if err != nil {
			return nil, nil, err
		}
		attachments = append(attachments, a)
		paths = append(paths, path)
	}

	return attachments, paths, nil
}

func (p *Provider) sendAttachments(ctx context.Context, id, text, model string, ids []string, queuedID string) error {
	access, err := p.SessionWriteAccess(ctx, id)
	if err != nil {
		return err
	}
	if access != provider.WriteAllowed {
		if access == provider.WriteReadOnly {
			return provider.ErrSessionReadOnly
		}
		return provider.ErrUnavailable
	}
	if p.def.Protocol == "zcode" {
		if err := p.refreshZCodeHistory(ctx, id); err != nil {
			return err
		}
	}
	rt, err := p.sessionRuntime(ctx, id, true)
	if err != nil {
		return err
	}
	attachments, paths, err := p.inputFiles(id, ids)
	if err != nil {
		return err
	}
	p.mu.Lock()
	s := p.sessions[id]
	if p.removed[id] || s.removing {
		p.mu.Unlock()
		return errors.New("会话已移除")
	}
	if s.configuring {
		p.mu.Unlock()
		return errors.New("正在更新会话设置")
	}
	if s.sending {
		p.mu.Unlock()
		return errors.New("Agent 正在回复，请等待完成或停止生成")
	}
	if p.closed || ctx.Err() != nil || s.runtime != rt {
		p.mu.Unlock()
		return provider.ErrUnavailable
	}
	if queuedID != "" {
		if !s.preparing || len(s.pending) == 0 || s.pending[0].ID != queuedID {
			p.mu.Unlock()
			return provider.ErrTurnChanged
		}
		// Remove the input in the same history patch that starts its turn.
		s.pending, s.preparing = s.pending[1:], false
		p.publishQueue(s)
	} else if len(s.pending) > 0 {
		p.mu.Unlock()
		return errors.New("请先处理待发送消息")
	}
	if model == "" && (p.def.Protocol != "zcode" || s.NativeID == "") {
		model = s.Session.Model
	}
	now := time.Now()
	nowMS := now.UnixMilli()
	turnID := device.Random()[:16]
	s.turn = turnID
	s.turnStarted = now
	s.assistant = ""
	s.sending = true
	s.Session.ActiveTurnID = turnID
	s.Session.Status = "inProgress"
	s.Session.UpdatedAt = nowMS
	s.Session.RecencyAt = nowMS
	s.Session.Model = model
	if p.def.Protocol == "acp" && model != "" {
		if s.acpSettings == nil {
			s.acpSettings = &acpSavedSettings{}
		}
		if s.acpSettings.Model != "" && s.acpSettings.Model != model {
			s.acpSettings.Effort = ""
			s.acpSettings.EffortLevel = ""
		}
		s.acpSettings.Model = model
	}
	if !s.Named && s.Session.Title == "新会话" {
		r := []rune(strings.TrimSpace(provider.SelectedSpans(ctx).PlainText(text)))
		s.Session.Title = string(r[:min(len(r), 60)])
	}
	user := provider.Item{ID: device.Random()[:16], Role: "user", Type: "userMessage", Text: text, PromptSpans: provider.SelectedSpans(ctx), Attachments: attachments, TimestampMS: ptr(s.Session.RecencyAt)}
	s.Turns = append(s.Turns, provider.Turn{ID: turnID, Status: "inProgress", RecencyAt: s.Session.RecencyAt, Items: []provider.Item{user}})
	s.mark(len(s.Turns)-1, 0)
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turnID, Kind: "turn", Status: "inProgress", RecencyAt: s.Session.RecencyAt})
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turnID, ItemID: user.ID, Kind: "item", Item: &user})
	p.mu.Unlock()
	if err = p.persist(id); err != nil {
		p.finish(id, turnID, err)
		return err
	}
	// The remote request acknowledges submission. Agent execution belongs to the
	// host lifetime and continues if a controller disconnects or goes to sleep.
	go func() { err := rt.Prompt(p.life, text, attachments, paths, model); p.finish(id, turnID, err) }()
	return nil
}

type turnFailure struct{ code, message string }

func (e *turnFailure) Error() string        { return e.message }
func (e *turnFailure) ResponseCode() string { return e.code }

func (p *Provider) finish(id, turn string, err error) {
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || !s.sending || s.turn != turn || p.closed {
		p.mu.Unlock()
		return
	}
	var quotaGroup string
	if p.standardAgyCLI() && err == nil && len(s.Turns) > 0 {
		t := &s.Turns[len(s.Turns)-1]
		if quotaGroup = agyQuotaTail(t); quotaGroup != "" {
			err = &turnFailure{provider.UsageLimitExceeded, provider.FailureMessage(provider.UsageLimitExceeded)}
			j := len(t.Items) - 1
			s.mark(len(s.Turns)-1, j)
			// A terminal item replaces the warning already streamed as text.
			item := t.Items[j]
			p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turn, ItemID: item.ID, Kind: "item", Item: &item})
		}
	}
	status := "completed"
	failureCode := ""
	if err != nil {
		status = "failed"
		var cause *turnFailure
		if p.def.Protocol == "acp" && p.life.Err() != nil {
			failureCode = "hostRestarted"
		} else if errors.Is(err, context.Canceled) {
			status = "interrupted"
		} else if errors.As(err, &cause) {
			failureCode = cause.code
		}
		p.lastError = err.Error()
	}
	var completedRuntime runtimeAgent
	if p.def.Protocol == "zcode" {
		completedRuntime = s.runtime
		s.runtime = nil
		s.Imported = err == nil
	}
	s.sending = false
	s.Session.Status = status
	if p.standardAgyCLI() && failureCode == provider.UsageLimitExceeded {
		if quotaGroup == "" {
			quotaGroup = provider.AntigravityQuotaGroup(s.Session.Model)
		}
		p.usageCache.Changed(nil)
	} else if status == "completed" && (p.standardAgyCLI() || p.zcodeLogin != nil) {
		p.usageCache.Changed(nil)
	}
	s.Session.ActiveTurnID = ""
	finished := time.Now()
	finishedMS := finished.UnixMilli()
	var durationMS *int64
	if !s.turnStarted.IsZero() {
		d := max(int64(0), finished.Sub(s.turnStarted).Milliseconds())
		durationMS = &d
		s.turnStarted = time.Time{}
	}
	s.Session.UpdatedAt = finishedMS
	if status == "completed" {
		s.Session.RecencyAt = max(s.Session.RecencyAt, finishedMS)
	}
	if len(s.Turns) > 0 {
		s.mark(len(s.Turns)-1, -1)
		t := &s.Turns[len(s.Turns)-1]
		t.Status = status
		t.FailureCode = failureCode
		t.QuotaGroup = quotaGroup
		t.RecencyAt = s.Session.RecencyAt
		t.DurationMS = durationMS
		if p.def.Protocol == "acp" && status == "completed" {
			for j := len(t.Items) - 1; j >= 0; j-- {
				item := &t.Items[j]
				if item.Role == "assistant" && item.Type == "agentMessage" {
					item.TimestampMS = ptr(finishedMS)
					s.mark(len(s.Turns)-1, j)
					snapshot := *item
					p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turn, ItemID: item.ID, Kind: "item", Item: &snapshot})
					break
				}
			}
		}
		if err != nil && status == "failed" {
			item := provider.Item{ID: device.Random()[:16], Role: "system", Type: "error", Text: err.Error()}
			t.Items = append(t.Items, item)
			s.mark(len(s.Turns)-1, len(t.Items)-1)
			p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turn, ItemID: item.ID, Kind: "item", Item: &item})
		}
	}
	queueInput := p.caps.QueueInput
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: turn, Kind: "turn", Status: status, FailureCode: failureCode, QuotaGroup: quotaGroup, DurationMS: durationMS, RecencyAt: s.Session.RecencyAt})
	p.mu.Unlock()
	if completedRuntime != nil {
		_ = completedRuntime.Close()
	}
	if e := p.persist(id); e != nil {
		p.mu.Lock()
		p.lastError = e.Error()
		p.mu.Unlock()
		err = e
	}
	if queueInput {
		p.advanceQueue(id, turn, err == nil)
	}
}
func (p *Provider) text(id, text string) {
	p.appendText(id, text, time.Now().UnixMilli(), false)
}

func (p *Provider) appendText(id, text string, timestamp int64, newMessage bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || !s.sending || text == "" {
		return ""
	}
	t := &s.Turns[len(s.Turns)-1]
	if newMessage || s.assistant == "" || t.Items[len(t.Items)-1].ID != s.assistant {
		s.assistant = device.Random()[:16]
		item := provider.Item{ID: s.assistant, Role: "assistant", Type: "agentMessage"}
		if timestamp > 0 {
			item.TimestampMS = ptr(timestamp)
			p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: s.turn, ItemID: item.ID, Kind: "item", Item: &item})
		}
		t.Items = append(t.Items, item)
	}
	i := &t.Items[len(t.Items)-1]
	offset := len(utf16.Encode([]rune(i.Text)))
	i.Text += text
	p.scheduleCommit(id, s)
	s.mark(len(s.Turns)-1, len(t.Items)-1)
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: s.turn, ItemID: i.ID, Kind: "text", Delta: text, Offset: offset})
	return i.ID
}

func (p *Provider) finishPiTimestamp(id, itemID string, stamp int64) {
	if itemID == "" || stamp <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || !s.sending || len(s.Turns) == 0 {
		return
	}
	t := &s.Turns[len(s.Turns)-1]
	for j := len(t.Items) - 1; j >= 0; j-- {
		item := &t.Items[j]
		if item.ID != itemID {
			continue
		}
		if item.TimestampMS == nil || *item.TimestampMS != stamp {
			item.TimestampMS = ptr(stamp)
			s.mark(len(s.Turns)-1, j)
			snapshot := *item
			p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: t.ID, ItemID: item.ID, Kind: "item", Item: &snapshot})
		}
		return
	}
}
func toolItem(id, title, status, kind string, files []codediff.File) provider.Item {
	if status == "in_progress" || status == "pending" {
		status = "inProgress"
	}
	return provider.Item{ID: id, Role: "tool", Type: "commandExecution", Text: title, Status: status, Activities: []provider.Activity{{Kind: kind, Title: title}}, FileChanges: files}
}

func upsertTool(t *provider.Turn, item provider.Item) int {
	for i, old := range t.Items {
		if old.ID != item.ID {
			continue
		}
		if item.Status == "" {
			item.Status = old.Status
		}
		if item.Text == "" || item.Activities[0].Kind == "" {
			item.Activities = old.Activities
		}
		if item.Text == "" {
			item.Text = old.Text
		}
		if item.FileChanges == nil {
			item.FileChanges = old.FileChanges
		}
		t.Items[i] = item
		return i
	}
	t.Items = append(t.Items, item)
	return len(t.Items) - 1
}

func (p *Provider) offloadDiffs(sessionID string, files []codediff.File) []codediff.File {
	if len(files) == 0 {
		return files
	}
	return p.assets.OffloadDiffs(assets.Scope(p.id, sessionID), files)
}

func (p *Provider) offloadTurns(sessionID string, turns []provider.Turn) {
	for i := range turns {
		for j := range turns[i].Items {
			if len(turns[i].Items[j].FileChanges) > 0 {
				turns[i].Items[j].FileChanges = p.offloadDiffs(sessionID, turns[i].Items[j].FileChanges)
			}
		}
	}
}

func (p *Provider) updateTurnDiff(id string, files []codediff.File) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || !s.sending || len(s.Turns) == 0 {
		return
	}
	t := &s.Turns[len(s.Turns)-1]
	item := provider.Item{ID: "reignhub:turn-diff:" + t.ID, Role: "system", Type: "turnDiff", Status: "completed", FileChanges: files}
	idx := -1
	for i := range t.Items {
		if t.Items[i].ID == item.ID {
			t.Items[i] = item
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Items = append(t.Items, item)
		idx = len(t.Items) - 1
	}
	s.mark(len(s.Turns)-1, idx)
	p.scheduleCommit(id, s)
	snapshot := t.Items[idx]
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: s.turn, ItemID: item.ID, Kind: "item", Item: &snapshot})
}

func (p *Provider) updateTool(id string, item provider.Item) {
	if len(item.FileChanges) > 0 {
		item.FileChanges = p.offloadDiffs(id, item.FileChanges)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || !s.sending || len(s.Turns) == 0 || item.ID == "" {
		return
	}
	s.assistant = ""
	t := &s.Turns[len(s.Turns)-1]
	i := upsertTool(t, item)
	s.mark(len(s.Turns)-1, i)
	p.scheduleCommit(id, s)
	snapshot := t.Items[i]
	p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: s.turn, ItemID: item.ID, Kind: "item", Item: &snapshot})
}
func (p *Provider) Interrupt(ctx context.Context, id, turn string) error {
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || !s.sending {
		p.mu.Unlock()
		return nil
	}
	if turn != "" && s.turn != turn {
		p.mu.Unlock()
		return errors.New("回复已变化")
	}
	rt := s.runtime
	p.mu.Unlock()
	return rt.Cancel(ctx)
}
func (p *Provider) Steer(ctx context.Context, id, turn, text string) error {
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || !s.sending || turn != "" && s.turn != turn {
		p.mu.Unlock()
		return provider.ErrTurnChanged
	}
	rt := s.runtime
	expected := s.turn
	p.mu.Unlock()
	if err := rt.Steer(ctx, text); err != nil {
		return err
	}
	p.mu.Lock()
	s = p.sessions[id]
	if s != nil && s.sending && s.turn == expected {
		item := provider.Item{ID: device.Random()[:16], Role: "user", Type: "userMessage", Text: text, PromptSpans: provider.SelectedSpans(ctx), TimestampMS: ptr(time.Now().UnixMilli())}
		s.Turns[len(s.Turns)-1].Items = append(s.Turns[len(s.Turns)-1].Items, item)
		s.mark(len(s.Turns)-1, len(s.Turns[len(s.Turns)-1].Items)-1)
		s.Session.RecencyAt = max(s.Session.RecencyAt, *item.TimestampMS)
		s.Session.UpdatedAt = max(s.Session.UpdatedAt, s.Session.RecencyAt)
		s.assistant = ""
		p.log.Publish(provider.StreamEvent{SessionID: id, TurnID: s.turn, ItemID: item.ID, Kind: "item", Item: &item})
	}
	p.mu.Unlock()
	return p.persist(id)
}
func (p *Provider) SteerAttachments(ctx context.Context, id, turn, text string, ids []string) error {
	if len(ids) > 0 {
		return errors.New("此 Agent 不支持在生成中追加附件")
	}
	return p.Steer(ctx, id, turn, text)
}
func (p *Provider) Models(ctx context.Context) ([]provider.Model, error) {
	p.mu.Lock()
	rt := p.probe
	p.mu.Unlock()
	if rt == nil {
		return []provider.Model{}, nil
	}
	if p.standardAgyCLI() {
		return p.agyModels(ctx, "")
	}
	return rt.Models(), nil
}
func (p *Provider) SessionModels(ctx context.Context, id string) ([]provider.Model, error) {
	if p.def.Protocol == "zcode" {
		settings, err := p.zcodeSessionModels(ctx, id)
		return settings.models(), err
	}
	rt, err := p.ensureRuntime(ctx, id)
	if err != nil {
		return nil, err
	}
	return rt.Models(), nil
}
func (p *Provider) Watch(ctx context.Context, id, epoch string, after int64) (provider.StreamBatch, error) {
	return p.log.Watch(ctx, id, epoch, after)
}
func (p *Provider) Probe(ctx context.Context, id, epoch string, after int64) (provider.StreamBatch, error) {
	batch, err := p.log.Probe(ctx, id, epoch, after)
	if err == nil {
		batch.WriteAccess, err = p.SessionWriteAccess(ctx, id)
	}
	return batch, err
}
func (p *Provider) SessionWriteAccess(ctx context.Context, id string) (provider.WriteAccess, error) {
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || p.removed[id] || s.removing {
		p.mu.Unlock()
		return provider.WriteUnconfirmed, errors.New("会话不存在或已移除")
	}
	if !p.enabled || p.closed || p.probe == nil {
		p.mu.Unlock()
		return provider.WriteUnconfirmed, provider.ErrUnavailable
	}
	reader, checksAccess := p.probe.(provider.SessionWriteAccessReader)
	native, sending, sendSupported := s.NativeID, s.sending, p.caps.Send
	p.mu.Unlock()
	if !sendSupported {
		return provider.WriteReadOnly, nil
	}
	if checksAccess && native != "" && !sending {
		access, err := reader.SessionWriteAccess(ctx, native)
		if err == nil {
			p.mu.Lock()
			if p.sessions[id] == s && s.NativeID == native && !s.sending {
				s.Session.WriteAccess = access
			}
			p.mu.Unlock()
		}
		return access, err
	}
	return provider.WriteAllowed, nil
}
func ptr[T any](v T) *T { return &v }

var _ provider.Provider = (*Provider)(nil)

type nativeSession struct {
	WriteAccess    provider.WriteAccess
	ID, CWD, Title string
	UpdatedAt      int64
	CreatedAt      int64
	RecencyAt      int64
}

func (p *Provider) replaceHistory(id string, turns []provider.Turn) {
	p.offloadTurns(id, turns)
	p.mu.Lock()
	if s := p.sessions[id]; s != nil && !s.sending {
		s.Turns = turns
		s.start = 0
		s.replace = true
		s.dirty = nil
		for i, t := range turns {
			s.mark(i, -1)
			for j := range t.Items {
				s.mark(i, j)
			}
		}
		s.Session.RecencyAt = max(s.Session.RecencyAt, provider.ConversationRecency(turns))
		if len(turns) > 0 {
			switch last := turns[len(turns)-1].Status; last {
			case "failed", "interrupted":
				s.Session.Status = last
			case "completed":
				if (s.Session.Status == "failed" || s.Session.Status == "interrupted") && lastAssistantIndex(turns[len(turns)-1].Items) >= 0 {
					s.Session.Status = "completed"
				}
			}
		}
		s.Imported = false
	}
	p.mu.Unlock()
}
func (p *Provider) RenameSession(ctx context.Context, id, title string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || p.removed[id] || s.removing {
		p.mu.Unlock()
		return errors.New("会话不存在或已移除")
	}
	oldNamed, oldTitle := s.Named, s.Session.Title
	s.Named, s.Session.Title = true, title
	if s.Turns == nil {
		s.Turns = []provider.Turn{}
	}
	p.mu.Unlock()
	if err := p.persistLocked(id); err != nil {
		p.mu.Lock()
		s.Named, s.Session.Title = oldNamed, oldTitle
		p.mu.Unlock()
		return err
	}
	return nil
}
func (p *Provider) metadata(id string, title, updated *string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil {
		return
	}
	if !s.Named && title != nil && *title != "" {
		s.Session.Title = *title
	}
	if updated != nil {
		if t, err := time.Parse(time.RFC3339Nano, *updated); err == nil {
			s.Session.UpdatedAt = t.UnixMilli()
		}
	}
}
func (p *Provider) discover(ctx context.Context) error {
	p.mu.Lock()
	rt := p.probe
	p.mu.Unlock()
	source, ok := rt.(interface {
		Discover(context.Context) ([]nativeSession, error)
	})
	if !ok {
		return nil
	}
	rows, err := source.Discover(ctx)
	if err != nil {
		return err
	}
	p.mu.Lock()
	byNative := make(map[string]*session, len(p.sessions))
	for _, s := range p.sessions {
		byNative[s.NativeID] = s
	}
	seen := make(map[string]bool, len(rows))
	var changed []string
	for _, row := range rows {
		seen[row.ID] = true
		s := byNative[row.ID]
		if s == nil {
			id := discoveredID(p.id, row.ID)
			s = &session{Transcript: provider.Transcript{Session: provider.Session{ID: id, ProviderID: p.id, Title: row.Title, WriteAccess: row.WriteAccess, CWD: row.CWD, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, RecencyAt: row.RecencyAt, SourceKind: "custom"}, Turns: []provider.Turn{}}, NativeID: row.ID, Imported: true}
			p.sessions[id] = s
			byNative[row.ID] = s
			changed = append(changed, id)
			continue
		}
		if s.sending || s.removing || p.removed[s.Session.ID] {
			continue
		}
		externalPi := p.def.Protocol == "pi" && s.Session.ID == discoveredID(p.id, row.ID)
		if p.def.Protocol != "zcode" && !externalPi {
			continue
		}
		s.nativeMissing = false
		if s.Named {
			row.Title = s.Session.Title
		}
		if s.Session.UpdatedAt == row.UpdatedAt && s.Session.Title == row.Title && s.Session.WriteAccess == row.WriteAccess {
			continue
		}
		s.Session.Title, s.Session.UpdatedAt, s.Session.WriteAccess = row.Title, row.UpdatedAt, row.WriteAccess
		s.Session.RecencyAt = max(s.Session.RecencyAt, row.RecencyAt)
		s.Imported = true
		if s.Turns == nil {
			s.Turns = []provider.Turn{}
		}
		changed = append(changed, s.Session.ID)
		p.log.Publish(provider.StreamEvent{Kind: "snapshot", SessionID: s.Session.ID})
	}
	if p.def.Protocol == "zcode" || p.def.Protocol == "pi" {
		for native, s := range byNative {
			// ZCode can defer saving a newly created session until its first input.
			if !seen[native] && !s.sending && s.Session.ID == discoveredID(p.id, native) {
				s.nativeMissing = true
			}
		}
	}
	p.mu.Unlock()
	for _, id := range changed {
		if err := p.persist(id); err != nil {
			return err
		}
	}
	return nil
}
func discoveredID(providerID, native string) string {
	return fmtID(sha256.Sum256([]byte(providerID + "\x00" + native)))
}

func fmtID(d [32]byte) string {
	const hex = "0123456789abcdef"
	b := make([]byte, 24)
	for i := range 12 {
		b[i*2] = hex[d[i]>>4]
		b[i*2+1] = hex[d[i]&15]
	}
	return string(b)
}
func (p *Provider) discoverOnce(ctx context.Context) error {
	p.discoverMu.Lock()
	defer p.discoverMu.Unlock()
	if time.Since(p.discovered) < time.Minute {
		return nil
	}
	if err := p.discover(ctx); err != nil {
		return err
	}
	p.discovered = time.Now()
	return nil
}

func (p *Provider) Managed() bool { return true }

func (p *Provider) scheduleCommit(id string, s *session) {
	if s.timer != nil || p.closed {
		return
	}
	s.timer = time.AfterFunc(250*time.Millisecond, func() {
		p.mu.Lock()
		s.timer = nil
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return
		}
		if err := p.persist(id); err != nil {
			p.mu.Lock()
			p.lastError = err.Error()
			p.mu.Unlock()
		}
	})
}
