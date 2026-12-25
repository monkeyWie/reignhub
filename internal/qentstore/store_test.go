//go:build !js

package qentstore_test

import (
	"context"
	"errors"
	"testing"

	"github.com/monkeyWie/reignhub/internal/qentstore"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

func openStore(t *testing.T, path string) (*appdb.Handle, *qentstore.Store) {
	t.Helper()
	app, err := appdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app, qentstore.New(app)
}

func TestPersistence(t *testing.T) {
	ctx := t.Context()
	path := appdb.Path(t.TempDir())
	app, s := openStore(t, path)
	if _, err := app.Exec("INSERT INTO settings(k,v) VALUES(?,?)", "untouched", []byte("kept")); err != nil {
		t.Fatal(err)
	}
	if b, v, err := s.Load(ctx, "host"); err != nil || b != nil || v != 0 {
		t.Fatal("unexpected initial state", err)
	}
	if ok, err := s.Commit(ctx, "host", 1, []byte("unknown")); err != nil || ok {
		t.Fatal("stale update created a record", err)
	}
	value := []byte("paired")
	if ok, err := s.Commit(ctx, "host", 0, value); err != nil || !ok {
		t.Fatal("create", err)
	}
	value[0] = 'X'
	if ok, err := s.Commit(ctx, "host", 0, value); err != nil || ok {
		t.Fatal("duplicate create", err)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app, s = openStore(t, path)
	b, v, err := s.Load(ctx, "host")
	if err != nil || v != 1 || string(b) != "paired" {
		t.Fatal("incorrect snapshot after reopening", err)
	}
	b[0] = 'X'
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := s.Commit(canceled, "host", 1, b); ok || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled write", err)
	}
	if b, v, err = s.Load(ctx, "host"); err != nil || v != 1 || string(b) != "paired" {
		t.Fatal("stored snapshot changed", err)
	}
	if _, v, err = s.Load(ctx, "controller"); err != nil || v != 0 {
		t.Fatal("scope overlap", err)
	}
	var setting string
	if err := app.QueryRow("SELECT v FROM settings WHERE k='untouched'").Scan(&setting); err != nil || setting != "kept" {
		t.Fatal("application state changed", err)
	}
}

func TestConcurrentRevision(t *testing.T) {
	path := appdb.Path(t.TempDir())
	_, a := openStore(t, path)
	_, b := openStore(t, path)
	ctx := t.Context()
	for revision := range uint64(2) {
		type result struct {
			value string
			ok    bool
			err   error
		}
		results := make(chan result, 2)
		start := make(chan struct{})
		for value, store := range map[string]*qentstore.Store{"first": a, "second": b} {
			go func() {
				<-start
				ok, err := store.Commit(ctx, "device", revision, []byte(value))
				results <- result{value, ok, err}
			}()
		}
		close(start)
		winner, other := <-results, <-results
		if winner.err != nil || other.err != nil || winner.ok == other.ok {
			t.Fatalf("expected one winner, got %+v and %+v", winner, other)
		}
		if !winner.ok {
			winner = other
		}
		data, got, err := a.Load(ctx, "device")
		if err != nil || got != revision+1 || string(data) != winner.value {
			t.Fatal("lost update", err)
		}
	}
}
