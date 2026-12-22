package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// LoadOrCreateCert loads the hub identity certificate, creating a long-lived
// self-signed one on first start. Clients pin it by device ID (the "id="
// parameter in discovery and relay URLs), so no CA is required.
func LoadOrCreateCert(certFile, keyFile string) (tls.Certificate, devid.ID, error) {
	if c, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
		return c, devid.FromCert(c.Certificate[0]), nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "syncthing", Organization: []string{"FerryNest Hub"}},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Date(2049, 12, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"syncthing"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return tls.Certificate{}, devid.ID{}, err
	}
	return c, devid.FromCert(der), nil
}

// ReadHubID returns the hub ID of an existing certificate file without
// creating one.
func ReadHubID(certFile string) (devid.ID, error) {
	b, err := os.ReadFile(certFile)
	if err != nil {
		return devid.ID{}, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return devid.ID{}, os.ErrInvalid
	}
	return devid.FromCert(blk.Bytes), nil
}
