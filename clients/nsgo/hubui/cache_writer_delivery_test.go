package hubui

import (
	"testing"

	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func TestSnapshotRetiresDeliveryAfterHistoryArrivesFirst(t *testing.T) {
	ctx := t.Context()
	dao := timelineTestDAO(t)
	key := persistence.Session{Env: "fixture-" + persistence.Revision(), Provider: "test", ID: "late-delivery"}
	defer dao.ForgetHistory(ctx, key.Env)
	w := snapshotWriter{storage: dao}
	cached := outgoingTranscript(Object{"id": "prompt", "role": "user", "text": "original"})
	cached["localMessages"] = []Object{
		{"id": "first", "status": "accepted", "known": Object{"t|other": true}},
		{"id": "another-tab", "status": "uncertain", "anchors": []any{"t|prior"}},
	}
	prior, err := w.save(ctx, key, nil, snapshotWrite{transcript: cached})
	if err != nil {
		t.Fatal(err)
	}

	// Live history can arrive before the UI has restored its pending messages.
	live := copyObject(cached)
	live["localMessages"] = []*outgoingMessage{}
	tail, err := w.save(ctx, key, prior, snapshotWrite{transcript: live})
	if err != nil {
		t.Fatal(err)
	}
	page, err := dao.ReadPage(ctx, key, persistence.PageQuery{})
	if err != nil || len(objects(page.Transcript["localMessages"])) != 2 {
		t.Fatal("unseen deliveries were discarded", err)
	}

	// Reconciliation now confirms just the first send. The other tab's
	// pending record and the original user item must survive.
	_, err = w.save(ctx, key, tail, snapshotWrite{
		transcript: Object{"_deliveryOnly": true, "localMessages": []*outgoingMessage{}},
		removed:    map[string]bool{"first": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err = dao.ReadPage(ctx, key, persistence.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	pending := objects(page.Transcript["localMessages"])
	if len(pending) != 1 || pending[0]["id"] != "another-tab" || pending[0]["status"] != "uncertain" {
		t.Fatal("late confirmation did not retire exactly the matched send")
	}
	if rows := messages(page.Transcript); len(rows) != 1 || rows[0].Text != "original" {
		t.Fatal("confirmation changed provider history")
	}
}
