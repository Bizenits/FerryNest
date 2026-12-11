// Package devid implements Syncthing-compatible device IDs
// (SHA-256 of the certificate, base32 with Luhn check characters).
package devid

import (
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
)

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// ID is a raw 32-byte device ID.
type ID [32]byte

// FromCert returns the device ID for a DER encoded certificate.
func FromCert(der []byte) ID { return ID(sha256.Sum256(der)) }

// FromBytes converts a 32 byte slice to an ID.
func FromBytes(b []byte) (ID, error) {
	var id ID
	if len(b) != 32 {
		return id, errors.New("device id must be 32 bytes")
	}
	copy(id[:], b)
	return id, nil
}

// String returns the canonical XXXXXXX-XXXXXXX-... form.
func (id ID) String() string {
	s := strings.Trim(base32.StdEncoding.EncodeToString(id[:]), "=")
	s = luhnify(s)
	var b strings.Builder
	for i := 0; i < len(s); i += 7 {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(s[i : i+7])
	}
	return b.String()
}

// Parse parses a device ID string in either canonical (56 char) or legacy (52 char) form.
func Parse(s string) (ID, error) {
	var id ID
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
	switch len(s) {
	case 56:
		var err error
		if s, err = unluhnify(s); err != nil {
			return id, err
		}
	case 52:
	default:
		return id, errors.New("device id: invalid length")
	}
	dec, err := base32.StdEncoding.DecodeString(s + "====")
	if err != nil {
		return id, err
	}
	return FromBytes(dec)
}

// Normalize returns the canonical form of s, or "" if invalid.
func Normalize(s string) string {
	id, err := Parse(s)
	if err != nil {
		return ""
	}
	return id.String()
}

func luhnify(s string) string {
	var b strings.Builder
	for i := 0; i < 4; i++ {
		p := s[i*13 : (i+1)*13]
		b.WriteString(p)
		b.WriteByte(luhnChar(p))
	}
	return b.String()
}

func unluhnify(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < 4; i++ {
		p := s[i*14 : (i+1)*14]
		if luhnChar(p[:13]) != p[13] {
			return "", errors.New("device id: check character mismatch")
		}
		b.WriteString(p[:13])
	}
	return b.String(), nil
}

func luhnChar(s string) byte {
	const n = 32
	factor, sum := 1, 0
	for i := 0; i < len(s); i++ {
		cp := strings.IndexByte(alphabet, s[i])
		if cp < 0 {
			cp = 0
		}
		addend := factor * cp
		if factor == 2 {
			factor = 1
		} else {
			factor = 2
		}
		sum += addend/n + addend%n
	}
	return alphabet[(n-sum%n)%n]
}
