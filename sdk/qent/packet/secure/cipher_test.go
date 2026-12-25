package secure

import (
	"strings"
	"testing"
)

func TestReplayWindowWrap(t *testing.T) {
	key := strings.Repeat("ab", 32)
	a, _ := Session(key, "peer", "c", "h", false)
	b, _ := Session(key, "peer", "c", "h", true)
	aad := AAD("peer", "chunk", false)
	first, _ := a.Seal(aad, nil)
	late, _ := a.Seal(aad, nil)
	for i := 3; i <= 4097; i++ {
		msg, err := a.Seal(aad, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Open(aad, msg); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Open(aad, first); err == nil {
		t.Fatal("accepted stale packet")
	}
	if _, err := b.Open(aad, late); err != nil {
		t.Fatal("rejected out-of-order packet", err)
	}
	if _, err := b.Open(aad, late); err == nil {
		t.Fatal("accepted replay")
	}
}
