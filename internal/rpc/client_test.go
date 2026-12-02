package rpc

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConcurrentDuplexAndDisconnect(t *testing.T) {
	approval := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		write := func(v any) { raw, _ := json.Marshal(v); _ = ws.Write(r.Context(), websocket.MessageText, raw) }
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var m Message
			_ = json.Unmarshal(raw, &m)
			if m.Method == "initialize" {
				write(map[string]any{"id": m.ID, "result": map[string]any{}})
			} else if m.Method == "initialized" {
				write(map[string]any{"id": "approval-1", "method": "item/commandExecution/requestApproval", "params": map[string]string{"command": "go test"}})
			} else if m.Method == "echo" {
				go func(id, params json.RawMessage) {
					time.Sleep(time.Millisecond)
					write(map[string]any{"id": id, "result": params})
				}(m.ID, m.Params)
			} else if m.Method == "disconnect" {
				return
			} else if string(m.ID) == `"approval-1"` {
				approval <- strings.Contains(string(m.Result), "accept")
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), func(m Message, reply func(context.Context, any) error) {
		if err := reply(ctx, map[string]string{"decision": "accept"}); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			var out struct{ N int }
			if err := c.Call(ctx, "echo", map[string]int{"n": n}, &out); err != nil {
				t.Error(err)
			} else if out.N != n {
				t.Error("response delivered to wrong caller")
			}
		}(i)
	}
	wg.Wait()
	select {
	case ok := <-approval:
		if !ok {
			t.Fatal("bad approval response")
		}
	case <-ctx.Done():
		t.Fatal("server request deadlocked")
	}
	if err = c.Call(ctx, "disconnect", nil, nil); err == nil {
		t.Fatal("disconnect did not fail pending call")
	}
}

func TestCancelDuringFramePreservesSharedWriter(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	c := &Client{ctx: t.Context(), writes: make(chan struct{}, 1)}
	writes := 0
	c.writeRaw = func(ctx context.Context, data []byte) error {
		writes++
		if writes == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
			}
		}
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.Notify(ctx, "reading", nil) }()
	<-started
	cancel()
	if err := c.Notify(ctx, "queued", nil); err != context.Canceled {
		t.Fatal("canceled queued request", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal("caller cancellation interrupted an active frame", err)
	}
	if err := c.Notify(t.Context(), "next", nil); err != nil || writes != 2 {
		t.Fatal("subsequent request lost or canceled request emitted", err, writes)
	}
}
