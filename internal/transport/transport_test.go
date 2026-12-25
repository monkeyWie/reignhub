package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	qframe "github.com/monkeyWie/qent/packet/frame"
)

func TestCompressionReducesHistoryAndBoundsDecoding(t *testing.T) {
	history := bytes.Repeat([]byte(`{"id":"message","text":"中文消息 and repeated tool output"}`), 20000)
	packed, encoding, err := qframe.Encode(history)
	if err != nil || encoding != qframe.Gzip || len(packed) > len(history)/10 {
		t.Fatalf("history not reduced sufficiently: %d -> %d, %s %v", len(history), len(packed), encoding, err)
	}
	decoded, err := qframe.Decode(packed, encoding, len(history))
	if err != nil || !bytes.Equal(decoded, history) {
		t.Fatal("history roundtrip failed", err)
	}
	if _, err := qframe.Decode(packed, encoding, 100); err == nil {
		t.Fatal("decompression exceeded declared size")
	}
	if _, err := qframe.Decode(packed, encoding, qframe.MaxPayload+1); err == nil {
		t.Fatal("unbounded decompression accepted")
	}
	if _, err := qframe.Decode(packed[:len(packed)-4], encoding, len(history)); err == nil {
		t.Fatal("truncated gzip accepted")
	}
	t.Logf("text history: %d -> %d bytes (%.1f%% reduction)", len(history), len(packed), 100*(1-float64(len(packed))/float64(len(history))))
}

func TestIncompressibleAttachmentsAndTinyMessagesKeepTheirBytes(t *testing.T) {
	random := make([]byte, 128<<10)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{random, []byte("new user message")} {
		packed, encoding, err := qframe.Encode(raw)
		if err != nil || encoding != qframe.Identity || !bytes.Equal(packed, raw) {
			t.Fatal("unnecessary compression", encoding, err)
		}
	}
}

func TestProgressiveReplyPartsStillUseCompression(t *testing.T) {
	part := bytes.Repeat([]byte("长回复🙂 repeated content\n"), 60)
	packed, encoding, err := qframe.Encode(part)
	if err != nil || encoding != qframe.Gzip || len(packed) >= len(part) {
		t.Fatal("small streamed reply lost compression", encoding, err)
	}
	decoded, err := qframe.Decode(packed, encoding, len(part))
	if err != nil || !bytes.Equal(decoded, part) {
		t.Fatal("compressed reply part changed its text", err)
	}
}

func awaitQueue(t *testing.T, s *Sender, p Priority, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.queuedCount(p) >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("priority %d did not reach %d queued (got %d)", p, n, s.queuedCount(p))
}

func TestPriorityOrderAndCancellationEviction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s Sender
	blocked := make(chan struct{})
	started := make(chan struct{})
	order := make(chan string, 16)
	done := make(chan error, 16)
	go func() {
		done <- s.Send(ctx, ctx, Bulk, func() error { close(started); <-blocked; order <- "first"; return nil })
	}()
	<-started
	bulkCtx, stopBulk := context.WithCancel(ctx)
	for i := range 4 {
		flow := fmt.Sprintf("bulk-%d", i)
		go func() {
			done <- s.Send(WithFlow(bulkCtx, flow), ctx, Bulk, func() error { order <- "bulk"; return nil })
		}()
	}
	awaitQueue(t, &s, Bulk, 4)
	go func() { done <- s.Send(ctx, ctx, Normal, func() error { order <- "normal"; return nil }) }()
	go func() { done <- s.Send(ctx, ctx, Interactive, func() error { order <- "interactive"; return nil }) }()
	go func() { done <- s.Send(ctx, ctx, Critical, func() error { order <- "critical"; return nil }) }()
	awaitQueue(t, &s, Normal, 1)
	awaitQueue(t, &s, Interactive, 1)
	awaitQueue(t, &s, Critical, 1)

	stopBulk()
	// Cancelled bulk frames must be evicted immediately without holding queue slots.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && s.queuedCount(Bulk) > 0 {
		time.Sleep(time.Millisecond)
	}
	if s.queuedCount(Bulk) != 0 {
		t.Fatalf("cancelled bulk frames leaked queue slots: %d", s.queuedCount(Bulk))
	}

	close(blocked)
	want := []string{"first", "critical", "interactive", "normal"}
	for _, w := range want {
		if got := <-order; got != w {
			t.Fatalf("order mismatch: got %q, want %q", got, w)
		}
	}
	for range 8 {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("sender leaked")
		}
	}
	select {
	case v := <-order:
		t.Fatal("cancelled bulk frame wrote", v)
	default:
	}
}

func TestContinuousHigherTiersDoNotStarveLowerTiers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s Sender
	blocked := make(chan struct{})
	started := make(chan struct{})
	order := make(chan Priority, 64)
	done := make(chan error, 64)
	go func() {
		done <- s.Send(ctx, ctx, Critical, func() error { close(started); <-blocked; return nil })
	}()
	<-started
	for i := range 20 {
		id := fmt.Sprintf("c-%d", i)
		go func() {
			done <- s.Send(WithFlow(ctx, id), ctx, Critical, func() error { order <- Critical; return nil })
		}()
	}
	for i := range 4 {
		id := fmt.Sprintf("i-%d", i)
		go func() {
			done <- s.Send(WithFlow(ctx, id), ctx, Interactive, func() error { order <- Interactive; return nil })
		}()
	}
	for i := range 4 {
		id := fmt.Sprintf("n-%d", i)
		go func() { done <- s.Send(WithFlow(ctx, id), ctx, Normal, func() error { order <- Normal; return nil }) }()
	}
	go func() { done <- s.Send(WithFlow(ctx, "b-0"), ctx, Bulk, func() error { order <- Bulk; return nil }) }()
	awaitQueue(t, &s, Critical, 20)
	awaitQueue(t, &s, Interactive, 4)
	awaitQueue(t, &s, Normal, 4)
	awaitQueue(t, &s, Bulk, 1)
	close(blocked)

	var sawInteractive, sawNormal, sawBulk bool
	for i := 0; i < 12; i++ {
		select {
		case p := <-order:
			if p == Interactive {
				sawInteractive = true
			}
			if p == Normal {
				sawNormal = true
			}
			if p == Bulk {
				sawBulk = true
			}
		case <-time.After(time.Second):
			t.Fatal("sender stalled")
		}
	}
	if !sawInteractive || !sawNormal || !sawBulk {
		t.Fatalf("starvation detected within first 12 frames: interactive=%t normal=%t bulk=%t", sawInteractive, sawNormal, sawBulk)
	}
	for range 30 {
		<-done
	}
}

func TestBulkTwoLevelFairnessBetweenGroupsAndFlows(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s Sender
	blocked := make(chan struct{})
	started := make(chan struct{})
	order := make(chan string, 32)
	done := make(chan error, 32)
	go func() {
		done <- s.Send(ctx, ctx, Bulk, func() error { close(started); <-blocked; return nil })
	}()
	<-started
	// Enqueue 8 concurrent download flows in GroupTransfer, plus 1 history flow and 1 preview flow.
	for i := range 8 {
		name := fmt.Sprintf("dl-%d", i)
		fctx := WithFlow(WithGroup(ctx, GroupTransfer), name)
		go func() { done <- s.Send(fctx, ctx, Bulk, func() error { order <- "transfer:" + name; return nil }) }()
	}
	awaitQueue(t, &s, Bulk, 8)
	histCtx := WithFlow(WithGroup(ctx, GroupHistory), "history")
	prevCtx := WithFlow(WithGroup(ctx, GroupPreview), "preview")
	go func() { done <- s.Send(histCtx, ctx, Bulk, func() error { order <- "history"; return nil }) }()
	go func() { done <- s.Send(prevCtx, ctx, Bulk, func() error { order <- "preview"; return nil }) }()
	awaitQueue(t, &s, Bulk, 10)
	close(blocked)

	// Within the first 3 frames after the blocker, all 3 groups (transfer, history, preview) must each get a frame
	// rather than history/preview waiting behind all 8 download flows.
	seen := map[string]bool{}
	for range 3 {
		item := <-order
		switch {
		case item == "history":
			seen["history"] = true
		case item == "preview":
			seen["preview"] = true
		default:
			seen["transfer"] = true
		}
	}
	if !seen["transfer"] || !seen["history"] || !seen["preview"] {
		t.Fatalf("bulk groups were not served fairly: %+v", seen)
	}
	for range 11 {
		<-done
	}
}

func TestDeferBulkLetsInteractivePassWhileBulkBackpressured(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var backpressured atomic.Bool
	backpressured.Store(true)
	s := Sender{DeferBulk: backpressured.Load}
	order := make(chan string, 4)
	done := make(chan error, 4)
	go func() { done <- s.Send(ctx, ctx, Bulk, func() error { order <- "bulk"; return nil }) }()
	awaitQueue(t, &s, Bulk, 1)
	go func() { done <- s.Send(ctx, ctx, Interactive, func() error { order <- "interactive"; return nil }) }()
	select {
	case got := <-order:
		if got != "interactive" {
			t.Fatalf("expected interactive first while bulk deferred, got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("interactive blocked behind deferred bulk")
	}
	backpressured.Store(false)
	select {
	case got := <-order:
		if got != "bulk" {
			t.Fatalf("expected bulk after backpressure cleared, got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("bulk did not resume after backpressure cleared")
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestMethodPriorityAndTerminalPacer(t *testing.T) {
	if got := PriorityFor(WithRequest(context.Background(), "request.cancel", "1"), 128); got != Critical {
		t.Fatalf("cancel priority = %v, want Critical", got)
	}
	if got := PriorityFor(WithRequest(context.Background(), "network", "1"), 128); got != Critical {
		t.Fatalf("network priority = %v, want Critical", got)
	}
	for _, m := range []string{"terminal.open", "terminal.openProfile", "terminal.attach", "terminal.input", "send", "steer", "decide", "interrupt"} {
		if got := PriorityFor(WithRequest(context.Background(), m, "1"), 256); got != Interactive {
			t.Fatalf("%s request priority = %v, want Interactive", m, got)
		}
	}
	if got := PriorityFor(WithResponse(context.Background(), "terminal.attach", "1"), 4<<10); got != Interactive {
		t.Fatalf("small terminal.attach response = %v, want Interactive", got)
	}
	if got := PriorityFor(WithResponse(context.Background(), "terminal.attach", "1"), 512<<10); got != Bulk {
		t.Fatalf("huge terminal.attach response = %v, want Bulk", got)
	}
	if got := PriorityFor(WithResponse(context.Background(), "watch", "1"), 512); got != Normal {
		t.Fatalf("watch response = %v, want Normal", got)
	}
	if got := PriorityFor(WithRequest(context.Background(), "transcript", "1"), 200); got != Normal {
		t.Fatalf("transcript request = %v, want Normal", got)
	}
	if got := PriorityFor(WithResponse(context.Background(), "transcript", "1"), 200); got != Bulk {
		t.Fatalf("transcript response = %v, want Bulk", got)
	}
	if got := PriorityFor(WithRequest(context.Background(), "attachment.read", "1"), 200); got != Normal {
		t.Fatalf("attachment.read request = %v, want Normal", got)
	}
	for _, m := range []string{"attachment.read", "attachment.write", "deviceLink.fileBlock"} {
		if got := PriorityFor(WithResponse(context.Background(), m, "1"), 48<<10); got != Bulk {
			t.Fatalf("%s priority = %v, want Bulk", m, got)
		}
	}

	pacer := NewTerminalPacer()
	now := time.Now()
	// Small interactive echo within burst stays Normal.
	for range 16 {
		if !pacer.AllowNormal(now, 4<<10) {
			t.Fatal("interactive echo within 64 KiB burst was demoted")
		}
	}
	// Sustained flood beyond burst demotes immediately.
	if pacer.AllowNormal(now, 4<<10) {
		t.Fatal("terminal flood beyond burst was not demoted")
	}
	// Single oversized frame always demotes.
	if pacer.AllowNormal(now.Add(5*time.Second), 32<<10) {
		t.Fatal("oversized terminal frame was not demoted")
	}
	// After quiet recovery window, small echo returns to Normal.
	if !pacer.AllowNormal(now.Add(7*time.Second), 1024) {
		t.Fatal("terminal echo did not recover after flood stopped")
	}
}

func TestInboxPreservesOrderAndBoundsAccumulatedResponses(t *testing.T) {
	inbox := NewInbox[int]()
	defer inbox.Close()
	for i := range 40 {
		inbox.PushSequence(i, 1024, uint32(i+1))
	}
	for i := range 40 {
		select {
		case <-inbox.Ready:
		case <-time.After(time.Second):
			t.Fatal("queue lost readiness")
		}
		value, ok, err := inbox.Take()
		if err != nil || !ok || value != i {
			t.Fatal("response order changed", value, ok, err)
		}
	}
	inbox.PushSequence(1, qframe.MaxPayload, 41)
	inbox.PushSequence(2, 1, 42)
	if _, _, err := inbox.Take(); err == nil {
		t.Fatal("unbounded receive queue")
	}
}
