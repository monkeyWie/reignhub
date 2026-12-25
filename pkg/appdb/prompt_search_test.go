package appdb

import (
	"context"
	"strconv"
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
		if err := db.IndexPrompts(ctx, k, []string{"a|sent", "a|answer"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(q string, n int) {
		t.Helper()
		hits, err := db.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: q, Limit: 50})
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

func TestPromptSearchOnlyLoadedRows(t *testing.T) {
	db, err := Open(Path(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	k := persistence.Session{Env: "test", Provider: "fixture", ID: "history"}
	var items []persistence.Object
	for i := range 1030 {
		items = append(items, persistence.Object{"id": strconv.Itoa(i), "role": "user", "text": "重新编排快捷键"})
	}
	data := persistence.Object{"turns": []persistence.Object{{"id": "turn", "items": items}}}
	if err := db.ApplyHistory(ctx, k, persistence.Diff("", nil, data)); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		hits, err := db.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: "快捷", Limit: 1200})
		if err != nil || len(hits) != want {
			t.Fatal(err, len(hits), want)
		}
	}
	check(0)
	if err := db.IndexPrompts(ctx, k, []string{"turn|0"}); err != nil {
		t.Fatal(err)
	}
	check(1)
	check(1)
	var ids []string
	for i := range items {
		ids = append(ids, "turn|"+strconv.Itoa(i))
	}
	if err := db.IndexPrompts(ctx, k, ids); err != nil {
		t.Fatal(err)
	}
	check(len(items))
	if err := db.IndexPrompts(ctx, k, ids); err != nil {
		t.Fatal(err)
	}
	check(len(items))
	grouped, err := db.SearchPrompts(ctx, persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: "快捷", Limit: 1, Group: true})
	if err != nil || len(grouped) != 1 || grouped[0].Matches != len(items) || grouped[0].Landmark.ID != "turn|1029" {
		t.Fatal(err, grouped)
	}
}
