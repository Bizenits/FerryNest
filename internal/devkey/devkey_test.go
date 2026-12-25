package devkey

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"testing"
)

func newKey(t *testing.T, s crypto.Signer) *Key {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, s.Public(), s)
	if err != nil {
		t.Fatal(err)
	}
	k, err := FromTLS(tls.Certificate{Certificate: [][]byte{der}, PrivateKey: s})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSignVerify(t *testing.T) {
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	ec, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	rs, _ := rsa.GenerateKey(rand.Reader, 2048)
	other := newKey(t, ed)
	for name, s := range map[string]crypto.Signer{"ed25519": ed, "ecdsa": ec, "rsa": rs} {
		k := newKey(t, s)
		msg := Message("test", "a", "b")
		sig, err := k.Sign(msg)
		if err != nil {
			t.Fatal(name, err)
		}
		if err := Verify(k.ID, k.Cert, msg, sig); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if CertID(k.Cert) != k.ID {
			t.Errorf("%s: cert id", name)
		}
		if Verify(k.ID, k.Cert, Message("other", "a", "b"), sig) == nil {
			t.Errorf("%s: signature accepted for another purpose", name)
		}
		if other.ID != k.ID && Verify(other.ID, k.Cert, msg, sig) == nil {
			t.Errorf("%s: certificate of another device accepted", name)
		}
		if other.ID != k.ID && Verify(other.ID, other.Cert, msg, sig) == nil {
			t.Errorf("%s: signature of another device accepted", name)
		}
	}
	if string(Message("p", "ab", "c")) == string(Message("p", "a", "bc")) {
		t.Error("field borders are ambiguous")
	}
}
