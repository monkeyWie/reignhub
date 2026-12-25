// Package relay configures independently deployed, authenticated TLS and QUIC endpoints.
package relay

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"github.com/monkeyWie/qent/internal/qstream"
	"github.com/monkeyWie/qent/provider"
	q "github.com/quic-go/quic-go"
)

func TLS(address string, cfg *tls.Config) provider.Endpoint {
	return provider.Endpoint{Name: "tls", Address: address, TCPOnly: true, Dial: func(ctx context.Context, address, host string) (net.Conn, error) {
		return (&tls.Dialer{Config: config(cfg)}).DialContext(ctx, "tcp", address)
	}}
}
func QUIC(address string, cfg *tls.Config) provider.Endpoint {
	return provider.Endpoint{Name: "quic-relay", Address: address, Dial: func(ctx context.Context, address, host string) (net.Conn, error) {
		c, e := q.DialAddr(ctx, address, config(cfg), qstream.Config())
		if e != nil {
			return nil, e
		}
		st, e := qstream.Open(ctx, c, true, nil)
		if e != nil {
			return nil, e
		}
		// Force the stream onto the wire before waiting for the server challenge.
		st.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, e = st.Write([]byte{1}); e != nil {
			st.Close()
			return nil, e
		}
		st.SetWriteDeadline(time.Time{})
		return st, nil
	}}
}
func config(cfg *tls.Config) *tls.Config {
	tc := &tls.Config{}
	if cfg != nil {
		tc = cfg.Clone()
	}
	tc.NextProtos = []string{"qent-relay"}
	tc.MinVersion = tls.VersionTLS13
	return tc
}
