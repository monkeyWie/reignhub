package qent_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/qenttest"
	"github.com/monkeyWie/qent/storage"
	"github.com/monkeyWie/qent/storage/file"
)

type signer ed25519.PrivateKey

func (k signer) Signer(context.Context, string) (crypto.Signer, error) {
	return ed25519.PrivateKey(k), nil
}
func TestStores(t *testing.T) {
	for k, s := range map[string]storage.Store{"file": file.New(t.TempDir()), "memory": &storage.Memory{}} {
		t.Run(k, func(t *testing.T) {
			qenttest.Store(t, s)
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			cfg := q.Config{Store: s, KeyStore: signer(key), Scope: "profile"}
			c := open(t, cfg)
			other := open(t, q.Config{})
			pair(t, c, other)
			c.Close()
			x := open(t, cfg)
			if x.ID() != c.ID() {
				t.Fatal("device changed")
			}
			if e := x.Revoke(t.Context(), other.ID()); e != nil {
				t.Fatal(e)
			}
			b, version, e := s.Load(t.Context(), "profile")
			if e != nil || bytes.Contains(b, key.Seed()) || version != 3 {
				t.Fatal("unexpected key or revision")
			}
			if ok, err := s.Commit(t.Context(), "profile", version, []byte("broken")); err != nil || !ok {
				t.Fatal("write corruption fixture", err)
			}
			if _, e = q.Open(t.Context(), cfg); e == nil {
				t.Fatal("corruption overwritten")
			}
			if e = x.Pair(t.Context(), other.ID()); !errors.Is(e, storage.ErrConflict) {
				t.Fatal("stale writer", e)
			}
		})
	}
}
