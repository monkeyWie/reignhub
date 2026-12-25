package qent_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/server"
)

func TestServerRestart(t *testing.T) {
	var service atomic.Pointer[server.Server]
	s := server.New()
	service.Store(s)
	defer func() { service.Load().Close() }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { service.Load().ServeHTTP(w, r) }))
	defer ts.Close()
	cfg := q.Config{Server: ts.URL, Mode: q.RelayOnly}
	c, h := open(t, cfg), open(t, cfg)
	pair(t, h, c)
	echo(t, h)
	old, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	exchange(t, old)
	old.Close()
	service.Store(server.New())
	s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		cc, e := c.Dial(ctx, h.ID(), "echo")
		if e != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		defer cc.Close()
		exchange(t, cc)
		return
	}
	t.Fatal("device did not recover after restart")
}
