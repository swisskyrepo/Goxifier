package divert

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"unsafe"
)

// buildIPv4TCP assembles a minimal IPv4 + TCP packet for the parser tests.
func buildIPv4TCP(src, dst netip.Addr, sport, dport uint16, flags uint8, payload []byte) []byte {
	const ipHdr, tcpHdr = 20, 20
	buf := make([]byte, ipHdr+tcpHdr+len(payload))

	buf[0] = 0x45 // version 4, header length 5 words
	binary.BigEndian.PutUint16(buf[2:4], uint16(len(buf)))
	buf[8] = 64 // TTL
	buf[9] = ProtoTCP
	s4, d4 := src.As4(), dst.As4()
	copy(buf[12:16], s4[:])
	copy(buf[16:20], d4[:])

	t := buf[ipHdr:]
	binary.BigEndian.PutUint16(t[0:2], sport)
	binary.BigEndian.PutUint16(t[2:4], dport)
	t[12] = 5 << 4 // data offset
	t[13] = flags
	copy(t[tcpHdr:], payload)
	return buf
}

func buildIPv4UDP(src, dst netip.Addr, sport, dport uint16, payload []byte) []byte {
	const ipHdr, udpHdr = 20, 8
	buf := make([]byte, ipHdr+udpHdr+len(payload))
	buf[0] = 0x45
	binary.BigEndian.PutUint16(buf[2:4], uint16(len(buf)))
	buf[8] = 64
	buf[9] = ProtoUDP
	s4, d4 := src.As4(), dst.As4()
	copy(buf[12:16], s4[:])
	copy(buf[16:20], d4[:])

	u := buf[ipHdr:]
	binary.BigEndian.PutUint16(u[0:2], sport)
	binary.BigEndian.PutUint16(u[2:4], dport)
	binary.BigEndian.PutUint16(u[4:6], uint16(udpHdr+len(payload)))
	copy(u[udpHdr:], payload)
	return buf
}

func mustAddr(s string) netip.Addr {
	a, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return a
}

func TestParseIPv4TCP(t *testing.T) {
	src, dst := mustAddr("192.168.1.10"), mustAddr("93.184.216.34")
	pkt := buildIPv4TCP(src, dst, 51000, 443, TCPSyn, nil)

	v, ok := Parse(pkt)
	if !ok {
		t.Fatal("Parse rejected a well-formed IPv4 TCP packet")
	}
	if v.IsIPv6 {
		t.Error("packet was classified as IPv6")
	}
	if !v.IsTCP() || v.IsUDP() {
		t.Error("protocol was misclassified")
	}
	if v.SrcIP() != src || v.DstIP() != dst {
		t.Errorf("addresses = %v -> %v, want %v -> %v", v.SrcIP(), v.DstIP(), src, dst)
	}
	if v.SrcPort() != 51000 || v.DstPort() != 443 {
		t.Errorf("ports = %d -> %d, want 51000 -> 443", v.SrcPort(), v.DstPort())
	}
	if !v.IsSyn() {
		t.Error("SYN flag was not detected")
	}
	if v.IsFinOrRst() {
		t.Error("a SYN must not look like a teardown")
	}
}

func TestSynAckIsNotSyn(t *testing.T) {
	pkt := buildIPv4TCP(mustAddr("1.1.1.1"), mustAddr("2.2.2.2"), 1000, 80, TCPSyn|TCPAck, nil)
	v, _ := Parse(pkt)
	if v.IsSyn() {
		t.Error("SYN+ACK must not be treated as a new connection")
	}
}

func TestFinAndRstDetected(t *testing.T) {
	for _, f := range []uint8{TCPFin, TCPRst} {
		pkt := buildIPv4TCP(mustAddr("1.1.1.1"), mustAddr("2.2.2.2"), 1000, 80, f|TCPAck, nil)
		v, _ := Parse(pkt)
		if !v.IsFinOrRst() {
			t.Errorf("flag 0x%02x should be reported as a teardown", f)
		}
	}
}

// The redirection transform must be exactly reversible: an outbound packet
// rewritten towards the local redirector, then rewritten back on the reply
// path, must reproduce the original addressing.
func TestRedirectRoundTrip(t *testing.T) {
	local, remote := mustAddr("192.168.1.10"), mustAddr("93.184.216.34")
	const appPort, dstPort, listenPort = 51000, 443, 60000

	pkt := buildIPv4TCP(local, remote, appPort, dstPort, TCPSyn, nil)
	v, ok := Parse(pkt)
	if !ok {
		t.Fatal("Parse failed")
	}

	// Outbound leg: point the packet at the redirector.
	v.SetDstPort(listenPort)
	v.SwapIPs()

	if v.SrcIP() != remote || v.DstIP() != local {
		t.Fatalf("after redirect, addresses = %v -> %v, want %v -> %v", v.SrcIP(), v.DstIP(), remote, local)
	}
	if v.SrcPort() != appPort || v.DstPort() != listenPort {
		t.Fatalf("after redirect, ports = %d -> %d, want %d -> %d", v.SrcPort(), v.DstPort(), appPort, listenPort)
	}

	// The redirector's reply, as the local stack would emit it.
	reply := buildIPv4TCP(local, remote, listenPort, appPort, TCPSyn|TCPAck, nil)
	rv, ok := Parse(reply)
	if !ok {
		t.Fatal("Parse failed on the reply")
	}
	rv.SetSrcPort(dstPort)
	rv.SwapIPs()

	if rv.SrcIP() != remote || rv.DstIP() != local {
		t.Fatalf("reply addresses = %v -> %v, want %v -> %v", rv.SrcIP(), rv.DstIP(), remote, local)
	}
	if rv.SrcPort() != dstPort || rv.DstPort() != appPort {
		t.Fatalf("reply ports = %d -> %d, want %d -> %d", rv.SrcPort(), rv.DstPort(), dstPort, appPort)
	}
}

func TestSwapIPsIsInvolution(t *testing.T) {
	src, dst := mustAddr("10.0.0.1"), mustAddr("10.0.0.2")
	pkt := buildIPv4TCP(src, dst, 1, 2, 0, nil)
	v, _ := Parse(pkt)
	v.SwapIPs()
	v.SwapIPs()
	if v.SrcIP() != src || v.DstIP() != dst {
		t.Errorf("swapping twice changed the packet: %v -> %v", v.SrcIP(), v.DstIP())
	}
}

func TestParseIPv6TCP(t *testing.T) {
	src, dst := mustAddr("2001:db8::1"), mustAddr("2606:4700::1111")
	buf := make([]byte, 40+20)
	buf[0] = 0x60
	binary.BigEndian.PutUint16(buf[4:6], 20)
	buf[6] = ProtoTCP
	buf[7] = 64
	s16, d16 := src.As16(), dst.As16()
	copy(buf[8:24], s16[:])
	copy(buf[24:40], d16[:])
	binary.BigEndian.PutUint16(buf[40:42], 51000)
	binary.BigEndian.PutUint16(buf[42:44], 443)
	buf[40+12] = 5 << 4
	buf[40+13] = TCPSyn

	v, ok := Parse(buf)
	if !ok {
		t.Fatal("Parse rejected a well-formed IPv6 TCP packet")
	}
	if !v.IsIPv6 {
		t.Error("packet was not classified as IPv6")
	}
	if v.SrcIP() != src || v.DstIP() != dst {
		t.Errorf("addresses = %v -> %v, want %v -> %v", v.SrcIP(), v.DstIP(), src, dst)
	}
	if v.SrcPort() != 51000 || v.DstPort() != 443 || !v.IsSyn() {
		t.Error("IPv6 transport header was misread")
	}

	v.SwapIPs()
	if v.SrcIP() != dst || v.DstIP() != src {
		t.Error("IPv6 address swap failed")
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	cases := map[string][]byte{
		"empty":          {},
		"too short":      make([]byte, 8),
		"bad version":    append([]byte{0x35}, make([]byte, 30)...),
		"short IHL":      append([]byte{0x43}, make([]byte, 30)...),
		"truncated IPv6": append([]byte{0x60}, make([]byte, 20)...),
	}
	for name, pkt := range cases {
		if _, ok := Parse(pkt); ok {
			t.Errorf("Parse accepted a %s packet", name)
		}
	}
}

func TestParseRejectsNonFirstFragment(t *testing.T) {
	pkt := buildIPv4TCP(mustAddr("1.1.1.1"), mustAddr("2.2.2.2"), 1, 2, 0, nil)
	// A non-zero fragment offset means the transport header is not present.
	binary.BigEndian.PutUint16(pkt[6:8], 0x0001)
	if _, ok := Parse(pkt); ok {
		t.Error("Parse accepted a non-first fragment")
	}
}

func TestParseRejectsOtherProtocols(t *testing.T) {
	pkt := buildIPv4TCP(mustAddr("1.1.1.1"), mustAddr("2.2.2.2"), 1, 2, 0, nil)
	pkt[9] = 1 // ICMP
	if _, ok := Parse(pkt); ok {
		t.Error("Parse accepted an ICMP packet")
	}
}

func TestUDPPayload(t *testing.T) {
	want := []byte("dns query bytes")
	pkt := buildIPv4UDP(mustAddr("192.168.1.10"), mustAddr("1.1.1.1"), 40000, 53, want)
	v, ok := Parse(pkt)
	if !ok {
		t.Fatal("Parse rejected a well-formed UDP packet")
	}
	if !v.IsUDP() || v.DstPort() != 53 {
		t.Fatal("UDP header was misread")
	}
	if got := string(v.UDPPayload()); got != string(want) {
		t.Errorf("payload = %q, want %q", got, want)
	}
}

// A truncated or lying UDP length field must not send the slice out of range.
func TestUDPPayloadWithBadLength(t *testing.T) {
	pkt := buildIPv4UDP(mustAddr("1.1.1.1"), mustAddr("2.2.2.2"), 1, 53, []byte("abc"))
	binary.BigEndian.PutUint16(pkt[20+4:20+6], 60000)
	v, _ := Parse(pkt)
	if got := string(v.UDPPayload()); got != "abc" {
		t.Errorf("payload = %q, want the buffer contents to be trusted over the length field", got)
	}
}

// ---------------------------------------------------------------- address ---

func TestAddressLayout(t *testing.T) {
	if got := unsafe.Sizeof(Address{}); got != AddressSize {
		t.Fatalf("Address is %d bytes, but the driver expects %d", got, AddressSize)
	}
}

func TestAddressBitfields(t *testing.T) {
	var a Address
	// Layer occupies the low byte, Event the next one.
	a.bits = uint32(LayerSocket) | uint32(EventSocketConnect)<<8
	if a.Layer() != LayerSocket {
		t.Errorf("Layer() = %d, want %d", a.Layer(), LayerSocket)
	}
	if a.Event() != EventSocketConnect {
		t.Errorf("Event() = %d, want %d", a.Event(), EventSocketConnect)
	}

	a.SetOutbound(true)
	if !a.Outbound() {
		t.Error("SetOutbound(true) did not take effect")
	}
	// Setting a flag must not disturb the layer or event fields.
	if a.Layer() != LayerSocket || a.Event() != EventSocketConnect {
		t.Error("setting Outbound corrupted the layer or event field")
	}
	a.SetOutbound(false)
	if a.Outbound() {
		t.Error("SetOutbound(false) did not take effect")
	}

	a.SetChecksumsValid(true)
	if a.bits&(1<<bitIPChecksum) == 0 || a.bits&(1<<bitTCPChecksum) == 0 || a.bits&(1<<bitUDPChecksum) == 0 {
		t.Error("SetChecksumsValid did not set all three bits")
	}
}

func TestAddressSocketAccessors(t *testing.T) {
	var a Address
	// ProcessId at offset 16, LocalPort at 52, RemotePort at 54, Protocol 56.
	binary.LittleEndian.PutUint32(a.data[16:20], 4321)
	binary.LittleEndian.PutUint16(a.data[52:54], 51000)
	binary.LittleEndian.PutUint16(a.data[54:56], 443)
	a.data[56] = ProtoTCP

	if a.ProcessID() != 4321 {
		t.Errorf("ProcessID() = %d, want 4321", a.ProcessID())
	}
	if a.LocalPort() != 51000 {
		t.Errorf("LocalPort() = %d, want 51000", a.LocalPort())
	}
	if a.RemotePort() != 443 {
		t.Errorf("RemotePort() = %d, want 443", a.RemotePort())
	}
	if a.Protocol() != ProtoTCP {
		t.Errorf("Protocol() = %d, want %d", a.Protocol(), ProtoTCP)
	}
}
