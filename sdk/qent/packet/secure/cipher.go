// Package secure protects packet sessions established over a pre-shared key.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
)

type Cipher struct {
	aead       cipher.AEAD
	prefix     [4]byte
	counter    atomic.Uint64
	mu         sync.Mutex
	highest    uint64
	seen       []uint64
	random     bool
	randomSeen map[string]struct{}
}

const domain = "qent/packet/"

// AAD binds the peer, direction and record kind to the authenticated packet.
func AAD(peer, kind string, fromHost bool) string {
	direction := "c2h"
	if fromHost {
		direction = "h2c"
	}
	return domain + peer + "/" + direction + "/" + kind
}

// Handshake uses random nonces because either endpoint can reconnect.
func Handshake(key, peer string) (*Cipher, error) {
	return derive("peer/"+peer+"/"+key, 0)
}

// Session requires fresh nonces from both sides of the authenticated hello.
func Session(key, peer, clientNonce, hostNonce string, host bool) (*Cipher, error) {
	prefix := byte(1)
	if host {
		prefix = 2
	}
	return derive("session/"+key+"/"+peer+"/"+clientNonce+"/"+hostNonce, prefix)
}

func TransportKey(key, peer, clientNonce, hostNonce string) [32]byte {
	return sha256.Sum256([]byte(domain + "tcp/" + key + "/" + peer + "/" + clientNonce + "/" + hostNonce))
}

func derive(material string, prefix byte) (*Cipher, error) {
	raw := sha256.Sum256([]byte(domain + material))
	key := sha256.Sum256(append([]byte(domain+"aead/"), raw[:]...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead, random: prefix == 0, prefix: [4]byte{prefix}}, nil
}
func (c *Cipher) Seal(aad string, plain []byte) ([]byte, error) {
	nonce := make([]byte, 12, 12+len(plain)+c.aead.Overhead())
	if c.random {
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		return c.aead.Seal(nonce, nonce, plain, []byte(aad)), nil
	}
	copy(nonce, c.prefix[:])
	sequence := c.counter.Add(1)
	if sequence == 0 {
		return nil, errors.New("nonce exhausted")
	}
	binary.BigEndian.PutUint64(nonce[4:], sequence)
	return c.aead.Seal(nonce, nonce, plain, []byte(aad)), nil
}
func (c *Cipher) Open(aad string, packet []byte) ([]byte, error) {
	n := c.aead.NonceSize()
	if len(packet) < n {
		return nil, errors.New("short packet")
	}
	plain, err := c.aead.Open(nil, packet[:n], packet[n:], []byte(aad))
	if err != nil {
		return nil, err
	}
	if c.random {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.randomSeen == nil {
			c.randomSeen = map[string]struct{}{}
		}
		nonce := string(packet[:n])
		if _, seen := c.randomSeen[nonce]; seen {
			return nil, errors.New("replayed handshake")
		}
		if len(c.randomSeen) >= 32 {
			return nil, errors.New("too many handshake packets")
		}
		c.randomSeen[nonce] = struct{}{}
		return plain, nil
	}
	sequence := binary.BigEndian.Uint64(packet[4:12])
	c.mu.Lock()
	defer c.mu.Unlock()
	if sequence == 0 || (c.highest >= 4096 && sequence <= c.highest-4096) {
		return nil, errors.New("stale packet")
	}
	// Live sequence numbers in a 4096-packet window have distinct slots.
	// Only authenticated, in-window records can replace an older slot.
	if c.seen == nil {
		c.seen = make([]uint64, 4096)
	}
	slot := sequence % 4096
	if c.seen[slot] == sequence {
		return nil, errors.New("replayed packet")
	}
	c.seen[slot] = sequence
	if sequence > c.highest {
		c.highest = sequence
	}
	return plain, nil
}
