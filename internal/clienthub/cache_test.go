package clienthub

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/composerdraft"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

type createdSessionHost struct{ localHost }

func (createdSessionHost) Path() string { return "In-process" }
func (createdSessionHost) Call(_ context.Context, r control.Request, out any) error {
	*out.(*any) = map[string]any{"id": r.Method, "providerId": r.Provider, "title": "New investigation"}
	return nil
}

func TestCreatedSessionSurvivesControllerRestartBeforeSync(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.SetLocal(createdSessionHost{}, "fixture")
	k := persistence.DirectoryKey{Env: control.LocalTarget, Provider: "codex-app"}
	head := persistence.DirectoryHead{Epoch: "previous", Cursor: 17}
	if err = h.DB.WriteDirectory(ctx, k, persistence.DirectoryHead{}, persistence.DirectoryBatch{Reset: true, Head: head}); err != nil {
		t.Fatal(err)
	}
	methods := []string{"create", "session.createMatched", "session.fork"}
	for _, method := range methods {
		if _, err := h.Call(ctx, k.Env, control.Request{Method: method, Provider: k.Provider}); err != nil {
			t.Fatal(err)
		}
	}
	h.Close()
	reopened, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	v, err := reopened.Cached(k.Env, control.Request{})
	if err != nil || len(v.(map[string]any)["sessions"].([]map[string]any)) != len(methods) {
		t.Fatal("lost created session before first sync", err)
	}
	if got, err := reopened.DB.DirectoryPosition(ctx, k); err != nil || got != head {
		t.Fatal("creation advanced the directory cursor", got, err)
	}
}

func TestLocalSnapshotsAndDirectoriesAreIndependentOfConnection(t *testing.T) {
	h, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for _, id := range []string{"one", "two"} {
		r := control.Request{Method: "providers"}
		b, _ := json.Marshal(r)
		if err = h.DB.Put("rpc:"+id+":"+string(b), []map[string]any{{"id": "codex-app"}}); err != nil {
			t.Fatal(err)
		}
		if err = h.DB.WriteDirectory(context.Background(), persistence.DirectoryKey{Env: id, Provider: "codex-app"}, persistence.DirectoryHead{}, persistence.DirectoryBatch{Upserts: []persistence.Object{{"id": id, "providerId": "codex-app"}}}); err != nil {
			t.Fatal(err)
		}
		if err = h.SaveSnapshot(id, "codex-app", "chat", json.RawMessage(`{"turns":[{"id":"latest-delta"}]}`)); err != nil {
			t.Fatal(err)
		}
	}
	v, err := h.Cached("one", control.Request{})
	if err != nil {
		t.Fatal(err)
	}
	catalogue := v.(map[string]any)
	if sessions := catalogue["sessions"].([]map[string]any); len(sessions) != 1 || sessions[0]["id"] != "one" {
		t.Fatal("cache mixed devices", catalogue)
	}
	v, err = h.Cached("one", control.Request{Method: "transcript", Provider: "codex-app", Session: "chat"})
	if err != nil || v == nil {
		t.Fatal("offline projection missing", v, err)
	}
	if _, err = h.Cached("one", control.Request{Method: "send"}); err == nil {
		t.Fatal("mutation accepted as a cache read")
	}
	if v, err = h.Cached("missing", control.Request{Method: "transcript"}); v != nil || err != nil {
		t.Fatal("cache miss must be immediate and empty", v, err)
	}
	if _, err = h.Call(context.Background(), "one", control.Request{Method: "send"}); err == nil {
		t.Fatal("offline cache enabled a write")
	}
	h.busy["one"] = true
	if err = h.ForgetDisconnected("one"); err == nil {
		t.Fatal("removed a route during a handshake")
	}
	delete(h.busy, "one")
	if v, err = h.Cached("one", control.Request{Method: "transcript", Provider: "codex-app", Session: "chat"}); v == nil || err != nil {
		t.Fatal("rejected cleanup lost the cached transcript", err)
	}
	if err = h.ForgetDisconnected("one"); err != nil {
		t.Fatal(err)
	}
	if v, err = h.Cached("one", control.Request{Method: "transcript", Provider: "codex-app", Session: "chat"}); v != nil || err != nil {
		t.Fatal("forgotten transcript retained", v, err)
	}
	if v, err = h.Cached("two", control.Request{Method: "transcript", Provider: "codex-app", Session: "chat"}); v == nil || err != nil {
		t.Fatal("forget removed other device", v, err)
	}
}

func TestForgetDisconnectedKeepsReplacementData(t *testing.T) {
	ctx := context.Background()
	h, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	session := func(id string) persistence.Session {
		return persistence.Session{Env: id, Provider: "codex-app", ID: "chat"}
	}
	for _, id := range []string{"old", "new"} {
		if err := h.DB.SaveEnvironment(id, Saved{ID: id, Name: "Studio PC", Public: "same-key", HasConnected: true}); err != nil {
			t.Fatal(err)
		}
		if err := h.DB.SaveDraft(ctx, session(id), composerdraft.Draft{Text: id}); err != nil {
			t.Fatal(err)
		}
		if err := h.Assets.Put(id, "preview", []byte(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.ForgetDisconnected("old"); err != nil {
		t.Fatal(err)
	}
	if ids, err := h.DB.Environments(); err != nil || len(ids) != 1 || ids[0] != "new" {
		t.Fatal("unexpected pairings after cleanup", ids, err)
	}
	for id, want := range map[string]string{"old": "", "new": "new"} {
		if d, err := h.DB.ReadDraft(ctx, session(id)); err != nil || d.Text != want {
			t.Fatal("wrong draft after cleanup", id, err)
		}
		if data, err := h.Assets.Get(id, "preview"); err != nil || string(data) != want {
			t.Fatal("wrong preview after cleanup", id, err)
		}
	}
}

func TestFirstPageIsCachedBeforeDirectoryScanCompletes(t *testing.T) {
	h, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	put := func(r control.Request, v any) {
		t.Helper()
		raw, _ := json.Marshal(r)
		if err := h.DB.Put("rpc:one:"+string(raw), v); err != nil {
			t.Fatal(err)
		}
	}
	put(control.Request{Method: "providers"}, []map[string]any{{"id": "codex-app"}})
	_ = h.DB.WriteDirectory(context.Background(), persistence.DirectoryKey{Env: "one", Provider: "codex-app"}, persistence.DirectoryHead{}, persistence.DirectoryBatch{Preview: true, Upserts: []persistence.Object{{"id": "preview", "providerId": "codex-app"}}})
	v, err := h.Cached("one", control.Request{})
	if err != nil || len(v.(map[string]any)["sessions"].([]map[string]any)) != 1 {
		t.Fatal("metadata page not cached", v, err)
	}
	// Once a complete empty directory arrives, stale preview entries stay deleted.
	if err = h.DB.WriteDirectory(context.Background(), persistence.DirectoryKey{Env: "one", Provider: "codex-app"}, persistence.DirectoryHead{}, persistence.DirectoryBatch{Reset: true}); err != nil {
		t.Fatal(err)
	}
	v, err = h.Cached("one", control.Request{})
	if err != nil || len(v.(map[string]any)["sessions"].([]map[string]any)) != 0 {
		t.Fatal("preview resurrected deleted session", v, err)
	}
}

func TestFreshReadCannotMistakeOfflineCacheForRemoteConfirmation(t *testing.T) {
	h, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	r := control.Request{Method: "transcript", Provider: "codex-app", Session: "chat"}
	if err = h.SaveSnapshot("one", r.Provider, r.Session, json.RawMessage(`{"turns":[]}`)); err != nil {
		t.Fatal(err)
	}
	if v, e := h.Call(context.Background(), "one", r); e != nil || v == nil {
		t.Fatal("ordinary cache fallback failed", v, e)
	}
	r.Fresh = true
	if _, e := h.Call(context.Background(), "one", r); e == nil {
		t.Fatal("fresh read silently returned an offline snapshot")
	}
}

func TestOfflineSyncCannotErasePersistedPreview(t *testing.T) {
	root := t.TempDir()
	h, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.DB.WriteDirectory(context.Background(), persistence.DirectoryKey{Env: "one", Provider: "codex-app"}, persistence.DirectoryHead{}, persistence.DirectoryBatch{Preview: true, Upserts: []persistence.Object{{"id": "preview", "providerId": "codex-app"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Sync(context.Background(), "one", "codex-app"); err == nil {
		t.Fatal("offline sync claimed authoritative empty directory")
	}
	h.Close()
	reopened, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	v, err := reopened.Cached("one", control.Request{})
	if err != nil || len(v.(map[string]any)["sessions"].([]map[string]any)) != 1 {
		t.Fatal("offline sync erased persisted sessions", v, err)
	}
}
