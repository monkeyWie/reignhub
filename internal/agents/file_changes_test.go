package agents

import (
	"encoding/json"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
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
