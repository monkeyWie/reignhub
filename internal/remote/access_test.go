package remote

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
)

func TestLocalKeyEnforcedOnDirectRPC(t *testing.T) {
	activeKey := strings.Repeat("ab", 32)
	w := &wire{
		key: activeKey,
		opts: Options{
			ResolveKey: func(device string) (string, bool) {
				if device == "controller" {
					return activeKey, true
				}
				return "", false
			},
		},
	}
	if err := w.authorize("host", "controller", control.Request{Method: "send", Provider: "codex-app"}); err != nil {
		t.Fatal(err)
	}
	if w.authorize("host", "attacker", control.Request{Method: "send"}) == nil {
		t.Fatal("unauthorized device passed local authorization")
	}
	activeKey = strings.Repeat("cd", 32)
	if w.authorize("host", "controller", control.Request{Method: "send"}) == nil {
		t.Fatal("rotated key allowed stale wire")
	}
}

func TestExpiredConnectionResponseClosesClientWithoutReplaying(t *testing.T) {
	token := strings.Repeat("r", 32)
	server := httptest.NewServer(relay.New(token))
	defer server.Close()
	pair := Pairing{Relay: "ws" + strings.TrimPrefix(server.URL, "http"), Host: relay.ID(), Key: strings.Repeat("ab", 32), RelayToken: token}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	d := &control.Dispatcher{Execute: func(req control.Request, _ func() control.Response) control.Response {
		calls.Add(1)
		response := authorizationFailure(req.ID, errConnectionAuthorization)
		return response
	}}
	monitor := NewHostStatus(pair.Relay)
	go RunHostObserved(ctx, pair, Options{RelayOnly: true}, d, monitor)
	waitFor(t, func() bool { return monitor.Snapshot().State == "connected" })
	c, err := Connect(ctx, pair, Options{RelayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	err = c.Call(ctx, control.Request{Method: "send", Provider: "fixture", Session: "fixture"}, nil)
	if err == nil || strings.Contains(err.Error(), "登录") || !strings.Contains(err.Error(), "续期") {
		t.Fatal("misleading expiry error", err)
	}
	waitFor(t, func() bool { return c.Path() == "Disconnected" })
	if calls.Load() != 1 {
		t.Fatal("command replayed", calls.Load())
	}
}
