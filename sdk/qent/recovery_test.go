package qent_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/storage"
	"github.com/monkeyWie/qent/transport/tcp"
)

type fakePath struct {
	calls *atomic.Int32
	other chan net.Conn
	gate  chan struct{}
}

func (p fakePath) Features() provider.Features {
	return provider.Features{ID: "custom", Kind: provider.Direct}
}
func (p fakePath) Connect(ctx context.Context, a provider.Attempt) (net.Conn, error) {
	p.calls.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.gate:
	}
	if a.Initiator {
		c, d := net.Pipe()
		select {
		case p.other <- d:
			return c, nil
		case <-ctx.Done():
			c.Close()
			d.Close()
			return nil, ctx.Err()
		}
	}
	select {
	case x := <-p.other:
		return x, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestUpgradeAndDrain(t *testing.T) {
	p := fakePath{&atomic.Int32{}, make(chan net.Conn), make(chan struct{})}
	cfg := q.Config{Server: control(t), Providers: []provider.Transport{p}}
	h, c := open(t, cfg), open(t, cfg)
	pair(t, h, c)
	echo(t, h)
	old, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer old.Close()
	if old.(*q.Conn).Route().Kind != provider.Relayed {
		t.Fatal("expected relay")
	}
	close(p.gate)
	deadline := time.Now().Add(4 * time.Second)
	for {
		info, ok := c.Stats(h.ID())
		if ok && info.Kind == provider.Direct {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(info, p.calls.Load())
		}
		time.Sleep(time.Millisecond * 10)
	}
	next, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if next.(*q.Conn).Route().Provider != "custom" {
		t.Fatal("did not switch")
	}
	exchange(t, old)
	exchange(t, next)
}
func TestPolicy(t *testing.T) {
	p := fakePath{&atomic.Int32{}, make(chan net.Conn), make(chan struct{})}
	cfg := q.Config{Server: control(t), Providers: []provider.Transport{p}, Mode: q.RelayOnly}
	run(t, cfg)
	if p.calls.Load() != 0 {
		t.Fatal("direct provider entered relay-only mode")
	}
	cfg.Mode = q.DirectOnly
	cfg.Providers = []provider.Transport{}
	h, c := open(t, cfg), open(t, cfg)
	pair(t, h, c)
	echo(t, h)
	if _, e := c.Dial(t.Context(), h.ID(), "echo"); !errors.Is(e, q.ErrNoRoute) {
		t.Fatal(e)
	}
}
func TestAddressReuseWithoutService(t *testing.T) {
	store := &storage.Memory{}
	url := control(t)
	h := open(t, q.Config{Server: url, Bind: "127.0.0.1:0", Providers: []provider.Transport{tcp.Provider{}}})
	cfg := q.Config{Server: url, Store: store, Providers: []provider.Transport{tcp.Provider{}}}
	c := open(t, cfg)
	pair(t, h, c)
	echo(t, h)
	conn, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	exchange(t, conn)
	conn.Close()
	c.Close()
	c = open(t, q.Config{Store: store, Mode: q.LANOnly})
	conn, e = c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	exchange(t, conn)
}
func TestHTTPAndServicePolicy(t *testing.T) {
	url := control(t)
	h := open(t, q.Config{Server: url, Mode: q.RelayOnly, Authorize: func(_ context.Context, peer, service string) error {
		if service != "web" {
			return q.ErrUnauthorized
		}
		return nil
	}})
	c := open(t, q.Config{Server: url, Mode: q.RelayOnly})
	pair(t, h, c)
	echo(t, h)
	if conn, e := c.Dial(t.Context(), h.ID(), "echo"); e == nil {
		conn.Close()
		t.Fatal("authorization bypass")
	}
	l, e := h.Listen("web")
	if e != nil {
		t.Fatal(e)
	}
	svc := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "private") })}
	defer svc.Close()
	go svc.Serve(l)
	client := c.HTTPClient(h.ID(), "web")
	defer client.CloseIdleConnections()
	res, e := client.Get("http://qent/hello")
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	b, e := io.ReadAll(res.Body)
	if e != nil || string(b) != "private" {
		t.Fatal("bad HTTP response", e)
	}
}

type blockingDiscovery struct{ entered, exited chan struct{} }

func (d blockingDiscovery) Addresses(ctx context.Context, peer string) ([]string, error) {
	close(d.entered)
	<-ctx.Done()
	close(d.exited)
	return nil, ctx.Err()
}
func TestCancelSoleDial(t *testing.T) {
	d := blockingDiscovery{make(chan struct{}), make(chan struct{})}
	h := open(t, q.Config{})
	c := open(t, q.Config{Discoverer: d})
	pair(t, h, c)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go c.Dial(ctx, h.ID(), "echo")
	select {
	case <-d.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("discovery missing")
	}
	cancel()
	select {
	case <-d.exited:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled dial left its providers running")
	}
}
func TestWrongDeviceAtAddress(t *testing.T) {
	h := open(t, q.Config{Bind: "127.0.0.1:0"})
	other := open(t, q.Config{})
	c := open(t, q.Config{Mode: q.LANOnly, Discoverer: discover(h.Addr().String())})
	pair(t, h, c)
	pair(t, c, other)
	echo(t, h)
	if cc, e := c.Dial(t.Context(), other.ID(), "echo"); e == nil {
		cc.Close()
		t.Fatal("accepted a different paired device")
	}
}
