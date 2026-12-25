package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	qframe "github.com/monkeyWie/qent/packet/frame"
	"github.com/monkeyWie/qent/packet/secure"
	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/store"
	"github.com/monkeyWie/reignhub/internal/terminal"
	"github.com/monkeyWie/reignhub/internal/transport"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

type concurrencyProvider struct {
	*testProvider
	id              string
	transcriptBlock func(ctx context.Context, session string) (provider.Transcript, error)
	sessionsBlock   func(ctx context.Context) (provider.SessionPage, error)
	sendHook        func(ctx context.Context, session, text string) error
	decideHook      func(ctx context.Context, approval string) error
	interruptHook   func(ctx context.Context, session, turn string) error
}

func (p *concurrencyProvider) Status(context.Context) provider.Status {
	id := p.id
	if id == "" {
		id = "test"
	}
	return provider.Status{ID: id, State: "ready", Capabilities: provider.Capabilities{Send: true, Streaming: true}}
}

func (p *concurrencyProvider) Sessions(ctx context.Context, cursor string) (provider.SessionPage, error) {
	if p.sessionsBlock != nil {
		return p.sessionsBlock(ctx)
	}
	return provider.SessionPage{Sessions: []provider.Session{{ID: "s-0", ProviderID: p.id}}}, nil
}

func (p *concurrencyProvider) Transcript(ctx context.Context, session, cursor string) (provider.Transcript, error) {
	if p.transcriptBlock != nil {
		return p.transcriptBlock(ctx, session)
	}
	return provider.Transcript{Session: provider.Session{ID: session, ProviderID: p.id}}, nil
}

func (p *concurrencyProvider) Probe(ctx context.Context, session, epoch string, after int64) (provider.StreamBatch, error) {
	return p.log.Probe(ctx, session, epoch, after)
}

func (p *concurrencyProvider) Send(ctx context.Context, session, text string) error {
	if p.sendHook != nil {
		return p.sendHook(ctx, session, text)
	}
	return nil
}

func (p *concurrencyProvider) Approvals() []provider.Approval {
	return []provider.Approval{{ID: "appr-1", SessionID: "s-0"}}
}

func (p *concurrencyProvider) Decide(ctx context.Context, id string, d provider.Decision) error {
	if p.decideHook != nil {
		return p.decideHook(ctx, id)
	}
	return nil
}

func (p *concurrencyProvider) Interrupt(ctx context.Context, session, turn string) error {
	if p.interruptHook != nil {
		return p.interruptHook(ctx, session, turn)
	}
	return nil
}

func (p *concurrencyProvider) SendAttachments(context.Context, string, string, string, []string) error {
	return nil
}
func (p *concurrencyProvider) SteerAttachments(context.Context, string, string, string, []string) error {
	return nil
}

func startIsolatedHostClient(t *testing.T, ctx context.Context, d *control.Dispatcher) (*Client, *HostStatus) {
	t.Helper()
	token := strings.Repeat("c", 32)
	service := relay.New(token)
	t.Cleanup(service.Close)
	service.Authorize = func(credential, host, role string) (string, bool) {
		return "controller-fixture", credential == token
	}
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)
	pair := Pairing{
		Relay:      "ws" + strings.TrimPrefix(server.URL, "http"),
		Host:       relay.ID(),
		Key:        strings.Repeat("ab", 32),
		RelayToken: token,
	}
	monitor := NewHostStatus(pair.Relay)
	go serveHostObserved(ctx, pair, Options{RelayOnly: true}, d, monitor)
	waitFor(t, func() bool { return monitor.Snapshot().State == "connected" })
	c, err := Connect(ctx, pair, Options{RelayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, monitor
}

func TestHundredSessionWatchesAndPurposeDedup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	log := provider.NewEventLog()
	p := &concurrencyProvider{testProvider: &testProvider{log: log}, id: "agent"}
	var delegationChanged = make(chan struct{})
	var delegationCalls atomic.Int32
	d := &control.Dispatcher{
		Providers: map[string]provider.Provider{"agent": p},
	}
	d.SetActivityWatch(func(ctx context.Context, rev string) (any, error) {
		n := delegationCalls.Add(1)
		if n == 1 {
			select {
			case <-delegationChanged:
				return map[string]any{"revision": "r2", "links": []any{}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[string]any{"revision": "r2", "links": []any{}}, nil
	})
	c, monitor := startIsolatedHostClient(t, ctx, d)

	epoch, after := log.Position()
	const sessionCount = 120
	watchCtx, cancelWatches := context.WithCancel(ctx)
	defer cancelWatches()

	type watchResult struct {
		batch provider.StreamBatch
		err   error
	}
	results := make([]chan watchResult, sessionCount)
	for i := range sessionCount {
		ch := make(chan watchResult, 1)
		results[i] = ch
		sessionID := fmt.Sprintf("s-%d", i)
		go func() {
			var batch provider.StreamBatch
			err := c.Call(watchCtx, control.Request{Method: "watch", Provider: "agent", Session: sessionID, Epoch: epoch, After: after}, &batch)
			ch <- watchResult{batch: batch, err: err}
		}()
	}

	// Open coexisting lifecycle, single-turn and delegation watches on the same peer.
	lifecycleDone := make(chan watchResult, 1)
	go func() {
		var batch provider.StreamBatch
		err := c.Call(watchCtx, control.Request{Method: "watch", Provider: "agent", Session: "s-0", Epoch: epoch, After: after, Lifecycle: true}, &batch)
		lifecycleDone <- watchResult{batch: batch, err: err}
	}()
	turnDone := make(chan watchResult, 1)
	go func() {
		var batch provider.StreamBatch
		err := c.Call(watchCtx, control.Request{Method: "watch", Provider: "agent", Session: "s-0", Epoch: epoch, After: after, Turn: "t-0"}, &batch)
		turnDone <- watchResult{batch: batch, err: err}
	}()
	delegationDone := make(chan error, 1)
	go func() {
		delegationDone <- c.Call(watchCtx, control.Request{Method: "host.agentActivity.watch", Revision: "r1"}, nil)
	}()

	// Wait until all 123 persistent subscriptions are active on the host.
	waitFor(t, func() bool { return monitor.admissionPool().count(laneWatch) >= sessionCount+3 })

	// Immediate write-access probe on s-0 must succeed and must NOT cancel s-0's session watch.
	var probeBatch provider.StreamBatch
	if err := c.Call(ctx, control.Request{Method: "watch", Provider: "agent", Session: "s-0", Epoch: epoch, After: after, Probe: true}, &probeBatch); err != nil {
		t.Fatalf("watch probe failed under 120+ active watches: %v", err)
	}
	select {
	case res := <-results[0]:
		t.Fatalf("watch probe unexpectedly ended s-0 session watch: %+v", res)
	default:
	}

	// Replacing s-5's session watch must cancel only the old s-5 watch.
	replaceDone := make(chan watchResult, 1)
	go func() {
		var batch provider.StreamBatch
		err := c.Call(watchCtx, control.Request{Method: "watch", Provider: "agent", Session: "s-5", Epoch: epoch, After: after}, &batch)
		replaceDone <- watchResult{batch: batch, err: err}
	}()
	select {
	case old := <-results[5]:
		if old.err == nil {
			t.Fatal("replaced s-5 watch succeeded instead of cancelling")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("duplicate s-5 session watch did not supersede the previous watch")
	}

	// Ordinary lightweight queries and liveness probes remain responsive.
	if err := c.Call(ctx, control.Request{Method: "network"}, nil); err != nil {
		t.Fatalf("network probe failed under 120+ watches: %v", err)
	}
	if err := c.Call(ctx, control.Request{Method: "providers"}, nil); err != nil {
		t.Fatalf("providers failed under 120+ watches: %v", err)
	}

	// Publish completion events and confirm delivery across full, lifecycle, turn and tail sessions.
	log.Publish(provider.StreamEvent{SessionID: "s-0", TurnID: "t-0", Kind: "turn", Status: "completed"})
	log.Publish(provider.StreamEvent{SessionID: "s-119", TurnID: "t-119", Kind: "turn", Status: "completed"})
	log.Publish(provider.StreamEvent{SessionID: "s-5", TurnID: "t-5", Kind: "turn", Status: "completed"})
	close(delegationChanged)

	for name, ch := range map[string]chan watchResult{"s-0": results[0], "s-119": results[119], "s-5-replacement": replaceDone, "lifecycle": lifecycleDone, "turn": turnDone} {
		select {
		case res := <-ch:
			if res.err != nil || len(res.batch.Events) == 0 || res.batch.Events[0].Status != "completed" {
				t.Fatalf("%s did not receive completion event: %+v", name, res)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s timed out waiting for completion", name)
		}
	}
	select {
	case err := <-delegationDone:
		if err != nil {
			t.Fatalf("delegation watch failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("delegation watch timed out")
	}

	cancelWatches()
	waitFor(t, func() bool { return monitor.admissionPool().count(laneWatch) == 0 })
}

func TestTenDownloadsDoNotBlockTerminalMessagesSwitchOrPreview(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Prepare 10 exported files on the host (each 4 chunks = 192 KiB).
	assetStore := assets.New(t.TempDir())
	srcDir := t.TempDir()
	const fileCount = 10
	const fileSize = assets.ChunkSize * 4
	type fixtureFile struct {
		id   string
		data []byte
		hash string
	}
	files := make([]fixtureFile, fileCount)
	scope := assets.Scope("agent", "s-0")
	for i := range fileCount {
		data := make([]byte, fileSize)
		_, _ = rand.Read(data)
		p := filepath.Join(srcDir, fmt.Sprintf("bundle-%d.bin", i))
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		meta := assetStore.ImportFile(ctx, scope, fmt.Sprintf("ref-%d", i), p, srcDir, false)
		if meta.State != "ready" {
			t.Fatalf("failed to export fixture %d: %+v", i, meta)
		}
		sum := sha256.Sum256(data)
		files[i] = fixtureFile{id: meta.ID, data: data, hash: hex.EncodeToString(sum[:])}
	}

	// Host terminal, provider and webpreview fixtures.
	termEngine := &wireTerminal{done: make(chan struct{}), text: "$ ", dirty: true}
	termDir := t.TempDir()
	termMgr := terminal.New(ctx, func(_ context.Context, cwd string, _ terminal.Size, _ string) (terminal.Engine, error) {
		return termEngine, nil
	})
	defer termMgr.Close()

	previewServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "preview-ok")
	}))
	defer previewServer.Close()
	previewHost := webpreview.NewHost(ctx)
	defer previewHost.CloseStreams()

	log := provider.NewEventLog()
	var sends, decides, interrupts atomic.Int32
	p := &concurrencyProvider{
		testProvider:  &testProvider{log: log},
		id:            "agent",
		sendHook:      func(context.Context, string, string) error { sends.Add(1); return nil },
		decideHook:    func(context.Context, string) error { decides.Add(1); return nil },
		interruptHook: func(context.Context, string, string) error { interrupts.Add(1); return nil },
	}
	d := &control.Dispatcher{
		Providers:             map[string]provider.Provider{"agent": p},
		Assets:                assetStore,
		Terminals:             termMgr,
		RemoteTerminalAllowed: func() bool { return true },
		Preview:               previewHost,
		RemotePreviewAllowed:  func() bool { return true },
	}
	c, _ := startIsolatedHostClient(t, ctx, d)

	// Run 10 concurrent downloads bounded by a shared 8-chunk connection budget (4 per file).
	connBudget := make(chan struct{}, 8)
	dlStarted := make(chan struct{}, 8)
	var dlWG sync.WaitGroup
	dlErrors := make(chan error, fileCount)
	for i := range fileCount {
		f := files[i]
		dlWG.Go(func() {
			buf := make([]byte, len(f.data))
			var fileWG sync.WaitGroup
			fileBudget := make(chan struct{}, 4)
			var firstErr error
			var errMu sync.Mutex
			for chunkIdx := range 4 {
				offset := int64(chunkIdx * assets.ChunkSize)
				fileWG.Go(func() {
					fileBudget <- struct{}{}
					defer func() { <-fileBudget }()
					connBudget <- struct{}{}
					defer func() { <-connBudget }()
					select {
					case dlStarted <- struct{}{}:
					default:
					}
					params, _ := json.Marshal(provider.AttachmentParams{ID: f.id, Offset: offset})
					var chunk assets.Chunk
					if err := c.Call(ctx, control.Request{Method: "attachment.read", Provider: "agent", Session: "s-0", Params: params}, &chunk); err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						errMu.Unlock()
						return
					}
					raw, err := base64.StdEncoding.DecodeString(chunk.Data)
					if err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						errMu.Unlock()
						return
					}
					copy(buf[offset:], raw)
				})
			}
			fileWG.Wait()
			if firstErr != nil {
				dlErrors <- firstErr
				return
			}
			if !bytes.Equal(buf, f.data) {
				dlErrors <- fmt.Errorf("download %d byte mismatch", i)
				return
			}
			dlErrors <- nil
		})
	}

	// Ensure downloads have saturated the connection budget before running interactive operations.
	for range 8 {
		<-dlStarted
	}

	// 1. Open remote terminal, send input, read echo, resize and close.
	termCall := func(method string, params terminal.Params) (terminal.Snapshot, error) {
		raw, _ := json.Marshal(params)
		var out terminal.Snapshot
		err := c.Call(ctx, control.Request{Method: method, Params: raw}, &out)
		return out, err
	}
	tp := terminal.Params{ID: strings.Repeat("ef", 32), CWD: termDir, Size: terminal.Size{Cols: 80, Rows: 24}}
	opened, err := termCall("terminal.open", tp)
	if err != nil {
		t.Fatalf("terminal.open failed under 10 downloads: %v", err)
	}
	tp.CWD = ""
	tp.Attachment, tp.After = opened.Attachment, opened.Sequence
	tp.Data, tp.InputSeq = []byte("echo ok\n"), 1
	if _, err := termCall("terminal.input", tp); err != nil {
		t.Fatalf("terminal.input failed under 10 downloads: %v", err)
	}
	readSnap, err := termCall("terminal.read", tp)
	if err != nil || !strings.Contains(string(readSnap.Data), "echo ok") {
		t.Fatalf("terminal.read failed under 10 downloads: snap=%+v err=%v", readSnap, err)
	}
	if _, err := termCall("terminal.close", terminal.Params{ID: tp.ID}); err != nil {
		t.Fatalf("terminal.close failed under 10 downloads: %v", err)
	}

	// 2. Interactive chat send, approval decide, and interrupt.
	if err := c.Call(ctx, control.Request{Method: "send", Provider: "agent", Session: "s-0", Text: "hello"}, nil); err != nil {
		t.Fatalf("send failed under 10 downloads: %v", err)
	}
	if err := c.Call(ctx, control.Request{Method: "decide", Provider: "agent", Session: "s-0", Approval: "appr-1", Decision: provider.Decision{Decision: "accept"}}, nil); err != nil {
		t.Fatalf("decide failed under 10 downloads: %v", err)
	}
	if err := c.Call(ctx, control.Request{Method: "interrupt", Provider: "agent", Session: "s-0", Turn: "t-1"}, nil); err != nil {
		t.Fatalf("interrupt failed under 10 downloads: %v", err)
	}

	// 3. Session switch: cancel previous watch, start new watch, fetch approvals and transcript.
	epoch, after := log.Position()
	oldWatchCtx, cancelOldWatch := context.WithCancel(ctx)
	oldWatchDone := make(chan error, 1)
	go func() {
		oldWatchDone <- c.Call(oldWatchCtx, control.Request{Method: "watch", Provider: "agent", Session: "s-0", Epoch: epoch, After: after}, nil)
	}()
	cancelOldWatch()
	<-oldWatchDone
	var switched provider.Transcript
	if err := c.Call(ctx, control.Request{Method: "transcript", Provider: "agent", Session: "s-1", HistoryItems: 50}, &switched); err != nil || switched.Session.ID != "s-1" {
		t.Fatalf("session switch transcript failed under 10 downloads: %+v err=%v", switched, err)
	}
	if err := c.Call(ctx, control.Request{Method: "approvals", Provider: "agent", Session: "s-1"}, nil); err != nil {
		t.Fatalf("approvals failed under 10 downloads: %v", err)
	}

	// 4. Independent port forwarding (web preview) request/read.
	reqParams, _ := json.Marshal(webpreview.Request{URL: previewServer.URL, Method: http.MethodGet})
	var prevResp webpreview.Response
	if err := c.Call(ctx, control.Request{Method: "preview.request", Params: reqParams}, &prevResp); err != nil || prevResp.Status != http.StatusOK {
		t.Fatalf("preview.request failed under 10 downloads: %+v err=%v", prevResp, err)
	}
	readParams, _ := json.Marshal(webpreview.Request{ID: prevResp.ID})
	var bodyResp webpreview.Response
	if err := c.Call(ctx, control.Request{Method: "preview.read", Params: readParams}, &bodyResp); err != nil || string(bodyResp.Data) != "preview-ok" {
		t.Fatalf("preview.read failed under 10 downloads: %+v err=%v", bodyResp, err)
	}

	dlWG.Wait()
	close(dlErrors)
	for err := range dlErrors {
		if err != nil {
			t.Fatalf("download failed: %v", err)
		}
	}
	if sends.Load() != 1 || decides.Load() != 1 || interrupts.Load() != 1 {
		t.Fatalf("missing interactive executions: sends=%d decides=%d interrupts=%d", sends.Load(), decides.Load(), interrupts.Load())
	}
}

func TestSlowAgentIsolatedFromHealthyAgentAndTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	slowHistStarted := make(chan context.Context, 16)
	slowQueryStarted := make(chan context.Context, 32)
	slow := &concurrencyProvider{
		testProvider: &testProvider{},
		id:           "slow",
		transcriptBlock: func(ctx context.Context, _ string) (provider.Transcript, error) {
			slowHistStarted <- ctx
			<-ctx.Done()
			return provider.Transcript{}, ctx.Err()
		},
		sessionsBlock: func(ctx context.Context) (provider.SessionPage, error) {
			slowQueryStarted <- ctx
			<-ctx.Done()
			return provider.SessionPage{}, ctx.Err()
		},
	}
	fast := &concurrencyProvider{testProvider: &testProvider{}, id: "fast"}
	termEngine := &wireTerminal{done: make(chan struct{}), text: "$ ", dirty: true}
	termDir := t.TempDir()
	termMgr := terminal.New(ctx, func(_ context.Context, _ string, _ terminal.Size, _ string) (terminal.Engine, error) {
		return termEngine, nil
	})
	defer termMgr.Close()

	d := &control.Dispatcher{
		Providers:             map[string]provider.Provider{"slow": slow, "fast": fast},
		Terminals:             termMgr,
		RemoteTerminalAllowed: func() bool { return true },
	}
	c, monitor := startIsolatedHostClient(t, ctx, d)

	slowCtx, cancelSlow := context.WithCancel(ctx)
	defer cancelSlow()

	// Saturate slow provider's per-provider history cap (8) and query cap (16).
	for i := range defaultLaneLimits[laneHistory].perProvider {
		s := fmt.Sprintf("slow-h-%d", i)
		go func() {
			_ = c.Call(slowCtx, control.Request{Method: "transcript", Provider: "slow", Session: s}, nil)
		}()
	}
	for range defaultLaneLimits[laneHistory].perProvider {
		select {
		case <-slowHistStarted:
		case <-ctx.Done():
			t.Fatal("slow history calls did not start")
		}
	}
	for range defaultLaneLimits[laneQuery].perProvider {
		go func() {
			_ = c.Call(slowCtx, control.Request{Method: "sessions", Provider: "slow"}, nil)
		}()
	}
	for range defaultLaneLimits[laneQuery].perProvider {
		select {
		case <-slowQueryStarted:
		case <-ctx.Done():
			t.Fatal("slow query calls did not start")
		}
	}

	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()

	// Additional calls to the wedged provider must fail fast with HOST_BUSY.
	if err := c.Call(short, control.Request{Method: "transcript", Provider: "slow", Session: "overflow"}, nil); control.ErrorCode(err) != "HOST_BUSY" {
		t.Fatalf("expected HOST_BUSY for wedged provider history, got %v", err)
	}
	if err := c.Call(short, control.Request{Method: "sessions", Provider: "slow"}, nil); control.ErrorCode(err) != "HOST_BUSY" {
		t.Fatalf("expected HOST_BUSY for wedged provider query, got %v", err)
	}

	// Healthy provider, global queries, liveness and terminal remain completely unaffected.
	if err := c.Call(short, control.Request{Method: "transcript", Provider: "fast", Session: "ok"}, nil); err != nil {
		t.Fatalf("healthy provider transcript blocked by slow agent: %v", err)
	}
	if err := c.Call(short, control.Request{Method: "sessions", Provider: "fast"}, nil); err != nil {
		t.Fatalf("healthy provider sessions blocked by slow agent: %v", err)
	}
	if err := c.Call(short, control.Request{Method: "send", Provider: "fast", Session: "ok", Text: "hi"}, nil); err != nil {
		t.Fatalf("healthy provider send blocked by slow agent: %v", err)
	}
	if err := c.Call(short, control.Request{Method: "providers"}, nil); err != nil {
		t.Fatalf("providers blocked by slow agent: %v", err)
	}
	raw, _ := json.Marshal(terminal.Params{ID: strings.Repeat("12", 32), CWD: termDir, Size: terminal.Size{Cols: 80, Rows: 24}})
	if err := c.Call(short, control.Request{Method: "terminal.open", Params: raw}, nil); err != nil {
		t.Fatalf("terminal.open blocked by slow agent: %v", err)
	}

	cancelSlow()
	waitFor(t, func() bool {
		return monitor.admissionPool().count(laneHistory) == 0 && monitor.admissionPool().count(laneQuery) == 0
	})
}

func TestWeakNetworkInteractivePassesDownloadsAndTerminalFloodDemotes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	accepted := make(chan *websocket.Conn, 1)
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(pacedResponse{w, started}, r, nil)
		if err != nil {
			return
		}
		accepted <- ws
		<-ctx.Done()
		ws.CloseNow()
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	hostWS := <-accepted
	select {
	case <-started:
	default:
	}

	secret := strings.Repeat("ab", 32)
	crypto, _ := secure.Session(secret, "test", "client", "host", false)
	receiver, _ := secure.Session(secret, "test", "client", "host", false)
	w := &wire{ctx: ctx, crypto: crypto, host: true, peer: "peer", relayLink: &relayLink{}}
	w.relayLink.socket.Store(hostWS)

	// Simulate an ongoing 512 KiB attachment download and a flooding terminal (>64 KiB burst).
	pacer := transport.NewTerminalPacer()
	now := time.Now()
	dl := make([]byte, 512<<10)
	_, _ = rand.Read(dl)
	flood := make([]byte, 256<<10)
	_, _ = rand.Read(flood)

	dlDone := make(chan error, 1)
	go func() {
		dlDone <- w.sendContext(transport.WithResponse(ctx, "attachment.read", "dl-1"), "dl-1", dl)
	}()
	<-started

	floodCtx := transport.WithResponse(ctx, "terminal.read", "term-flood")
	if !pacer.AllowNormal(now, len(flood)) {
		floodCtx = transport.WithPriority(floodCtx, transport.Bulk)
	}
	floodDone := make(chan error, 1)
	go func() { floodDone <- w.sendContext(floodCtx, "term-flood", flood) }()

	// Issue Critical (network), Interactive (terminal.open, send), and Normal (watch) responses.
	begin := time.Now()
	urgentReqs := map[string]string{
		"probe-1": "network",
		"term-1":  "terminal.open",
		"send-1":  "send",
		"watch-1": "watch",
	}
	for id, method := range urgentReqs {
		reqID, m := id, method
		go func() {
			_ = w.sendContext(transport.WithResponse(ctx, m, reqID), reqID, []byte("ok:"+reqID))
		}()
	}

	got := map[string]int{}
	frames := 0
	for len(got) < len(urgentReqs) {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var f relay.Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		plain, err := receiver.Open(w.aad("chunk", true), f.Body)
		if err != nil {
			t.Fatal(err)
		}
		var c chunk
		_ = c.UnmarshalBinary(plain)
		frames++
		if _, wanted := urgentReqs[c.Request]; wanted {
			got[c.Request] = frames
		}
		if frames > 32 {
			t.Fatalf("interactive/control frames stuck behind bulk download and terminal flood: got=%v frames=%d", got, frames)
		}
	}
	elapsed := time.Since(begin)
	if elapsed > 2*time.Second {
		t.Fatalf("interactive frames delayed %s on simulated 32 KiB/s weak link (got=%v)", elapsed, got)
	}
	t.Logf("32 KiB/s weak link: network/terminal.open/send/watch all arrived in %s within %d frames (order=%v)", elapsed, frames, got)
	cancel()
	<-dlDone
	<-floodDone
}

func TestDisconnectAndReassemblyBoundsReclaimResources(t *testing.T) {
	// Part A: single-chunk fast-path under full multi-chunk reassembly pressure + strict 20 MiB cap.
	secret := strings.Repeat("ab", 32)
	sender, _ := secure.Session(secret, "test", "client", "host", false)
	receiver, _ := secure.Session(secret, "test", "client", "host", false)
	var received []string
	w := &wire{
		crypto: receiver,
		peer:   "peer",
		chunks: map[string]*assembly{},
		onData: func(b []byte) { received = append(received, string(b)) },
	}
	sendPart := func(c chunk) {
		raw, _ := c.MarshalBinary()
		sealed, err := sender.Seal(w.aad("chunk", false), raw)
		if err != nil {
			t.Fatal(err)
		}
		w.onChunk(sealed)
	}
	// Saturate all 128 multi-chunk assembly slots.
	for i := range maxAssemblies {
		sendPart(chunk{
			Request: fmt.Sprintf("bulk-%d", i), ID: fmt.Sprintf("asm-%d", i),
			Index: 0, Total: 2, Encoding: qframe.Identity, RawSize: 8, Data: []byte("abcd"),
		})
	}
	if len(w.chunks) != maxAssemblies {
		t.Fatalf("expected %d assemblies, got %d", maxAssemblies, len(w.chunks))
	}
	// Single-chunk control/cancel/ack must still pass through untouched.
	sendPart(chunk{
		Request: "ctrl-1", ID: "single-1",
		Index: 0, Total: 1, Encoding: qframe.Identity, RawSize: 4, Data: []byte("pong"),
	})
	if len(received) != 1 || received[0] != "pong" {
		t.Fatalf("single-chunk message dropped under full reassembly table: %v", received)
	}
	// Enforce strict 20 MiB byte cap on subsequent chunks of an existing assembly.
	w.mu.Lock()
	w.chunkBytes = maxChunkBytes - 2
	w.mu.Unlock()
	sendPart(chunk{
		Request: "bulk-0", ID: "asm-0",
		Index: 1, Total: 2, Encoding: qframe.Identity, RawSize: 8, Data: []byte("efgh"),
	})
	if w.chunks["asm-0"] != nil || w.chunkBytes > maxChunkBytes {
		t.Fatalf("oversized reassembly was not evicted: chunks=%d bytes=%d", len(w.chunks), w.chunkBytes)
	}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	w.close()
	if len(w.chunks) != 0 || w.chunkBytes != 0 {
		t.Fatalf("wire close retained reassembly memory: chunks=%d bytes=%d", len(w.chunks), w.chunkBytes)
	}

	// Part B: abrupt disconnect cancels 100 watches + slow reads and returns all host lanes to 0.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log := provider.NewEventLog()
	histStarted := make(chan context.Context, 4)
	p := &concurrencyProvider{
		testProvider: &testProvider{log: log},
		id:           "agent",
		transcriptBlock: func(ctx context.Context, _ string) (provider.Transcript, error) {
			histStarted <- ctx
			<-ctx.Done()
			return provider.Transcript{}, ctx.Err()
		},
	}
	c, monitor := startIsolatedHostClient(t, ctx, &control.Dispatcher{Providers: map[string]provider.Provider{"agent": p}})
	epoch, after := log.Position()
	for i := range 100 {
		s := fmt.Sprintf("disc-%d", i)
		go func() {
			_ = c.Call(ctx, control.Request{Method: "watch", Provider: "agent", Session: s, Epoch: epoch, After: after}, nil)
		}()
	}
	var hostHist []context.Context
	for i := range 4 {
		s := fmt.Sprintf("slow-%d", i)
		go func() {
			_ = c.Call(ctx, control.Request{Method: "transcript", Provider: "agent", Session: s}, nil)
		}()
	}
	for range 4 {
		hostHist = append(hostHist, <-histStarted)
	}
	waitFor(t, func() bool {
		return monitor.admissionPool().count(laneWatch) == 100 && monitor.admissionPool().count(laneHistory) == 4
	})
	_ = c.Close()
	for _, hctx := range hostHist {
		select {
		case <-hctx.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("abrupt disconnect did not cancel host history read")
		}
	}
	waitFor(t, func() bool {
		pool := monitor.admissionPool()
		for lane := admissionLane(0); lane < laneCount; lane++ {
			if pool.count(lane) != 0 {
				return false
			}
		}
		return true
	})
}

func TestSameSessionWriteOrderAndUnknownOutcomeNeverReplays(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := store.Open(appdb.Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var orderMu sync.Mutex
	var events []string
	var invocations atomic.Int32
	write1Started := make(chan struct{}, 1)
	releaseWrite1 := make(chan struct{})
	otherSessionStarted := make(chan struct{}, 1)

	p := &concurrencyProvider{
		testProvider: &testProvider{},
		id:           "agent",
		sendHook: func(ctx context.Context, session, text string) error {
			invocations.Add(1)
			if session == "other" {
				otherSessionStarted <- struct{}{}
				return nil
			}
			orderMu.Lock()
			events = append(events, "start:"+text)
			orderMu.Unlock()
			if text == "first" {
				select {
				case write1Started <- struct{}{}:
				default:
				}
				<-releaseWrite1
			}
			orderMu.Lock()
			events = append(events, "end:"+text)
			orderMu.Unlock()
			return nil
		},
	}
	d := &control.Dispatcher{
		Providers: map[string]provider.Provider{"agent": p},
		Execute:   db.Execute,
	}
	c, _ := startIsolatedHostClient(t, ctx, d)

	// Start write "first" with an explicit command ID.
	write1Ctx, cancelWrite1 := context.WithCancel(ctx)
	write1Done := make(chan error, 1)
	go func() {
		write1Done <- c.Call(write1Ctx, control.Request{ID: "cmd-first", Method: "send", Provider: "agent", Session: "same", Text: "first"}, nil)
	}()
	<-write1Started

	// Queue write "second" on the SAME session: it must wait for "first" to finish.
	write2Done := make(chan error, 1)
	go func() {
		write2Done <- c.Call(ctx, control.Request{ID: "cmd-second", Method: "send", Provider: "agent", Session: "same", Text: "second"}, nil)
	}()

	// A write to a DIFFERENT session executes independently without waiting on "same".
	otherDone := make(chan error, 1)
	go func() {
		otherDone <- c.Call(ctx, control.Request{ID: "cmd-other", Method: "send", Provider: "agent", Session: "other", Text: "parallel"}, nil)
	}()
	select {
	case <-otherSessionStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("write to unrelated session was blocked by another session")
	}
	if err := <-otherDone; err != nil {
		t.Fatalf("unrelated session write failed: %v", err)
	}

	// Cancel write1 on the client side while it is executing on the host.
	// Client returns uncertain error; host MUST NOT cancel the write and MUST NOT replay on duplicate ID.
	cancelWrite1()
	if err := <-write1Done; err == nil || !strings.Contains(err.Error(), "操作结果可能尚未返回") {
		t.Fatalf("expected uncertain write error on client cancel, got %v", err)
	}

	// Also attempt to send an explicit request.cancel targeting cmd-first; host must ignore it for writes.
	rawCancel, _ := json.Marshal(control.Request{ID: "cancel-attempt", Method: control.CancelRead, Cancel: "cmd-first"})
	_ = c.wire.sendContext(transport.WithRequest(ctx, control.CancelRead, "cancel-attempt"), "cancel-attempt", rawCancel)

	// Releasing write1 completes both same-session writes strictly in FIFO order.
	// Before releasing, also ensure write2 had time to enter the session queue.
	time.Sleep(50 * time.Millisecond)
	close(releaseWrite1)
	if err := <-write2Done; err != nil {
		t.Fatalf("second same-session write failed: %v", err)
	}

	orderMu.Lock()
	gotEvents := append([]string(nil), events...)
	orderMu.Unlock()
	wantEvents := []string{"start:first", "end:first", "start:second", "end:second"}
	if strings.Join(gotEvents, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("same-session write ordering broken: got %v, want %v", gotEvents, wantEvents)
	}

	// Resubmitting cmd-first returns the durable receipt and NEVER invokes the provider again.
	before := invocations.Load()
	if err := c.Call(ctx, control.Request{ID: "cmd-first", Method: "send", Provider: "agent", Session: "same", Text: "first"}, nil); err != nil {
		t.Fatalf("idempotent receipt lookup failed: %v", err)
	}
	if invocations.Load() != before {
		t.Fatalf("durable receipt replayed write: invocations %d -> %d", before, invocations.Load())
	}

	// Pending receipt (e.g. crashed/unknown write) must report outcomeUnknown and never replay.
	if err := c.Call(ctx, control.Request{ID: "cmd-crashed", Method: "send", Provider: "agent", Session: "same", Text: "crash"}, nil); err != nil {
		t.Fatalf("setup crash command failed: %v", err)
	}
	res, err := db.Exec("UPDATE command_receipts SET state='pending' WHERE id LIKE '%/cmd-crashed'")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("expected 1 receipt row for cmd-crashed, updated %d", n)
	}
	before = invocations.Load()
	err = c.Call(ctx, control.Request{ID: "cmd-crashed", Method: "send", Provider: "agent", Session: "same", Text: "crash"}, nil)
	if err == nil || !strings.Contains(err.Error(), "outcomeUnknown") {
		t.Fatalf("pending receipt did not return outcomeUnknown: %v", err)
	}
	if invocations.Load() != before {
		t.Fatal("unknown-outcome write was replayed")
	}
}

func TestWebRTCAttachmentDownloadThroughput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	assetStore := assets.New(t.TempDir())
	srcDir := t.TempDir()
	const fileSize = assets.ChunkSize * 32 // 1.5 MiB incompressible payload
	data := make([]byte, fileSize)
	_, _ = rand.Read(data)
	p := filepath.Join(srcDir, "payload.apk")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	scope := assets.Scope("agent", "s-0")
	meta := assetStore.ImportFile(ctx, scope, "ref-apk", p, srcDir, false)
	if meta.State != "ready" {
		t.Fatalf("export failed: %+v", meta)
	}

	token := strings.Repeat("w", 32)
	service := relay.New(token)
	t.Cleanup(service.Close)
	service.Authorize = func(credential, host, role string) (string, bool) {
		return "controller-fixture", credential == token
	}
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)
	pair := Pairing{
		Relay:      "ws" + strings.TrimPrefix(server.URL, "http"),
		Host:       relay.ID(),
		Key:        strings.Repeat("ab", 32),
		RelayToken: token,
	}
	d := &control.Dispatcher{
		Providers: map[string]provider.Provider{"agent": &concurrencyProvider{testProvider: &testProvider{log: provider.NewEventLog()}, id: "agent"}},
		Assets:    assetStore,
	}
	opts := Options{DisableNative: true, DisableTCP: true}
	monitor := NewHostStatus(pair.Relay)
	go serveHostObserved(ctx, pair, opts, d, monitor)
	waitFor(t, func() bool { return monitor.Snapshot().State == "connected" })
	c, err := Connect(ctx, pair, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, func() bool { return c.Path() == "P2P · WebRTC" })

	started := time.Now()
	buf := make([]byte, fileSize)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	var firstErr error
	var errMu sync.Mutex
	for i := range 32 {
		offset := int64(i * assets.ChunkSize)
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			params, _ := json.Marshal(provider.AttachmentParams{ID: meta.ID, Offset: offset})
			var chunk assets.Chunk
			if err := c.Call(ctx, control.Request{Method: "attachment.read", Provider: "agent", Session: "s-0", Params: params}, &chunk); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			raw, err := base64.StdEncoding.DecodeString(chunk.Data)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			copy(buf[offset:], raw)
		})
	}
	wg.Wait()
	elapsed := time.Since(started)
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	if !bytes.Equal(buf, data) {
		t.Fatal("downloaded bytes mismatch")
	}
	mbps := (float64(fileSize) / (1 << 20)) / elapsed.Seconds()
	t.Logf("WebRTC 1.5 MiB download: %s (%.2f MiB/s)", elapsed.Round(time.Millisecond), mbps)
}

func TestAttachmentFlowSerializesSameFileAndSharesDistinctFiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	accepted := make(chan *websocket.Conn, 1)
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(pacedResponse{w, started}, r, nil)
		if err != nil {
			return
		}
		accepted <- ws
		<-ctx.Done()
		ws.CloseNow()
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	hostWS := <-accepted
	select {
	case <-started:
	default:
	}

	secret := strings.Repeat("ef", 32)
	crypto, _ := secure.Session(secret, "test", "client", "host", false)
	receiver, _ := secure.Session(secret, "test", "client", "host", false)
	w := &wire{ctx: ctx, crypto: crypto, host: true, peer: "peer", relayLink: &relayLink{}}
	w.relayLink.socket.Store(hostWS)

	// 4 chunks each (~16 KiB incompressible) so each response emits 4 wire chunks.
	payloadA1 := make([]byte, 16<<10)
	payloadA2 := make([]byte, 16<<10)
	payloadB1 := make([]byte, 16<<10)
	_, _ = rand.Read(payloadA1)
	_, _ = rand.Read(payloadA2)
	_, _ = rand.Read(payloadB1)

	done := make(chan error, 4)
	// Same file flow ("att:agent:s:fileA"): A1 and A2 must NOT interleave chunks.
	go func() {
		done <- w.sendContext(transport.WithResponse(ctx, "attachment.read", "att:agent:s:fileA"), "req-a1", payloadA1)
	}()
	<-started
	go func() {
		done <- w.sendContext(transport.WithResponse(ctx, "attachment.read", "att:agent:s:fileA"), "req-a2", payloadA2)
	}()
	// Distinct file flow ("att:agent:s:fileB"): must fair-share with fileA before fileA finishes both responses.
	go func() {
		done <- w.sendContext(transport.WithResponse(ctx, "attachment.read", "att:agent:s:fileB"), "req-b1", payloadB1)
	}()
	// Cancelled waiter on same file flow must exit promptly without blocking or leaking.
	cancelCtx, cancelWaiter := context.WithCancel(ctx)
	waiterDone := make(chan error, 1)
	go func() {
		waiterDone <- w.sendContext(transport.WithResponse(cancelCtx, "attachment.read", "att:agent:s:fileA"), "req-a-cancel", payloadA1)
	}()
	time.Sleep(15 * time.Millisecond)
	cancelWaiter()
	select {
	case err := <-waiterDone:
		if err == nil {
			t.Fatal("cancelled flow waiter unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled flow waiter blocked behind active response")
	}

	var seenA []string
	var order []string
	counts := map[string]int{}
	for len(order) < 12 {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var f relay.Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		plain, err := receiver.Open(w.aad("chunk", true), f.Body)
		if err != nil {
			t.Fatal(err)
		}
		var c chunk
		_ = c.UnmarshalBinary(plain)
		order = append(order, c.Request)
		counts[c.Request]++
		if c.Request == "req-a1" || c.Request == "req-a2" {
			seenA = append(seenA, c.Request)
		}
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	// All 4 chunks of the first fileA response must arrive before any chunk of the second fileA response.
	if len(seenA) != 8 {
		t.Fatalf("unexpected fileA chunk count: %v", seenA)
	}
	firstA := seenA[0]
	for i := range 4 {
		if seenA[i] != firstA {
			t.Fatalf("same-file responses interleaved chunks: %v", seenA)
		}
	}
	for i := 4; i < 8; i++ {
		if seenA[i] == firstA {
			t.Fatalf("second same-file response did not follow cleanly: %v", seenA)
		}
	}
	// Distinct fileB must have started before all 8 fileA chunks completed.
	bFirst := -1
	for i, r := range order {
		if r == "req-b1" {
			bFirst = i
			break
		}
	}
	if bFirst < 0 || bFirst >= 8 {
		t.Fatalf("distinct file flow did not fair-share with fileA: order=%v", order)
	}
	w.flowMu.Lock()
	leaked := len(w.flowGates)
	w.flowMu.Unlock()
	if leaked != 0 {
		t.Fatalf("flowGates leaked %d entries after completion", leaked)
	}
}

func TestActivityWatchPreservesListenerRevision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := &control.Dispatcher{}
	d.SetActivityWatch(func(ctx context.Context, revision string) (any, error) {
		return map[string]any{"revision": revision + "x", "links": []any{}, "operations": []any{map[string]any{"kind": "pull"}}}, nil
	})
	c, _ := startIsolatedHostClient(t, ctx, d)
	for _, revision := range []string{"", "x", "xx"} {
		var result struct {
			Revision   string
			Operations []struct{ Kind string }
		}
		if err := c.Call(ctx, control.Request{Method: control.AgentActivityWatch, Revision: revision}, &result); err != nil {
			t.Fatal(err)
		}
		if result.Revision != revision+"x" || len(result.Operations) != 1 || result.Operations[0].Kind != "pull" {
			t.Fatalf("watch lost the listener cursor or operation: %+v", result)
		}
	}
}
