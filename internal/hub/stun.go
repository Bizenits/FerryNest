package hub

import (
	"encoding/binary"
	"net"
	"sync/atomic"
)

// STUN is a minimal RFC 5389 / 3489 binding server used by Syncthing to
// learn its external QUIC address and NAT type for hole punching.
//
// It listens on two UDP ports of the same IP. Responses carry
// CHANGED-ADDRESS/OTHER-ADDRESS pointing at the second port, so clients
// can tell endpoint-independent NATs (punchable) from symmetric ones.
// Requests asking for a response from a different IP/port are ignored,
// which makes the classification conservative (never claims "full cone").
type STUN struct {
	PublicIP func() net.IP
	Requests atomic.Int64
}

const (
	stunMagic          = 0x2112A442
	stunBindingReq     = 0x0001
	stunBindingResp    = 0x0101
	attrMappedAddress  = 0x0001
	attrChangeRequest  = 0x0003
	attrSourceAddress  = 0x0004
	attrChangedAddress = 0x0005
	attrXorMapped      = 0x0020
	attrOtherAddress   = 0x802c
)

// Serve runs on two already-bound sockets: primary and alternate.
func (s *STUN) Serve(primary, alternate *net.UDPConn) {
	go s.loop(primary, alternate)
	s.loop(alternate, primary)
}

func (s *STUN) loop(c, other *net.UDPConn) {
	buf := make([]byte, 1500)
	for {
		n, raddr, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if resp := s.respond(buf[:n], raddr, c, other); resp != nil {
			_, _ = c.WriteToUDP(resp, raddr)
		}
	}
}

func (s *STUN) respond(req []byte, raddr *net.UDPAddr, self, other *net.UDPConn) []byte {
	if len(req) < 20 || binary.BigEndian.Uint16(req[0:]) != stunBindingReq {
		return nil
	}
	mlen := int(binary.BigEndian.Uint16(req[2:]))
	if 20+mlen > len(req) {
		return nil
	}
	// Ignore change requests (we have a single IP).
	attrs := req[20 : 20+mlen]
	for len(attrs) >= 4 {
		t := binary.BigEndian.Uint16(attrs[0:])
		l := int(binary.BigEndian.Uint16(attrs[2:]))
		if 4+l > len(attrs) {
			break
		}
		if t == attrChangeRequest && l >= 4 && binary.BigEndian.Uint32(attrs[4:])&0x6 != 0 {
			return nil
		}
		adv := 4 + l + pad4(l)
		if adv > len(attrs) {
			break
		}
		attrs = attrs[adv:]
	}
	s.Requests.Add(1)
	txid := req[4:20]

	selfAddr := self.LocalAddr().(*net.UDPAddr)
	otherAddr := other.LocalAddr().(*net.UDPAddr)
	ip := s.PublicIP()
	if ip == nil {
		ip = selfAddr.IP
	}
	var body []byte
	body = appendAddrAttr(body, attrMappedAddress, raddr.IP, raddr.Port, nil)
	body = appendAddrAttr(body, attrXorMapped, raddr.IP, raddr.Port, txid)
	body = appendAddrAttr(body, attrSourceAddress, ip, selfAddr.Port, nil)
	body = appendAddrAttr(body, attrChangedAddress, ip, otherAddr.Port, nil)
	body = appendAddrAttr(body, attrOtherAddress, ip, otherAddr.Port, nil)

	out := make([]byte, 20, 20+len(body))
	binary.BigEndian.PutUint16(out[0:], stunBindingResp)
	binary.BigEndian.PutUint16(out[2:], uint16(len(body)))
	copy(out[4:20], txid) // includes magic cookie when the client sent one
	return append(out, body...)
}

func appendAddrAttr(dst []byte, typ uint16, ip net.IP, port int, xorTx []byte) []byte {
	fam := byte(0x01)
	addr := ip.To4()
	if addr == nil {
		fam = 0x02
		addr = ip.To16()
	}
	val := make([]byte, 4+len(addr))
	val[1] = fam
	p := uint16(port)
	a := append([]byte(nil), addr...)
	if xorTx != nil {
		p ^= uint16(stunMagic >> 16)
		for i := range a {
			a[i] ^= xorTx[i] // xorTx starts with the magic cookie, then the transaction id
		}
	}
	binary.BigEndian.PutUint16(val[2:], p)
	copy(val[4:], a)
	var hdr [4]byte
	binary.BigEndian.PutUint16(hdr[0:], typ)
	binary.BigEndian.PutUint16(hdr[2:], uint16(len(val)))
	dst = append(dst, hdr[:]...)
	return append(dst, val...)
}
