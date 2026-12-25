// Command qentd runs an account-free signaling and relay server.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/monkeyWie/qent/server"
)

func main() {
	addr := flag.String("http", "127.0.0.1:8080", "WebSocket signaling and relay listener")
	derp := flag.String("derp", "", "advertise an operator DERP host:port")
	stun := flag.String("stun", "", "optional TCP and UDP binding service address")
	secure := flag.String("native", "", "optional shared host:port for TLS/TCP and QUIC")
	cert := flag.String("cert", "", "TLS certificate PEM")
	key := flag.String("key", "", "TLS private key PEM")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if e := serve(ctx, *addr, *derp, *stun, *secure, *cert, *key); e != nil {
		log.Fatal(e)
	}
}
func serve(ctx context.Context, addr, derp, stun, native, cert, key string) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s := server.New()
	s.DERP = derp
	defer s.Close()
	errs := make(chan error, 3)
	if stun != "" {
		tcp, e := server.ListenTCPSTUN(stun)
		if e != nil {
			return e
		}
		defer tcp.Close()
		udp, e := server.ListenSTUN(tcp.Addr().String())
		if e != nil {
			return e
		}
		defer udp.Close()
	}
	var tc *tls.Config
	if cert != "" || key != "" {
		pair, e := tls.LoadX509KeyPair(cert, key)
		if e != nil {
			return e
		}
		tc = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}
	}
	if native != "" {
		if tc == nil {
			return errors.New("native endpoints require -cert and -key")
		}
		l, e := net.Listen("tcp", native)
		if e != nil {
			return e
		}
		pc, e := net.ListenPacket("udp", l.Addr().String())
		if e != nil {
			l.Close()
			return e
		}
		defer pc.Close()
		go func() { errs <- s.ServeTLS(ctx, l, tc) }()
		go func() { errs <- s.ServeQUIC(ctx, pc, tc) }()
	}
	web := &http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 5 * time.Second, TLSConfig: tc}
	defer web.Close()
	go func() {
		if tc != nil {
			errs <- web.ListenAndServeTLS("", "")
		} else {
			errs <- web.ListenAndServe()
		}
	}()
	select {
	case e := <-errs:
		return e
	case <-ctx.Done():
		return nil
	}
}
