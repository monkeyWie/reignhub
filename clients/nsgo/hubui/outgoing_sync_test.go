package hubui

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type staleTurnAPI struct {
	*independentStreamAPI
	mutations *retryMessageAPI
}

func (f *staleTurnAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && (str(r, "method") == "steer" || str(r, "method") == "send") {
		return f.mutations.Call(ctx, method, p, target, r)
	}
	return f.independentStreamAPI.Call(ctx, method, p, target, r)
}

func TestStalePiFollowUpRestoresDraftAndReadsCompletedTurn(t *testing.T) {
	f := &staleTurnAPI{
		independentStreamAPI: &independentStreamAPI{demoAPI: newDemoAPI(), snapshots: make(chan snapshotRequest, 4), events: make(chan Object, 8), approvalsStarted: make(chan struct{})},
		mutations:            &retryMessageAPI{requests: make(chan retryRequest, 2)},
	}
	app, s := conversationFixture(t, f, 360, nil, true)
	app.Post(func() {
		s.selected = Object{"id": "demo-chat", "providerId": "pi", "writeAccess": "writable"}
		w := s.workspace(s.target)
		w.providers = []Object{{"id": "pi", "capabilities": Object{"steer": true, "send": true, "interrupt": true}}}
		s.workspaces[s.target] = w
		s.applyCataloguePage("pi", []Object{s.selected}, true)
		s.startSessionWatch()
	})
	app.WaitUntil(time.Second, func() bool { return len(f.snapshots) == 1 && s.stream.epoch == "live" })
	old := lifecycleSyncTranscript("inProgress", "working", 0)
	history := Object{"id": "restored", "status": "completed", "items": []Object{{"id": "reply", "role": "assistant", "text": "prior answer"}}}
	old["turns"] = append([]Object{history}, objects(old["turns"])...)
	(<-f.snapshots).reply <- old
	app.WaitUntil(time.Second, func() bool { return activeTurn(s.transcript) != nil && !s.stream.snapshotInFlight })
	app.Type("id:chat-input", "  next question  ")
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.mutations.requests) == 1 })
	stale := <-f.mutations.requests
	if str(stale.params, "method") != "steer" || str(stale.params, "turn") != "work" {
		t.Fatal("did not exercise a follow-up to the stale turn")
	}
	stale.result <- &control.ResponseError{Code: control.TurnChanged, Message: "turn changed"}
	app.WaitUntil(time.Second, func() bool { return len(f.snapshots) == 1 })
	(<-f.snapshots).reply <- Object{"streamEpoch": "live", "streamCursor": 1, "session": Object{"id": "demo-chat", "status": "completed"}, "turns": []Object{history}}
	app.WaitUntil(time.Second, func() bool { return activeTurn(s.transcript) == nil && !s.stream.snapshotInFlight })
	if app.Find("id:chat-input").Text != "  next question  " || len(f.mutations.requests) != 0 || len(s.outgoing[s.key()]) != 0 {
		t.Fatal("reconciliation lost the draft, repeated the write or retained the failed bubble")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.mutations.requests) == 1 })
	next := <-f.mutations.requests
	if str(next.params, "method") != "send" || str(next.params, "turn") != "" || str(next.params, "text") != "next question" {
		t.Fatal("the restored draft did not start a new turn")
	}
	next.result <- nil
}

type outgoingSyncAPI struct {
	*independentStreamAPI
	saved chan Object
}

func (f *outgoingSyncAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.snapshot" {
		data, _ := json.Marshal(p["transcript"])
		var value Object
		_ = json.Unmarshal(data, &value)
		select {
		case f.saved <- value:
		default:
		}
		return nil, nil
	}
	return f.independentStreamAPI.Call(ctx, method, p, target, r)
}
func TestCompleteFreshHistoryClearsAbsentFailuresAndPersistsReconciliation(t *testing.T) {
	f := &outgoingSyncAPI{independentStreamAPI: &independentStreamAPI{demoAPI: newDemoAPI(), snapshots: make(chan snapshotRequest, 4), events: make(chan Object, 8), approvalsStarted: make(chan struct{})}, saved: make(chan Object, 16)}
	app, s := conversationFixture(t, f, 390, Object{}, true)
	app.Post(func() {
		s.cx.Post(func() {
			settled := time.Now().Add(-time.Second)
			s.outgoing[s.key()] = []*outgoingMessage{
				{ID: "absent", Text: "failed and absent", Status: "failed", FinishedAt: settled},
				{ID: "echo", Text: "actually sent", Status: "failed", FinishedAt: settled},
				{ID: "inflight", Text: "still sending", Status: "sending"},
			}
			s.rebuildMessages()
			s.startSessionWatch()
		})
	})
	app.WaitUntil(time.Second, func() bool { return len(f.snapshots) > 0 })
	request := <-f.snapshots
	request.fragments <- provider.Transcript{Turns: []provider.Turn{{ID: "turn", Status: "completed", Items: []provider.Item{{ID: "partial", Role: "assistant", Text: "first history fragment"}}}}}
	app.WaitFor("text:first history fragment", time.Second)
	app.Find("id:delivery-absent")
	app.Find("id:retry-message-absent")
	request.reply <- outgoingTranscript(Object{"id": "remote", "role": "user", "text": "actually sent"}, Object{"id": "answer", "role": "assistant", "text": "fully synchronized"})
	app.WaitFor("text:fully synchronized", time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:delivery-absent") && !app.Exists("id:delivery-echo") })
	app.Find("id:message-inflight")
	// Cleanup must survive navigating away or reopening the app, rather than
	// leaving the old failed overlay in the next persisted projection.
	app.WaitUntil(2*time.Second, func() bool {
		for {
			select {
			case value := <-f.saved:
				local := objects(value["localMessages"])
				if len(local) == 1 && str(local[0], "id") == "inflight" {
					return true
				}
			default:
				return false
			}
		}
	})
	app.Screenshot("failed-message-reconciled-after-sync")
}
