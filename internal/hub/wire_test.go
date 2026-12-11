package hub

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func TestRelayMessageRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	from := bytes.Repeat([]byte{7}, 32)
	key := bytes.Repeat([]byte{9}, 32)
	if err := writeRelayMsg(&buf, msgInvitation, encInvitation(from, key, 22067, true)); err != nil {
		t.Fatal(err)
	}
	typ, body, err := readRelayMsg(&buf)
	if err != nil || typ != msgInvitation {
		t.Fatal(typ, err)
	}
	f, rest, _ := decBytes(body)
	k, rest, _ := decBytes(rest)
	addr, rest, _ := decBytes(rest)
	port := binary.BigEndian.Uint32(rest)
	server := binary.BigEndian.Uint32(rest[4:])
	if !bytes.Equal(f, from) || !bytes.Equal(k, key) || len(addr) != 0 || port != 22067 || server != 1 {
		t.Fatalf("bad invitation decode")
	}
	// strings are padded to 4 bytes
	if r := encResponse(0, "success"); len(r) != 4+4+8 {
		t.Fatalf("padding: %d", len(r))
	}
}

func TestSTUNBinding(t *testing.T) {
	a, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	b, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer a.Close()
	defer b.Close()
	s := &STUN{PublicIP: func() net.IP { return net.IPv4(127, 0, 0, 1) }}
	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req, stunBindingReq)
	binary.BigEndian.PutUint32(req[4:], stunMagic)
	copy(req[8:], "abcdefghijkl")
	raddr := &net.UDPAddr{IP: net.IPv4(203, 0, 113, 5), Port: 40000}
	resp := s.respond(req, raddr, a, b)
	if binary.BigEndian.Uint16(resp) != stunBindingResp || !bytes.Equal(resp[4:20], req[4:20]) {
		t.Fatal("bad header")
	}
	found := map[uint16][]byte{}
	attrs := resp[20:]
	for len(attrs) >= 4 {
		typ := binary.BigEndian.Uint16(attrs)
		l := int(binary.BigEndian.Uint16(attrs[2:]))
		found[typ] = attrs[4 : 4+l]
		attrs = attrs[4+l:]
	}
	x := found[attrXorMapped]
	port := binary.BigEndian.Uint16(x[2:]) ^ uint16(stunMagic>>16)
	ip := make(net.IP, 4)
	for i := range ip {
		ip[i] = x[4+i] ^ req[4+i]
	}
	if port != 40000 || !ip.Equal(raddr.IP) {
		t.Fatalf("xor-mapped decoded to %v:%d", ip, port)
	}
	if found[attrChangedAddress] == nil || found[attrMappedAddress] == nil {
		t.Fatal("missing attributes")
	}
	// change requests are ignored (single IP server)
	cr := append(append([]byte{}, req...), 0, 3, 0, 4, 0, 0, 0, 6)
	binary.BigEndian.PutUint16(cr[2:], 8)
	if s.respond(cr, raddr, a, b) != nil {
		t.Fatal("change request must be ignored")
	}
}

func TestFixupAddresses(t *testing.T) {
	remote := &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 5555}
	got := fixupAddresses(remote, []string{"tcp://0.0.0.0:22000", "quic://:22000", "tcp://127.0.0.1:22000", "relay://hub:22067/?id=X", "tcp://192.168.1.2:22000", "bogus"})
	want := []string{"tcp://198.51.100.7:22000", "quic://198.51.100.7:22000", "relay://hub:22067/?id=X", "tcp://192.168.1.2:22000"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}
