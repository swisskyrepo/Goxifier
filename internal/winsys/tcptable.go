package winsys

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi           = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTCP = iphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUDP = iphlpapi.NewProc("GetExtendedUdpTable")
	procSetTCPEntry    = iphlpapi.NewProc("SetTcpEntry")
)

const (
	afInet  = 2
	afInet6 = 23

	tcpTableOwnerPIDAll = 5
	udpTableOwnerPID    = 1

	rowTCP4 = 24 // MIB_TCPROW_OWNER_PID
	rowTCP6 = 56 // MIB_TCP6ROW_OWNER_PID
	rowUDP4 = 12 // MIB_UDPROW_OWNER_PID
	rowUDP6 = 28 // MIB_UDP6ROW_OWNER_PID
)

// portTable maps a local port to the process that owns it.
type portTable map[uint16]uint32

// tableCache keeps a recently built port-to-PID map. Rebuilding costs a
// syscall and a full copy of the connection table, which is far too expensive
// to repeat for every packet during a connection burst.
type tableCache struct {
	mu      sync.Mutex
	table   portTable
	fetched time.Time
	build   func() portTable
}

// refreshWindow is how long a built table is reused when it already answers the
// question being asked.
const refreshWindow = 250 * time.Millisecond

func (c *tableCache) lookup(port uint16) (uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.table != nil && time.Since(c.fetched) < refreshWindow {
		if pid, ok := c.table[port]; ok {
			return pid, true
		}
	}
	// A miss must never be answered from an existing snapshot. The caller is
	// asking about a connection that has just been opened, so it is very
	// likely to be newer than the table; reporting "no owner" would leave the
	// connection unattributed, and an unattributed connection silently falls
	// through to the profile's default action instead of matching its rule.
	// Rebuilding costs a syscall per new connection, which is affordable
	// because this is only reached when a flow is first seen.
	c.table = c.build()
	c.fetched = time.Now()
	pid, ok := c.table[port]
	return pid, ok
}

var (
	tcpCache = &tableCache{build: func() portTable { return buildTCP() }}
	udpCache = &tableCache{build: func() portTable { return buildUDP() }}
)

// LookupTCPPID returns the process that owns the socket bound to localPort.
// Both address families are searched because a dual-stack socket can appear in
// either table.
func LookupTCPPID(localPort uint16) (uint32, bool) { return tcpCache.lookup(localPort) }

// LookupUDPPID is the UDP equivalent of LookupTCPPID.
func LookupUDPPID(localPort uint16) (uint32, bool) { return udpCache.lookup(localPort) }

// Field offsets within one table row.
//
//	MIB_TCPROW_OWNER_PID:   dwState 0, dwLocalAddr 4, dwLocalPort 8,
//	                        dwRemoteAddr 12, dwRemotePort 16, dwOwningPid 20
//	MIB_TCP6ROW_OWNER_PID:  ucLocalAddr 0, dwLocalScopeId 16, dwLocalPort 20,
//	                        ucRemoteAddr 24, dwRemoteScopeId 40,
//	                        dwRemotePort 44, dwState 48, dwOwningPid 52
//	MIB_UDPROW_OWNER_PID:   dwLocalAddr 0, dwLocalPort 4, dwOwningPid 8
//	MIB_UDP6ROW_OWNER_PID:  ucLocalAddr 0, dwLocalScopeId 16, dwLocalPort 20,
//	                        dwOwningPid 24
type rowLayout struct {
	size     int
	addrOff  int
	portOff  int
	pidOff   int
	stateOff int // -1 when the row carries no state field
	// peerAddrOff and peerPortOff are -1 for the connectionless UDP rows,
	// which name no peer.
	peerAddrOff int
	peerPortOff int
	isV6        bool
}

var (
	layoutTCP4 = rowLayout{size: rowTCP4, addrOff: 4, portOff: 8, pidOff: 20, stateOff: 0, peerAddrOff: 12, peerPortOff: 16}
	layoutTCP6 = rowLayout{size: rowTCP6, addrOff: 0, portOff: 20, pidOff: 52, stateOff: 48, peerAddrOff: 24, peerPortOff: 44, isV6: true}
	layoutUDP4 = rowLayout{size: rowUDP4, addrOff: 0, portOff: 4, pidOff: 8, stateOff: -1, peerAddrOff: -1, peerPortOff: -1}
	layoutUDP6 = rowLayout{size: rowUDP6, addrOff: 0, portOff: 20, pidOff: 24, stateOff: -1, peerAddrOff: -1, peerPortOff: -1, isV6: true}
)

// dwState values from the MIB_TCP_STATE enumeration.
const (
	// TCPStateListen is the state of a passive socket.
	TCPStateListen uint32 = 2
	// TCPStateEstablished is the state of a connection that is carrying
	// traffic, which is the only kind worth interrupting.
	TCPStateEstablished uint32 = 5
	// mibTCPStateDeleteTCB is not a state a connection is ever found in: it is
	// the value written back to tear a connection down.
	mibTCPStateDeleteTCB uint32 = 12
)

func buildTCP() portTable {
	t := make(portTable, 512)
	addRows(t, extendedTable(procGetExtendedTCP, afInet, tcpTableOwnerPIDAll), layoutTCP4)
	addRows(t, extendedTable(procGetExtendedTCP, afInet6, tcpTableOwnerPIDAll), layoutTCP6)
	return t
}

func buildUDP() portTable {
	t := make(portTable, 256)
	addRows(t, extendedTable(procGetExtendedUDP, afInet, udpTableOwnerPID), layoutUDP4)
	addRows(t, extendedTable(procGetExtendedUDP, afInet6, udpTableOwnerPID), layoutUDP6)
	return t
}

// addRows walks a MIB_*TABLE_OWNER_PID buffer and records the owner of each
// local port.
func addRows(t portTable, buf []byte, l rowLayout) {
	if len(buf) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(buf[0:4]))
	body := buf[4:]
	for i := 0; i < n; i++ {
		off := i * l.size
		if off+l.size > len(body) {
			return
		}
		row := body[off : off+l.size]
		// A listening socket must not shadow the outbound connection whose
		// ephemeral port we are actually looking for.
		if l.stateOff >= 0 {
			state := binary.LittleEndian.Uint32(row[l.stateOff : l.stateOff+4])
			if state == TCPStateListen {
				continue
			}
		}
		// The port occupies the low half of a DWORD in network byte order.
		port := binary.BigEndian.Uint16(row[l.portOff : l.portOff+2])
		pid := binary.LittleEndian.Uint32(row[l.pidOff : l.pidOff+4])
		if port != 0 {
			if _, exists := t[port]; !exists {
				t[port] = pid
			}
		}
	}
}

// ----------------------------------------------------------------- flows ---

// Flow is one connection from the system table, with both endpoints and its
// owner. LookupTCPPID answers a narrower question and is what the packet path
// uses; this is for the rare case that needs to reason about connections the
// engine did not open.
type Flow struct {
	Local  netip.AddrPort
	Remote netip.AddrPort
	State  uint32
	PID    uint32
}

// ErrIPv6NotSupported is returned by CloseTCPFlow for an IPv6 connection.
// Windows exposes SetTcpEntry for IPv4 only; there is no SetTcp6Entry, so an
// IPv6 connection cannot be torn down from user mode.
var ErrIPv6NotSupported = errors.New("windows cannot abort an IPv6 connection")

// TCPFlows returns every row of the system TCP table, both address families.
// Listening sockets are included, with a zero peer, because knowing which
// process serves a port is as useful as knowing who is connected to it; State
// is what tells the two apart.
func TCPFlows() []Flow {
	var out []Flow
	out = appendFlows(out, extendedTable(procGetExtendedTCP, afInet, tcpTableOwnerPIDAll), layoutTCP4)
	out = appendFlows(out, extendedTable(procGetExtendedTCP, afInet6, tcpTableOwnerPIDAll), layoutTCP6)
	return out
}

func appendFlows(out []Flow, buf []byte, l rowLayout) []Flow {
	if len(buf) < 4 {
		return out
	}
	n := int(binary.LittleEndian.Uint32(buf[0:4]))
	body := buf[4:]
	for i := 0; i < n; i++ {
		off := i * l.size
		if off+l.size > len(body) {
			return out
		}
		row := body[off : off+l.size]
		state := binary.LittleEndian.Uint32(row[l.stateOff : l.stateOff+4])
		out = append(out, Flow{
			Local:  rowEndpoint(row, l.addrOff, l.portOff, l.isV6),
			Remote: rowEndpoint(row, l.peerAddrOff, l.peerPortOff, l.isV6),
			State:  state,
			PID:    binary.LittleEndian.Uint32(row[l.pidOff : l.pidOff+4]),
		})
	}
	return out
}

// rowEndpoint reads one address and port pair out of a table row. The address
// bytes are already in network order, and the port occupies the low half of a
// DWORD, also in network order.
func rowEndpoint(row []byte, addrOff, portOff int, isV6 bool) netip.AddrPort {
	var ip netip.Addr
	if isV6 {
		ip = netip.AddrFrom16([16]byte(row[addrOff : addrOff+16])).Unmap()
	} else {
		ip = netip.AddrFrom4([4]byte(row[addrOff : addrOff+4]))
	}
	return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(row[portOff:portOff+2]))
}

// mibTCPRow mirrors MIB_TCPROW, the row SetTcpEntry takes. Every field is a
// DWORD holding a value in network byte order, exactly as the table reported
// it.
type mibTCPRow struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
}

// CloseTCPFlow aborts an established connection by deleting its transmission
// control block, which is what Resource Monitor's "close connection" does. The
// application's socket fails on its next use, and a client that pools
// connections opens a fresh one, which is the point: a connection opened before
// the engine started never had its SYN diverted and would otherwise keep
// flowing outside the tunnel for as long as the application held it open.
//
// It needs administrator rights, which Goxifier already has to have for the
// driver.
func CloseTCPFlow(f Flow) error {
	if !f.Local.Addr().Is4() || !f.Remote.Addr().Is4() {
		return ErrIPv6NotSupported
	}
	row := mibTCPRow{
		State:      mibTCPStateDeleteTCB,
		LocalAddr:  addrDWORD(f.Local.Addr()),
		LocalPort:  portDWORD(f.Local.Port()),
		RemoteAddr: addrDWORD(f.Remote.Addr()),
		RemotePort: portDWORD(f.Remote.Port()),
	}
	r, _, _ := procSetTCPEntry.Call(uintptr(unsafe.Pointer(&row)))
	if r != 0 {
		// The code is worth printing alongside the text: SetTcpEntry answers
		// with values that have no message in the system table.
		return fmt.Errorf("SetTcpEntry returned %d: %w", r, windows.Errno(r))
	}
	return nil
}

// addrDWORD packs an IPv4 address into a DWORD in network byte order.
func addrDWORD(a netip.Addr) uint32 {
	b := a.As4()
	return binary.LittleEndian.Uint32(b[:])
}

// portDWORD packs a port into the low half of a DWORD in network byte order,
// the form both GetExtendedTcpTable reports and SetTcpEntry expects.
func portDWORD(p uint16) uint32 {
	var b [4]byte
	binary.BigEndian.PutUint16(b[:2], p)
	return binary.LittleEndian.Uint32(b[:])
}

func extendedTable(proc *windows.LazyProc, family, class uintptr) []byte {
	var size uint32
	// First call sizes the buffer.
	proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, family, class, 0)
	for attempt := 0; attempt < 4 && size > 0; attempt++ {
		buf := make([]byte, size)
		r, _, _ := proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			family,
			class,
			0,
		)
		switch r {
		case 0: // NO_ERROR
			if int(size) <= len(buf) {
				return buf[:size]
			}
			return buf
		case uintptr(windows.ERROR_INSUFFICIENT_BUFFER):
			continue // size was updated; try again
		default:
			return nil
		}
	}
	return nil
}
