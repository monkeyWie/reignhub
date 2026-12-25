//go:build !js

package swarm

import (
	"errors"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/pkg/appdb"
)

func TestPersistEditForget(t *testing.T) {
	ctx := t.Context()
	path := appdb.Path(t.TempDir())
	open := func() *appdb.Handle {
		h, err := appdb.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return h
	}
	h := open()
	p, err := Save(ctx, h.DB, Profile{Name: " Windows QA ", Device: "server|windows", DeviceName: "Windows", Agent: "test", Model: "m", Effort: "high", Role: " Run a test\nReport errors  ", Offline: true})
	if err != nil || p.Name != "Windows QA" || p.Role != "Run a test\nReport errors" || p.Offline || !ValidRef(p.Ref()) {
		t.Fatal(p, err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h = open()
	got, err := Resolve(ctx, h.DB, p.Ref())
	if err != nil || got != p {
		t.Fatal(got, err)
	}
	q := Profile{Name: "windows  qa", Device: "local", Agent: "test"}
	if _, err := Save(ctx, h.DB, q); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate", err)
	}
	q.Name = "Local"
	local, err := Save(ctx, h.DB, q)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = q.Name
	if _, err := Save(ctx, h.DB, p); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate on rename", err)
	}
	p.Name = "Win"
	updated, err := Save(ctx, h.DB, p)
	if err != nil || updated.Ref() == p.Ref() || updated.ID != p.ID {
		t.Fatal(updated, err)
	}
	if _, err := Resolve(ctx, h.DB, p.Ref()); !errors.Is(err, ErrStale) {
		t.Fatal("old reference accepted", err)
	}
	if _, err := Save(ctx, h.DB, p); !errors.Is(err, ErrStale) {
		t.Fatal("stale update", err)
	}
	if err := Delete(ctx, h.DB, p.Ref()); !errors.Is(err, ErrStale) {
		t.Fatal("stale delete", err)
	}
	if err := h.ForgetHistory(ctx, p.Device); err != nil {
		t.Fatal(err)
	}
	rows, err := List(ctx, h.DB)
	if err != nil || len(rows) != 1 || rows[0] != local {
		t.Fatal(rows, err)
	}
	local.Device = p.Device
	if _, err := Save(ctx, h.DB, local); err == nil {
		t.Fatal("retargeted to forgotten device")
	}
	if err := Delete(ctx, h.DB, local.Ref()); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(ctx, h.DB, local.Ref()); !errors.Is(err, ErrStale) {
		t.Fatal("deleted profile", err)
	}
}

func TestInvalidProfile(t *testing.T) {
	for _, p := range []Profile{
		{Name: "", Device: "local", Agent: "test"},
		{Name: "a\nb", Device: "local", Agent: "test"},
		{Name: "bad", Device: "local", Agent: "test", Role: strings.Repeat("a", 16<<10+1)},
		{Name: "ok", Device: "local", Agent: "test", ID: "x"},
		{Name: "ok", Device: "", Agent: "test"},
		{Name: "ok", Device: "local"},
	} {
		if _, err := Save(t.Context(), nil, p); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid input", err)
		}
	}
	for _, ref := range []string{"", token(), token() + "-" + token(), strings.Repeat("A", 32) + "." + token()} {
		if ValidRef(ref) {
			t.Fatal(ref)
		}
	}
}
