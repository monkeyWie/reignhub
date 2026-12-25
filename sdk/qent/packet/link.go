// Package packet carries bounded opaque records over TLS/TCP or two QUIC streams.
package packet

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"time"
)

const ALPN = "qent-packet/1"

type Endpoint struct {
	Address    string `json:"address,omitempty"`
	UDPAddress string `json:"udpAddress,omitempty"`
	TCPAddress string `json:"tcpAddress,omitempty"`
	WSS        string `json:"wss,omitempty"`
	Pin        string `json:"pin"` // Ed25519 public key, base64url.
}

func (e Endpoint) AddressFor(network string) string {
	switch network {
	case "WSS":
		return e.WSS
	case "QUIC":
		if e.UDPAddress != "" {
			return e.UDPAddress
		}
	case "TCP":
		if e.TCPAddress != "" {
			return e.TCPAddress
		}
	default:
		return ""
	}
	return e.Address
}

// Derive separate TLS identities without using the service signing key in TLS.
func Key(seed []byte, label string) ed25519.PrivateKey {
	m := hmac.New(sha256.New, seed)
	m.Write([]byte("qent/packet/tls/v1/" + label))
	return ed25519.NewKeyFromSeed(m.Sum(nil))
}
func Pin(key ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}
func ServerTLS(key ed25519.PrivateKey) (*tls.Config, error) {
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS13, NextProtos: []string{ALPN}}, nil
}
func ClientTLS(pin string) *tls.Config { return PinnedClientTLS(pin, ALPN) }

// PinnedClientTLS verifies the peer key and the negotiated application protocol.
func PinnedClientTLS(pin, protocol string) *tls.Config {
	// The authenticated discovery channel names the exact public key. TLS
	// proves possession during the handshake without requiring a public CA.
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{protocol}, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		// The HTTP/1.1 WebSocket upgrade may omit ALPN when HTTP/2 is disabled.
		negotiated := cs.NegotiatedProtocol == protocol || protocol == "http/1.1" && cs.NegotiatedProtocol == ""
		if len(cs.PeerCertificates) == 1 && negotiated {
			if key, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok && base64.RawURLEncoding.EncodeToString(key) == pin {
				return nil
			}
		}
		return errors.New("native transport identity mismatch")
	}}
}

type stream interface {
	io.ReadWriter
	SetDeadline(time.Time) error
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}
type Link struct {
	Network                   string
	LocalAddress, PeerAddress string
	done                      chan struct{}
	lanes                     []stream
	readers                   []*bufio.Reader
	mu                        [2]sync.Mutex
	once                      sync.Once
	close                     func()
}

var framePool = sync.Pool{New: func() any {
	b := make([]byte, 3+32768)
	return &b
}}

func (l *Link) addLane(s stream) {
	l.lanes = append(l.lanes, s)
	l.readers = append(l.readers, bufio.NewReaderSize(s, 32*1024))
}

func (l *Link) Done() <-chan struct{} { return l.done }
func (l *Link) Close()                { l.once.Do(func() { l.close(); close(l.done) }) }

func (l *Link) Send(ctx context.Context, lane byte, body []byte) error {
	if lane > 1 || len(body) == 0 || len(body) > 32768 {
		return errors.New("invalid native record")
	}
	idx := int(lane) % len(l.lanes)
	l.mu[idx].Lock()
	defer l.mu[idx].Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	s := l.lanes[idx]
	_ = s.SetWriteDeadline(deadline)
	bufPtr := framePool.Get().(*[]byte)
	frame := (*bufPtr)[:3+len(body)]
	frame[0] = lane
	binary.BigEndian.PutUint16(frame[1:], uint16(len(body)))
	copy(frame[3:], body)
	_, err := s.Write(frame)
	framePool.Put(bufPtr)
	return err
}
func (l *Link) read(idx int, idle time.Duration) (byte, []byte, error) {
	var header [3]byte
	if idle > 0 {
		_ = l.lanes[idx].SetReadDeadline(time.Now().Add(idle))
	}
	r := l.readers[idx]
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := int(binary.BigEndian.Uint16(header[1:]))
	lane := header[0]
	if size == 0 || size > 32768 || lane > 1 || int(lane)%len(l.lanes) != idx {
		return 0, nil, errors.New("invalid native record")
	}
	body := make([]byte, size)
	_, err := io.ReadFull(r, body)
	return lane, body, err
}

// Setup reads one bounded control record before the link carries payloads.
func (l *Link) Setup(ctx context.Context) ([]byte, error) {
	d, _ := ctx.Deadline()
	_ = l.lanes[0].SetDeadline(d)
	defer l.lanes[0].SetDeadline(time.Time{})
	lane, b, err := l.read(0, 0)
	if lane != 0 {
		return nil, errors.New("invalid setup lane")
	}
	return b, err
}
func (l *Link) Receive(fn func(byte, []byte) error) {
	l.ReceiveIdle(0, fn)
}

// ReceiveIdle reads frames until an error occurs or no frame arrives within idle.
func (l *Link) ReceiveIdle(idle time.Duration, fn func(byte, []byte) error) {
	var workers sync.WaitGroup
	for idx := range l.lanes {
		workers.Go(func() {
			defer l.Close()
			for {
				lane, b, err := l.read(idx, idle)
				if err != nil || fn(lane, b) != nil {
					return
				}
			}
		})
	}
	workers.Wait()
}
func TCPLink(c net.Conn) *Link {
	l := &Link{done: make(chan struct{}), Network: "TCP", LocalAddress: c.LocalAddr().String(), PeerAddress: c.RemoteAddr().String(), close: func() { _ = c.Close() }}
	l.addLane(c)
	return l
}
