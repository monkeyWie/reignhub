package qent_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/server"
	"github.com/monkeyWie/qent/storage/file"
)

// An application shares a durable store between controller-only and accepting
// identities. Unread bulk data must never consume the control stream window.
func TestApplicationStreams(t *testing.T) {
	adapter := file.New(t.TempDir())
	var watches atomic.Int32
	hub := server.New()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-WebSocket-Protocol") == "qent.watch" {
			watches.Add(1)
		}
		hub.ServeHTTP(w, r)
	}))
	defer ts.Close()
	defer hub.Close()
	cfg := q.Config{Server: ts.URL, Scope: "host", Store: adapter, Mode: q.RelayOnly}
	h := open(t, cfg)
	defer h.Close()
	cfg.DialOnly = true
	cfg.Scope = "controller"
	c := open(t, cfg)
	pair(t, h, c)
	id := c.ID()
	c.Close()
	c = open(t, cfg)
	defer c.Close()
	if c.ID() != id {
		t.Fatal("lost scoped identity")
	}
	if l, e := c.Listen("unused"); e == nil {
		l.Close()
		t.Fatal("unexpected controller listener")
	}
	echo(t, h)
	l, e := h.Listen("files")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	a, e := c.Dial(ctx, h.ID(), "files")
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	if b.(*q.Conn).Peer() != id {
		t.Fatal("wrong caller")
	}
	end, _ := ctx.Deadline()
	a.SetDeadline(end)
	b.SetDeadline(end)
	payload := bytes.Repeat([]byte{23, 0, 19, 18}, 1<<19)
	sent := make(chan error, 1)
	go func() { _, err := b.Write(payload); sent <- err }()
	got := make([]byte, len(payload))
	if _, e = io.ReadFull(a, got[:1024]); e != nil {
		t.Fatal(e)
	}
	control, e := c.Dial(ctx, h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer control.Close()
	exchange(t, control)
	select {
	case <-sent:
		t.Fatal("bulk stream was not backpressured")
	default:
	}
	if _, e = io.ReadFull(a, got[1024:]); e != nil {
		t.Fatal(e)
	}
	if e = <-sent; e != nil || !bytes.Equal(got, payload) {
		t.Fatal("corrupt bulk transfer", e)
	}
	if watches.Load() != 1 {
		t.Fatal("controller registered a watch")
	}
	if e = h.Revoke(ctx, id); e != nil {
		t.Fatal(e)
	}
	control.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, e = control.Read(got[:1]); e == nil || errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("revocation failed", e)
	}
}
