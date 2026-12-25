//go:build !js && !qent_minimal

package qent_test

import (
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/qenttest"
)

func TestDirect(t *testing.T) {
	for _, p := range q.DefaultTransports() {
		if p.Features().Kind != provider.Direct {
			continue
		}
		t.Run(p.Features().ID, func(t *testing.T) {
			run(t, q.Config{Server: control(t), Mode: q.DirectOnly, Providers: []provider.Transport{p}})
		})
	}
}
func TestContracts(t *testing.T) {
	for _, p := range q.DefaultTransports() {
		if p.Features().Kind != provider.Direct {
			continue
		}
		t.Run(p.Features().ID, func(t *testing.T) {
			qenttest.Transport(t, func() provider.Transport { return p })
		})
	}
}

func TestAutomaticRace(t *testing.T) {
	cfg := q.Config{Server: control(t)}
	h, c := open(t, cfg), open(t, cfg)
	echo(t, h)
	pair(t, h, c)
	ch, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer ch.Close()
	exchange(t, ch)
	until := time.Now().Add(4 * time.Second)
	for {
		route, ok := c.Stats(h.ID())
		if ok && route.Kind == provider.Direct {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no direct upgrade", route)
		}
		time.Sleep(time.Millisecond * 15)
	}
	next, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	exchange(t, next)
	route, ok := c.Stats(h.ID())
	if !ok || route.Latency <= 0 || route.Kind != provider.Direct {
		t.Fatal(route)
	}
	actual := next.(*q.Conn).Route()
	if actual.Sent < 65536 || actual.Received < 65536 {
		t.Fatal(actual)
	}
	c.Refresh(h.ID())
	exchange(t, next)
	again, e := c.Dial(t.Context(), h.ID(), "echo")
	if e != nil {
		t.Fatal(e)
	}
	defer again.Close()
	exchange(t, again)
}

func TestDefaults(t *testing.T) {
	expected := map[string]string{"tailcat": "udp", "tcp": "tcp", "webrtc": "webrtc"}
	for _, p := range q.DefaultTransports() {
		f := p.Features()
		if expected[f.ID] != f.Protocol || f.Protocol == "" {
			t.Fatal(f)
		}
		delete(expected, f.ID)
	}
	if len(expected) > 0 {
		t.Fatal(expected)
	}
}
