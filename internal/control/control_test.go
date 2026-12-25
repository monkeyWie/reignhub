package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestLocalAttachmentPathIsScopedToItsSession(t *testing.T) {
	store := assets.New(t.TempDir())
	ctx := context.Background()
	original := filepath.Join(t.TempDir(), "report.md")
	if err := os.WriteFile(original, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	a := store.Import(ctx, assets.Scope("codex", "first"), "item", original, false)
	d := &Dispatcher{Assets: store}
	params, _ := json.Marshal(provider.AttachmentParams{ID: a.ID})
	r := Request{Method: "host.attachment.path", Provider: "codex", Session: "first", Params: params}
	response := d.HandleRequest(ctx, r)
	var path string
	if response.Error != "" || json.Unmarshal(response.Result, &path) != nil || filepath.Base(path) != "report.md" {
		t.Fatal("missing named local copy", response.Error)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "fixture" {
		t.Fatal("local copy has wrong contents", err)
	}
	if denied := d.HandleRemote(ctx, r); denied.Error == "" || len(denied.Result) != 0 {
		t.Fatal("remote caller received host-local path")
	}
	r.Session = "second"
	if denied := d.HandleRequest(ctx, r); denied.Error == "" || len(denied.Result) != 0 {
		t.Fatal("local caller received a different session's attachment")
	}
}

func TestActivityWatchIsExposedToRemoteControllers(t *testing.T) {
	d := &Dispatcher{}
	d.SetActivityWatch(func(ctx context.Context, revision string) (any, error) {
		if revision != "before" {
			t.Fatalf("revision = %q", revision)
		}
		return map[string]any{"revision": "after", "links": []any{}}, nil
	})
	response := d.HandleRemote(context.Background(), Request{Method: "host.agentActivity.watch", Revision: "before"})
	// Device Link operations use the same stream while Agent Swarm is off.
	if response.Error != "" || !ReadOnly("host.agentActivity.watch") || d.HostFeatures().Delegation {
		t.Fatalf("activity watch was not dispatched: %+v", response)
	}
	d.SetDelegationEnabled(true)
	if !d.HostFeatures().Delegation {
		t.Fatal("Agent Swarm was not advertised")
	}
	var snapshot map[string]any
	if err := json.Unmarshal(response.Result, &snapshot); err != nil || snapshot["revision"] != "after" {
		t.Fatalf("invalid activity snapshot: %s", response.Result)
	}
}

type snapshotProvider struct {
	provider.Provider
	title  string
	state  string
	writes atomic.Int32
}

func (p *snapshotProvider) Status(context.Context) provider.Status {
	state := p.state
	if state == "" {
		state = "ready"
	}
	return provider.Status{ID: "test", State: state, Installed: true, Running: true, Detail: "runtime detail"}
}
func (p *snapshotProvider) Sessions(context.Context, string) (provider.SessionPage, error) {
	return provider.SessionPage{Sessions: []provider.Session{{ID: "same-thread", Title: p.title, Preview: strings.Repeat("history", 300000)}}}, nil
}
func (p *snapshotProvider) Send(context.Context, string, string) error { p.writes.Add(1); return nil }
func TestSnapshotsAvoidRepeatedHistoryAndMutationsExecute(t *testing.T) {
	p := &snapshotProvider{title: "before"}
	d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	r := Request{ID: "first", Method: "sessions", Provider: "test"}
	first := d.Handle(context.Background(), r)
	if first.Error != "" || first.Revision == "" || first.NotModified || len(first.Result) < 1<<20 {
		t.Fatal("bad initial snapshot")
	}
	r.ID = "second"
	r.Revision = first.Revision
	unchanged := d.Handle(context.Background(), r)
	encoded, _ := json.Marshal(unchanged)
	if !unchanged.NotModified || unchanged.Revision != first.Revision || len(unchanged.Result) != 0 || len(encoded) > 200 {
		t.Fatalf("unchanged snapshot was retransmitted (%d bytes)", len(encoded))
	}
	p.title = "after"
	changed := d.Handle(context.Background(), r)
	if changed.NotModified || changed.Revision == first.Revision || !strings.Contains(string(changed.Result), "after") {
		t.Fatal("changed data was incorrectly cached")
	}
	r.Method = "send"
	r.Session = "same-thread"
	r.Text = "continue"
	for i := 0; i < 2; i++ {
		result := d.Handle(context.Background(), r)
		if result.Error != "" || result.NotModified || result.Revision != "" {
			t.Fatal("mutation returned a conditional response")
		}
	}
	if p.writes.Load() != 2 {
		t.Fatal("mutation was cached")
	}
}

func TestControlDependsOnLiveReadinessWithoutEnableSwitch(t *testing.T) {
	p := &snapshotProvider{state: "detected"}
	d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	ctx := context.Background()
	status := func() provider.Status {
		t.Helper()
		response := d.Handle(ctx, Request{Method: "providers"})
		var statuses []provider.Status
		if err := json.Unmarshal(response.Result, &statuses); err != nil {
			t.Fatal(err)
		}
		return statuses[0]
	}
	if s := status(); s.Controllable || !s.Running || s.Detail != "runtime detail" {
		t.Fatalf("bad detected status: %+v", s)
	}
	if r := d.HandleRemote(ctx, Request{Method: "send", Provider: "test", Text: "hello"}); r.Error == "" {
		t.Fatal("unattached provider accepted write")
	}
	p.state = "ready"
	if !status().Controllable {
		t.Fatal("connected provider requires an extra switch")
	}
	if r := d.HandleRemote(ctx, Request{Method: "send", Provider: "test", Text: "hello"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if p.writes.Load() != 1 {
		t.Fatal("unexpected write count")
	}
}

type probingProvider struct {
	provider.Provider
	log *provider.EventLog
}

func (p *probingProvider) Probe(ctx context.Context, session, epoch string, after int64) (provider.StreamBatch, error) {
	return p.log.Probe(ctx, session, epoch, after)
}
func (p *probingProvider) Watch(ctx context.Context, session, epoch string, after int64) (provider.StreamBatch, error) {
	return p.log.Watch(ctx, session, epoch, after)
}
func TestWatchProbeDispatchesWithoutWaitingForNewText(t *testing.T) {
	p := &probingProvider{log: provider.NewEventLog()}
	epoch, cursor := p.log.Position()
	d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A caught-up ordinary Watch would wait; a probe must return immediately.
	result := make(chan Response, 1)
	go func() {
		result <- d.Handle(ctx, Request{Method: "watch", Provider: "test", Session: "chat", Epoch: epoch, After: cursor, Probe: true})
	}()
	select {
	case response := <-result:
		var batch provider.StreamBatch
		if response.Error != "" || json.Unmarshal(response.Result, &batch) != nil || batch.Reset || batch.Epoch != epoch {
			t.Fatal("invalid probe reply", response)
		}
	case <-time.After(time.Second):
		t.Fatal("probe dispatched as a long poll")
	}
}

type taskHistoryFixture struct{ snapshotProvider }

func (*taskHistoryFixture) Transcript(context.Context, string, string) (provider.Transcript, error) {
	return provider.Transcript{Turns: []provider.Turn{{ID: "task", Status: "completed", Items: []provider.Item{{Text: strings.Repeat("private body", 200000)}}}}}, nil
}

type taskStatusFixture struct{ taskHistoryFixture }

func (*taskStatusFixture) TurnStatus(context.Context, string, string) (provider.Turn, error) {
	return provider.Turn{ID: "task", Status: "completed", Items: []provider.Item{{Text: "must not transfer"}}}, nil
}
func TestBackgroundTurnStatusTransfersNoConversationContent(t *testing.T) {
	for _, p := range []provider.Provider{&taskHistoryFixture{}, &taskStatusFixture{}} {
		d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}, Execute: func(Request, func() Response) Response { t.Fatal("status read treated as mutation"); return Response{} }}
		r := d.HandleRemote(context.Background(), Request{Method: "turn.status", Provider: "test", Session: "session", Turn: "task"})
		var turn provider.Turn
		if r.Error != "" || json.Unmarshal(r.Result, &turn) != nil || turn.ID != "task" || turn.Status != "completed" || len(turn.Items) != 0 || len(r.Result) > 100 {
			t.Fatalf("unexpected task state response: %+v", r)
		}
	}
}

func TestLifecycleWatchOnlyProjectsTurnsAndApprovals(t *testing.T) {
	p := &probingProvider{log: provider.NewEventLog()}
	epoch, cursor := p.log.Position()
	for _, kind := range []string{"item", "delta", "approval", "turn"} {
		p.log.Publish(provider.StreamEvent{SessionID: "chat", TurnID: "a", Kind: kind, Delta: "private text", Item: &provider.Item{Text: "secret"}})
	}
	r := Request{Method: "watch", Provider: "test", Session: "chat", Epoch: epoch, After: cursor, Lifecycle: true, Probe: true}
	batch, err := watch(t.Context(), p, r)
	if err != nil || len(batch.Events) != 2 || batch.Events[0].Kind != "approval" || batch.Events[1].Kind != "turn" {
		t.Fatal("invalid lifecycle watch", err)
	}
	for _, e := range batch.Events {
		if e.Delta != "" || e.Item != nil {
			t.Fatal("leaked activity")
		}
	}
	r.Turn = "a"
	if _, err := watch(t.Context(), p, r); err == nil {
		t.Fatal("ambiguous filter accepted")
	}
}

type boundedModels struct {
	provider.Provider
	budget time.Duration
}

func (p *boundedModels) Status(context.Context) provider.Status {
	return provider.Status{ID: "test", State: "ready", Installed: true, Running: true}
}

func (p *boundedModels) SendWithModel(context.Context, string, string, string) error { return nil }

func (p *boundedModels) Models(ctx context.Context) ([]provider.Model, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, nil
	}
	p.budget = time.Until(deadline)
	return []provider.Model{}, nil
}

// The in-process device never crosses a transport with its own watchdog, so
// discovery is bounded here for every Agent and every controller.
func TestModelDiscoveryIsBounded(t *testing.T) {
	p := &boundedModels{}
	d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	response := d.HandleRequest(t.Context(), Request{Method: "models", Provider: "test"})
	if response.Error != "" || p.budget <= 0 || p.budget > modelDiscoveryTimeout {
		t.Fatalf("discovery budget = %v, error = %q", p.budget, response.Error)
	}
}

type boundedAPIProvider struct {
	provider.Provider
	budgets map[string]time.Duration
	project provider.Project
}

func (p *boundedAPIProvider) record(name string, ctx context.Context) {
	if deadline, ok := ctx.Deadline(); ok {
		p.budgets[name] = time.Until(deadline)
	}
}

func (p *boundedAPIProvider) Status(context.Context) provider.Status {
	return provider.Status{
		ID: "test", State: "ready", Installed: true, Running: true,
		Capabilities: provider.Capabilities{
			Create: true, Usage: true, ProjectList: true, ProjectManage: true,
			SessionRename: true, SessionDetach: true, QueueInput: true,
		},
	}
}

func (p *boundedAPIProvider) Usage(ctx context.Context, _ provider.UsageRequest) (provider.Usage, error) {
	p.record("usage", ctx)
	return provider.Usage{}, nil
}

func (p *boundedAPIProvider) ProjectPermissions(ctx context.Context, _ string) ([]provider.ComposerControl, error) {
	p.record("composer.settings.project", ctx)
	return []provider.ComposerControl{}, nil
}

func (p *boundedAPIProvider) ComposerControls(ctx context.Context, _, _ string) ([]provider.ComposerControl, error) {
	p.record("composer.settings.session", ctx)
	return []provider.ComposerControl{}, nil
}

func (p *boundedAPIProvider) ConfigureComposer(ctx context.Context, _ string, _ provider.ComposerChange) error {
	p.record("composer.configure", ctx)
	return nil
}

func (p *boundedAPIProvider) ResolveMessageLink(ctx context.Context, _, _, _, _ string) (*provider.Attachment, error) {
	p.record("attachment.resolve", ctx)
	return nil, nil
}

func (p *boundedAPIProvider) Projects(ctx context.Context) ([]provider.Project, error) {
	p.record("projects", ctx)
	return []provider.Project{p.project}, nil
}

func (p *boundedAPIProvider) ReadProject(ctx context.Context, _ string) (provider.Project, error) {
	p.record("project.read", ctx)
	return p.project, nil
}

func (p *boundedAPIProvider) SaveProject(ctx context.Context, pr provider.Project, _ string) (provider.Project, error) {
	p.record("project.save", ctx)
	return pr, nil
}

func (p *boundedAPIProvider) Create(ctx context.Context, _ provider.CreateOptions) (provider.Session, error) {
	p.record("create", ctx)
	return provider.Session{ID: "created"}, nil
}

func (p *boundedAPIProvider) RenameSession(ctx context.Context, _, _ string) error {
	p.record("session.rename", ctx)
	return nil
}

func (p *boundedAPIProvider) ForkSession(ctx context.Context, _ string) (provider.Session, error) {
	p.record("session.fork", ctx)
	return provider.Session{ID: "forked"}, nil
}

func (p *boundedAPIProvider) RemoveSession(ctx context.Context, _ string, _ provider.RemovalOptions) error {
	p.record("session.detach", ctx)
	return nil
}

func (p *boundedAPIProvider) Approvals() []provider.Approval {
	return []provider.Approval{{ID: "req-1", SessionID: "chat"}}
}

func (p *boundedAPIProvider) Decide(ctx context.Context, _ string, _ provider.Decision) error {
	p.record("decide", ctx)
	return nil
}

func (p *boundedAPIProvider) Enqueue(context.Context, string, string, string, []string) error {
	return nil
}

func (p *boundedAPIProvider) RemoveQueued(ctx context.Context, _, _ string) error {
	p.record("queue.remove", ctx)
	return nil
}

func (p *boundedAPIProvider) ResumeQueue(ctx context.Context, _, _ string) error {
	p.record("queue.resume", ctx)
	return nil
}

func TestBoundedControlAPIs(t *testing.T) {
	dir := t.TempDir()
	p := &boundedAPIProvider{
		budgets: map[string]time.Duration{},
		project: provider.Project{ID: "proj-1", Name: "Fixture", Root: dir, Roots: []string{dir}},
	}
	d := &Dispatcher{Providers: map[string]provider.Provider{"test": p}}
	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		key   string
		req   Request
		limit time.Duration
	}{
		{"usage", Request{Method: "usage", Provider: "test"}, usageReadTimeout},
		{"composer.settings.project", Request{Method: "composer.settings", Provider: "test", Options: provider.CreateOptions{CWD: dir}}, composerControlTimeout},
		{"composer.settings.session", Request{Method: "composer.settings", Provider: "test", Session: "chat"}, composerControlTimeout},
		{"composer.configure", Request{Method: "composer.configure", Provider: "test", Session: "chat", Params: mustJSON(provider.ComposerChange{Control: "effort", Value: "high"})}, composerControlTimeout},
		{"attachment.resolve", Request{Method: "attachment.resolve", Provider: "test", Session: "chat", Turn: "t1", Params: mustJSON(map[string]string{"item": "i1", "source": "a.png"})}, attachmentResolveTimeout},
		{"projects", Request{Method: "projects", Provider: "test"}, projectReadTimeout},
		{"project.read", Request{Method: "project.read", Provider: "test", Params: mustJSON(map[string]string{"id": "proj-1"})}, projectReadTimeout},
		{"project.save", Request{Method: "project.save", Provider: "test", Params: mustJSON(p.project)}, projectWriteTimeout},
		{"create", Request{Method: "create", Provider: "test", Options: provider.CreateOptions{CWD: dir}}, sessionActionTimeout},
		{"session.rename", Request{Method: "session.rename", Provider: "test", Session: "chat", Text: "Renamed"}, sessionActionTimeout},
		{"session.fork", Request{Method: "session.fork", Provider: "test", Session: "chat"}, sessionActionTimeout},
		{"session.detach", Request{Method: "session.detach", Provider: "test", Session: "chat"}, sessionActionTimeout},
		{"decide", Request{Method: "decide", Provider: "test", Session: "chat", Approval: "req-1", Decision: provider.Decision{Decision: "approve"}}, sessionActionTimeout},
		{"queue.remove", Request{Method: "queue.remove", Provider: "test", Session: "chat", Params: mustJSON(map[string]string{"id": "q1"})}, sessionActionTimeout},
		{"queue.resume", Request{Method: "queue.resume", Provider: "test", Session: "chat", Params: mustJSON(map[string]string{"id": "q1"})}, sessionActionTimeout},
	}
	for _, tc := range cases {
		res := d.HandleRequest(t.Context(), tc.req)
		if res.Error != "" {
			t.Fatalf("%s failed: %s", tc.key, res.Error)
		}
		budget := p.budgets[tc.key]
		if budget <= 0 || budget > tc.limit {
			t.Fatalf("%s budget = %v, want (0, %v]", tc.key, budget, tc.limit)
		}
	}
	for _, method := range []string{"preview.list", "preview.check"} {
		if !CancellableRead(method) {
			t.Fatalf("%s should be a cancellable read", method)
		}
	}
}

func TestAttachmentReadAllowedWithoutAttachmentSender(t *testing.T) {
	store := assets.New(t.TempDir())
	hunks := "@@ -1,1 +1,1 @@\n-old\n+new\n"
	id, _, _, err := store.StoreDiff(assets.Scope("readonly-agent", "s1"), hunks)
	if err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{
		Providers: map[string]provider.Provider{"readonly-agent": &boundedAPIProvider{}},
		Assets:    store,
	}
	readParams, _ := json.Marshal(provider.AttachmentParams{ID: id})
	if res := d.HandleRequest(t.Context(), Request{Method: "attachment.read", Provider: "readonly-agent", Session: "s1", Params: readParams}); res.Error != "" {
		t.Fatalf("attachment.read rejected for non-AttachmentSender provider: %s", res.Error)
	}
	beginParams, _ := json.Marshal(provider.AttachmentParams{Name: "a.txt", Size: 3, SHA256: assets.Hash([]byte("abc"))})
	if res := d.HandleRequest(t.Context(), Request{Method: "attachment.begin", Provider: "readonly-agent", Session: "s1", Params: beginParams}); res.Error == "" {
		t.Fatal("attachment.begin should still require AttachmentSender")
	}
}
