package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/internal/connectivity"
)

const ResolveTimeout = 8 * time.Second

var directory = resolver{newClient: connectivity.NewServiceHTTPClient}

type resolver struct {
	mu        sync.Mutex
	client    *http.Client
	newClient func() *http.Client
}

func Resolve(ctx context.Context, service, token, code string, accountAccess bool, out any) error {
	return directory.resolve(ctx, ResolveTimeout, service, token, code, accountAccess, out)
}

func (r *resolver) acquire() *http.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		r.client = r.newClient()
	}
	return r.client
}

func (r *resolver) retire(client *http.Client) {
	// A busy HTTP/2 connection can survive CloseIdleConnections. Detach
	// its pool for the next attempt without interrupting other streams.
	r.mu.Lock()
	if r.client == client {
		r.client = nil
	}
	r.mu.Unlock()
	client.CloseIdleConnections()
}

func (r *resolver) resolve(ctx context.Context, budget time.Duration, service, token, code string, accountAccess bool, out any) error {
	client := r.acquire()
	start := time.Now()
	call, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var trace lookupTrace
	call = httptrace.WithClientTrace(call, trace.hooks())
	err := post(call, client, service, token, "/p2p/v1/devices/resolve", map[string]any{
		"connectionId": code, "accountAccess": accountAccess,
	}, out)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if errors.Is(call.Err(), context.DeadlineExceeded) {
		r.retire(client)
	}
	qroute.Note(ctx, "resolve-http", "resolve-http", "设备查询未完成", trace.detail(time.Since(start)), "warning")
	return err
}

type lookupTrace struct {
	mu     sync.Mutex
	step   int
	reused bool
}

func (t *lookupTrace) hooks() *httptrace.ClientTrace {
	// Concurrent IPv4 and IPv6 attempts may report earlier stages late.
	advance := func(step int) {
		t.mu.Lock()
		t.step = max(t.step, step)
		t.mu.Unlock()
	}
	return &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { advance(1) },
		ConnectStart:      func(string, string) { advance(2) },
		TLSHandshakeStart: func() { advance(3) },
		GotConn: func(c httptrace.GotConnInfo) {
			t.mu.Lock()
			t.step, t.reused = 4, c.Reused
			t.mu.Unlock()
		},
		WroteRequest: func(w httptrace.WroteRequestInfo) {
			if w.Err == nil {
				advance(5)
			}
		},
		GotFirstResponseByte: func() { advance(6) },
	}
}

func (t *lookupTrace) detail(elapsed time.Duration) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	stage := [...]string{"HTTP", "DNS", "TCP", "TLS", "write", "wait-first-byte", "response"}[t.step]
	detail := fmt.Sprintf("stage=%s elapsed=%s", stage, elapsed.Round(time.Millisecond))
	if t.step >= 4 {
		detail += fmt.Sprintf(" reused=%t", t.reused)
	}
	return detail
}
