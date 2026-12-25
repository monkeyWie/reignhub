package qent_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/server"
)

func control(t *testing.T) string {
	s := server.New()
	ts := httptest.NewServer(s)
	t.Cleanup(func() { s.Close(); ts.Close() })
	return ts.URL
}
func open(t *testing.T, c q.Config) *q.Node {
	n, e := q.Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { n.Close() })
	select {
	case <-n.Ready():
	case <-time.After(8 * time.Second):
		t.Fatal("registration timeout")
	}
	return n
}
func echo(t *testing.T, h *q.Node) {
	l, e := h.Listen("echo")
	if e != nil {
		t.Fatal(e)
	}
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
}
func pair(t *testing.T, h, c *q.Node) {
	for _, e := range []error{h.Pair(t.Context(), c.ID()), c.Pair(t.Context(), h.ID())} {
		if e != nil {
			t.Fatal(e)
		}
	}
}
func exchange(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(6 * time.Second))
	sent := bytes.Repeat([]byte{0, 1, 2, 255}, 16384)
	got := make([]byte, len(sent))
	if _, e := c.Write(sent); e != nil {
		t.Fatal(e)
	}
	if _, e := io.ReadFull(c, got); e != nil || !bytes.Equal(sent, got) {
		t.Fatal("echo", e)
	}
}
func run(t *testing.T, cfg q.Config) {
	t.Helper()
	h := open(t, cfg)
	client := open(t, cfg)
	echo(t, h)
	if _, err := client.Dial(t.Context(), h.ID(), "echo"); !errors.Is(err, q.ErrUnauthorized) {
		t.Fatal(err)
	}
	if cfg.Mode == q.RelayOnly {
		if e := client.Pair(t.Context(), h.ID()); e != nil {
			t.Fatal(e)
		}
		wait, end := context.WithTimeout(t.Context(), 2*time.Second)
		_, e := client.Dial(wait, h.ID(), "echo")
		end()
		if e == nil || errors.Is(e, context.DeadlineExceeded) {
			t.Fatal("missing immediate denial", e)
		}
	}
	pair(t, h, client)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	conn, e := client.Dial(ctx, h.ID(), "echo")
	cancel()
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	exchange(t, conn)
	next, e := client.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	exchange(t, next)
	if e = h.Revoke(t.Context(), client.ID()); e != nil {
		t.Fatal(e)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, e = conn.Read(make([]byte, 1)); e == nil || errors.Is(e, os.ErrDeadlineExceeded) {
		t.Fatal("revoked connection remained open")
	}
}
func TestRelay(t *testing.T) { run(t, q.Config{Server: control(t), Mode: q.RelayOnly}) }
func TestExternal(t *testing.T) {
	if url := os.Getenv("QENT_TEST_SERVER"); url != "" {
		run(t, q.Config{Server: url, Mode: q.RelayOnly})
	} else {
		t.Skip("set QENT_TEST_SERVER for external service test")
	}
}

type discover string

func (d discover) Addresses(context.Context, string) ([]string, error) {
	return []string{string(d)}, nil
}
func TestLocal(t *testing.T) {
	h := open(t, q.Config{Mode: q.LANOnly, Bind: "127.0.0.1:0"})
	client := open(t, q.Config{Mode: q.LANOnly, Discoverer: discover(h.Addr().String())})
	pair(t, h, client)
	echo(t, h)
	c, e := client.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	exchange(t, c)
	if info, _ := client.Stats(h.ID()); info.Kind != provider.Direct {
		t.Fatal(info)
	}
}
