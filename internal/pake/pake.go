// Package pake implements SPAKE2 (RFC 9382 style) over P-256 so that two
// computers can pair with a short numeric code: both sides prove that they
// know the code without revealing it. An attacker – a rogue "host" on the
// LAN or someone sniffing traffic – gets at most one online guess per
// session and nothing to brute force offline.
package pake

import (
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
	"sync"
)

var (
	curve = elliptic.P256()

	initOnce sync.Once
	mx, my   *big.Int // M: client blinding point
	nx, ny   *big.Int // N: server blinding point
)

// hashToPoint derives a point with unknown discrete log ("nothing up my
// sleeve") by try-and-increment on SHA-256.
func hashToPoint(label string) (*big.Int, *big.Int) {
	p := curve.Params().P
	b := curve.Params().B
	three := big.NewInt(3)
	exp := new(big.Int).Add(p, big.NewInt(1))
	exp.Rsh(exp, 2) // (p+1)/4, p ≡ 3 mod 4
	for i := uint32(0); ; i++ {
		var ctr [4]byte
		binary.BigEndian.PutUint32(ctr[:], i)
		h := sha256.Sum256(append([]byte(label), ctr[:]...))
		x := new(big.Int).SetBytes(h[:])
		x.Mod(x, p)
		// y² = x³ − 3x + b
		rhs := new(big.Int).Exp(x, three, p)
		rhs.Sub(rhs, new(big.Int).Mul(x, three))
		rhs.Add(rhs, b)
		rhs.Mod(rhs, p)
		y := new(big.Int).Exp(rhs, exp, p)
		if new(big.Int).Exp(y, big.NewInt(2), p).Cmp(rhs) != 0 {
			continue
		}
		if curve.IsOnCurve(x, y) {
			return x, y
		}
	}
}

func setup() {
	initOnce.Do(func() {
		mx, my = hashToPoint("FerryNest SPAKE2 P-256 M")
		nx, ny = hashToPoint("FerryNest SPAKE2 P-256 N")
	})
}

// Role of a participant.
type Role int

const (
	Client Role = iota // the computer that types the code
	Server             // the hub that issued the code
)

// State is one side of a pairing exchange.
type State struct {
	role Role
	w    *big.Int
	x    []byte // own secret scalar
	msg  []byte // own public message
}

func scalarFromCode(code string, context string) *big.Int {
	h := sha256.Sum256([]byte("FerryNest pairing v1\x00" + context + "\x00" + code))
	w := new(big.Int).SetBytes(h[:])
	return w.Mod(w, curve.Params().N)
}

func randScalar() ([]byte, error) {
	n := curve.Params().N
	for {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		k := new(big.Int).SetBytes(b)
		if k.Sign() > 0 && k.Cmp(n) < 0 {
			return k.FillBytes(make([]byte, 32)), nil
		}
	}
}

// Start begins an exchange and returns the message to send to the peer.
func Start(role Role, code, context string) (*State, []byte, error) {
	setup()
	s := &State{role: role, w: scalarFromCode(code, context)}
	x, err := randScalar()
	if err != nil {
		return nil, nil, err
	}
	s.x = x
	gx, gy := curve.ScalarBaseMult(x)
	bx, by := mx, my
	if role == Server {
		bx, by = nx, ny
	}
	wx, wy := curve.ScalarMult(bx, by, s.w.Bytes())
	px, py := curve.Add(gx, gy, wx, wy)
	s.msg = elliptic.Marshal(curve, px, py)
	return s, s.msg, nil
}

// Keys are the confirmation values of a finished exchange. Each side sends
// its own confirmation and checks the peer's with Verify.
type Keys struct {
	ClientConfirm []byte
	ServerConfirm []byte
	Shared        []byte
}

var ErrBadMessage = errors.New("invalid pairing message")

// Finish computes the keys. clientID and serverID are the identities both
// sides agree on (device ID of the new computer and hub ID); binding them
// into the transcript stops a man in the middle from relaying.
func (s *State) Finish(peer []byte, clientID, serverID string) (*Keys, error) {
	px, py := elliptic.Unmarshal(curve, peer)
	if px == nil {
		return nil, ErrBadMessage
	}
	bx, by := nx, ny // peer of a client is the server
	if s.role == Server {
		bx, by = mx, my
	}
	// K = x · (peer − w·B)
	wx, wy := curve.ScalarMult(bx, by, s.w.Bytes())
	negY := new(big.Int).Sub(curve.Params().P, wy)
	tx, ty := curve.Add(px, py, wx, negY)
	if tx.Sign() == 0 && ty.Sign() == 0 {
		return nil, ErrBadMessage
	}
	kx, ky := curve.ScalarMult(tx, ty, s.x)
	if kx.Sign() == 0 && ky.Sign() == 0 {
		return nil, ErrBadMessage
	}
	k := elliptic.Marshal(curve, kx, ky)

	clientMsg, serverMsg := s.msg, peer
	if s.role == Server {
		clientMsg, serverMsg = peer, s.msg
	}
	h := sha256.New()
	for _, part := range [][]byte{[]byte("FerryNest pairing v1"), []byte(clientID), []byte(serverID), clientMsg, serverMsg, k, s.w.Bytes()} {
		var l [8]byte
		binary.LittleEndian.PutUint64(l[:], uint64(len(part)))
		h.Write(l[:])
		h.Write(part)
	}
	tt := h.Sum(nil)
	mac := func(label string) []byte {
		m := hmac.New(sha256.New, tt)
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	return &Keys{ClientConfirm: mac("client confirm"), ServerConfirm: mac("server confirm"), Shared: mac("shared key")}, nil
}

// Equal compares confirmation values in constant time.
func Equal(a, b []byte) bool { return hmac.Equal(a, b) }
