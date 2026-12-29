package divert

import (
	"encoding/binary"
	"net/netip"
)

// IP protocol numbers we care about.
const (
	ProtoTCP uint8 = 6
	ProtoUDP uint8 = 17
)

// TCP header flag bits.
const (
	TCPFin uint8 = 1 << 0
	TCPSyn uint8 = 1 << 1
	TCPRst uint8 = 1 << 2
	TCPPsh uint8 = 1 << 3
	TCPAck uint8 = 1 << 4
)

// View is a parsed, mutable window onto a raw IP packet. All methods write
// through to the underlying buffer.
type View struct {
	Buf      []byte
	IsIPv6   bool
	Proto    uint8
	ipHdrLen int
	transOff int
}

// Parse locates the IP and transport headers. It reports false for packets
// that are truncated, fragmented past the header, or carry a protocol other
// than TCP or UDP.
func Parse(buf []byte) (View, bool) {
	var v View
	if len(buf) < 20 {
		return v, false
	}
	v.Buf = buf
	switch buf[0] >> 4 {
	case 4:
		ihl := int(buf[0]&0x0F) * 4
		if ihl < 20 || len(buf) < ihl {
			return v, false
		}
		// A non-zero fragment offset means the transport header is absent.
		if binary.BigEndian.Uint16(buf[6:8])&0x1FFF != 0 {
			return v, false
		}
		v.ipHdrLen = ihl
		v.Proto = buf[9]
		v.transOff = ihl
	case 6:
		if len(buf) < 40 {
			return v, false
		}
		v.IsIPv6 = true
		v.ipHdrLen = 40
		next := buf[6]
		off := 40
		// Walk the extension header chain to reach the transport header.
		for hops := 0; hops < 8; hops++ {
			switch next {
			case ProtoTCP, ProtoUDP:
				v.Proto = next
				v.transOff = off
				if len(buf) < off+4 {
					return v, false
				}
				return v, true
			case 0, 43, 60, 135, 139, 140: // hop-by-hop, routing, dest opts, mobility
				if len(buf) < off+8 {
					return v, false
				}
				next = buf[off]
				off += (int(buf[off+1]) + 1) * 8
			case 44: // fragment header: only the first fragment has the transport header
				if len(buf) < off+8 {
					return v, false
				}
				if binary.BigEndian.Uint16(buf[off+2:off+4])&0xFFF8 != 0 {
					return v, false
				}
				next = buf[off]
				off += 8
			case 51: // authentication header
				if len(buf) < off+8 {
					return v, false
				}
				next = buf[off]
				off += (int(buf[off+1]) + 2) * 4
			default:
				return v, false
			}
			if off >= len(buf) {
				return v, false
			}
		}
		return v, false
	default:
		return v, false
	}

	if v.Proto != ProtoTCP && v.Proto != ProtoUDP {
		return v, false
	}
	if len(buf) < v.transOff+4 {
		return v, false
	}
	return v, true
}

// IsTCP and IsUDP classify the transport header.
func (v *View) IsTCP() bool { return v.Proto == ProtoTCP }
func (v *View) IsUDP() bool { return v.Proto == ProtoUDP }

func (v *View) srcSlice() []byte {
	if v.IsIPv6 {
		return v.Buf[8:24]
	}
	return v.Buf[12:16]
}

func (v *View) dstSlice() []byte {
	if v.IsIPv6 {
		return v.Buf[24:40]
	}
	return v.Buf[16:20]
}

func addrFrom(b []byte) netip.Addr {
	if len(b) == 4 {
		return netip.AddrFrom4([4]byte(b))
	}
	return netip.AddrFrom16([16]byte(b))
}

// SrcIP and DstIP read the addresses out of the IP header.
func (v *View) SrcIP() netip.Addr { return addrFrom(v.srcSlice()) }
func (v *View) DstIP() netip.Addr { return addrFrom(v.dstSlice()) }

// SwapIPs exchanges the source and destination addresses in place. This is the
// core of the redirection trick: it lets a packet bound for a remote host be
// reinjected as an inbound packet from that host.
func (v *View) SwapIPs() {
	s, d := v.srcSlice(), v.dstSlice()
	for i := range s {
		s[i], d[i] = d[i], s[i]
	}
}

// SetSrcIP and SetDstIP overwrite an address. The new address must match the
// packet's IP version.
func (v *View) SetSrcIP(a netip.Addr) { copyAddr(v.srcSlice(), a) }
func (v *View) SetDstIP(a netip.Addr) { copyAddr(v.dstSlice(), a) }

func copyAddr(dst []byte, a netip.Addr) {
	if len(dst) == 4 {
		b := a.Unmap().As4()
		copy(dst, b[:])
		return
	}
	b := a.As16()
	copy(dst, b[:])
}

// SrcPort and DstPort read the transport ports.
func (v *View) SrcPort() uint16 {
	return binary.BigEndian.Uint16(v.Buf[v.transOff : v.transOff+2])
}

func (v *View) DstPort() uint16 {
	return binary.BigEndian.Uint16(v.Buf[v.transOff+2 : v.transOff+4])
}

// SetSrcPort and SetDstPort overwrite the transport ports.
func (v *View) SetSrcPort(p uint16) {
	binary.BigEndian.PutUint16(v.Buf[v.transOff:v.transOff+2], p)
}

func (v *View) SetDstPort(p uint16) {
	binary.BigEndian.PutUint16(v.Buf[v.transOff+2:v.transOff+4], p)
}

// TCPFlags returns the control bits, or zero for non-TCP packets.
func (v *View) TCPFlags() uint8 {
	if !v.IsTCP() || len(v.Buf) < v.transOff+14 {
		return 0
	}
	return v.Buf[v.transOff+13]
}

// IsSyn reports a connection-opening segment: SYN set, ACK clear.
func (v *View) IsSyn() bool {
	f := v.TCPFlags()
	return f&TCPSyn != 0 && f&TCPAck == 0
}

// IsFinOrRst reports a segment that tears a connection down.
func (v *View) IsFinOrRst() bool {
	f := v.TCPFlags()
	return f&(TCPFin|TCPRst) != 0
}

// UDPPayload returns the datagram body, or nil when the packet is not a
// well-formed UDP datagram.
func (v *View) UDPPayload() []byte {
	if !v.IsUDP() || len(v.Buf) < v.transOff+8 {
		return nil
	}
	length := int(binary.BigEndian.Uint16(v.Buf[v.transOff+4 : v.transOff+6]))
	end := v.transOff + length
	if length < 8 || end > len(v.Buf) {
		// Trust the buffer over a bogus length field.
		return v.Buf[v.transOff+8:]
	}
	return v.Buf[v.transOff+8 : end]
}
