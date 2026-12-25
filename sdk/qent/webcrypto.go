package qent

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"

	r "github.com/monkeyWie/qent/internal/rendezvous"
)

// The browser profile uses Web Crypto primitives over either byte transport.
// Both signatures cover the two ephemeral keys, both device IDs and the
// unique attempt token. The host accepts only a previously paired signer.
func webHandshake(ctx context.Context, c net.Conn, key crypto.Signer, host, peer, token string) (net.Conn, error) {
	curve := ecdh.X25519()
	local, e := curve.GenerateKey(rand.Reader)
	if e != nil {
		return nil, e
	}
	var client [32]byte
	if _, e = io.ReadFull(c, client[:]); e != nil {
		return nil, e
	}
	remote, e := curve.NewPublicKey(client[:])
	if e != nil {
		return nil, e
	}
	secret, e := local.ECDH(remote)
	if e != nil {
		return nil, ErrUnauthorized
	}
	pub := local.PublicKey().Bytes()
	transcript := []byte("qent/web/1|" + host + "|" + peer + "|" + token + "|" + r.Encoding.EncodeToString(client[:]) + "|" + r.Encoding.EncodeToString(pub))
	sig, e := key.Sign(rand.Reader, append([]byte("server|"), transcript...), crypto.Hash(0))
	if e != nil {
		return nil, e
	}
	if _, e = c.Write(append(pub, sig...)); e != nil {
		return nil, e
	}
	var proof [64]byte
	if _, e = io.ReadFull(c, proof[:]); e != nil {
		return nil, e
	}
	id, e := r.Encoding.DecodeString(peer)
	if e != nil || len(id) != 32 || !ed25519.Verify(id, append([]byte("client|"), transcript...), proof[:]) {
		return nil, ErrUnauthorized
	}
	salt := sha256.Sum256(transcript)
	direction := func(label string) (cipher.AEAD, error) {
		b, e := hkdf.Key(sha256.New, secret, salt[:], "qent/web/"+label, 32)
		if e != nil {
			return nil, e
		}
		block, e := aes.NewCipher(b)
		if e != nil {
			return nil, e
		}
		return cipher.NewGCM(block)
	}
	send, e := direction("server")
	if e != nil {
		return nil, e
	}
	recv, e := direction("client")
	if e != nil {
		return nil, e
	}
	return &webConn{Conn: c, rx: recv, tx: send}, ctx.Err()
}

type webConn struct {
	net.Conn
	rx, tx       cipher.AEAD
	read, write  sync.Mutex
	rxSeq, txSeq uint64
	pending      []byte
}

const maxPlain = 16384

func nonce(seq uint64) []byte { var b [12]byte; binary.BigEndian.PutUint64(b[4:], seq); return b[:] }
func (c *webConn) Read(p []byte) (n int, err error) {
	defer func() {
		if err != nil {
			c.Conn.Close()
		}
	}()
	c.read.Lock()
	defer c.read.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if len(c.pending) == 0 {
		var h [2]byte
		if _, e := io.ReadFull(c.Conn, h[:]); e != nil {
			return 0, e
		}
		size := int(binary.BigEndian.Uint16(h[:]))
		if size <= c.rx.Overhead() || size > maxPlain+c.rx.Overhead() || c.rxSeq >= 1<<32 {
			return 0, errors.New("qent: invalid secure record")
		}
		b := make([]byte, size)
		if _, e := io.ReadFull(c.Conn, b); e != nil {
			return 0, e
		}
		plain, e := c.rx.Open(nil, nonce(c.rxSeq), b, h[:])
		if e != nil {
			return 0, ErrUnauthorized
		}
		c.rxSeq++
		c.pending = plain
	}
	n = copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}
func (c *webConn) Write(b []byte) (nwritten int, err error) {
	defer func() {
		if err != nil {
			c.Conn.Close()
		}
	}()
	c.write.Lock()
	defer c.write.Unlock()
	wrote := 0
	for len(b) > 0 {
		if c.txSeq >= 1<<32 {
			return wrote, errors.New("qent: secure record limit")
		}
		n := min(maxPlain, len(b))
		h := make([]byte, 2)
		binary.BigEndian.PutUint16(h, uint16(n+c.tx.Overhead()))
		data := c.tx.Seal(h, nonce(c.txSeq), b[:n], h)
		c.txSeq++
		if k, e := c.Conn.Write(data); e != nil {
			return wrote, e
		} else if k != len(data) {
			return wrote, io.ErrShortWrite
		}
		b = b[n:]
		wrote += n
	}
	return wrote, nil
}
