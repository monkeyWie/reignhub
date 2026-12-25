package server

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"time"

	"github.com/monkeyWie/qent/internal/qstream"
	q "github.com/quic-go/quic-go"
)

func config(cfg *tls.Config) *tls.Config {
	tc := cfg.Clone()
	tc.NextProtos = []string{"qent-relay"}
	tc.MinVersion = tls.VersionTLS13
	return tc
}

// ServeTLS takes ownership of the listener. Close the server to drain active legs.
func (s *Server) ServeTLS(ctx context.Context, l net.Listener, tc *tls.Config) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	listener := tls.NewListener(l, config(tc))
	defer listener.Close()
	for {
		c, e := listener.Accept()
		if e != nil {
			return e
		}
		go s.serve(c, "")
	}
}
func (s *Server) ServeQUIC(ctx context.Context, pc net.PacketConn, tc *tls.Config) error {
	l, e := q.Listen(pc, config(tc), qstream.Config())
	if e != nil {
		return e
	}
	defer l.Close()
	slots := make(chan struct{}, 256)
	for {
		c, e := l.Accept(ctx)
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			c.CloseWithError(1, "busy")
			continue
		}
		go func() {
			defer func() { <-slots }()
			wait, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			stream, e := qstream.Open(wait, c, false, nil)
			if e != nil {
				return
			}
			stream.SetReadDeadline(time.Now().Add(5 * time.Second))
			var b [1]byte
			if _, e = io.ReadFull(stream, b[:]); e != nil || b[0] != 1 {
				stream.Close()
				return
			}
			s.serve(stream, "")
		}()
	}
}
