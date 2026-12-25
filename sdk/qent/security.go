package qent

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"time"

	"github.com/monkeyWie/qent/internal/binding"
	"github.com/monkeyWie/qent/provider"
)

// SecurityMode never permits plaintext. Either endpoint can require an overlay.
type SecurityMode uint8

const (
	TransportSecurity SecurityMode = iota
	AlwaysEncrypt
)

type protection struct {
	web   bool
	reuse bool
}

// Reuse is negotiated on the authenticated bootstrap. A missing or mismatched
// binding after negotiation is an error, never a downgrade to another profile.
func (n *Node) secure(ctx context.Context, c net.Conn, peer, token string, client bool, profile protection) (net.Conn, string, provider.Protection, error) {
	if profile.reuse {
		bound, ok := c.(*binding.Conn)
		if !ok || n.cfg.Security != TransportSecurity || !n.paired(peer) || !bound.Matches(peer, token) {
			return nil, "", "", ErrUnauthorized
		}
		if err := confirm(c, token, client); err != nil {
			return nil, "", "", err
		}
		return c, peer, provider.Reused, nil
	}
	if token == "bootstrap" {
		var marker [1]byte
		if client {
			marker[0] = 1
			if _, err := c.Write(marker[:]); err != nil {
				return nil, "", "", err
			}
		} else {
			if _, err := io.ReadFull(c, marker[:]); err != nil {
				return nil, "", "", err
			}
			switch marker[0] {
			case 1:
			case 2:
				profile.web = true
			default:
				return nil, "", "", ErrUnauthorized
			}
		}
	}
	if profile.web {
		if client || !n.paired(peer) {
			return nil, "", "", ErrUnauthorized
		}
		stream, err := webHandshake(ctx, c, n.key, n.id, peer, token)
		return stream, peer, provider.WebCrypto, err
	}
	tc, id, err := n.authenticate(ctx, c, peer, token, client)
	return tc, id, provider.MutualTLS, err
}

// Confirm possession of this attempt's secret on the bound transport. Role
// separation prevents echoing a verifier back to its sender.
func confirm(c net.Conn, token string, client bool) error {
	tag := func(role string) []byte {
		m := hmac.New(sha256.New, []byte(token))
		m.Write([]byte("qent/bind/" + role))
		return m.Sum(nil)
	}
	read := func(role string) error {
		var got [32]byte
		if _, err := io.ReadFull(c, got[:]); err != nil {
			return err
		}
		if !hmac.Equal(got[:], tag(role)) {
			return errors.New("qent: invalid channel confirmation")
		}
		return nil
	}
	if client {
		if _, err := c.Write(tag("client")); err != nil {
			return err
		}
		return read("server")
	}
	if err := read("client"); err != nil {
		return err
	}
	_, err := c.Write(tag("server"))
	return err
}

func (n *Node) protect(ctx context.Context, c net.Conn, peer, token string, client bool, p protection) (net.Conn, string, provider.Protection, error) {
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	secure, id, mode, err := n.secure(ctx, c, peer, token, client, p)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		c.Close()
		return nil, "", "", err
	}
	c.SetDeadline(time.Time{})
	return secure, id, mode, nil
}
