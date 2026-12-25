package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type QuotaItem struct {
	ID       string `json:"id"`
	ResetsAt int64  `json:"resetsAt"`
	Status   string `json:"status"`
	Text     string `json:"text"`
	Model    string `json:"model"`
}

func (r Request) QuotaPreview() string { return QuotaPreview(r.PromptSpans.PlainText(r.Text)) }

// QuotaPreview bounds the list and scheduling response, including receipt
// replays. The queued request keeps the exact message until it is delivered.
func QuotaPreview(text string) string {
	const limit = 160
	line := make([]rune, 0, limit+2)
	space := false
	for _, ch := range text {
		if unicode.IsSpace(ch) || unicode.IsControl(ch) {
			space = len(line) != 0
			continue
		}
		if space {
			line = append(line, ' ')
			space = false
		}
		line = append(line, ch)
		if len(line) > limit {
			return strings.TrimSpace(string(line[:limit-1])) + "…"
		}
	}
	return string(line)
}

// Peer is the authenticated incoming route. A blank peer is the host itself.
type QuotaScope struct {
	Provider, Session, Peer, Grant string
}

type QuotaJob struct {
	QuotaScope
	ID, AccountKey string
	ResetsAt       int64
	Attempts       int
	Send           Request
	started        bool
	recheck        bool
}

type QuotaDue struct {
	Command, Provider, Session string
	Next                       int64
}

type QuotaStore interface {
	ReserveQuota(context.Context, QuotaJob) error
	ListQuota(context.Context, QuotaScope) ([]QuotaItem, error)
	CancelQuota(context.Context, QuotaScope, string) error
	RecoverQuota(context.Context) error
	UpcomingQuota(context.Context) ([]QuotaDue, error)
	LoadQuota(context.Context, string) (QuotaJob, error)
	UpdateQuota(ctx context.Context, command, from, to string, next int64) error
}

type quotaScheduler struct {
	store QuotaStore
	wake  chan struct{}
}

// SetQuotaStore is called during host construction, before starting RPCs.
func (d *Dispatcher) SetQuotaStore(store QuotaStore) {
	d.quota = &quotaScheduler{store: store, wake: make(chan struct{}, 1)}
}

func (q *quotaScheduler) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

var quotaID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (d *Dispatcher) quotaScope(ctx context.Context, r Request) (QuotaScope, error) {
	var scope QuotaScope
	if d.quota == nil || d.Execute == nil || r.Provider == "" || r.Session == "" || len(r.Session) > 512 || strings.ContainsRune(r.Session, 0) {
		return scope, errors.New("无法确认定时发送的会话")
	}
	scope.Provider, scope.Session = r.Provider, r.Session
	if peer, remote := ctx.Value(remoteIdentityKey{}).(string); remote {
		if peer == "" || d.QuotaGrant == nil {
			return scope, errors.New("设备授权不可用")
		}
		scope.Peer, scope.Grant = peer, d.QuotaGrant(peer)
		if scope.Grant == "" {
			return scope, errors.New("设备授权已失效")
		}
	}
	return scope, nil
}

func (d *Dispatcher) manageQuota(ctx context.Context, r Request) (any, error) {
	scope, err := d.quotaScope(ctx, r)
	if err != nil {
		return nil, err
	}
	if r.Method == "quota.list" {
		return d.quota.store.ListQuota(ctx, scope)
	}
	var in struct{ ID string }
	if json.Unmarshal(r.Params, &in) != nil || !quotaID.MatchString(in.ID) {
		return nil, errors.New("请选择要取消的定时发送")
	}
	if err := d.quota.store.CancelQuota(ctx, scope, in.ID); err != nil {
		return nil, err
	}
	d.quota.notify()
	return nil, nil
}

func (d *Dispatcher) scheduleQuota(ctx context.Context, r Request, p provider.Provider, status provider.Status) (any, error) {
	scope, err := d.quotaScope(ctx, r)
	if err != nil {
		return nil, err
	}
	var in struct {
		ID, AccountKey string
		ResetsAt       int64
	}
	if json.Unmarshal(r.Params, &in) != nil || !quotaID.MatchString(in.ID) || in.ResetsAt <= time.Now().Unix() || len(in.AccountKey) != 64 {
		return nil, errors.New("请重新检查额度和恢复时间")
	}
	if _, err := hex.DecodeString(in.AccountKey); err != nil {
		return nil, errors.New("无法确认额度账号")
	}
	if _, ok := p.(provider.UsageReader); !ok || !status.Capabilities.Usage || !status.Capabilities.Send {
		return nil, errors.New("此 Agent 暂不支持定时发送")
	}
	if r.Delegated || len(r.Attachments) > 32 || (strings.TrimSpace(r.Text) == "" && len(r.Attachments) == 0) || len(r.Model) > 4096 || !validComposerSelection(r) || len(r.Resources) > 0 && !validComposerWorkspace(r) {
		return nil, errors.New("无效的待发送消息")
	}
	if len(r.Attachments) > 0 {
		if _, ok := p.(provider.AttachmentSender); !ok || d.Assets == nil {
			return nil, errors.New("此 Agent 暂不支持附件")
		}
		for _, id := range r.Attachments {
			if id == "" || len(id) > 512 {
				return nil, errors.New("无效的附件")
			}
			if _, _, err := d.Assets.Input(r.Provider+"\x00"+r.Session, id); err != nil {
				return nil, errors.New("附件不可用，请重新上传")
			}
		}
	}
	// Keep only send inputs. A reservation cannot turn into a steer, inherit
	// an arbitrary delegation origin, or reuse the scheduling receipt.
	send := Request{ID: "quota/" + device.Random(), Provider: r.Provider, Session: r.Session, Method: "send", Text: r.Text, Model: r.Model, Attachments: r.Attachments, Targets: r.Targets, Resources: r.Resources, PromptSpans: r.PromptSpans}
	send.Options.CWD = r.Options.CWD
	job := QuotaJob{QuotaScope: scope, ID: in.ID, AccountKey: in.AccountKey, ResetsAt: in.ResetsAt, Send: send}
	if err := d.quota.store.ReserveQuota(ctx, job); err != nil {
		return nil, err
	}
	d.quota.notify()
	return QuotaItem{ID: job.ID, ResetsAt: job.ResetsAt, Status: "waiting", Text: r.QuotaPreview(), Model: r.Model}, nil
}

// RunQuota belongs to the embedded host lifetime. At most four independent
// sessions can check or submit at once. The next due time drives the timer.
func (d *Dispatcher) RunQuota(ctx context.Context) {
	q := d.quota
	if q == nil {
		return
	}
	active := map[mutationKey]bool{}
	done := make(chan mutationKey, 4)
	defer func() {
		for len(active) > 0 {
			delete(active, <-done)
		}
	}()
	recovered := false
	for ctx.Err() == nil {
		delay := time.Minute
		if !recovered {
			recovered = q.store.RecoverQuota(ctx) == nil
		}
		if recovered && len(active) < cap(done) {
			if due, err := q.store.UpcomingQuota(ctx); err == nil {
				delay = 0
				for _, row := range due {
					key := mutationKey{row.Provider, row.Session}
					if active[key] {
						continue
					}
					if wait := time.Until(time.Unix(row.Next, 0)); wait > 0 {
						delay = min(wait, time.Minute)
						break
					}
					active[key] = true
					go func() {
						if err := d.runScheduledSend(ctx, row.Command); err != nil {
							// Avoid a hot loop if local storage is unavailable.
							select {
							case <-ctx.Done():
							case <-time.After(time.Second):
							}
						}
						done <- key
					}()
					if len(active) == cap(done) {
						break
					}
				}
			}
		}
		var timer <-chan time.Time
		if delay > 0 {
			timer = time.After(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case key := <-done:
			delete(active, key)
		case <-timer:
		}
	}
}

func (d *Dispatcher) checkQuotaGrant(ctx context.Context, job *QuotaJob) error {
	if job.Peer != "" && (d.QuotaGrant == nil || d.QuotaGrant(job.Peer) != job.Grant) {
		return errors.New("设备授权已失效")
	}
	return ctx.Err()
}

// A mutation can finish before its Agent turn. Require a current, idle
// session and an empty input queue while holding the session mutation lock.
func quotaSessionIdle(ctx context.Context, p provider.Provider, history provider.Transcript, id string, hasQueue bool) bool {
	s := history.Session
	if s.ID != id || provider.SessionBusy(s) || s.DelegationRunning || (s.WriteAccess != "" && s.WriteAccess != provider.WriteAllowed) {
		return false
	}
	if q := history.Queue; q == nil {
		if hasQueue {
			return false
		}
	} else if q.State != "ready" || len(q.Messages) != 0 {
		return false
	}
	if n := len(history.Turns); n > 0 {
		switch history.Turns[n-1].Status {
		case "completed", "failed", "interrupted":
		default:
			return false
		}
	}
	switch s.Status {
	case "idle", "completed", "failed", "interrupted":
		return true
	}
	checker, ok := p.(provider.ScheduledSessionChecker)
	return ok && len(history.Turns) > 0 && checker.ScheduledSessionReady(ctx, history)
}

// The waiting -> sending transition is the durable no-replay boundary. It
// happens after acquiring the session queue, so cancellation can still win
// while a quota check or a previous session mutation is in flight.
func (d *Dispatcher) beginScheduledSend(ctx context.Context, job *QuotaJob) error {
	if err := d.checkQuotaGrant(ctx, job); err != nil {
		return err
	}
	p := d.Providers[job.Provider]
	status := p.Status(ctx)
	history, err := p.Transcript(provider.WithHistoryItems(provider.WithRecentTurns(ctx, 1), 1), job.Session, "")
	if err != nil || !status.Ready() || !quotaSessionIdle(ctx, p, history, job.Session, status.Capabilities.QueueInput) {
		job.recheck = true
		return errors.New("会话尚未就绪")
	}
	if err := d.checkQuotaGrant(ctx, job); err != nil {
		return err
	}
	if err := d.quota.store.UpdateQuota(ctx, job.Send.ID, "waiting", "sending", 0); err != nil {
		return err
	}
	job.started = true
	return nil
}

func (d *Dispatcher) runScheduledSend(life context.Context, command string) error {
	store := d.quota.store
	job, err := store.LoadQuota(life, command)
	if err != nil {
		return err
	}
	update := func(to string, next int64) error {
		from := "waiting"
		if job.started {
			from = "sending"
		}
		return store.UpdateQuota(life, command, from, to, next)
	}
	retry := func() error {
		if job.Attempts >= 5 {
			return update("failed", 0)
		}
		return update("waiting", time.Now().Unix()+60)
	}
	p := d.Providers[job.Provider]
	if p == nil || d.ProviderEnabled != nil && !d.ProviderEnabled(job.Provider) {
		return update("failed", 0)
	}
	ctx := life
	if job.Peer != "" {
		if d.QuotaGrant == nil {
			return update("failed", 0)
		}
		grant := d.QuotaGrant(job.Peer)
		// The host may still be restoring its authenticated directory.
		if grant == "" {
			return retry()
		}
		if grant != job.Grant {
			return update("failed", 0)
		}
		ctx = WithRemoteIdentity(ctx, job.Peer)
	}
	reader, ok := p.(provider.UsageReader)
	if !ok {
		return update("failed", 0)
	}
	read, cancel := context.WithTimeout(ctx, usageReadTimeout)
	defer cancel()
	status := p.Status(read)
	if !status.Ready() {
		return retry()
	}
	if !status.Capabilities.Send || !status.Capabilities.Usage {
		return update("failed", 0)
	}
	usage, err := reader.Usage(read, provider.UsageRequest{ForSend: true})
	if err != nil || read.Err() != nil {
		return retry()
	}
	quota := usage.Quota(job.Send.Model)
	if quota.AccountKey != "" && quota.AccountKey != job.AccountKey {
		return update("failed", 0)
	}
	if !quota.Known || quota.AccountKey == "" || quota.Exhausted {
		return retry()
	}
	r := job.Send
	r.scheduled = &job
	send, stop := context.WithTimeout(ctx, sessionActionTimeout)
	defer stop()
	result := d.HandleRequest(send, r)
	switch {
	case job.recheck:
		return retry()
	case !job.started:
		return update("failed", 0)
	case result.Error == "":
		return update("", 0)
	case result.Code == WriteOutcomeUnknown || strings.HasPrefix(result.Error, "outcomeUnknown:") || send.Err() != nil:
		return update("uncertain", 0)
	default:
		return update("failed", 0)
	}
}
