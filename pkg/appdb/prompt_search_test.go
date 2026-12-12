package appdb

import (
	"context"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func TestPromptSearch(t *testing.T) {
	db, err := Open(Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	k := persistence.Session{Env: "local", Provider: "fixture", ID: "session"}
	ctx := context.Background()
	var prev persistence.Object
	var rev string
	save := func(body string) {
		v := persistence.Object{"turns": []persistence.Object{{"id": "a", "items": []persistence.Object{
			{"id": "sent", "role": "user", "text": body},
			{"id": "answer", "role": "assistant", "text": "不应命中"},
		}}}}
		p := persistence.Diff(rev, prev, v)
		if err := db.ApplyHistory(ctx, k, p); err != nil {
			t.Fatal(err)
		}
		prev, rev = v, p.Revision
	}
	check := func(q string, n int) {
		t.Helper()
		hits, err := db.SearchPrompts(ctx, []persistence.Session{k}, q, 50)
		if err != nil || len(hits) != n {
			t.Fatalf("query %q got %d, %v", q, len(hits), err)
		}
		if n > 0 && hits[0].Landmark.ID != "a|sent" {
			t.Fatalf("wrong target %+v", hits)
		}
	}
	save(strings.Repeat("头", 600) + "远程终端 CF Worker \"中继\"")
	check("端", 1)
	check("终端", 1)
	check("远程终端 cf Worker", 1)
	check("终程", 0)
	check("不应命中", 0)
	save("改写")
	check("端", 0)
	check("改写", 1)
	if err := db.ForgetHistory(ctx, k.Env); err != nil {
		t.Fatal(err)
	}
	check("改写", 0)
}
