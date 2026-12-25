package hubui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type budgetTestAPI struct {
	*demoAPI
	mu            sync.Mutex
	files         map[string][]byte
	activeByConn  map[string]int
	peakByConn    map[string]int
	activeByFile  map[string]int
	peakByFile    map[string]int
	uploadStarted chan string
	readGate      chan struct{}
	blockTargets  map[string]chan struct{}
	readCount     atomic.Int64
	writeCount    atomic.Int64
}

func newBudgetTestAPI() *budgetTestAPI {
	return &budgetTestAPI{
		demoAPI:      newDemoAPI(),
		files:        make(map[string][]byte),
		activeByConn: make(map[string]int),
		peakByConn:   make(map[string]int),
		activeByFile: make(map[string]int),
		peakByFile:   make(map[string]int),
		blockTargets: make(map[string]chan struct{}),
	}
}

func (a *budgetTestAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "client.call" {
		return a.demoAPI.Call(ctx, method, p, target, r)
	}
	rpcMethod := str(r, "method")
	params := object(r["params"])
	switch rpcMethod {
	case "attachment.read":
		id := str(params, "id")
		offset := number(params, "offset")
		a.readCount.Add(1)
		a.mu.Lock()
		a.activeByConn[target]++
		if a.activeByConn[target] > a.peakByConn[target] {
			a.peakByConn[target] = a.activeByConn[target]
		}
		fileKey := target + "|" + id
		a.activeByFile[fileKey]++
		if a.activeByFile[fileKey] > a.peakByFile[fileKey] {
			a.peakByFile[fileKey] = a.activeByFile[fileKey]
		}
		gate := a.blockTargets[target]
		if gate == nil {
			gate = a.readGate
		}
		data := a.files[id]
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.activeByConn[target]--
			a.activeByFile[fileKey]--
			a.mu.Unlock()
		}()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			select {
			case <-time.After(3 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		end := min(offset+downloadChunkSize, int64(len(data)))
		part := data[offset:end]
		return Object{
			"offset": offset,
			"size":   len(data),
			"sha256": hashBytes(data),
			"data":   base64.StdEncoding.EncodeToString(part),
			"eof":    end == int64(len(data)),
		}, nil
	case "attachment.begin":
		return Object{"id": str(params, "id"), "offset": 0}, nil
	case "attachment.write":
		a.writeCount.Add(1)
		a.mu.Lock()
		a.activeByConn[target]++
		if a.activeByConn[target] > a.peakByConn[target] {
			a.peakByConn[target] = a.activeByConn[target]
		}
		ch := a.uploadStarted
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.activeByConn[target]--
			a.mu.Unlock()
		}()
		if ch != nil {
			select {
			case ch <- str(params, "id"):
			default:
			}
		}
		decoded, _ := base64.StdEncoding.DecodeString(str(params, "data"))
		return Object{"id": str(params, "id"), "offset": number(params, "offset") + int64(len(decoded))}, nil
	case "attachment.finish":
		return Object{"id": str(params, "id"), "attachment": Object{"id": str(params, "id"), "kind": "file", "size": 0, "sha256": ""}}, nil
	}
	return a.demoAPI.Call(ctx, method, p, target, r)
}

func TestPerConnectionTransferBudgetCapsTenDownloadsAndPrioritizesInteractive(t *testing.T) {
	api := newBudgetTestAPI()
	const fileCount = 10
	const fileSize = downloadChunkSize * 6
	for i := range fileCount {
		id := fmt.Sprintf("file-%d", i)
		api.files[id] = bytes.Repeat([]byte{byte('a' + i)}, fileSize)
	}
	api.files["preview-img"] = bytes.Repeat([]byte("P"), downloadChunkSize*4)

	s := &State{api: api}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Launch 10 concurrent downloads + 1 interactive preview on the same remote connection.
	var wg sync.WaitGroup
	errs := make(chan error, fileCount+1)
	for i := range fileCount {
		id := fmt.Sprintf("file-%d", i)
		data := api.files[id]
		meta := Object{"id": id, "name": id + ".bin", "size": len(data), "state": "ready", "sha256": hashBytes(data)}
		wg.Go(func() {
			got, err := s.collectDownload(ctx, "host-a", "agent", "s-1", meta, func(int64, int64) {})
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(got, data) {
				errs <- fmt.Errorf("%s corrupted", id)
				return
			}
			errs <- nil
		})
	}

	// Interactive preview competes on the same connection and must complete without starving or breaking the 8-chunk cap.
	previewDone := make(chan error, 1)
	wg.Go(func() {
		data := api.files["preview-img"]
		meta := Object{"id": "preview-img", "name": "img.png", "kind": "image", "size": len(data), "state": "ready", "sha256": hashBytes(data)}
		got, err := s.attachmentBytes(ctx, "host-a", "agent", "s-1", meta, false)
		if err == nil && !bytes.Equal(got, data) {
			err = fmt.Errorf("preview corrupted")
		}
		previewDone <- err
		errs <- err
	})

	select {
	case err := <-previewDone:
		if err != nil {
			t.Fatalf("interactive preview failed under 10 downloads: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interactive preview starved behind 10 downloads")
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	api.mu.Lock()
	peakConn := api.peakByConn["host-a"]
	api.mu.Unlock()
	if peakConn != maxTransferChunksPerConn {
		t.Fatalf("expected connection budget to saturate at %d chunks, got peak %d", maxTransferChunksPerConn, peakConn)
	}
	for i := range fileCount {
		key := fmt.Sprintf("host-a|file-%d", i)
		api.mu.Lock()
		peakFile := api.peakByFile[key]
		api.mu.Unlock()
		if peakFile < 1 || peakFile > maxTransferChunksPerFile {
			t.Fatalf("file %s peak concurrency %d outside [1, %d]", key, peakFile, maxTransferChunksPerFile)
		}
	}

	// Budget map must be completely reclaimed once all transfers finish.
	s.transfers.mu.Lock()
	remaining := len(s.transfers.conns)
	s.transfers.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("transfer budget leaked %d connection entries", remaining)
	}
}

func TestTransferBudgetFairnessAndCrossConnectionIsolation(t *testing.T) {
	var b transferBudget
	ctx := context.Background()

	// Fill all 8 slots on conn-a across two download flows (4 each).
	var releases []func()
	for i := range 4 {
		rel, err := b.acquire(ctx, "conn-a", "dl-1", 4, false)
		if err != nil {
			t.Fatalf("dl-1 slot %d: %v", i, err)
		}
		releases = append(releases, rel)
	}
	for i := range 4 {
		rel, err := b.acquire(ctx, "conn-a", "dl-2", 4, false)
		if err != nil {
			t.Fatalf("dl-2 slot %d: %v", i, err)
		}
		releases = append(releases, rel)
	}

	// Unrelated connection conn-b must acquire immediately even while conn-a is full.
	relB, err := b.acquire(ctx, "conn-b", "dl-b", 4, false)
	if err != nil {
		t.Fatalf("conn-b blocked by conn-a: %v", err)
	}
	relB()

	// Queue a background download waiter and an interactive upload waiter on conn-a.
	bgGranted := make(chan func(), 1)
	go func() {
		rel, err := b.acquire(ctx, "conn-a", "dl-3", 4, false)
		if err == nil {
			bgGranted <- rel
		}
	}()
	// Wait until dl-3 is queued.
	for {
		b.mu.Lock()
		queued := len(b.conns["conn-a"].background)
		b.mu.Unlock()
		if queued == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	uploadGranted := make(chan func(), 1)
	go func() {
		rel, err := b.acquire(ctx, "conn-a", "upload-1", 1, true)
		if err == nil {
			uploadGranted <- rel
		}
	}()
	for {
		b.mu.Lock()
		queued := len(b.conns["conn-a"].interactive)
		b.mu.Unlock()
		if queued == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// Releasing ONE slot on conn-a must serve interactive upload before waiting download.
	releases[0]()
	select {
	case rel := <-uploadGranted:
		rel()
	case <-bgGranted:
		t.Fatal("background download preempted interactive upload")
	case <-time.After(time.Second):
		t.Fatal("interactive upload was not granted")
	}

	// Upload released its slot, so background download dl-3 now gets the slot.
	select {
	case rel := <-bgGranted:
		rel()
	case <-time.After(time.Second):
		t.Fatal("background download did not receive released slot")
	}

	// Cancelled waiter must clean up without leaking slots.
	cancelCtx, cancel := context.WithCancel(ctx)
	canceledDone := make(chan error, 1)
	// Re-fill slot 0 so conn-a is full again.
	relFill, err := b.acquire(ctx, "conn-a", "dl-1", 4, false)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, err := b.acquire(cancelCtx, "conn-a", "dl-cancel", 4, false)
		canceledDone <- err
	}()
	for {
		b.mu.Lock()
		queued := len(b.conns["conn-a"].background)
		b.mu.Unlock()
		if queued == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-canceledDone; err == nil {
		t.Fatal("cancelled waiter unexpectedly acquired slot")
	}

	relFill()
	for _, rel := range releases[1:] {
		rel()
	}
	b.mu.Lock()
	leaked := len(b.conns)
	b.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("transfer budget leaked %d entries after cleanup", leaked)
	}
}

func TestDownloadQueuesAreScopedPerConnection(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses isolated native directory service")
	}
	api := newBudgetTestAPI()
	blockA := make(chan struct{})
	api.blockTargets["host-a"] = blockA
	api.files["f1"] = []byte("file-one")
	api.files["f2"] = []byte("file-two")
	api.files["fb"] = []byte("host-b-fast")

	dir := t.TempDir()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, api)
		s.downloads.pick = func(_ *core.Scope, done func(string, error)) { done(dir, nil) }
		return core.View{Style: fill, Children: []core.Node{s.downloadButton(cx)}}
	})
	startDL := func(target, id string) {
		app.Post(func() {
			s.target = target
			s.selected = Object{"providerId": "agent", "id": "sess"}
			data := api.files[id]
			s.download(Object{"id": id, "name": id + ".txt", "size": len(data), "state": "ready", "sha256": hashBytes(data)}, nil)
		})
	}
	// Fill host-a's 2 active download slots with stalled transfers.
	startDL("host-a", "f1")
	startDL("host-a", "f2")
	app.WaitUntil(2*time.Second, func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return api.activeByConn["host-a"] == 2
	})
	// Starting a download on host-b must run immediately and finish while host-a is still blocked.
	startDL("host-b", "fb")
	app.WaitUntil(2*time.Second, func() bool {
		for _, task := range s.downloads.tasks.GetUntracked() {
			if task.target == "host-b" && task.status.GetUntracked().phase == "complete" {
				return true
			}
		}
		return false
	})
	close(blockA)
	app.WaitUntil(2*time.Second, func() bool { return s.downloads.count.GetUntracked() == 0 })
}
