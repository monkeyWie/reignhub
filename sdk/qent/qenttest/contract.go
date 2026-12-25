// Package qenttest supplies black-box checks for application-defined extensions.
package qenttest

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/storage"
)

func Store(t *testing.T, s storage.Store) {
	t.Helper()
	ctx := t.Context()
	if _, v, e := s.Load(ctx, "one"); e != nil || v != 0 {
		t.Fatalf("expected empty record, got %d %v", v, e)
	}
	b := []byte("paired")
	if ok, e := s.Commit(ctx, "one", 0, b); e != nil || !ok {
		t.Fatal(e)
	}
	if ok, e := s.Commit(ctx, "one", 0, b); ok || e != nil {
		t.Fatal("duplicate creation", e)
	}
	if ok, e := s.Commit(ctx, "two", 1, b); ok || e != nil {
		t.Fatal("updated missing scope", e)
	}
	b[0] = 'A'
	old, v, e := s.Load(ctx, "one")
	if e != nil || v != 1 || string(old) != "paired" {
		t.Fatal("stored bytes changed")
	}
	old[0] = 'B'
	if b, _, _ := s.Load(ctx, "one"); string(b) != "paired" {
		t.Fatal("borrowed bytes")
	}
	if ok, e := s.Commit(ctx, "one", 1, []byte("revoked")); e != nil || !ok {
		t.Fatal(e)
	}
	if ok, e := s.Commit(ctx, "one", 1, []byte("paired")); e != nil || ok {
		t.Fatal("lost update", e)
	}
	if _, v, e := s.Load(ctx, "two"); e != nil || v != 0 {
		t.Fatal("scope overlap")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := s.Commit(c, "one", 2, b); err == nil || ok {
		t.Fatal("canceled write")
	}
	if b, v, e := s.Load(ctx, "one"); e != nil || v != 2 || string(b) != "revoked" {
		t.Fatal("revocation lost")
	}
}

// Transport connects both roles over an ordered, buffered negotiation channel.
func Transport(t *testing.T, makeProvider func() provider.Transport) {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	a, e := net.Dial("tcp", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type result struct {
		c net.Conn
		e error
	}
	out := make(chan result, 2)
	for _, side := range []net.Conn{a, b} {
		go func() {
			c, e := makeProvider().Connect(ctx, provider.Attempt{Signal: side, Initiator: side == a, Token: "test-only"})
			out <- result{c, e}
		}()
	}
	cs := make([]net.Conn, 0, 2)
	for range 2 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case r := <-out:
			if r.e != nil {
				t.Fatal(r.e)
			}
			defer r.c.Close()
			cs = append(cs, r.c)
		}
	}
	cancel()
	a.Close()
	b.Close()
	for i, src := range cs {
		input := bytes.Repeat([]byte{3, 5, 0, 8}, 1024)
		src.SetDeadline(time.Now().Add(4 * time.Second))
		cs[1-i].SetDeadline(time.Now().Add(4 * time.Second))
		wrote := make(chan error, 1)
		go func() { _, e := src.Write(input); wrote <- e }()
		got := make([]byte, len(input))
		if _, e := io.ReadFull(cs[1-i], got); e != nil || !bytes.Equal(input, got) {
			t.Fatal("data lost", e)
		}
		if e := <-wrote; e != nil {
			t.Fatal(e)
		}
	}
}
