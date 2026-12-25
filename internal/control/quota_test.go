package control_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
)

type quotaProvider struct {
	provider.Provider
	provider.AttachmentSender
	usage   func(context.Context) (provider.Usage, error)
	history func(context.Context, string) (provider.Transcript, error)
	submit  func(context.Context, string, string, string, []string) error
	count   atomic.Int32
	sends   atomic.Int32
	cwd     string
}

func (p *quotaProvider) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", ID: "fixture", Capabilities: provider.Capabilities{Usage: true, Send: true}}
}
func (p *quotaProvider) Transcript(ctx context.Context, id, cursor string) (provider.Transcript, error) {
	if cursor != "" || provider.HistoryItems(ctx) != 1 || provider.RecentTurns(ctx) != 1 {
		return provider.Transcript{}, errors.New("expected a bounded latest turn check")
	}
	if p.history != nil {
		return p.history(ctx, id)
	}
	return provider.Transcript{Session: provider.Session{ID: id, Status: "idle"}}, nil
}
func (p *quotaProvider) Usage(ctx context.Context, r provider.UsageRequest) (provider.Usage, error) {
	p.count.Add(1)
	if !r.ForSend || r.Identify {
		return provider.Usage{}, errors.New("expected an execution-time quota read")
	}
	return p.usage(ctx)
}
func (p *quotaProvider) Send(ctx context.Context, session, text string) error {
	return p.SendAttachments(ctx, session, text, "", nil)
}
func (p *quotaProvider) SendAttachments(ctx context.Context, session, text, model string, ids []string) error {
	p.sends.Add(1)
	if p.submit != nil {
		return p.submit(ctx, session, text, model, ids)
	}
	return nil
}
func (p *quotaProvider) SessionDirectory(context.Context, string) (string, error) { return p.cwd, nil }
func (p *quotaProvider) ComposerResources(context.Context, string) ([]provider.ComposerResource, error) {
	return []provider.ComposerResource{{Kind: "skill", Name: "review"}}, nil
}

type quotaAssets struct{}

func (quotaAssets) Handle(context.Context, string, string, provider.AttachmentParams) (any, error) {
	return nil, nil
}
func (quotaAssets) Input(scope, id string) (provider.Attachment, string, error) {
	if scope != "fixture\x00session" || id != "upload" {
		return provider.Attachment{}, "", errors.New("invalid scope")
	}
	return provider.Attachment{}, "fixture", nil
}

func quotaUsage(account string, percent float64) provider.Usage {
	u := provider.UsageIdentity("fixture", account, "", "")
	u.Windows = []provider.UsageWindow{{UsedPercent: percent, ResetsAt: time.Now().Unix() + 3600}}
	return u
}

func quotaRequest(id string) control.Request {
	params, _ := json.Marshal(map[string]any{"id": id, "accountKey": quotaUsage("a", 100).AccountKey, "resetsAt": time.Now().Unix() + 3600})
	return control.Request{ID: "reserve-" + id, Method: "quota.schedule", Provider: "fixture", Session: "session", Text: "private test message", Params: params}
}

type quotaDB struct {
	*store.DB
	finished chan string
}

func (db *quotaDB) UpdateQuota(ctx context.Context, id, from, to string, next int64) error {
	err := db.DB.UpdateQuota(ctx, id, from, to, next)
	if to != "sending" {
		db.finished <- to
	}
	return err
}

func newQuotaDispatcher(t *testing.T) (*control.Dispatcher, *quotaDB, *quotaProvider) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	db := &quotaDB{st, make(chan string, 16)}
	p := &quotaProvider{cwd: t.TempDir(), usage: func(context.Context) (provider.Usage, error) { return quotaUsage("a", 0), nil }}
	d := &control.Dispatcher{Execute: db.Execute, Providers: map[string]provider.Provider{"fixture": p}, Assets: quotaAssets{},
		QuotaGrant: func(peer string) string { return "paired:" + peer }}
	d.SetQuotaStore(db)
	return d, db, p
}

func (db *quotaDB) due(t *testing.T) {
	t.Helper()
	if _, err := db.Exec("UPDATE quota_sends SET next_at=0 WHERE status='waiting'"); err != nil {
		t.Fatal(err)
	}
}
func (db *quotaDB) run(t *testing.T, d *control.Dispatcher, want string) {
	t.Helper()
	db.due(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); d.RunQuota(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case state := <-db.finished:
		if state != want {
			t.Fatalf("transition to %q, want %q", state, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("due work did not run")
	}
}
func TestQuotaRemoteDisconnectedRunsOnceWithReferences(t *testing.T) {
	d, db, p := newQuotaDispatcher(t)
	r := quotaRequest("first")
	r.Targets = []control.ComposerTarget{{Device: "local"}}
	r.Text = (provider.PromptRoute{Device: "local"}).Expand("#Studio", false)
	r.PromptSpans = provider.PromptSpans{{Start: 0, End: len(r.Text), Label: "#Studio"}}
	r.Model = "fixture-model"
	r.Attachments = []string{"upload"}
	r.Resources = []provider.ComposerResource{{Kind: "skill", Name: "review"}}
	r.Options.CWD = p.cwd
	ctx, cancel := context.WithCancel(control.WithRemoteIdentity(t.Context(), "host/phone"))
	defer cancel()
	if bad := d.HandleRemote(t.Context(), r); bad.Error == "" {
		t.Fatal("unauthenticated controller scheduled a send")
	}
	r.ID = "reservation"
	resp := d.HandleRemote(ctx, r)
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	if strings.Contains(string(resp.Result), "Device Link") || !strings.Contains(string(resp.Result), "#Studio") {
		t.Fatal("schedule exposed execution text")
	}
	if replay := d.HandleRemote(ctx, r); replay.Error != "" || string(replay.Result) != string(resp.Result) {
		t.Fatal("missing original schedule receipt", replay.Error)
	}
	cancel()
	if p.count.Load() != 0 {
		t.Fatal("schedule read quota twice")
	}
	var raw []byte
	if err := db.QueryRow("SELECT response FROM command_receipts WHERE id=?", r.ID).Scan(&raw); err != nil || strings.Contains(string(raw), r.Text) {
		t.Fatal("stored prompt in command receipt", err)
	}
	p.submit = func(ctx context.Context, session, text, model string, ids []string) error {
		if session != r.Session || text != r.Text || model != r.Model || !slices.Equal(ids, r.Attachments) || !slices.Equal(provider.SelectedResources(ctx), r.Resources) || !slices.Equal(provider.SelectedSpans(ctx), r.PromptSpans) {
			t.Error("send fields not preserved")
		}
		return nil
	}
	db.run(t, d, "")
	if p.sends.Load() != 1 || p.count.Load() != 1 {
		t.Fatal("wrong number of sends or checks")
	}
	if rows, err := db.ListQuota(t.Context(), control.QuotaScope{Provider: r.Provider, Session: r.Session}); err != nil || len(rows) != 0 {
		t.Fatal("sent reservation retained", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM command_receipts WHERE owner='remote:host/phone' AND id LIKE 'quota/%' AND state='done'").Scan(&count); err != nil || count != 1 {
		t.Fatal("wrong command owner", err)
	}
}

func TestQuotaListAndCancellationScope(t *testing.T) {
	d, _, p := newQuotaDispatcher(t)
	ctx := control.WithRemoteIdentity(t.Context(), "host/phone")
	other := control.WithRemoteIdentity(t.Context(), "host/other")
	r := quotaRequest("phone")
	if resp := d.HandleRemote(ctx, r); resp.Error != "" {
		t.Fatal(resp.Error)
	}
	r.Method = "quota.list"
	for _, c := range []context.Context{ctx, t.Context()} {
		var jobs []control.QuotaItem
		result := d.HandleRequest(c, r)
		if result.Error != "" || json.Unmarshal(result.Result, &jobs) != nil || len(jobs) != 1 || jobs[0].Status != "waiting" || jobs[0].Text != r.Text {
			t.Fatal("missing scheduled delivery", result.Error)
		}
	}
	if result := d.HandleRemote(other, r); string(result.Result) != "[]" {
		t.Fatal("shared with another remote controller")
	}
	r.Session = "other"
	if result := d.HandleRemote(ctx, r); string(result.Result) != "[]" {
		t.Fatal("shared with another session")
	}
	r.Session = "session"
	r.ID, r.Method = "cancel-other", "quota.cancel"
	if result := d.HandleRemote(other, r); result.Error == "" {
		t.Fatal("another controller cancelled the delivery")
	}
	r.ID = "cancel-local"
	if result := d.HandleRequest(t.Context(), r); result.Error != "" {
		t.Fatal("local cancellation failed", result.Error)
	}
	r.Method = "quota.list"
	if result := d.HandleRemote(ctx, r); string(result.Result) != "[]" || p.sends.Load() != 0 {
		t.Fatal("cancelled item remained active")
	}
}

func TestQuotaRetryOnlyBeforeDispatch(t *testing.T) {
	d, db, p := newQuotaDispatcher(t)
	p.usage = func(context.Context) (provider.Usage, error) {
		if p.count.Load()%2 == 0 {
			return provider.Usage{}, errors.New("temporarily unavailable")
		}
		return quotaUsage("a", 100), nil
	}
	if r := d.HandleRequest(t.Context(), quotaRequest("recheck")); r.Error != "" {
		t.Fatal(r.Error)
	}
	for attempt := 1; attempt <= 5; attempt++ {
		start := time.Now().Unix()
		db.run(t, d, "waiting")
		var next int64
		var attempts int
		if err := db.QueryRow("SELECT next_at, attempts FROM quota_sends").Scan(&next, &attempts); err != nil || attempts != attempt || next < start+60 || next > time.Now().Unix()+60 {
			t.Fatal("retry not persisted at one minute", err)
		}
	}
	db.run(t, d, "failed")
	if p.sends.Load() != 0 || p.count.Load() != 6 {
		t.Fatal("exhausted quota caused writes or incorrect retry count")
	}
}

func TestQuotaAccountGrantAndUncertainWrite(t *testing.T) {
	for _, scenario := range []string{"account", "authorization", "uncertain", "failed", "removed"} {
		t.Run(scenario, func(t *testing.T) {
			d, db, p := newQuotaDispatcher(t)
			ctx := control.WithRemoteIdentity(t.Context(), "host/phone")
			if result := d.HandleRemote(ctx, quotaRequest(scenario)); result.Error != "" {
				t.Fatal(result.Error)
			}
			want, sends := "failed", int32(0)
			switch scenario {
			case "account":
				p.usage = func(context.Context) (provider.Usage, error) { return quotaUsage("b", 10), nil }
			case "authorization":
				d.QuotaGrant = func(string) string { return "new-pairing" }
			case "uncertain":
				want, sends = "uncertain", 1
				p.submit = func(context.Context, string, string, string, []string) error {
					return &control.ResponseError{Code: control.WriteOutcomeUnknown, Message: "transport lost"}
				}
			case "failed":
				sends = 1
				p.submit = func(context.Context, string, string, string, []string) error { return provider.ErrSessionReadOnly }
			case "removed":
				if _, err := db.Exec("INSERT INTO removed_sessions VALUES('fixture','session')"); err != nil {
					t.Fatal(err)
				}
			}
			db.run(t, d, want)
			if err := db.RecoverQuota(t.Context()); err != nil {
				t.Fatal(err)
			}
			if jobs, err := db.UpcomingQuota(t.Context()); err != nil || len(jobs) != 0 || p.sends.Load() != sends {
				t.Fatal("incorrect submission or replay", err)
			}
		})
	}
}

func TestQuotaPreviewMatchesListAndReplayWithoutChangingSend(t *testing.T) {
	d, db, p := newQuotaDispatcher(t)
	r := quotaRequest("preview")
	r.Text = "  一\r\n\t二\u2028" + strings.Repeat("文", 180) + " "
	want := "一 二 " + strings.Repeat("文", 155) + "…"
	for range 2 {
		var row control.QuotaItem
		resp := d.HandleRequest(t.Context(), r)
		if resp.Error != "" || json.Unmarshal(resp.Result, &row) != nil || row.Text != want {
			t.Fatalf("unexpected preview: %q, %v", row.Text, resp.Error)
		}
	}
	list := d.HandleRequest(t.Context(), control.Request{Method: "quota.list", Provider: r.Provider, Session: r.Session})
	var rows []control.QuotaItem
	if list.Error != "" || json.Unmarshal(list.Result, &rows) != nil || len(rows) != 1 || rows[0].Text != want {
		t.Fatal("list and scheduling preview differ", list.Error)
	}
	var raw []byte
	if err := db.QueryRow("SELECT response FROM command_receipts WHERE id=?", r.ID).Scan(&raw); err != nil || strings.Contains(string(raw), "文") {
		t.Fatal("saved preview in permanent receipt", err)
	}
	p.submit = func(_ context.Context, _, text, _ string, _ []string) error {
		if text != r.Text {
			t.Error("the preview replaced the original message")
		}
		return nil
	}
	db.run(t, d, "")
}

func TestQuotaDefersUntilSessionAndQueueAreIdle(t *testing.T) {
	d, db, p := newQuotaDispatcher(t)
	for _, id := range []string{"first", "second"} {
		r := quotaRequest(id)
		r.Text = id
		if result := d.HandleRequest(t.Context(), r); result.Error != "" {
			t.Fatal(result.Error)
		}
	}
	p.history = func(ctx context.Context, id string) (provider.Transcript, error) {
		h := provider.Transcript{Session: provider.Session{ID: id, Status: "idle"}}
		if p.sends.Load() > 0 {
			h.Session.ActiveTurnID = "first"
		}
		return h, nil
	}
	p.submit = func(_ context.Context, _, text, _ string, _ []string) error {
		if p.sends.Load() == 1 && text != "first" || p.sends.Load() == 2 && text != "second" {
			t.Error("changed reservation order")
		}
		return nil
	}
	db.due(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); d.RunQuota(ctx) }()
	defer func() { cancel(); <-done }()
	for _, want := range []string{"", "waiting"} {
		select {
		case got := <-db.finished:
			if got != want {
				t.Fatalf("unexpected transition %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("did not process both reservations")
		}
	}
	cancel()
	<-done
	for _, history := range []provider.Transcript{
		{Session: provider.Session{ID: "session", Status: "unknown"}},
		{Session: provider.Session{ID: "session", Status: "idle"}, Turns: []provider.Turn{{Status: "inProgress"}}},
		{Session: provider.Session{ID: "session", Status: "idle"}, Queue: &provider.MessageQueue{State: "unknown"}},
		{Session: provider.Session{ID: "session", Status: "completed"}, Queue: &provider.MessageQueue{State: "ready", Messages: []provider.QueuedMessage{{ID: "other"}}}},
	} {
		p.history = func(context.Context, string) (provider.Transcript, error) { return history, nil }
		db.run(t, d, "waiting")
	}
	if p.sends.Load() != 1 {
		t.Fatal("sent into a busy or uncertain session")
	}
	p.history = nil
	db.run(t, d, "")
	if p.sends.Load() != 2 {
		t.Fatal("did not resume when idle")
	}
}

type checkingQuotaProvider struct {
	*quotaProvider
	ready  bool
	checks int
}

func (p *checkingQuotaProvider) Status(ctx context.Context) provider.Status {
	status := p.quotaProvider.Status(ctx)
	status.Capabilities.QueueInput = true
	return status
}

func (p *checkingQuotaProvider) ScheduledSessionReady(ctx context.Context, history provider.Transcript) bool {
	p.checks++
	return p.ready && ctx.Err() == nil && (history.Session.Status == "notLoaded" || history.Session.Status == "systemError")
}

func quotaFailedTurn(status string) provider.Transcript {
	return provider.Transcript{
		Session: provider.Session{ID: "session", Status: status},
		Turns:   []provider.Turn{{ID: "last", Status: "failed"}},
		Queue:   &provider.MessageQueue{State: "ready"},
	}
}

func TestQuotaProviderConfirmsReadinessAfterFailedTurn(t *testing.T) {
	for _, status := range []string{"notLoaded", "systemError"} {
		t.Run(status, func(t *testing.T) {
			d, db, p := newQuotaDispatcher(t)
			p.history = func(context.Context, string) (provider.Transcript, error) {
				return quotaFailedTurn(status), nil
			}
			r := quotaRequest("recovery")
			if result := d.HandleRequest(t.Context(), r); result.Error != "" {
				t.Fatal(result.Error)
			}
			db.run(t, d, "waiting") // No provider-specific evidence.
			checker := &checkingQuotaProvider{quotaProvider: p}
			d.Providers[r.Provider] = checker
			db.run(t, d, "waiting")
			if checker.checks != 1 || p.sends.Load() != 0 {
				t.Fatal("did not wait for the provider to confirm readiness")
			}
			checker.ready = true
			db.run(t, d, "")
			if checker.checks != 2 || p.sends.Load() != 1 {
				t.Fatal("did not send exactly once after recovery")
			}
			if jobs, err := db.UpcomingQuota(t.Context()); err != nil || len(jobs) != 0 {
				t.Fatal("sent message remained scheduled", err)
			}
		})
	}
}

func TestQuotaProviderReadinessCannotOverrideSessionSafety(t *testing.T) {
	for name, change := range map[string]func(*provider.Transcript){
		"different session": func(h *provider.Transcript) { h.Session.ID = "other" },
		"read only":         func(h *provider.Transcript) { h.Session.WriteAccess = provider.WriteReadOnly },
		"unconfirmed":       func(h *provider.Transcript) { h.Session.WriteAccess = provider.WriteUnconfirmed },
		"active":            func(h *provider.Transcript) { h.Session.ActiveTurnID = "active" },
		"delegation":        func(h *provider.Transcript) { h.Session.DelegationRunning = true },
		"missing turn":      func(h *provider.Transcript) { h.Turns = nil },
		"unfinished turn":   func(h *provider.Transcript) { h.Turns[0].Status = "inProgress" },
		"missing queue":     func(h *provider.Transcript) { h.Queue = nil },
		"unknown queue":     func(h *provider.Transcript) { h.Queue.State = "unknown" },
		"queued message":    func(h *provider.Transcript) { h.Queue.Messages = []provider.QueuedMessage{{ID: "pending"}} },
	} {
		t.Run(name, func(t *testing.T) {
			d, db, p := newQuotaDispatcher(t)
			r := quotaRequest("unsafe")
			checker := &checkingQuotaProvider{quotaProvider: p, ready: true}
			d.Providers[r.Provider] = checker
			p.history = func(context.Context, string) (provider.Transcript, error) {
				history := quotaFailedTurn("notLoaded")
				change(&history)
				return history, nil
			}
			if result := d.HandleRequest(t.Context(), r); result.Error != "" {
				t.Fatal(result.Error)
			}
			db.run(t, d, "waiting")
			if checker.checks != 0 || p.sends.Load() != 0 {
				t.Fatal("provider-specific check bypassed a shared precondition")
			}
		})
	}
}

func TestQuotaCancelDuringUsagePreventsSend(t *testing.T) {
	d, db, p := newQuotaDispatcher(t)
	r := quotaRequest("inflight")
	if result := d.HandleRequest(t.Context(), r); result.Error != "" {
		t.Fatal(result.Error)
	}
	// The controller may cancel while the provider is refreshing usage.
	// A late successful read must not revive the cancelled reservation.
	p.usage = func(ctx context.Context) (provider.Usage, error) {
		cancel := control.Request{ID: "cancel", Method: "quota.cancel", Provider: r.Provider, Session: r.Session, Params: r.Params}
		if result := d.HandleRequest(ctx, cancel); result.Error != "" {
			t.Error("cancel failed", result.Error)
		}
		return quotaUsage("a", 0), nil
	}
	db.run(t, d, "failed")
	rows, err := db.ListQuota(t.Context(), control.QuotaScope{Provider: r.Provider, Session: r.Session})
	if err != nil || len(rows) != 0 || p.sends.Load() != 0 {
		t.Fatal("late result revived a cancelled reservation", err)
	}
}
