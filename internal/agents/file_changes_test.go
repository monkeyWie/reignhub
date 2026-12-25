package agents

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/codediff"
)

func TestACPEditReplayKeepsProposalUntilCompletion(t *testing.T) {
	turns := []provider.Turn{{ID: "turn", Status: "completed"}}
	for _, raw := range []string{`{"sessionUpdate":"tool_call","toolCallId":"id","title":"edit","kind":"edit","status":"in_progress","content":[{"type":"diff","path":"a","oldText":"one\n","newText":"two\n"}]}`, `{"sessionUpdate":"tool_call_update","toolCallId":"id","status":"completed"}`} {
		var u acp.SessionUpdate
		if err := json.Unmarshal([]byte(raw), &u); err != nil {
			t.Fatal(err)
		}
		turns = appendReplay(turns, u)
	}
	if len(turns[0].Items) != 1 {
		t.Fatal(turns)
	}
	edit := turns[0].Items[0]
	if edit.Status != "completed" || len(edit.FileChanges) != 1 || edit.FileChanges[0].Added != 1 || edit.FileChanges[0].Deleted != 1 {
		t.Fatal(edit)
	}
}
func TestPiHistoryUsesSuccessfulToolResults(t *testing.T) {
	var m []piStoredMessage
	err := json.Unmarshal([]byte(`[{"role":"user","content":"change it"},{"role":"assistant","content":[{"type":"toolCall","id":"call","name":"edit","arguments":{"path":"src/a.go"}}]},{"role":"toolResult","toolCallId":"call","toolName":"edit","details":{"patch":"--- src/a.go\n+++ src/a.go\n@@ -3 +3 @@\n-old\n+new\n"}},{"role":"toolResult","toolCallId":"other","toolName":"read","content":"private"},{"role":"user","content":"try edit"},{"role":"assistant","content":[{"type":"toolCall","id":"bad","name":"write","arguments":{"path":"a.go"}}]},{"role":"toolResult","toolCallId":"bad","toolName":"write","isError":true}]`), &m)
	if err != nil {
		t.Fatal(err)
	}
	turns := piHistory(m)
	if len(turns) != 2 || len(turns[0].Items) != 2 || len(turns[1].Items) != 1 {
		t.Fatal(turns)
	}
	f := turns[0].Items[1].FileChanges
	if len(f) != 1 || f[0].Path != "src/a.go" || f[0].Added != 1 || f[0].Deleted != 1 {
		t.Fatal(f)
	}
}
func TestZCodeResultFileDiff(t *testing.T) {
	var e zcodeEventPayload
	if err := json.Unmarshal([]byte(`{"kind":"result","result":{"display":{"kind":"file_diff","filePath":"hello.go","structuredPatch":[{"oldStart":9,"oldLines":1,"newStart":9,"newLines":2,"lines":["-a","+b","+c"]}]}}}`), &e); err != nil {
		t.Fatal(err)
	}
	files := e.Result.Display.changes()
	if len(files) != 1 || files[0].Added != 2 || files[0].Deleted != 1 {
		t.Fatal(files)
	}
	e.Result.Display.Truncated = true
	if !e.Result.Display.changes()[0].Unavailable {
		t.Fatal("truncated diff presented as complete")
	}
}

func TestACPTurnNetDiffLargeFileAndOffload(t *testing.T) {
	store := assets.New(t.TempDir())
	scope := assets.Scope("antigravity", "s1")

	// Build a >150 KiB document (previously rejected by 192 KiB old+new cap).
	var base strings.Builder
	for i := range 2400 {
		fmt.Fprintf(&base, "line-%04d: %s\n", i, strings.Repeat("abcdefgh", 7))
	}
	v0 := base.String()
	v1 := strings.Replace(v0, "line-1200:", "line-1200-step1:", 1)
	v2 := strings.Replace(v1, "line-1200-step1:", "line-1200-final:", 1)
	v2 += strings.Repeat("appended-line-exceeding-inline-threshold\n", 150)

	var tracker acpTurnDiffTracker
	// Edit 1 on big.md (in_progress -> completed)
	tracker.observe("call-1", "inProgress", []acpRawDiff{{path: "docs/big.md", oldText: v0, newText: v1}})
	if tracker.observe("call-1", "completed", nil) != true {
		t.Fatal("expected completion to report change")
	}
	// Edit 2 on big.md (updates the same line + appends 150 lines)
	if !tracker.observe("call-2", "completed", []acpRawDiff{{path: "docs/big.md", oldText: v1, newText: v2}}) {
		t.Fatal("expected second edit to report change")
	}
	// Edit 3 & 4 on temp.go: edit then revert back to original -> net change is empty!
	tracker.observe("call-3", "completed", []acpRawDiff{{path: "temp.go", oldText: "a\n", newText: "b\n"}})
	tracker.observe("call-4", "completed", []acpRawDiff{{path: "temp.go", oldText: "b\n", newText: "a\n"}})
	// Failed edit on nope.go must be ignored.
	tracker.observe("call-5", "inProgress", []acpRawDiff{{path: "nope.go", oldText: "x\n", newText: "y\n"}})
	tracker.observe("call-5", "failed", nil)

	files := tracker.compute(func(in []codediff.File) []codediff.File {
		return store.OffloadDiffs(scope, in)
	})
	if len(files) != 1 || files[0].Path != "docs/big.md" {
		t.Fatalf("expected only net-changed docs/big.md, got %+v", files)
	}
	f := files[0]
	if f.Unavailable || f.Added != 151 || f.Deleted != 1 || f.Hunks != "" || f.AssetID == "" {
		t.Fatalf("expected offloaded net diff with +151 -1, got %+v", f)
	}
	chunk, err := store.Handle(t.Context(), scope, "attachment.read", assets.Params{ID: f.AssetID})
	if err != nil || chunk.(assets.Chunk).Size != f.AssetSize {
		t.Fatalf("stored diff unreadable: %v", err)
	}
}

func TestACPReplayNetDiffFinalization(t *testing.T) {
	turns := []provider.Turn{{ID: "turn-1", Status: "completed"}}
	trackers := map[int]*acpTurnDiffTracker{}
	updates := []string{
		`{"sessionUpdate":"tool_call","toolCallId":"e1","title":"edit","kind":"edit","status":"in_progress","content":[{"type":"diff","path":"a.go","oldText":"one\n","newText":"two\n"}]}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"e1","status":"completed"}`,
		`{"sessionUpdate":"tool_call","toolCallId":"e2","title":"edit","kind":"edit","status":"completed","content":[{"type":"diff","path":"a.go","oldText":"two\n","newText":"three\nfour\n"}]}`,
	}
	for _, raw := range updates {
		var u acp.SessionUpdate
		if err := json.Unmarshal([]byte(raw), &u); err != nil {
			t.Fatal(err)
		}
		turns = appendReplayWithDiffs(turns, u, trackers)
	}
	finalizeReplayDiffs(turns, trackers, nil)
	var found *provider.Item
	for i := range turns[0].Items {
		if turns[0].Items[i].Type == "turnDiff" {
			found = &turns[0].Items[i]
		}
	}
	if found == nil || len(found.FileChanges) != 1 || found.FileChanges[0].Added != 2 || found.FileChanges[0].Deleted != 1 {
		t.Fatalf("expected net replay turnDiff +2 -1, got %+v", turns[0].Items)
	}
}
