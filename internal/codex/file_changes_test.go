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
	p.appendTurnDiff("session", &final, nil)
	if len(final.Items) != 1 || final.Items[0].Type != "turnDiff" || len(final.Items[0].FileChanges) != 0 {
		t.Fatal(final)
	}
}

func TestSynthesizedTurnDiffSurvivesTruncation(t *testing.T) {
	p := new(Provider)
	// Build a long completed turn (>150 items) with early and late fileChange
	// edits so a 50-item window drops the early edits unless turnDiff is
	// synthesized from the untruncated turn and appended at the tail.
	items := make([]any, 0, 180)
	items = append(items, map[string]any{
		"id": "fc-early", "type": "fileChange", "status": "completed",
		"changes": []any{
			map[string]any{"path": "early1.go", "kind": map[string]any{"type": "add"}, "diff": "a\nb\nc\n"},
			map[string]any{"path": "early2.go", "kind": map[string]any{"type": "add"}, "diff": "x\n"},
		},
	})
	for i := range 170 {
		items = append(items, map[string]any{
			"id": "cmd-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26)), "type": "commandExecution", "status": "completed",
		})
	}
	items = append(items, map[string]any{
		"id": "fc-late", "type": "fileChange", "status": "completed",
		"changes": []any{
			map[string]any{"path": "late.go", "kind": map[string]any{"type": "delete"}, "diff": "old1\nold2\n"},
		},
	})
	fullTurn := map[string]any{"id": "long-turn", "status": "completed", "items": items}

	// Simulate remote window truncation (50 items -> only fc-late survives in visible).
	visible, _, partial := itemWindow([]map[string]any{fullTurn}, 50, "sess", "", "", false)
	if partial != "long-turn" || len(visible) != 1 {
		t.Fatalf("expected truncated partial turn, got partial=%q len=%d", partial, len(visible))
	}
	truncated := normalizeTurn(rawJSON(visible[0]))
	p.appendTurnDiff("sess", &truncated, fullTurn)
	last := truncated.Items[len(truncated.Items)-1]
	if last.Type != "turnDiff" || last.ID != "reignhub:turn-diff:long-turn" {
		t.Fatalf("expected turnDiff at tail, got %+v", last)
	}
	if len(last.FileChanges) != 3 {
		t.Fatalf("expected all 3 files across untruncated turn, got %+v", last.FileChanges)
	}
	added, deleted := 0, 0
	for _, f := range last.FileChanges {
		added += f.Added
		deleted += f.Deleted
	}
	if added != 4 || deleted != 2 {
		t.Fatalf("counts = +%d -%d, want +4 -2", added, deleted)
	}

	// Full (untruncated) turn must produce the exact same tail turnDiff summary.
	full := normalizeTurn(rawJSON(fullTurn))
	p.appendTurnDiff("sess", &full, nil)
	fullLast := full.Items[len(full.Items)-1]
	if fullLast.Type != "turnDiff" || len(fullLast.FileChanges) != 3 {
		t.Fatalf("full turn summary mismatch: %+v", fullLast)
	}

	// An in-progress turn must not freeze a synthetic turnDiff prematurely.
	inProg := provider.Turn{ID: "live-turn", Status: "inProgress", Items: full.Items[:len(full.Items)-1]}
	p.appendTurnDiff("sess", &inProg, nil)
	if inProg.Items[len(inProg.Items)-1].Type == "turnDiff" {
		t.Fatal("in-progress turn should not receive synthetic turnDiff")
	}
}
