package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/webpreview"
)

func TestDeviceWebPreviewOverPairedRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	payload := strings.Repeat("project asset", 16000)
	eventClosed := make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hmr":
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer c.CloseNow()
			kind, b, err := c.Read(r.Context())
			if err == nil {
				c.Write(r.Context(), kind, b)
			}
		case "/events":
			defer close(eventClosed)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: ready\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/page":
			if r.URL.Query().Get("q") != "selected" {
				t.Error("query lost")
			}
			if strings.Contains(r.Header.Get("Cookie"), "rh_") {
				t.Error("mapping credentials reached service")
			}
			io.WriteString(w, payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	token := strings.Repeat("fixture", 6)
	service := relay.New(token)
	defer service.Close()
	service.Authorize = func(credential, host, role string) (string, bool) { return "preview-fixture", credential == token }
	server := httptest.NewServer(service)
	defer server.Close()
	pair := Pairing{Relay: "ws" + strings.TrimPrefix(server.URL, "http"), Host: relay.ID(), Key: strings.Repeat("cd", 32), RelayToken: token}
	h := webpreview.NewHost(ctx)
	defer h.CloseStreams()
	d := &control.Dispatcher{Preview: h, RemotePreviewAllowed: func() bool { return true }}
	opts := Options{RelayOnly: true}
	monitor := NewHostStatus(pair.Relay)
	go serveHostObserved(ctx, pair, opts, d, monitor)
	waitFor(t, func() bool { return monitor.Snapshot().State == "connected" })
	peer, err := Connect(ctx, pair, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !peer.HostFeatures().WebPreview {
		t.Fatal("missing preview negotiation")
	}
	call := func(ctx context.Context, method string, p webpreview.Request) (webpreview.Response, error) {
		b, _ := json.Marshal(p)
		var resp webpreview.Response
		err := peer.Call(ctx, control.Request{Method: method, Params: b}, &resp)
		return resp, err
	}
	u, _ := webpreview.Parse(fixture.URL + "/page?q=selected#fragment")
	m, err := webpreview.Listen(ctx, u, "", "", call)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Origin == fixture.URL {
		t.Fatal("port collision")
	}
	client := &http.Client{Timeout: 8 * time.Second}
	response, err := client.Get(m.URL(u).String())
	if err != nil {
		t.Fatal(err)
	}
	contents, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || len(response.Cookies()) != 0 || string(contents) != payload || response.Request.URL.Fragment != "fragment" {
		t.Fatalf("page response %d, bytes %d, err %v", response.StatusCode, len(contents), err)
	}
	response, err = client.Get(m.Origin + "/events")
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, len("data: ready\n\n"))
	_, err = io.ReadFull(response.Body, data)
	response.Body.Close()
	if err != nil || string(data) != "data: ready\n\n" {
		t.Fatal("SSE flush", err)
	}
	select {
	case <-eventClosed:
	case <-time.After(4 * time.Second):
		t.Fatal("leaving the event stream did not cancel the upstream request")
	}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(m.Origin, "http")+"/hmr", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Origin": []string{m.Origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err = c.Write(ctx, websocket.MessageText, []byte("reload")); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil || string(b) != "reload" {
		t.Fatal("websocket", err, string(b))
	}
}
