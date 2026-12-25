//go:build !js

package device

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestAccountWatchReconcilesWelcomeChangesAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/account/device-watch" {
			t.Errorf("unexpected watch path")
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"reign.p2p.v1"}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for _, msg := range []string{"ready", "reign:pong", "changed", "online:0123456789abcdef0123456789abcdef"} {
			if ws.Write(r.Context(), websocket.MessageText, []byte(msg)) != nil {
				return
			}
		}
		_, _, _ = ws.Read(r.Context())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events := make(chan string, 8)
	finished := make(chan error, 1)
	go func() {
		_, err := AccountAction(WithAccountChange(ctx, func(event string) { events <- event }), server.URL, "fixture", "watch", AccountRequest{})
		finished <- err
	}()
	for _, want := range []string{"ready", "changed", "online:0123456789abcdef0123456789abcdef"} {
		select {
		case event := <-events:
			if event != want {
				t.Fatalf("got %q want %q", event, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("watch did not cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("socket leaked after cancellation")
	}
}
