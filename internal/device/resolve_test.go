package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	qroute "github.com/monkeyWie/qent/route"
)

type readinessTransport struct {
	requests int
	ready    bool
}

func (tr *readinessTransport) RoundTrip(*http.Request) (*http.Response, error) {
	tr.requests++
	body := fmt.Sprintf(`{"ready":%t}`, tr.ready)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestAccountReadinessBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &readinessTransport{}
		pool := resolver{client: &http.Client{Transport: tr}}
		wait := func(ctx context.Context) error {
			return pool.waitAccountHost(ctx, "https://example.invalid", "", "fixture")
		}
		start := time.Now()
		err := wait(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 15*time.Second || tr.requests != 9 {
			t.Fatalf("pending: %v, elapsed=%s, requests=%d", err, time.Since(start), tr.requests)
		}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		if err = wait(ctx); !errors.Is(err, context.Canceled) || tr.requests != 10 {
			t.Fatalf("stopped: %v, requests=%d", err, tr.requests)
		}
		tr.ready = true
		start = time.Now()
		if err = wait(t.Context()); err != nil || time.Since(start) != 0 || tr.requests != 11 {
			t.Fatalf("ready: %v, elapsed=%s, requests=%d", err, time.Since(start), tr.requests)
		}
	})
}

func TestResolveRecoversWithoutInterruptingOtherHTTP2Streams(t *testing.T) {
	var requests atomic.Int32
	active := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		var input struct{ ConnectionID string }
		if req.ProtoMajor != 2 || req.URL.Path != "/p2p/v1/devices/resolve" || json.NewDecoder(req.Body).Decode(&input) != nil {
			t.Error("expected HTTP/2 resolve")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch input.ConnectionID {
		case "other":
			close(active)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		case "stall-secret":
			<-req.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(req.RemoteAddr)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool := resolver{newClient: func() *http.Client {
		return &http.Client{Transport: server.Client().Transport.(*http.Transport).Clone()}
	}}
	lookup := func(code string) (string, error) {
		var conn string
		err := pool.resolve(ctx, ResolveTimeout, server.URL, "", code, true, &conn)
		return conn, err
	}
	first, err := lookup("warm")
	if err != nil {
		t.Fatal(err)
	}
	other := make(chan error, 1)
	go func() {
		conn, err := lookup("other")
		if err == nil && conn != first {
			err = fmt.Errorf("concurrent query did not reuse the warm connection")
		}
		other <- err
	}()
	select {
	case <-active:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var detail string
	observed := qroute.WithProgress(ctx, func(p qroute.Progress) { detail = p.Detail })
	err = pool.resolve(observed, 200*time.Millisecond, server.URL, "token-secret", "stall-secret", true, nil)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(detail, "stage=wait-first-byte") ||
		!strings.Contains(detail, "reused=true") || strings.Contains(detail, "secret") {
		t.Fatalf("lookup timeout: %v, detail=%q", err, detail)
	}
	next, err := lookup("retry")
	if err != nil || next == first {
		t.Fatalf("expected a fresh connection, got %q, %v", next, err)
	}
	close(release)
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	if conn, err := lookup("healthy"); err != nil || conn != next {
		t.Fatalf("expected to reuse the new connection, got %q, %v", conn, err)
	}
	if n := requests.Load(); n != 5 {
		t.Fatalf("expected exactly one request per lookup, got %d", n)
	}
}

func TestResolveCallerCancellationPreservesPool(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if requests.Add(1) == 1 {
			close(started)
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	pool := resolver{newClient: server.Client}
	parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ctx, stop := context.WithCancel(parent)
	defer stop()
	go func() {
		select {
		case <-started:
			stop()
		case <-ctx.Done():
		}
	}()
	err := pool.resolve(ctx, ResolveTimeout, server.URL, "", "cancel", false, nil)
	if !errors.Is(err, context.Canceled) || pool.client == nil || requests.Load() != 1 {
		t.Fatalf("cancel: %v, requests=%d", err, requests.Load())
	}
	short, end := context.WithTimeout(parent, 100*time.Millisecond)
	defer end()
	err = pool.resolve(short, ResolveTimeout, server.URL, "", "short", false, nil)
	if !errors.Is(err, context.DeadlineExceeded) || pool.client == nil || requests.Load() != 2 {
		t.Fatalf("parent deadline: %v, requests=%d", err, requests.Load())
	}
}
