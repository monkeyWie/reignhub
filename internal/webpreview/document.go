package webpreview

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

// OpenDocument hands an in-memory HTML preview to the local system browser.
// The random URL serves only this document and expires with the app or timer.
func OpenDocument(parent context.Context, page string) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host, path := listener.Addr().String(), "/"+token()
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.URL.Path != path || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, page)
		}
	})}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	go func() { defer cancel(); defer stop(); _ = server.Serve(listener) }()
	return "http://" + host + path, nil
}
