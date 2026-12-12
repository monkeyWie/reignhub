package relay

import (
	"context"
	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/device"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchOnlineChecksGrantOnWake(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		s := New("")
		server := httptest.NewServer(s)
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		host, client := ID(), ID()
		var revoked atomic.Bool
		s.Authorize = func(token, id, role string) (string, bool) {
			if role == "host" {
				return host, token == host
			}
			return client, token == client && !revoked.Load()
		}
		done := make(chan error, 1)
		go func() {
			done <- device.WaitOnline(ctx, device.PresenceTarget{Service: server.URL, Host: host, Token: client})
		}()
		for {
			s.mu.Lock()
			ready := len(s.waiting[host]) == 1
			s.mu.Unlock()
			if ready {
				break
			}
			select {
			case err := <-done:
				t.Fatal("early completion", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
		revoked.Store(revoke)
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/p2p/v3/signal?role=host&id="+host, &websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer " + host}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = <-done; (err != nil) != revoke || ctx.Err() != nil {
			t.Fatal("unexpected wake", revoke, err)
		}
		ws.CloseNow()
		cancel()
		server.Close()
	}
}
