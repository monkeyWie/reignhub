// This self-contained example uses only the public SDK.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http/httptest"
	"time"

	"github.com/monkeyWie/qent"
	"github.com/monkeyWie/qent/server"
)

func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	srv := server.New()
	web := httptest.NewServer(srv)
	defer web.Close()
	defer srv.Close()
	cfg := qent.Config{Server: web.URL}
	alice, e := qent.Open(ctx, cfg)
	if e != nil {
		return e
	}
	defer alice.Close()
	bob, e := qent.Open(ctx, cfg)
	if e != nil {
		return e
	}
	defer bob.Close()
	// A real application verifies each ID out of band before approving it.
	if e = alice.Pair(ctx, bob.ID()); e != nil {
		return e
	}
	if e = bob.Pair(ctx, alice.ID()); e != nil {
		return e
	}
	l, e := bob.Listen("echo")
	if e != nil {
		return e
	}
	defer l.Close()
	go func() {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	select {
	case <-bob.Ready():
	case <-ctx.Done():
		return ctx.Err()
	}
	c, e := alice.Dial(ctx, bob.ID(), "echo")
	if e != nil {
		return e
	}
	defer c.Close()
	if _, e = io.WriteString(c, "hello Qent"); e != nil {
		return e
	}
	b := make([]byte, 10)
	if _, e = io.ReadFull(c, b); e != nil {
		return e
	}
	fmt.Printf("Echo %q over %s\n", b, c.(*qent.Conn).Route().Provider)
	return nil
}
