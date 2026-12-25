package tailcat_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/server"
	"github.com/monkeyWie/qent/server/derp"
	"github.com/monkeyWie/qent/transport/tailcat"
	"tailscale.com/net/portmapper/portmappertype"
)

func TestTunnel(t *testing.T) {
	if _, ok := portmappertype.HookNewPortMapper.GetOk(); !ok {
		t.Fatal("portmapper missing")
	}
	t.Setenv("TS_DISABLE_PORTMAPPER", "1")
	h := derp.New()
	ts := httptest.NewTLSServer(h)
	defer ts.Close()
	defer h.Close()
	u, e := server.ListenSTUN("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer u.Close()
	p := tailcat.Provider{Host: "127.0.0.1", Port: ts.Listener.Addr().(*net.TCPAddr).Port, STUNPort: u.Addr().Port, CertificateSHA256: fmt.Sprintf("%x", sha256.Sum256(ts.Certificate().Raw))}
	t.Run("quic", func(t *testing.T) { opt := p; opt.QUIC = true; testNode(t, opt) })
	t.Run("node", func(t *testing.T) { testNode(t, p) })
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ready := make(chan error, 1)
	go func() {
		c, e := p.Connect(t.Context(), provider.Attempt{Signal: a})
		if e == nil {
			defer c.Close()
			_, e = io.WriteString(c, "hello")
			if e == nil {
				_, e = io.ReadFull(c, make([]byte, 1))
			}
		}
		ready <- e
	}()
	c, e := p.Connect(t.Context(), provider.Attempt{Initiator: true, Signal: b})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var buf [5]byte
	if _, e = io.ReadFull(c, buf[:]); e != nil || string(buf[:]) != "hello" {
		t.Fatal(e)
	}
	c.Write([]byte{1})
	if e := <-ready; e != nil {
		t.Fatal(e)
	}
}
func testNode(t *testing.T, p tailcat.Provider) {
	srv := server.New()
	srv.DERP = net.JoinHostPort(p.Host, fmt.Sprint(p.Port))
	p.Host = ""
	p.Port = 0
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer srv.Close()
	config := q.Config{Server: ts.URL, Providers: []provider.Transport{p}, Selector: func(routes []provider.Route) int {
		if routes[1].Kind == provider.Hybrid {
			return 1
		}
		return 0
	}}
	host, e := q.Open(t.Context(), config)
	if e != nil {
		t.Fatal(e)
	}
	defer host.Close()
	client, e := q.Open(t.Context(), config)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	if host.Pair(t.Context(), client.ID()) != nil || client.Pair(t.Context(), host.ID()) != nil {
		t.Fatal("pairing failed")
	}
	l, e := host.Listen("example")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	select {
	case <-host.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("registration timeout")
	}
	first, e := client.Dial(t.Context(), host.ID(), "example")
	if e != nil {
		t.Fatal(e)
	}
	defer first.Close()
	deadline := time.Now().Add(7 * time.Second)
	for {
		route, ok := client.Stats(host.ID())
		if ok && route.Provider == "tailcat" && route.Protection == provider.Reused {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing hybrid path", route)
		}
		time.Sleep(10 * time.Millisecond)
	}
	c, e := client.Dial(t.Context(), host.ID(), "example")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(deadline)
	if _, e = c.Write([]byte("hey")); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 3)
	if _, e = io.ReadFull(c, buf); e != nil || string(buf) != "hey" {
		t.Fatal("echo failed", e)
	}
}
