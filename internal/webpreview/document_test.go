package webpreview

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestLocalDocumentHandoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const page = "<title>Preview</title>"
	address, err := OpenDocument(ctx, page)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: time.Second}
	read := func(address, host string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode, string(b)
	}
	if status, html := read(address, ""); status != 200 || html != page {
		t.Fatal("preview unavailable")
	}
	u, _ := url.Parse(address)
	if status, _ := read(u.Scheme+"://"+u.Host+"/", ""); status != 404 {
		t.Fatal("unscoped request accepted")
	}
	if status, _ := read(address, "another.test"); status != 404 {
		t.Fatal("unexpected host accepted")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r, err := client.Get(address)
		if err != nil {
			return
		}
		r.Body.Close()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("preview survived application shutdown")
}
