package qstream

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

type stream struct {
	*quic.Stream
	c       *quic.Conn
	once    sync.Once
	cleanup func()
}

func (s *stream) LocalAddr() net.Addr  { return s.c.LocalAddr() }
func (s *stream) RemoteAddr() net.Addr { return s.c.RemoteAddr() }
func (s *stream) Close() error {
	s.once.Do(func() {
		s.c.CloseWithError(0, "")
		if s.cleanup != nil {
			s.cleanup()
		}
	})
	return nil
}
func Open(ctx context.Context, c *quic.Conn, client bool, cleanup func()) (net.Conn, error) {
	f := c.AcceptStream
	if client {
		f = c.OpenStreamSync
	}
	st, e := f(ctx)
	if e != nil {
		c.CloseWithError(0, "")
		return nil, e
	}
	link := &stream{Stream: st, c: c, cleanup: cleanup}
	// QUIC doesn't announce an opened stream until its first write.
	// A provider must work even when the application waits for the other end.
	deadline := time.Now().Add(4 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	link.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { link.Close() })
	if client {
		_, e = link.Write([]byte{1})
	} else {
		var b [1]byte
		_, e = io.ReadFull(link, b[:])
		if e == nil && b[0] != 1 {
			e = errors.New("qent: invalid QUIC preface")
		}
	}
	if !stop() && e == nil {
		e = ctx.Err()
	}
	if e != nil {
		link.Close()
		return nil, e
	}
	link.SetDeadline(time.Time{})
	return link, nil
}
func Config() *quic.Config {
	return &quic.Config{MaxIncomingStreams: 1, MaxIncomingUniStreams: -1, KeepAlivePeriod: 15 * time.Second, MaxIdleTimeout: 60 * time.Second, InitialPacketSize: 1200, DisablePathMTUDiscovery: true}
}
