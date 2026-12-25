package qent_test

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"testing"

	q "github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/relay"
	"github.com/monkeyWie/qent/server"
)

func TestNativeRelay(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	ca := x509.NewCertPool()
	ca.AddCert(fixture.Certificate())
	tc := &tls.Config{RootCAs: ca, ServerName: "127.0.0.1"}
	for _, name := range []string{"tls", "quic"} {
		t.Run(name, func(t *testing.T) {
			s := server.New()
			defer s.Close()
			var ep provider.Endpoint
			if name == "tls" {
				l, e := net.Listen("tcp", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				go s.ServeTLS(t.Context(), l, fixture.TLS)
				ep = relay.TLS(l.Addr().String(), tc)
			} else {
				pc, e := net.ListenPacket("udp", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { pc.Close() })
				go s.ServeQUIC(t.Context(), pc, fixture.TLS)
				ep = relay.QUIC(pc.LocalAddr().String(), tc)
			}
			run(t, q.Config{Endpoints: []provider.Endpoint{ep}, Mode: q.RelayOnly})
		})
	}
}
