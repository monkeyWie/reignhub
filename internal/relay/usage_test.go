package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestControlSocketSharedAndFenced(t *testing.T) {
	public, key, _ := ed25519.GenerateKey(rand.Reader)
	var sockets atomic.Int32
	messages := make(chan controlMessage, 8)
	conns := make(chan *websocket.Conn, 3)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "ReignNode "), ".")
		if len(parts) != 4 {
			t.Error("missing proof")
			return
		}
		sig, _ := b64.DecodeString(parts[3])
		proof := "reign-relay-control-v1\nwss://" + r.Host + r.URL.Path + "\n" + strings.Join(parts[:3], "\n")
		if !ed25519.Verify(public, []byte(proof), sig) {
			t.Error("bad proof")
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		sockets.Add(1)
		conns <- c
		for {
			_, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var m controlMessage
			if json.Unmarshal(b, &m) != nil {
				return
			}
			messages <- m
			if m.Op == "acquire" {
				b, _ = json.Marshal(controlMessage{Op: "allow", Holder: m.Holder, Until: time.Now().Unix() + 600})
				if c.Write(r.Context(), websocket.MessageText, b) != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	pool := &controlPool{http: server.Client()}
	newSlot := func() (*relayAdmission, chan bool) {
		closed := make(chan bool, 1)
		return &relayAdmission{pool: pool, endpoint: "wss" + strings.TrimPrefix(server.URL, "https") + "/api/relay/control", signer: key, invite: Invitation{Host: ID(), Device: ID()}, close: func() { closed <- true }}, closed
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	a, ac := newSlot()
	b, bc := newSlot()
	if err := a.admit(ctx, []byte{2}); err != nil || sockets.Load() != 0 {
		t.Fatal("probe allocated a slot")
	}
	for _, x := range []*relayAdmission{a, b} {
		for range 4 {
			if err := x.admit(ctx, []byte{1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	c := <-conns
	revoke, _ := json.Marshal(controlMessage{Op: "revoke", Holder: a.holder})
	if err := c.Write(ctx, websocket.MessageText, revoke); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ac:
	case <-ctx.Done():
		t.Fatal("revocation ignored")
	}
	if a.admit(ctx, []byte{1}) == nil || b.admit(ctx, []byte{1}) != nil || sockets.Load() != 1 || len(messages) != 2 {
		t.Fatal("incorrect admission isolation")
	}
	c.CloseNow()
	select {
	case <-bc:
	case <-ctx.Done():
		t.Fatal("lost control did not fence holders")
	}
	d, _ := newSlot()
	if err := d.admit(ctx, []byte{1}); err != nil {
		t.Fatal(err)
	}
	d.release()
	for range 3 {
		<-messages
	}
	select {
	case m := <-messages:
		if m.Op != "release" {
			t.Fatal(m.Op)
		}
	case <-ctx.Done():
		t.Fatal("missing release")
	}
	(<-conns).CloseNow()
}
