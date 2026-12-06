package codex

import (
	"context"
	"encoding/json"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
	"testing"
)

func TestNativeFileChangesAndTurnDiffReplay(t *testing.T) {
	turn := normalizeTurn(json.RawMessage(`{"id":"turn","status":"completed","items":[{"id":"e","type":"fileChange","status":"completed","changes":[{"path":"a","kind":{"type":"add"},"diff":"first\nsecond\n"},{"path":"b","kind":{"type":"delete"},"diff":"old"},{"path":"c","kind":{"type":"update","move_path":"d"},"diff":"@@ -1 +1 @@\n-x\n+y\n\n\nMoved to: d"}]}]}`))
	f := turn.Items[0].FileChanges
	if len(f) != 3 || f[0].Added != 2 || f[1].Deleted != 1 || f[2].Path != "d" || f[2].From != "c" || f[2].Added != 1 {
		t.Fatal(f)
	}
	p := new(Provider)
	log := p.stream().log
	epoch, cursor := log.Position()
	for _, diff := range []string{"diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-x\n+y\n", ""} {
		raw, _ := json.Marshal(map[string]string{"threadId": "session", "turnId": "turn", "diff": diff})
		p.observeStream(rpc.Message{Method: "turn/diff/updated", Params: raw})
	}
	batch, err := log.Probe(context.Background(), "session", epoch, cursor)
	if err != nil || len(batch.Events) != 2 || batch.Events[0].Item.FileChanges[0].Added != 1 || len(batch.Events[1].Item.FileChanges) != 0 {
		t.Fatal(batch, err)
	}
	final := provider.Turn{ID: "turn"}
	p.appendTurnDiff("session", &final)
	if len(final.Items) != 1 || final.Items[0].Type != "turnDiff" || len(final.Items[0].FileChanges) != 0 {
		t.Fatal(final)
	}
}
