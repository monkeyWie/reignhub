//go:build !js

// Package tunnel carries bounded streams on a previously admitted packet link.
// Only DERP bootstrap and relayed traffic flow here. Direct UDP bypasses it.
package tunnel

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/monkeyWie/qent/packet"
)

const Record byte = 5
const Hello byte = 0
const Data byte = 1

type Pipe struct {
	*yamux.Session
	input net.Conn
}

type stream struct {
	net.Conn
	ctx  context.Context
	link *packet.Link
}

func (s stream) Write(b []byte) (int, error) {
	written := 0
	for len(b) > 0 {
		n := min(len(b), 16<<10)
		if err := s.link.Send(s.ctx, 0, append([]byte{Record, Data}, b[:n]...)); err != nil {
			return written, err
		}
		written += n
		b = b[n:]
	}
	return written, nil
}
func New(ctx context.Context, l *packet.Link, server bool) (*Pipe, error) {
	r, w := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.AcceptBacklog = 4
	cfg.EnableKeepAlive = false
	cfg.StreamOpenTimeout = 8 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	open := yamux.Client
	if server {
		open = yamux.Server
	}
	session, err := open(stream{r, ctx, l}, cfg)
	if err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	return &Pipe{session, w}, nil
}

func (p *Pipe) Feed(b []byte) error {
	if len(b) == 0 || len(b) > 16<<10 {
		return io.ErrUnexpectedEOF
	}
	p.input.SetWriteDeadline(time.Now().Add(8 * time.Second))
	_, err := p.input.Write(b)
	return err
}

func (p *Pipe) Close() error { p.input.Close(); return p.Session.Close() }

// Loopback exposes only the pinned TLS endpoint through this session. The
// tunnel cannot carry arbitrary destinations.
func (p *Pipe) Loopback(ctx context.Context) (net.Listener, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		defer listener.Close()
		slots := make(chan struct{}, 4)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			default:
				c.Close()
				continue
			}
			go func() {
				defer func() { <-slots }()
				defer c.Close()
				upstream, err := p.Open()
				if err != nil {
					return
				}
				defer upstream.Close()
				stop := context.AfterFunc(ctx, func() { c.Close(); upstream.Close() })
				defer stop()
				var wg sync.WaitGroup
				wg.Go(func() { io.Copy(upstream, c); upstream.Close() })
				io.Copy(c, upstream)
				c.Close()
				wg.Wait()
			}()
		}
	}()
	return listener, nil
}
