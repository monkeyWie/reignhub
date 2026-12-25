// Package rendezvous defines the control records exchanged before a transparent
// byte tunnel. The relay never participates in the inner TLS handshake.
package rendezvous

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

var Encoding = base64.RawURLEncoding.Strict()

func Random() string { var b [32]byte; rand.Read(b[:]); return Encoding.EncodeToString(b[:]) }
func Valid(id string) bool {
	b, e := Encoding.DecodeString(id)
	return len(id) == 43 && e == nil && len(b) == 32
}

type Frame struct {
	Paths map[string]bool `json:"paths,omitempty"`
	DERP  string          `json:"derp,omitempty"`
	Op    string          `json:"op"`
	Host  string          `json:"host,omitempty"`
	ID    string          `json:"id,omitempty"`
	Token string          `json:"token,omitempty"`
	Proof string          `json:"proof,omitempty"`
}

func (f Frame) Message(challenge string) []byte {
	return []byte(strings.Join([]string{"qent/1", challenge, f.Op, f.Host, f.ID, f.Token}, "|"))
}
func (f Frame) Verify(challenge string) bool {
	pub, _ := Encoding.DecodeString(f.ID)
	sig, e := Encoding.DecodeString(f.Proof)
	return e == nil && Valid(f.Host) && Valid(f.ID) && ed25519.Verify(pub, f.Message(challenge), sig)
}
func Send(c net.Conn, f Frame) error {
	b, e := json.Marshal(f)
	if e != nil {
		return e
	}
	_, e = c.Write(append(b, '\n'))
	return e
}

// Never read past a control record into the next protocol.
func Read(c net.Conn) (Frame, error) {
	var f Frame
	var b [4096]byte
	for i := range b {
		if _, e := io.ReadFull(c, b[i:i+1]); e != nil {
			return f, e
		}
		if b[i] == '\n' {
			return f, json.Unmarshal(b[:i], &f)
		}
	}
	return f, errors.New("qent: oversized control record")
}

type Dialer func(context.Context, string, string) (net.Conn, error)

type listenKey struct{}

const WatchProtocol = "qent.watch"

func WebSocket(ctx context.Context, addr, host string) (net.Conn, error) {
	u, e := url.Parse(addr)
	if e != nil {
		return nil, e
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return nil, errors.New("qent: invalid signaling endpoint")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/qent/" + host
	opts := &websocket.DialOptions{}
	kind := websocket.MessageBinary
	if ctx.Value(listenKey{}) != nil {
		opts.Subprotocols = []string{WatchProtocol}
		kind = websocket.MessageText
	}
	ws, _, e := websocket.Dial(ctx, u.String(), opts)
	if e != nil {
		return nil, e
	}
	conn := websocket.NetConn(context.Background(), ws, kind)
	ws.SetReadLimit(65536)
	return conn, nil
}

type ServiceConn struct {
	net.Conn
	DERP string
}

func Open(ctx context.Context, dial Dialer, addr string, key crypto.Signer, f Frame) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if f.Op == "listen" {
		ctx = context.WithValue(ctx, listenKey{}, true)
	}
	c, err := dial(ctx, addr, f.Host)
	if err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done {
			c.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	h, err := Read(c)
	if err != nil {
		return nil, err
	}
	if h.Op != "challenge" || !Valid(h.Token) {
		return nil, errors.New("qent: bad challenge")
	}
	f.ID = Encoding.EncodeToString(key.Public().(ed25519.PublicKey))
	sig, err := key.Sign(rand.Reader, f.Message(h.Token), crypto.Hash(0))
	if err != nil {
		return nil, err
	}
	f.Proof = Encoding.EncodeToString(sig)
	if err = Send(c, f); err != nil {
		return nil, err
	}
	r, err := Read(c)
	if err != nil {
		return nil, err
	}
	if r.Op != "ok" {
		return nil, errors.New("qent: rendezvous rejected or offline")
	}
	if !stop() {
		return nil, ctx.Err()
	}
	done = true
	return &ServiceConn{c, h.DERP}, nil
}
