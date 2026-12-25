package qstream

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"time"
)

// Exchange Pin over the authenticated bootstrap before dialing. Certificates
// are unique to a single attempt and are never checked against the system CA.
type Identity struct {
	cert tls.Certificate
	Pin  [32]byte
}

func NewIdentity() (Identity, error) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return Identity{}, e
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if e != nil {
		return Identity{}, e
	}
	return Identity{tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, sha256.Sum256(der)}, nil
}
func (i Identity) TLS(proto string, peer [32]byte) *tls.Config {
	return &tls.Config{NextProtos: []string{proto}, InsecureSkipVerify: true, ClientAuth: tls.RequireAnyClientCert, Certificates: []tls.Certificate{i.cert}, VerifyConnection: func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) != 1 || sha256.Sum256(cs.PeerCertificates[0].Raw) != peer {
			return errors.New("qent: invalid QUIC peer")
		}
		return nil
	}}
}
