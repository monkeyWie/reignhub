package rendezvous

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestRegistrationProof(t *testing.T) {
	pub, private, _ := ed25519.GenerateKey(rand.Reader)
	f := Frame{Op: "listen", Host: Encoding.EncodeToString(pub), ID: Encoding.EncodeToString(pub)}
	nonce := Random()
	f.Proof = Encoding.EncodeToString(ed25519.Sign(private, f.Message(nonce)))
	if !f.Verify(nonce) || f.Verify(Random()) {
		t.Fatal("challenge binding")
	}
	f.Op = "dial"
	if f.Verify(nonce) {
		t.Fatal("role substitution")
	}
}
