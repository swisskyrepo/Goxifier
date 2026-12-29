// Package divert is a thin, cgo-free binding for the WinDivert 2.2 user-mode
// library. Only the subset Goxifier needs is exposed.
package divert

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Layer selects which part of the network stack a handle attaches to.
type Layer uint8

const (
	LayerNetwork        Layer = 0
	LayerNetworkForward Layer = 1
	LayerFlow           Layer = 2
	LayerSocket         Layer = 3
	LayerReflect        Layer = 4
)

// Event identifies why a record was delivered.
type Event uint8

const (
	EventNetworkPacket Event = 0
	EventFlowEstablish Event = 1
	EventFlowDeleted   Event = 2
	EventSocketBind    Event = 3
	EventSocketConnect Event = 4
	EventSocketListen  Event = 5
	EventSocketAccept  Event = 6
	EventSocketClose   Event = 7
	EventReflectOpen   Event = 8
	EventReflectClose  Event = 9
)

// Open flags.
const (
	FlagSniff     uint64 = 0x0001
	FlagDrop      uint64 = 0x0002
	FlagRecvOnly  uint64 = 0x0004
	FlagSendOnly  uint64 = 0x0008
	FlagNoInstall uint64 = 0x0010
	FlagFragments uint64 = 0x0020
)

// Param identifiers for SetParam.
type Param uint32

const (
	ParamQueueLength Param = 0
	ParamQueueTime   Param = 1
	ParamQueueSize   Param = 2
)

// Shutdown directions.
const (
	ShutdownRecv = 1
	ShutdownSend = 2
	ShutdownBoth = 3
)

// Queue tuning. The defaults are small enough that a busy machine can drop
// packets while the Go side is scheduling, so we raise them at open time.
const (
	QueueLength = 8192
	QueueTime   = 2000
	QueueSize   = 33554432
)

var (
	// loadMu guards the load, and loaded records that it worked. A failure is
	// deliberately not recorded: see Load.
	loadMu sync.Mutex
	loaded bool

	procOpen          *windows.Proc
	procRecv          *windows.Proc
	procSend          *windows.Proc
	procShutdown      *windows.Proc
	procClose         *windows.Proc
	procSetParam      *windows.Proc
	procCalcChecksums *windows.Proc
)

// ErrNoData is returned by Recv once the handle has been shut down.
var ErrNoData = errors.New("windivert: handle shut down")

// DLLName and DriverName are the files that must sit next to the executable.
const (
	DLLName      = "WinDivert.dll"
	DriverName64 = "WinDivert64.sys"
	DriverName32 = "WinDivert32.sys"
)

// SearchDirs lists the directories probed for WinDivert.dll, in order.
func SearchDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	return dirs
}

// ErrDriverUnavailable wraps every reason the library could not be brought up:
// missing, unreadable, or not the library it claims to be. They all have the
// same answer, which is to install or repair WinDivert, so a caller that wants
// to offer that answer can test for this one error rather than reading the
// message.
var ErrDriverUnavailable = errors.New("the WinDivert driver is not available")

// Load resolves WinDivert.dll. It is safe to call repeatedly.
//
// Only a success is remembered. A failure is not, because the ordinary reason
// for one is that the library was not there yet, and the interface offers to
// download it without restarting: remembering the first answer would mean the
// engine still refused to start with the driver sitting right beside it. Once
// a load works the procedure addresses never change again, so the work is done
// exactly once in the life that matters.
func Load() error {
	loadMu.Lock()
	defer loadMu.Unlock()
	if loaded {
		return nil
	}

	var path string
	for _, dir := range SearchDirs() {
		p := filepath.Join(dir, DLLName)
		if _, err := os.Stat(p); err == nil {
			path = p
			break
		}
	}
	if path == "" {
		return fmt.Errorf("%w: %s was not found next to the executable", ErrDriverUnavailable, DLLName)
	}
	d, err := windows.LoadDLL(path)
	if err != nil {
		return fmt.Errorf("%w: load %s: %w", ErrDriverUnavailable, path, err)
	}

	var missing error
	find := func(name string) *windows.Proc {
		p, err := d.FindProc(name)
		if err != nil && missing == nil {
			missing = fmt.Errorf("%w: %s has no %s export: %w", ErrDriverUnavailable, path, name, err)
		}
		return p
	}
	open := find("WinDivertOpen")
	recv := find("WinDivertRecv")
	send := find("WinDivertSend")
	shutdown := find("WinDivertShutdown")
	closeProc := find("WinDivertClose")
	setParam := find("WinDivertSetParam")
	checksums := find("WinDivertHelperCalcChecksums")
	if missing != nil {
		// Handed back so that a repaired copy can be loaded in its place
		// rather than this one being pinned for the rest of the run.
		_ = d.Release()
		return missing
	}

	// Published together, and only once every one of them resolved, so that
	// nothing can be called through a half-loaded library.
	procOpen, procRecv, procSend = open, recv, send
	procShutdown, procClose, procSetParam = shutdown, closeProc, setParam
	procCalcChecksums = checksums
	loaded = true
	return nil
}

// Handle is an open WinDivert handle.
type Handle struct {
	h      windows.Handle
	closed sync.Once
}

// Open installs (if necessary) and starts the WinDivert driver, returning a
// handle that receives every packet or event matching filter.
func Open(filter string, layer Layer, priority int16, flags uint64) (*Handle, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	f, err := windows.BytePtrFromString(filter)
	if err != nil {
		return nil, err
	}
	r, _, e := procOpen.Call(
		uintptr(unsafe.Pointer(f)),
		uintptr(layer),
		uintptr(uint16(priority)),
		uintptr(flags),
	)
	if windows.Handle(r) == windows.InvalidHandle {
		return nil, openError(e, filter)
	}
	h := &Handle{h: windows.Handle(r)}
	// Best effort; a driver that rejects tuning still works with defaults.
	_ = h.SetParam(ParamQueueLength, QueueLength)
	_ = h.SetParam(ParamQueueTime, QueueTime)
	_ = h.SetParam(ParamQueueSize, QueueSize)
	return h, nil
}

func openError(e error, filter string) error {
	var errno windows.Errno
	if !errors.As(e, &errno) {
		return fmt.Errorf("windivert: open failed: %w", e)
	}
	switch errno {
	case windows.ERROR_ACCESS_DENIED:
		return errors.New("windivert: access denied - Goxifier must run as Administrator")
	case windows.ERROR_INVALID_PARAMETER:
		return fmt.Errorf("windivert: the driver rejected the filter %q", filter)
	case windows.ERROR_FILE_NOT_FOUND:
		return fmt.Errorf("windivert: %s is missing next to %s", DriverName64, DLLName)
	case 577: // ERROR_INVALID_IMAGE_HASH
		return errors.New("windivert: the driver signature was rejected by Windows (Secure Boot or an outdated WinDivert build)")
	case 1275: // ERROR_DRIVER_BLOCKED
		return errors.New("windivert: the driver is blocked by a security policy or another security product")
	case 1060: // ERROR_SERVICE_DOES_NOT_EXIST
		return errors.New("windivert: the driver service could not be created - run as Administrator")
	}
	return fmt.Errorf("windivert: open failed: %w", e)
}

// Recv blocks until the next packet or event arrives. For the socket and flow
// layers pass a nil packet buffer.
func (h *Handle) Recv(packet []byte, addr *Address) (int, error) {
	var (
		pkt     uintptr
		pktLen  uintptr
		recvLen uint32
		pRecv   uintptr
	)
	if len(packet) > 0 {
		pkt = uintptr(unsafe.Pointer(&packet[0]))
		pktLen = uintptr(len(packet))
		pRecv = uintptr(unsafe.Pointer(&recvLen))
	}
	r, _, e := procRecv.Call(
		uintptr(h.h), pkt, pktLen, pRecv, uintptr(unsafe.Pointer(addr)),
	)
	if r == 0 {
		if errors.Is(e, windows.ERROR_NO_DATA) {
			return 0, ErrNoData
		}
		return 0, fmt.Errorf("windivert recv: %w", e)
	}
	return int(recvLen), nil
}

// Send injects a packet back into the stack. The direction is taken from
// addr.Outbound.
func (h *Handle) Send(packet []byte, addr *Address) (int, error) {
	if len(packet) == 0 {
		return 0, errors.New("windivert send: empty packet")
	}
	var sendLen uint32
	r, _, e := procSend.Call(
		uintptr(h.h),
		uintptr(unsafe.Pointer(&packet[0])),
		uintptr(len(packet)),
		uintptr(unsafe.Pointer(&sendLen)),
		uintptr(unsafe.Pointer(addr)),
	)
	if r == 0 {
		return 0, fmt.Errorf("windivert send: %w", e)
	}
	return int(sendLen), nil
}

// SetParam tunes the driver's queue for this handle.
func (h *Handle) SetParam(p Param, v uint64) error {
	r, _, e := procSetParam.Call(uintptr(h.h), uintptr(p), uintptr(v))
	if r == 0 {
		return fmt.Errorf("windivert setparam: %w", e)
	}
	return nil
}

// Shutdown unblocks any goroutine sitting in Recv.
func (h *Handle) Shutdown(how int) error {
	r, _, e := procShutdown.Call(uintptr(h.h), uintptr(how))
	if r == 0 {
		return fmt.Errorf("windivert shutdown: %w", e)
	}
	return nil
}

// Close releases the handle. Any packets still queued are reinjected by the
// driver, so applications do not lose connectivity when Goxifier exits.
func (h *Handle) Close() error {
	var err error
	h.closed.Do(func() {
		_ = h.Shutdown(ShutdownBoth)
		r, _, e := procClose.Call(uintptr(h.h))
		if r == 0 {
			err = fmt.Errorf("windivert close: %w", e)
		}
	})
	return err
}

// CalcChecksums recomputes the IP and transport checksums of a modified
// packet and marks them valid in addr.
func CalcChecksums(packet []byte, addr *Address, flags uint64) error {
	if len(packet) == 0 {
		return errors.New("windivert checksums: empty packet")
	}
	r, _, e := procCalcChecksums.Call(
		uintptr(unsafe.Pointer(&packet[0])),
		uintptr(len(packet)),
		uintptr(unsafe.Pointer(addr)),
		uintptr(flags),
	)
	if r == 0 {
		return fmt.Errorf("windivert checksums: %w", e)
	}
	return nil
}
