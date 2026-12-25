// Package devkey signs and verifies short statements with the certificate
// a computer uses for syncing. The device ID is the hash of that
// certificate, so a signature proves "this really is device X" to anybody
// who knows the device ID, without trusting the server in between.
package devkey

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// Key is the identity of this computer.
type Key struct {
	ID     string // canonical device ID
	Cert   string // certificate, base64 DER
	signer crypto.Signer
}

// Load reads the identity from the sync engine's home folder.
func Load(home string) (*Key, error) {
	return LoadPair(filepath.Join(home, "cert.pem"), filepath.Join(home, "key.pem"))
}

// LoadPair reads an identity from a certificate and a key file.
func LoadPair(certFile, keyFile string) (*Key, error) {
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return FromTLS(c)
}

// FromTLS uses an identity that is already loaded.
func FromTLS(c tls.Certificate) (*Key, error) {
	s, ok := c.PrivateKey.(crypto.Signer)
	if !ok || len(c.Certificate) == 0 {
		return nil, errors.New("key cannot sign")
	}
	return &Key{ID: devid.FromCert(c.Certificate[0]).String(), Cert: base64.StdEncoding.EncodeToString(c.Certificate[0]), signer: s}, nil
}

// Message builds the bytes that are signed: a purpose, so that a signature
// made for one thing is never valid for another, and the fields with their
// lengths, so that no two different lists give the same bytes.
func Message(purpose string, fields ...string) []byte {
	var b strings.Builder
	b.WriteString("ferrynest:" + purpose + "\n")
	for _, f := range fields {
		b.WriteString(strconv.Itoa(len(f)))
		b.WriteByte(':')
		b.WriteString(f)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// Sign signs msg and returns the signature in base64.
func (k *Key) Sign(msg []byte) (string, error) {
	var sig []byte
	var err error
	if _, ok := k.signer.Public().(ed25519.PublicKey); ok {
		sig, err = k.signer.Sign(rand.Reader, msg, crypto.Hash(0))
	} else {
		h := sha256.Sum256(msg)
		sig, err = k.signer.Sign(rand.Reader, h[:], crypto.SHA256)
	}
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// CertID returns the device ID of a base64 DER certificate, "" if invalid.
func CertID(cert string) string {
	der, err := base64.StdEncoding.DecodeString(cert)
	if err != nil || len(der) == 0 {
		return ""
	}
	return devid.FromCert(der).String()
}

// Verify checks that sig is a signature of msg by the device id, whose
// certificate is cert.
func Verify(id, cert string, msg []byte, sig string) error {
	der, err := base64.StdEncoding.DecodeString(cert)
	if err != nil {
		return err
	}
	if want := devid.Normalize(id); want == "" || devid.FromCert(der).String() != want {
		return errors.New("certificate does not belong to the device")
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return err
	}
	switch pub := c.PublicKey.(type) {
	case ed25519.PublicKey:
		if !ed25519.Verify(pub, msg, s) {
			return errors.New("bad signature")
		}
	case *ecdsa.PublicKey:
		h := sha256.Sum256(msg)
		if !ecdsa.VerifyASN1(pub, h[:], s) {
			return errors.New("bad signature")
		}
	case *rsa.PublicKey:
		h := sha256.Sum256(msg)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], s)
	default:
		return fmt.Errorf("unsupported key type %T", pub)
	}
	return nil
}
