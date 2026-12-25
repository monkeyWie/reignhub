package qent

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"net"
	"time"

	r "github.com/monkeyWie/qent/internal/rendezvous"
	"github.com/monkeyWie/qent/storage"
)

var ErrUnauthorized = errors.New("qent: peer not paired or operation denied")
var ErrNoRoute = errors.New("qent: no permitted route")

type identity struct {
	ID    string
	Seed  []byte
	Peers map[string]bool
}

func (n *Node) saveIdentity(ctx context.Context, rev uint64, s identity) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	ok, err := n.cfg.Store.Commit(ctx, n.cfg.Scope, rev, data)
	if err != nil {
		return err
	}
	if !ok {
		return storage.ErrConflict
	}
	return nil
}

func (n *Node) initIdentity(ctx context.Context) error {
	b, rev, e := n.cfg.Store.Load(ctx, n.cfg.Scope)
	if e != nil {
		return e
	}
	var s identity
	if rev != 0 {
		if e = json.Unmarshal(b, &s); e != nil {
			return e
		}
		if !r.Valid(s.ID) || s.Peers == nil {
			return errors.New("qent: invalid stored identity")
		}
	}
	var key crypto.Signer
	if n.cfg.KeyStore != nil {
		if len(s.Seed) != 0 {
			return errors.New("qent: expected external signer")
		}
		key, e = n.cfg.KeyStore.Signer(ctx, n.cfg.Scope)
		if e != nil {
			return e
		}
	} else {
		if rev == 0 {
			s.Seed = make([]byte, 32)
			rand.Read(s.Seed)
		}
		if len(s.Seed) != 32 {
			return errors.New("qent: invalid identity seed")
		}
		key = ed25519.NewKeyFromSeed(s.Seed)
	}
	if key == nil {
		return errors.New("qent: signer unavailable")
	}
	public, ok := key.Public().(ed25519.PublicKey)
	if !ok || len(public) != 32 {
		return errors.New("qent: expected Ed25519 key")
	}
	n.id = r.Encoding.EncodeToString(public)
	if rev == 0 {
		s = identity{n.id, s.Seed, map[string]bool{}}
		if e = n.saveIdentity(ctx, 0, s); e != nil {
			return e
		}
		rev++
	} else if s.ID != n.id {
		return errors.New("qent: signer mismatch")
	}
	n.state = s
	n.revision = rev
	n.key = key
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(5, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, e := x509.CreateCertificate(rand.Reader, template, template, public, key)
	if e != nil {
		return e
	}
	n.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return nil
}
func (n *Node) ID() string { return n.id }

// Pair pins a verified device public key. Each endpoint consents independently.
func (n *Node) Pair(ctx context.Context, id string) error   { return n.change(ctx, id, true) }
func (n *Node) Revoke(ctx context.Context, id string) error { return n.change(ctx, id, false) }
func (n *Node) change(ctx context.Context, id string, allow bool) error {
	if !r.Valid(id) || id == n.id {
		return ErrUnauthorized
	}
	n.write.Lock()
	defer n.write.Unlock()
	if n.ctx.Err() != nil {
		return net.ErrClosed
	}
	n.mu.Lock()
	s := n.state
	n.mu.Unlock()
	if s.Peers[id] == allow {
		return nil
	}
	s.Peers = maps.Clone(s.Peers)
	if allow {
		s.Peers[id] = true
	} else {
		delete(s.Peers, id)
	}
	if e := n.saveIdentity(ctx, n.revision, s); e != nil {
		return e
	}
	n.revision++
	n.mu.Lock()
	n.state = s
	var stale []*path
	if !allow {
		n.generation[id]++
		if pool := n.pools[id]; pool != nil {
			pool.cancel()
			delete(n.pools, id)
		}
		for p := range n.paths {
			if p.peer == id {
				stale = append(stale, p)
			}
		}
	}
	n.mu.Unlock()
	for _, p := range stale {
		p.mux.Close()
	}
	return nil
}
func (n *Node) paired(peer string) bool { n.mu.Lock(); defer n.mu.Unlock(); return n.state.Peers[peer] }
func (n *Node) authenticate(ctx context.Context, c net.Conn, peer, token string, client bool) (*tls.Conn, string, error) {
	proto := "qent/1/" + token
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{n.cert}, NextProtos: []string{proto}, SessionTicketsDisabled: true,
		// Pin the actual signing key. Device IDs are raw Ed25519 public keys, not DNS names.
		InsecureSkipVerify: true, ClientAuth: tls.RequireAnyClientCert,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 || s.NegotiatedProtocol != proto {
				return ErrUnauthorized
			}
			k, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok {
				return ErrUnauthorized
			}
			got := r.Encoding.EncodeToString(k)
			if peer != "" && got != peer || !n.paired(got) {
				return ErrUnauthorized
			}
			peer = got
			return nil
		}}
	var tc *tls.Conn
	if client {
		tc = tls.Client(c, cfg)
	} else {
		tc = tls.Server(c, cfg)
	}
	if e := tc.HandshakeContext(ctx); e != nil {
		c.Close()
		return nil, "", e
	}
	return tc, peer, nil
}
