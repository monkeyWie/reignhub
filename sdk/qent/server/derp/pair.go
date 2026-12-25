//go:build !js

package derp

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"github.com/hashicorp/yamux"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/monkeyWie/qent/packet"
	"github.com/monkeyWie/qent/packet/tunnel"
)

// Pair isolates one authorized meeting. Its TLS server has no public listener.
// Each of the two legs may open exactly one multiplexed transport.
type Pair struct {
	mu      sync.Mutex
	handler *Handler
	config  *tls.Config
	pin     [32]byte
	legs    map[*packet.Link]*tunnel.Pipe
}

func (p *Pair) Handle(ctx context.Context, link *packet.Link, b []byte) error {
	if len(b) < 2 || b[0] != tunnel.Record {
		return errors.New("invalid DERP record")
	}
	if b[1] == tunnel.Data {
		p.mu.Lock()
		pipe := p.legs[link]
		p.mu.Unlock()
		if pipe == nil {
			return errors.New("DERP not admitted")
		}
		return pipe.Feed(b[2:])
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(b) != 2 || b[1] != tunnel.Hello || p.legs[link] != nil || len(p.legs) >= 2 {
		return errors.New("invalid DERP handshake")
	}
	if p.handler == nil {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		cfg, err := packet.ServerTLS(key)
		if err != nil {
			return err
		}
		cfg.NextProtos = []string{"http/1.1"}
		p.pin = sha256.Sum256(cfg.Certificates[0].Certificate[0])
		p.config = cfg
		p.legs = make(map[*packet.Link]*tunnel.Pipe)
		p.handler = New()
	}
	pipe, err := tunnel.New(ctx, link, true)
	if err != nil {
		return err
	}
	p.legs[link] = pipe
	server := &http.Server{Handler: p.handler, ReadHeaderTimeout: 8 * time.Second, MaxHeaderBytes: 16 << 10}
	listener := tls.NewListener(deadlineListener{pipe}, p.config)
	go func() { _ = server.Serve(listener) }()
	return link.Send(ctx, 0, append([]byte{tunnel.Record, tunnel.Hello}, p.pin[:]...))
}

// Close runs after both read loops exit.
func (p *Pair) Close() {
	for _, l := range p.legs {
		l.Close()
	}
	if p.handler != nil {
		p.handler.Close()
	}
}

// HTTP hijacking interrupts a pending TLS read with a past deadline. Normalize
// the multiplexer's permanent timeout to the temporary net.Conn deadline error.
type deadlineListener struct{ net.Listener }

func (l deadlineListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return deadlineConn{c}, nil
}

type deadlineConn struct{ net.Conn }

func (c deadlineConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if errors.Is(err, yamux.ErrTimeout) {
		err = os.ErrDeadlineExceeded
	}
	return n, err
}
