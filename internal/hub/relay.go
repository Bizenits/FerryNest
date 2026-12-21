package hub

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// Relay implements the Syncthing relay protocol (the same wire protocol as
// strelaysrv). Protocol mode connections are TLS (ALPN "bep-relay") and
// carry control messages; session mode connections are plain TCP on the
// same port and are spliced together. Payload is end-to-end encrypted
// between the two devices, the relay only sees ciphertext.
type Relay struct {
	Token      string
	Port       int // advertised session port
	Registered func(deviceID string) bool
	Cert       tls.Certificate

	mu       sync.Mutex
	joined   map[devid.ID]*relayPeer
	sessions map[string]*relaySession

	BytesProxied atomic.Int64
	ActiveSess   atomic.Int64
}

const (
	relayMagic    = 0x9E79BC40
	relayALPN     = "bep-relay"
	msgPing       = 0
	msgPong       = 1
	msgJoinRelay  = 2
	msgJoinSess   = 3
	msgResponse   = 4
	msgConnect    = 5
	msgInvitation = 6
	msgRelayFull  = 7
)

type relayPeer struct {
	conn net.Conn
	wmu  sync.Mutex
	done chan struct{}
}

func (p *relayPeer) write(typ int32, body []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return writeRelayMsg(p.conn, typ, body)
}

type relaySession struct {
	keys  [2]string
	conns [2]net.Conn
	mu    sync.Mutex
	timer *time.Timer
}

func NewRelay(cert tls.Certificate, token string, port int, registered func(string) bool) *Relay {
	return &Relay{Cert: cert, Token: token, Port: port, Registered: registered,
		joined: map[devid.ID]*relayPeer{}, sessions: map[string]*relaySession{}}
}

// Serve accepts connections on l.
func (r *Relay) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go r.handle(c)
	}
}

// Stats returns (connected devices, active sessions, bytes proxied).
func (r *Relay) Stats() (int, int64, int64) {
	r.mu.Lock()
	n := len(r.joined)
	r.mu.Unlock()
	return n, r.ActiveSess.Load(), r.BytesProxied.Load()
}

// Kick disconnects a device (on revoke).
func (r *Relay) Kick(id string) {
	did, err := devid.Parse(id)
	if err != nil {
		return
	}
	r.mu.Lock()
	p := r.joined[did]
	r.mu.Unlock()
	if p != nil {
		p.conn.Close()
	}
}

type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (r *Relay) handle(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	br := bufio.NewReader(c)
	first, err := br.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	pc := &peekConn{Conn: c, r: br}
	if first[0] == 0x16 { // TLS handshake
		r.protocolConn(pc)
	} else {
		r.sessionConn(pc)
	}
}

func (r *Relay) protocolConn(c net.Conn) {
	tc := tls.Server(c, &tls.Config{
		Certificates: []tls.Certificate{r.Cert},
		ClientAuth:   tls.RequestClientCert,
		NextProtos:   []string{relayALPN},
		MinVersion:   tls.VersionTLS12,
	})
	defer tc.Close()
	if err := tc.Handshake(); err != nil {
		return
	}
	cs := tc.ConnectionState()
	if cs.NegotiatedProtocol != relayALPN || len(cs.PeerCertificates) == 0 {
		return
	}
	id := devid.FromCert(cs.PeerCertificates[0].Raw)
	if !r.Registered(id.String()) {
		_ = writeRelayMsg(tc, msgResponse, encResponse(3, "device not registered"))
		return
	}

	peer := &relayPeer{conn: tc, done: make(chan struct{})}
	joined := false
	defer func() {
		close(peer.done)
		if joined {
			r.mu.Lock()
			if r.joined[id] == peer {
				delete(r.joined, id)
			}
			r.mu.Unlock()
		}
	}()

	for {
		_ = tc.SetReadDeadline(time.Now().Add(3 * time.Minute))
		typ, body, err := readRelayMsg(tc)
		if err != nil {
			return
		}
		switch typ {
		case msgPing:
			if peer.write(msgPong, nil) != nil {
				return
			}
		case msgPong:
		case msgJoinRelay:
			tok := ""
			if len(body) > 0 {
				tok, _, _ = decString(body)
			}
			if r.Token != "" && tok != r.Token {
				_ = peer.write(msgResponse, encResponse(3, "wrong token"))
				return
			}
			r.mu.Lock()
			if old := r.joined[id]; old != nil {
				old.conn.Close() // a reconnecting device replaces its stale session
			}
			r.joined[id] = peer
			r.mu.Unlock()
			joined = true
			if peer.write(msgResponse, encResponse(0, "success")) != nil {
				return
			}
			go r.pinger(peer)
		case msgConnect:
			target, _, err := decBytes(body)
			if err != nil {
				return
			}
			tid, err := devid.FromBytes(target)
			if err != nil {
				_ = peer.write(msgResponse, encResponse(1, "not found"))
				return
			}
			r.mu.Lock()
			tp := r.joined[tid]
			r.mu.Unlock()
			if tp == nil || !r.Registered(tid.String()) {
				_ = peer.write(msgResponse, encResponse(1, "not found"))
				return
			}
			ckey, skey := randKey(), randKey()
			r.newSession(ckey, skey)
			if err := tp.write(msgInvitation, encInvitation(id[:], skey, uint16(r.Port), true)); err != nil {
				_ = peer.write(msgResponse, encResponse(1, "not found"))
				return
			}
			_ = peer.write(msgInvitation, encInvitation(tid[:], ckey, uint16(r.Port), false))
			return
		default:
			_ = peer.write(msgResponse, encResponse(100, "unexpected message"))
			return
		}
	}
}

func (r *Relay) pinger(p *relayPeer) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-t.C:
			if p.write(msgPing, nil) != nil {
				p.conn.Close()
				return
			}
		}
	}
}

func (r *Relay) newSession(k1, k2 []byte) {
	s := &relaySession{keys: [2]string{string(k1), string(k2)}}
	r.mu.Lock()
	r.sessions[s.keys[0]] = s
	r.sessions[s.keys[1]] = s
	r.mu.Unlock()
	s.timer = time.AfterFunc(30*time.Second, func() { r.dropSession(s) })
}

func (r *Relay) dropSession(s *relaySession) {
	r.mu.Lock()
	delete(r.sessions, s.keys[0])
	delete(r.sessions, s.keys[1])
	r.mu.Unlock()
	s.mu.Lock()
	for _, c := range s.conns {
		if c != nil {
			c.Close()
		}
	}
	s.mu.Unlock()
}

func (r *Relay) sessionConn(c net.Conn) {
	typ, body, err := readRelayMsg(c)
	if err != nil || typ != msgJoinSess {
		c.Close()
		return
	}
	key, _, err := decBytes(body)
	if err != nil {
		c.Close()
		return
	}
	r.mu.Lock()
	s := r.sessions[string(key)]
	r.mu.Unlock()
	if s == nil {
		_ = writeRelayMsg(c, msgResponse, encResponse(1, "not found"))
		c.Close()
		return
	}
	idx := 0
	if s.keys[1] == string(key) {
		idx = 1
	}
	s.mu.Lock()
	if s.conns[idx] != nil {
		s.mu.Unlock()
		_ = writeRelayMsg(c, msgResponse, encResponse(2, "already connected"))
		c.Close()
		return
	}
	s.conns[idx] = c
	both := s.conns[0] != nil && s.conns[1] != nil
	s.mu.Unlock()
	if err := writeRelayMsg(c, msgResponse, encResponse(0, "success")); err != nil {
		r.dropSession(s)
		return
	}
	_ = c.SetDeadline(time.Time{})
	if !both {
		return
	}
	s.timer.Stop()
	r.mu.Lock()
	delete(r.sessions, s.keys[0])
	delete(r.sessions, s.keys[1])
	r.mu.Unlock()
	go r.splice(s.conns[0], s.conns[1])
}

func (r *Relay) splice(a, b net.Conn) {
	r.ActiveSess.Add(1)
	defer r.ActiveSess.Add(-1)
	var wg sync.WaitGroup
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		n, _ := io.Copy(dst, src)
		r.BytesProxied.Add(n)
		dst.Close()
		src.Close()
	}
	wg.Add(2)
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
}

// ---- wire format (XDR) ----

func writeRelayMsg(w io.Writer, typ int32, body []byte) error {
	buf := make([]byte, 12+len(body))
	binary.BigEndian.PutUint32(buf[0:], relayMagic)
	binary.BigEndian.PutUint32(buf[4:], uint32(typ))
	binary.BigEndian.PutUint32(buf[8:], uint32(len(body)))
	copy(buf[12:], body)
	_, err := w.Write(buf)
	return err
}

func readRelayMsg(r io.Reader) (int32, []byte, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if binary.BigEndian.Uint32(hdr[0:]) != relayMagic {
		return 0, nil, errors.New("relay: bad magic")
	}
	typ := int32(binary.BigEndian.Uint32(hdr[4:]))
	n := binary.BigEndian.Uint32(hdr[8:])
	if n > 1024 {
		return 0, nil, fmt.Errorf("relay: message too large (%d)", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return typ, body, nil
}

func pad4(n int) int { return (4 - n%4) % 4 }

func encBytes(dst, b []byte) []byte {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(b)))
	dst = append(dst, l[:]...)
	dst = append(dst, b...)
	return append(dst, make([]byte, pad4(len(b)))...)
}

func encUint32(dst []byte, v uint32) []byte {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], v)
	return append(dst, l[:]...)
}

func decBytes(b []byte) ([]byte, []byte, error) {
	if len(b) < 4 {
		return nil, nil, errors.New("xdr: short")
	}
	n := int(binary.BigEndian.Uint32(b))
	if n > 256 || len(b) < 4+n {
		return nil, nil, errors.New("xdr: bad length")
	}
	end := 4 + n + pad4(n)
	if end > len(b) {
		end = len(b)
	}
	return b[4 : 4+n], b[end:], nil
}

func decString(b []byte) (string, []byte, error) {
	v, rest, err := decBytes(b)
	return string(v), rest, err
}

func encResponse(code int32, msg string) []byte {
	b := encUint32(nil, uint32(code))
	return encBytes(b, []byte(msg))
}

func encInvitation(from, key []byte, port uint16, server bool) []byte {
	b := encBytes(nil, from)
	b = encBytes(b, key)
	b = encBytes(b, nil) // address: empty = "use the relay's address"
	b = encUint32(b, uint32(port))
	s := uint32(0)
	if server {
		s = 1
	}
	return encUint32(b, s)
}

func randKey() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return k
}

var _ = log.Printf
