package webpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type Call func(context.Context, string, Request) (Response, error)

type Mapping struct {
	Origin    string
	upstream  string
	call      Call
	listeners []net.Listener
	server    *http.Server
	cancel    context.CancelFunc
}

// Listen allocates a controller loopback endpoint for one published origin.
func Listen(parent context.Context, source *url.URL, localPort, storageScope string, call Call) (*Mapping, error) {
	port := localPort
	if port == "" {
		port = source.Port()
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("无效的本机端口")
	}
	listeners, err := listenLoopback(port)
	if err != nil && localPort == "" {
		for range 4 {
			listeners, err = listenLoopback("0")
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		return nil, errors.New("本机端口不可用")
	}
	ctx, cancel := context.WithCancel(parent)
	listener := listeners[0]
	port = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	authority := listener.Addr().String()
	if storageScope != "" {
		// Web storage is keyed by origin. Two devices can serve different
		// applications on the same forwarded port, even on successive visits.
		sum := sha256.Sum256([]byte(storageScope + "\x00" + Origin(source)))
		name := hex.EncodeToString(sum[:16]) + ".localhost"
		authority = net.JoinHostPort(name, port)
	}
	authority = strings.TrimSuffix(authority, ":80")
	m := &Mapping{Origin: "http://" + authority, upstream: Origin(source), call: call, listeners: listeners, cancel: cancel}
	// Cookie domains span ports. Only forward upstream cookies belonging to this mapping.
	cookiePrefix := "rh_" + token() + "_"
	hosts := map[string]bool{authority: true}
	for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
		hosts[strings.TrimSuffix(net.JoinHostPort(name, port), ":80")] = true
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = source.Scheme, source.Host
			// The RPC dials the host in Out.URL. Keep the validated local Host
			// available to ModifyResponse for redirects and absolute resources.
			r.Out.Host = r.In.Host
			// Request a representation we can translate for HTML, scripts and
			// styles. Media, range requests and upgrades keep their negotiation.
			switch r.In.Header.Get("Sec-Fetch-Dest") {
			case "audio", "video", "font":
			default:
				if r.In.Header.Get("Range") == "" && r.In.Header.Get("Upgrade") == "" {
					r.Out.Header.Set("Accept-Encoding", "identity")
				}
			}
			// Loopback sites on different ports share a browser cookie domain.
			// Only cookies issued by this mapping may reach this service.
			r.Out.Header.Del("Cookie")
			for _, cookie := range r.In.Cookies() {
				if name, ok := strings.CutPrefix(cookie.Name, cookiePrefix); ok {
					r.Out.AddCookie(&http.Cookie{Name: name, Value: cookie.Value})
				}
			}
		},
		Transport: roundTripper{call: call},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Set("Cache-Control", "no-store")
			resp.Header.Del("Clear-Site-Data")
			cs := resp.Cookies()
			resp.Header.Del("Set-Cookie")
			for _, c := range cs {
				c.Name = cookiePrefix + c.Name
				c.Domain = ""
				resp.Header.Add("Set-Cookie", c.String())
			}
			localHost := strings.TrimSuffix(resp.Request.Host, ":80")
			if location, err := resp.Location(); err == nil {
				if local, err := Parse(location.String()); err == nil && Origin(local) == Origin(source) {
					local.Scheme, local.Host = "http", localHost
					resp.Header.Set("Location", local.String())
				}
			}
			rewriteResourceURLs(resp, source, "http://"+localHost)
			return nil
		}, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "网页服务已断开，请检查被控设备上的服务后刷新。", http.StatusBadGateway)
		},
	}
	m.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 64 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !hosts[strings.TrimSuffix(r.Host, ":80")] || r.URL.IsAbs() || r.Method == "CONNECT" || strings.EqualFold(r.Header.Get("Service-Worker"), "script") {
				http.Error(w, "Invalid preview target", http.StatusForbidden)
				return
			}
			// Allow entering the address from another site, while keeping that
			// site's scripts and forms from acting as a local client.
			navigation := r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
			site, origin := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
			if !navigation && (site == "cross-site" || site == "same-site" || origin != "" && origin != "http://"+strings.TrimSuffix(r.Host, ":80")) {
				http.Error(w, "Invalid preview origin", http.StatusForbidden)
				return
			}
			proxy.ServeHTTP(w, r)
		})}
	context.AfterFunc(ctx, m.stop)
	for _, l := range listeners {
		go m.server.Serve(l)
	}
	return m, nil
}

// Browsers resolve localhost to either loopback family. Reserve the same
// port on both before publishing the URL so it always identifies this mapping.
func listenLoopback(port string) ([]net.Listener, error) {
	v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	port = strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
	if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) {
		return []net.Listener{v4}, nil
	}
	if err != nil {
		v4.Close()
		return nil, err
	}
	return []net.Listener{v4, v6}, nil
}

// URL preserves the service route on the mapping's stable local origin.
func (m *Mapping) URL(u *url.URL) *url.URL {
	to := *u
	to.Scheme = "http"
	to.Host = strings.TrimPrefix(m.Origin, "http://")
	return &to
}

func (m *Mapping) Port() string { return strconv.Itoa(m.listeners[0].Addr().(*net.TCPAddr).Port) }

// Probe checks the owning device, not the controller's live loopback listener.
// Any HTTP response proves reachability, including 404 and 405. Never replay
// a page route, its query, or browser cookies during this check.
func (m *Mapping) Probe(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, m.upstream+"/", nil)
	if err != nil {
		return err
	}
	resp, err := (roundTripper{call: m.call}).RoundTrip(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (m *Mapping) stop() {
	// Serve may not have registered its listener yet when a mapping is
	// immediately closed and the controller reuses its chosen local port.
	for _, l := range m.listeners {
		l.Close()
	}
	m.server.Close()
}

func (m *Mapping) Close() {
	m.cancel()
	m.stop()
}

type roundTripper struct{ call Call }

func (t roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	var data []byte
	if r.Body != nil {
		defer r.Body.Close()
		var err error
		data, err = io.ReadAll(io.LimitReader(r.Body, maxUpload+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxUpload {
			return nil, errors.New("网页请求体超过 512 KiB")
		}
	}
	v, err := t.call(r.Context(), "preview.request", Request{URL: r.URL.String(), Method: r.Method, Header: r.Header, Data: data})
	if err != nil {
		return nil, err
	}
	if v.ID == "" || v.Status < 100 || v.Status > 599 {
		return nil, errors.New("无效的预览响应")
	}
	if v.Header == nil {
		v.Header = make(http.Header)
	}
	ctx, cancel := context.WithCancel(r.Context())
	body := &remoteBody{id: v.ID, ctx: ctx, cancel: cancel, call: t.call}
	return &http.Response{StatusCode: v.Status, Header: v.Header, Body: body, Request: r, ContentLength: -1}, nil
}

type remoteBody struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	call   Call
	buf    []byte
	end    atomic.Bool
	once   sync.Once
}

func (b *remoteBody) Read(p []byte) (int, error) {
	for len(b.buf) == 0 {
		if b.end.Load() {
			return 0, io.EOF
		}
		v, err := b.call(b.ctx, "preview.read", Request{ID: b.id})
		if err != nil {
			return 0, err
		}
		b.buf = v.Data
		b.end.Store(v.End)
	}
	n := copy(p, b.buf)
	b.buf = b.buf[n:]
	return n, nil
}
func (b *remoteBody) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(len(p), chunkSize)
		if _, err := b.call(b.ctx, "preview.write", Request{ID: b.id, Data: p[:n]}); err != nil {
			return total, err
		}
		p = p[n:]
		total += n
	}
	return total, nil
}
func (b *remoteBody) Close() error {
	b.once.Do(func() {
		b.cancel()
		if b.end.Load() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.call(ctx, "preview.close", Request{ID: b.id})
	})
	return nil
}
