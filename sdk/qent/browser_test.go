//go:build !js && !qent_minimal

package qent_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/server"
)

func TestBrowser(t *testing.T) {
	browser := os.Getenv("QENT_CHROME")
	if browser == "" {
		t.Skip("set QENT_CHROME to test browser")
	}
	tmp := t.TempDir()
	bundle := filepath.Join(tmp, "index.js")
	cmd := exec.CommandContext(t.Context(), "../../node_modules/.bin/esbuild", "internal/browsercheck/fixture.ts", "--bundle", "--format=esm", "--outfile="+bundle)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	relay := server.New()
	defer relay.Close()
	mux := http.NewServeMux()
	mux.Handle("/qent/", relay)
	ts := httptest.NewUnstartedServer(mux)
	if port := os.Getenv("QENT_BROWSER_PORT"); port != "" {
		ts.Listener.Close()
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatal(err)
		}
		ts.Listener = l
	}
	ts.Start()
	defer ts.Close()
	endpoint := os.Getenv("QENT_BROWSER_SERVER")
	if endpoint == "" {
		endpoint = ts.URL
	}
	h := open(t, q.Config{Server: endpoint})
	echo(t, h)
	reports := make(chan string, 8)
	mux.HandleFunc("/report", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
		reports <- string(b)
	})
	mux.HandleFunc("/pair", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Origin") != ts.URL || h.Pair(ctx, r.URL.Query().Get("id")) != nil {
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, h.ID())
	})
	mux.HandleFunc("/index.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, bundle) })
	mux.HandleFunc("/endpoint", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, endpoint) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src 'self'")
		fmt.Fprint(w, `<!doctype html><script type="module" src="/index.js"></script>`)
	})
	chrome := exec.CommandContext(ctx, browser, "--headless", "--no-first-run", "--disable-background-networking", "--disable-default-apps", "--user-data-dir="+filepath.Join(tmp, "profile"), ts.URL)
	if e := chrome.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		cancel()
		chrome.Wait()
		// A Chrome helper can still be finishing its last profile write.
		profile := filepath.Join(tmp, "profile")
		for range 20 {
			if os.RemoveAll(profile) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case msg := <-reports:
			t.Log(msg)
			switch msg {
			case "ok":
				return
			case "relay", "direct", "auto":
			default:
				t.Fatal(msg)
			}
		}
	}
}
