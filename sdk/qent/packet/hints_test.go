package packet

import (
	"github.com/monkeyWie/qent/storage"
	"testing"
)

func TestBoundedHints(t *testing.T) {
	var store storage.Memory
	ctx := t.Context()
	h := Hints{Store: &store, Scope: "peer", Binding: "a"}
	for _, n := range []string{"a", "b", "c", "d", "d"} {
		e := Endpoint{Address: n, Pin: "pin"}
		if err := h.Remember(ctx, n, []Endpoint{e, e, {Address: n}}); err != nil {
			t.Fatal(err)
		}
	}
	_, rev, _ := store.Load(ctx, "peer")
	if rev != 4 || !h.Has(ctx) || len(h.Candidates(ctx, "a", nil)) != 0 {
		t.Fatal("unexpected revision or eviction", rev)
	}
	got := h.Candidates(ctx, "b", []Endpoint{{Address: "base", Pin: "pin"}})
	if len(got) != 2 || got[0].Address != "b" || got[1].Address != "base" {
		t.Fatal("network mixup")
	}
	h.Binding = "b"
	if h.Has(ctx) || len(h.Candidates(ctx, "d", nil)) != 0 {
		t.Fatal("pairing crossed")
	}
}
