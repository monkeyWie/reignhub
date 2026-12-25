// Package binding carries evidence from built-in transports that bind their
// cryptographic peer keys through Qent's authenticated upgrade stream.
package binding

import (
	"crypto/subtle"
	"net"
)

type Conn struct {
	net.Conn
	peer, token string
}

func Bind(c net.Conn, peer, token string) *Conn { return &Conn{c, peer, token} }
func (c *Conn) Matches(peer, token string) bool {
	return peer != "" && token != "" && c.peer == peer && subtle.ConstantTimeCompare([]byte(c.token), []byte(token)) == 1
}
