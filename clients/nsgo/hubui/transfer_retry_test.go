package hubui

import (
	"context"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTransferRetryBySessionAndDevice(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks queue state on the headless UI thread")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		return core.View{Style: fill}
	})
	s.target, s.selected = "device", Object{"providerId": "provider", "id": "current"}
	// Keep this device's workers busy so we can inspect both queues after each event.
	s.uploadActive, s.downloads.running = maxActiveUploadsPerConn, maxActiveDownloadsPerConn
	s.uploadActiveByTarget = map[string]int{s.target: maxActiveUploadsPerConn}
	s.downloads.runningByTarget = map[string]int{s.target: maxActiveDownloadsPerConn}
	s.devices = []Object{{"id": s.target, "connected": false}}
	s.observeTransports()
	failed := func(target, session string) *Upload {
		return &Upload{Target: target, Provider: "provider", Session: session, Status: "failed", ID: session, Sent: 8}
	}
	current, other := failed(s.target, "current"), failed(s.target, "other")
	foreign, restored := failed("second", "second"), failed(s.target, "pending")
	restored.Status = "restored"
	s.uploads = []*Upload{current}
	s.drafts["device|provider|other"] = draftState{Uploads: []*Upload{other, restored}}
	s.drafts["second|provider|second"] = draftState{Uploads: []*Upload{foreign}}
	download := func(key string, readFailed bool) *attachmentDownload {
		return &attachmentDownload{target: "device", sessionKey: key, directory: "dir",
			status: core.NewSignal(s.cx, downloadStatus{phase: "error", received: 12, readFailed: readFailed}), run: func(context.Context) {}}
	}
	active, background, saveError := download(s.key(), true), download("device|provider|other", true), download(s.key(), false)
	s.downloads.tasks.Set([]*attachmentDownload{active, background, saveError})
	s.resumeSessionTransfers()
	s.connection("device").reconnecting = true
	s.devices = []Object{{"id": s.target, "connected": true}}
	s.observeTransports()
	if len(s.uploadQueue)+len(s.downloads.pending) != 0 {
		t.Fatal("resumed without a verified connection")
	}
	s.connection("device").reconnecting = false
	s.resumeSessionTransfers()
	s.resumeSessionTransfers()
	if len(s.uploadQueue) != 1 || s.uploadQueue[0] != current || current.Sent != 8 || len(s.downloads.pending) != 1 || s.downloads.pending[0] != active || active.status.GetUntracked().received != 12 {
		t.Fatal("session entry should queue only its own failed transfers once, preserving progress")
	}
	s.devices = []Object{{"id": s.target, "connected": false}}
	s.observeTransports()
	s.devices = []Object{{"id": s.target, "connected": true}}
	s.observeTransports()
	s.observeTransports()
	if len(s.uploadQueue) != 2 || s.uploadQueue[1] != other || len(s.downloads.pending) != 2 || s.downloads.pending[1] != background || s.downloads.count.GetUntracked() != 2 {
		t.Fatal("reconnect must also wake failed transfers in background drafts on that device")
	}
	if saveError.status.GetUntracked().phase != "error" || restored.Status != "restored" || foreign.Status != "failed" {
		t.Fatal("replayed a save, an unopened draft or a different device's transfer")
	}
	app.Settle()
}

func TestTransferRetryStopsAndCancels(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires the virtual clock")
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, newDemoAPI())
		return core.View{Style: fill}
	})
	s.target, s.selected = "device", Object{"providerId": "provider", "id": "session"}
	s.devices = []Object{{"id": s.target, "connected": true}}
	var retry transferRetry
	var calls int
	var again func()
	again = func() { calls++; retry.schedule(s, s.target, again) }
	retry.schedule(s, s.target, again)
	u := &Upload{Status: "failed", Target: s.target}
	s.uploads = []*Upload{u}
	u.retry.schedule(s, s.target, func() { t.Error("removed upload retried") })
	s.discardSessionDraft("device", "provider", "session")
	task := &attachmentDownload{status: core.NewSignal(s.cx, downloadStatus{phase: "error"})}
	task.retry.schedule(s, s.target, func() { t.Error("removed download retried") })
	s.removeDownload(task)
	for i, delay := range []time.Duration{2, 6, 20} {
		app.Advance(delay*time.Second - time.Millisecond)
		if calls != i {
			t.Fatal("retried too soon", calls)
		}
		app.Advance(time.Millisecond)
		if calls != i+1 {
			t.Fatal("missing retry", calls)
		}
	}
	app.Advance(time.Minute)
	if calls != 3 || retry.stop != nil {
		t.Fatal("unbounded retries", calls)
	}
}
