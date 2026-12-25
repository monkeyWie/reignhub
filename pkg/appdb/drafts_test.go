package appdb

import (
	"encoding/json"
	"testing"

	"github.com/monkeyWie/reignhub/pkg/composerdraft"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func TestDraftReferencesAreAtomicAndScoped(t *testing.T) {
	ctx := t.Context()
	path := Path(t.TempDir())
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := persistence.Session{Env: "device", Provider: "agent", ID: "session"}
	other := persistence.Session{Env: "other-device", Provider: "agent", ID: "session"}
	const refs = `[{"path":"src/hello.go"}]`
	draft := composerdraft.Draft{Text: "Read @hello.go", References: json.RawMessage(refs)}
	if err = db.SaveDraft(ctx, key, draft); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveDraft(ctx, other, draft); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(k persistence.Session, text, want string) {
		t.Helper()
		got, err := db.ReadDraft(ctx, k)
		if err != nil || got.Text != text || string(got.References) != want {
			t.Fatalf("draft for %v: %+v %v", k, got, err)
		}
	}
	check(key, draft.Text, refs)
	check(persistence.Session{Env: key.Env, Provider: "another", ID: key.ID}, "", "")
	check(persistence.Session{Env: key.Env, Provider: key.Provider, ID: "another"}, "", "")

	// Failing a later attachment write must leave the original text and references intact.
	failed := composerdraft.Draft{Text: "changed", References: json.RawMessage(`[{"path":"wrong"}]`), Files: []composerdraft.File{{Name: "missing", Hash: "missing", Size: 1}}}
	if err = db.SaveDraft(ctx, key, failed); err == nil {
		t.Fatal("accepted missing attachment")
	}
	check(key, draft.Text, refs)
	if err = db.SaveDraft(ctx, key, composerdraft.Draft{Text: "changed", References: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("accepted invalid references")
	}
	check(key, draft.Text, refs)
	if err = db.SaveDraft(ctx, key, composerdraft.Draft{Text: "plain", References: json.RawMessage(`[]`)}); err != nil {
		t.Fatal(err)
	}
	check(key, "plain", "")
	if err = db.SaveDraft(ctx, key, draft); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveDraft(ctx, key, composerdraft.Draft{}); err != nil {
		t.Fatal(err)
	}
	check(key, "", "")
	var count int
	if err = db.QueryRow("SELECT count(*) FROM draft_references WHERE env=?", key.Env).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = db.SaveDraft(ctx, key, draft); err != nil {
		t.Fatal(err)
	}
	if err = db.ForgetHistory(ctx, key.Env); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveDraft(ctx, key, draft); err == nil {
		t.Fatal("recreated forgotten draft")
	}
	check(key, "", "")
	check(other, draft.Text, refs)
	if err = db.QueryRow("SELECT count(*) FROM draft_references WHERE env=?", key.Env).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestDraftReferencesReadDetectsCorruption(t *testing.T) {
	ctx := t.Context()
	db, err := Open(Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := persistence.Session{Env: "d", Provider: "p", ID: "s"}
	p := map[string]any{"provider": key.Provider, "session": key.ID, "draft": map[string]any{"text": "with skill", "references": []any{map[string]any{"skill": "fixture"}}}}
	if _, err = composerdraft.Dispatch(ctx, db, "client.draft.put", key.Env, p); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE draft_references SET value=? WHERE env=?", []byte("invalid"), key.Env); err != nil {
		t.Fatal(err)
	}
	if _, err = composerdraft.Dispatch(ctx, db, "client.draft.get", key.Env, p); err == nil {
		t.Fatal("discarded invalid references on read")
	}
}
