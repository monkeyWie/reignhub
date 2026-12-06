package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestPiRepairLegacyReplyTimestamps(t *testing.T) {
	dir := t.TempDir()
	p := fixtureProvider(t, "pi", dir, false)
	source := filepath.Join(dir, "legacy.jsonl")
	f, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	for j, body := range []string{"known", "duplicate", "duplicate", "fallback", "untouched"} {
		entry := map[string]any{"type": "message", "timestamp": "2026-01-01T00:00:03Z", "message": map[string]any{"role": "assistant", "timestamp": int64(9000 + j), "content": []map[string]string{{"type": "text", "text": body}}}}
		if body == "fallback" {
			delete(entry["message"].(map[string]any), "timestamp")
		}
		if err := json.NewEncoder(f).Encode(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var items []provider.Item
	for _, body := range []string{"known", "duplicate", "unmatched", "fallback", "untouched"} {
		item := provider.Item{ID: body, Role: "assistant", Type: "agentMessage", Text: body}
		if body == "untouched" {
			item.TimestampMS = ptr(int64(123))
		}
		items = append(items, item)
	}
	p.mu.Lock()
	s := &session{NativeID: source, Transcript: provider.Transcript{Session: provider.Session{ID: "legacy", ProviderID: p.id}, Turns: []provider.Turn{{ID: "original-turn", Items: items, Status: "completed"}}}}
	for i := range items {
		s.mark(0, i)
	}
	p.sessions["legacy"] = s
	p.mu.Unlock()
	if err := p.persist("legacy"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	restore := fixtureProvider(t, "pi", dir, false)
	restore.piRepairs.Wait()
	tr, err := restore.Transcript(context.Background(), "legacy", "")
	if err != nil || len(tr.Turns) != 1 || tr.Turns[0].ID != "original-turn" || len(tr.Turns[0].Items) != 5 {
		t.Fatalf("history after repair: %v", err)
	}
	for _, item := range tr.Turns[0].Items {
		expected := map[string]int64{"known": 9000, "fallback": 1767225603000, "untouched": 123}[item.ID]
		if expected == 0 && item.TimestampMS != nil || expected != 0 && (item.TimestampMS == nil || *item.TimestampMS != expected) {
			t.Fatal("incorrect restored timestamp", item.ID, item.TimestampMS)
		}
	}
}
