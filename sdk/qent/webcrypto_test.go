package qent

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestSecureRecords(t *testing.T) {
	block, e := aes.NewCipher(make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	aead, e := cipher.NewGCM(block)
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []bool{false, true} {
		x, y := net.Pipe()
		x.SetDeadline(time.Now().Add(3 * time.Second))
		y.SetDeadline(time.Now().Add(3 * time.Second))
		sender := &webConn{Conn: x, tx: aead}
		receiver := &webConn{Conn: y, rx: aead}
		b := make([]byte, maxPlain*2+5)
		rand.Read(b)
		if bad {
			// A flipped ciphertext byte must poison this entire channel.
			data := aead.Seal(nil, nonce(0), []byte{42}, []byte{0, 17})
			data[0] ^= 1
			go func() { x.Write(append([]byte{0, 17}, data...)) }()
			if _, e = receiver.Read(b); !errors.Is(e, ErrUnauthorized) {
				t.Fatal(e)
			}
			if _, e = x.Write([]byte{1}); !errors.Is(e, io.ErrClosedPipe) {
				t.Fatal("channel survived invalid record", e)
			}
		} else {
			done := make(chan error, 1)
			go func() { _, err := sender.Write(b); done <- err }()
			out := make([]byte, len(b))
			if _, e = io.ReadFull(receiver, out); e != nil || !bytes.Equal(b, out) {
				t.Fatal("roundtrip", e)
			}
			if e = <-done; e != nil {
				t.Fatal(e)
			}
			if receiver.rxSeq != 3 {
				t.Fatal("record counter")
			}
		}
		x.Close()
		y.Close()
	}
}
