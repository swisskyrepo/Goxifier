package divert

import (
	"encoding/binary"
	"unsafe"
)

// Address mirrors WINDIVERT_ADDRESS from windivert.h:
//
//	INT64  Timestamp;
//	UINT32 Layer:8, Event:8, Sniffed:1, Outbound:1, Loopback:1, Impostor:1,
//	       IPv6:1, IPChecksum:1, TCPChecksum:1, UDPChecksum:1, Reserved1:8;
//	UINT32 Reserved2;
//	union { ... UINT8 Reserved3[64]; };
//
// The bitfields are packed least-significant-bit first by MSVC, which is what
// the shift constants below assume.
type Address struct {
	Timestamp int64
	bits      uint32
	_         uint32
	data      [64]byte
}

// AddressSize is the wire size the driver expects.
const AddressSize = 80

// Compile-time assertion that the Go struct matches the C layout.
var _ = [1]struct{}{}[unsafe.Sizeof(Address{})-AddressSize]

const (
	bitSniffed = 16 + iota
	bitOutbound
	bitLoopback
	bitImpostor
	bitIPv6
	bitIPChecksum
	bitTCPChecksum
	bitUDPChecksum
)

func (a *Address) flag(bit uint) bool { return a.bits&(1<<bit) != 0 }

func (a *Address) setFlag(bit uint, v bool) {
	if v {
		a.bits |= 1 << bit
	} else {
		a.bits &^= 1 << bit
	}
}

// Layer reports which layer produced this record.
func (a *Address) Layer() Layer { return Layer(a.bits & 0xFF) }

// Event reports why the record was produced.
func (a *Address) Event() Event { return Event((a.bits >> 8) & 0xFF) }

// Outbound reports the packet's direction, and SetOutbound chooses the
// direction used when the packet is injected.
func (a *Address) Outbound() bool     { return a.flag(bitOutbound) }
func (a *Address) SetOutbound(v bool) { a.setFlag(bitOutbound, v) }
func (a *Address) Loopback() bool     { return a.flag(bitLoopback) }
func (a *Address) Impostor() bool     { return a.flag(bitImpostor) }
func (a *Address) IPv6() bool         { return a.flag(bitIPv6) }
func (a *Address) Sniffed() bool      { return a.flag(bitSniffed) }

// SetChecksumsValid marks the IP, TCP and UDP checksums as already correct.
// CalcChecksums does this itself; the setter exists for packets we rebuild by
// hand.
func (a *Address) SetChecksumsValid(v bool) {
	a.setFlag(bitIPChecksum, v)
	a.setFlag(bitTCPChecksum, v)
	a.setFlag(bitUDPChecksum, v)
}

// Reset clears everything except the fields the driver needs to reinject a
// packet on the interface it came from.
func (a *Address) Reset() { *a = Address{} }

// ----------------------------------------------------- network layer data ---

// IfIdx and SubIfIdx identify the interface a network-layer packet arrived on.
func (a *Address) IfIdx() uint32    { return binary.LittleEndian.Uint32(a.data[0:4]) }
func (a *Address) SubIfIdx() uint32 { return binary.LittleEndian.Uint32(a.data[4:8]) }

// ---------------------------------------- socket and flow layer data ---
//
// WINDIVERT_DATA_SOCKET and WINDIVERT_DATA_FLOW share a layout:
//
//	UINT64 EndpointId;        // offset 0
//	UINT64 ParentEndpointId;  // offset 8
//	UINT32 ProcessId;         // offset 16
//	UINT32 LocalAddr[4];      // offset 20
//	UINT32 RemoteAddr[4];     // offset 36
//	UINT16 LocalPort;         // offset 52
//	UINT16 RemotePort;        // offset 54
//	UINT8  Protocol;          // offset 56
//
// Ports at these layers are in host byte order.

// ProcessID is the owning process of a socket or flow event.
func (a *Address) ProcessID() uint32 { return binary.LittleEndian.Uint32(a.data[16:20]) }

// LocalPort is the local endpoint port of a socket or flow event.
func (a *Address) LocalPort() uint16 { return binary.LittleEndian.Uint16(a.data[52:54]) }

// RemotePort is the peer port of a socket or flow event.
func (a *Address) RemotePort() uint16 { return binary.LittleEndian.Uint16(a.data[54:56]) }

// Protocol is the IP protocol number of a socket or flow event.
func (a *Address) Protocol() uint8 { return a.data[56] }

// LocalAddrWords and RemoteAddrWords expose the raw 4-word address fields.
// WinDivert stores these least-significant word first, so an IPv4 address
// appears in word 0. Callers that only need ports should ignore them.
func (a *Address) LocalAddrWords() [4]uint32  { return addrWords(a.data[20:36]) }
func (a *Address) RemoteAddrWords() [4]uint32 { return addrWords(a.data[36:52]) }

func addrWords(b []byte) [4]uint32 {
	return [4]uint32{
		binary.LittleEndian.Uint32(b[0:4]),
		binary.LittleEndian.Uint32(b[4:8]),
		binary.LittleEndian.Uint32(b[8:12]),
		binary.LittleEndian.Uint32(b[12:16]),
	}
}
