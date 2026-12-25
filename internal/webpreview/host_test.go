package webpreview

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"testing/iotest"
	"time"
)

func TestMappedResourceURLsAcrossReadBoundaries(t *testing.T) {
	u, _ := Parse("http://localhost:5173")
	const mapped = "http://fixture.localhost:58123"
	const css = `url('http://localhost:5173/art/icon.png?v=1#map') url(http://localhost:51730/other.png)`
	const want = `url('http://fixture.localhost:58123/art/icon.png?v=1#map') url(http://localhost:51730/other.png)`
	for _, tc := range []struct{ kind, want string }{
		{"text/javascript; charset=utf-8", want}, {"text/css", want}, {"image/png", css},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {tc.kind}, "Content-Length": {strconv.Itoa(len(css))}},
				Body: io.NopCloser(iotest.OneByteReader(bytes.NewReader([]byte(css))))}
			rewriteResourceURLs(resp, u, mapped)
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || string(b) != tc.want || (resp.Header.Get("Content-Length") == "") != (tc.want != css) {
				t.Fatalf("unexpected resource representation %q, err %v", b, err)
			}
		})
	}
}

func TestMappingProbeUsesOnlyOriginAndReleasesStream(t *testing.T) {
	u, err := Parse("http://localhost:5173/start?tab=1#part")
	if err != nil {
		t.Fatal(err)
	}
	requests, closed := 0, 0
	m, err := Listen(t.Context(), u, "", "device", func(ctx context.Context, method string, r Request) (Response, error) {
		switch method {
		case "preview.request":
			if r.Method != http.MethodHead || r.URL != "http://localhost:5173/" || len(r.Header) != 0 || len(r.Data) != 0 {
				t.Fatal("probe included page data")
			}
			requests++
			if ctx.Err() != nil {
				return Response{}, ctx.Err()
			}
			return Response{ID: "probe", Status: http.StatusNotFound}, nil
		case "preview.close":
			if r.ID != "probe" {
				t.Fatal("closed a different stream")
			}
			closed++
		default:
			t.Fatalf("unexpected probe operation %s", method)
		}
		return Response{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Probe(t.Context()); err != nil || requests != 1 || closed != 1 {
		t.Fatalf("probe error %v, requests %d, closed %d", err, requests, closed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.Probe(ctx); err != context.Canceled || closed != 1 {
		t.Fatalf("canceled probe error %v, closed %d", err, closed)
	}
}

func TestScopedMappingAvoidsPortInUseOnIPv6(t *testing.T) {
	other, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	defer other.Close()
	port := strconv.Itoa(other.Addr().(*net.TCPAddr).Port)
	u, _ := Parse("http://localhost:" + port)
	if m, err := Listen(t.Context(), u, port, "device", nil); err == nil {
		m.Close()
		t.Fatal("claimed a port belonging to a different service on IPv6")
	}
	m, err := Listen(t.Context(), u, "", "device", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Port() == port {
		t.Fatal("automatic mapping did not choose an available port")
	}
}

func TestScopedMappingServesNumericLoopbackDirectly(t *testing.T) {
	var source string
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, source+"/game", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/css")
		io.WriteString(w, "url("+source+"/sprites.png)")
	}))
	defer fixture.Close()
	source = fixture.URL
	u, _ := Parse(source)
	h := NewHost(t.Context())
	m, err := Listen(t.Context(), u, "", "device", func(ctx context.Context, method string, r Request) (Response, error) {
		return h.Call(ctx, "fixture", method, r, true)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	local := "http://127.0.0.1:" + m.Port()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(local + "/start")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || resp.Request.URL.String() != local+"/game" || string(b) != "url("+local+"/sprites.png)" || len(resp.Cookies()) > 0 {
		t.Fatal("numeric address did not preserve its origin across redirects and assets")
	}
}

func TestShareScopeAndRevocation(t *testing.T) {
	closed := make(chan struct{})
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(closed)
		io.WriteString(w, "ready")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer service.Close()
	h := NewHost(t.Context())
	defer h.CloseStreams()
	req := Request{URL: service.URL, Method: "GET"}
	if _, err := h.Call(t.Context(), "one", "preview.request", req, false); err == nil {
		t.Fatal("unshared origin accepted")
	}
	if err := h.Share(service.URL, true); err != nil {
		t.Fatal(err)
	}
	res, err := h.Call(t.Context(), "one", "preview.request", req, false)
	if err != nil {
		t.Fatal(err)
	}
	p := Request{ID: res.ID}
	if _, err = h.Call(t.Context(), "another", "preview.read", p, false); err == nil {
		t.Fatal("another controller read the stream")
	}
	p.Data = []byte("invalid")
	if _, err = h.Call(t.Context(), "one", "preview.write", p, false); err == nil {
		t.Fatal("ordinary HTTP response became writable")
	}
	if err = h.Share(service.URL, false); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Call(t.Context(), "one", "preview.read", p, false); err == nil {
		t.Fatal("revoked stream was readable")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("unsharing did not close the upstream request")
	}
}

func TestLoopbackOnly(t *testing.T) {
	for _, raw := range []string{"http://example.org:5173", "http://127.0.0.1.example.org", "http://localhost@external.invalid", "http://example.invalid@localhost:80", "http://[::ffff:127.0.0.1]:80", "file:///app", "localhost:0", "localhost:65536", "http://localhost:/", "ftp://localhost:21"} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, raw := range []string{"localhost:80/?next=https://example.org", "http://[::1]/path#section", "https://localhost", "127.0.0.1:65535"} {
		if _, err := Parse(raw); err != nil {
			t.Errorf("rejected %q: %v", raw, err)
		}
	}
}

func TestPreviewStaticAssetReadBoundaries(t *testing.T) {
	payload := bytes.Repeat([]byte("game asset"), 2*assetChunkSize/10+3)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.Write(payload)
	}))
	defer service.Close()
	host := NewHost(t.Context())
	result, err := host.Call(t.Context(), "controller", "preview.request", Request{URL: service.URL, Method: "GET"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(payload); {
		part, err := host.Call(t.Context(), "controller", "preview.read", Request{ID: result.ID}, true)
		if err != nil {
			t.Fatal(err)
		}
		next := min(len(payload), offset+assetChunkSize)
		if !bytes.Equal(part.Data, payload[offset:next]) || part.End != (next == len(payload)) {
			t.Fatalf("incorrect static asset chunk at offset %d", offset)
		}
		offset = next
	}
}

func TestPreviewStorageScopeOnPortReuse(t *testing.T) {
	source, _ := Parse("http://localhost:5173")
	port := ""
	origin := func(device string, source *url.URL) string {
		t.Helper()
		m, err := Listen(t.Context(), source, port, device, func(context.Context, string, Request) (Response, error) {
			t.Fatal("unexpected upstream request")
			return Response{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		port = m.Port()
		return m.Origin
	}
	first := origin("device-one", source)
	if first != origin("device-one", source) || first == origin("device-two", source) {
		t.Fatal("storage origin must be stable for each device")
	}
	other, _ := Parse("http://localhost:5174")
	if first == origin("device-one", other) {
		t.Fatal("services share a storage origin")
	}
}
