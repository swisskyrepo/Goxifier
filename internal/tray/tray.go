// Package tray puts Goxifier in the notification area and keeps it there while
// the main window is out of the way.
//
// A proxifier is a background tool: once it is running the window has nothing
// to say, and the useful state is one bit, on or off. So minimising takes the
// window off the taskbar entirely and leaves the tray icon as the way back in,
// with the two things worth doing without opening it, starting or stopping,
// and quitting, on the right-click menu.
package tray

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Config describes the icon and what its menu does.
//
// OnToggle and OnExit are called on the tray's own thread, not the interface
// goroutine, so they must be safe to call from anywhere.
type Config struct {
	// Owner is the application's main window. It is hidden when the user
	// minimises it and restored when the icon is clicked.
	Owner uintptr
	// Title names the application in the tooltip.
	Title string
	// Running reports whether the engine is proxifying, which decides whether
	// the menu offers Start or Stop.
	Running func() bool
	// OnToggle is the Start/Stop item.
	OnToggle func()
	// OnExit is the Exit item.
	OnExit func()
}

// Icon is a live notification-area icon.
type Icon struct {
	cfg Config

	// hwnd is written before Run returns and never again, so the methods that
	// post to it from other goroutines see a settled value.
	hwnd  uintptr
	hicon windows.Handle

	// The fields below belong to the tray thread alone. Everything that
	// touches them is reached by posting a message, never by calling across.

	// tip is the last tooltip written, so it is only rewritten when it changes.
	tip string
	// suppress skips a few polls after a restore. The window is restored
	// asynchronously, so for a tick or two it can still report itself
	// minimised, and the poll would put it straight back in the tray.
	suppress int
}

// Menu item identifiers. Zero is what TrackPopupMenu returns when the menu is
// dismissed, so the real items start at one.
const (
	cmdToggle = 1
	cmdExit   = 2
)

// trayMessage is the private message the shell sends when the icon is clicked.
const trayMessage = wmApp + 1

// iconUID identifies the icon within this window. One icon, one id.
const iconUID = 1

// pollTimer watches for the window being minimised. There is no notification
// for that without subclassing the window Gio owns, and 120ms is quick enough
// that the window appears to go straight to the tray.
const (
	pollTimer = 1
	pollEvery = 120
)

// active is the icon the window procedure belongs to. The callback is a plain
// C function pointer with nowhere to carry a receiver, and a process has one
// tray icon, so it is held here. Guarded because Run and the tray thread touch
// it in that order.
var (
	activeMu sync.Mutex
	active   *Icon
)

// Run creates the icon and returns once it is visible. The message loop it
// needs runs on its own locked thread for the life of the process: a window
// belongs to the thread that created it, and that thread must keep pumping.
func Run(cfg Config) (*Icon, error) {
	if cfg.Running == nil || cfg.OnToggle == nil || cfg.OnExit == nil {
		return nil, errors.New("tray: Running, OnToggle and OnExit are all required")
	}
	if cfg.Title == "" {
		cfg.Title = "Goxifier"
	}

	ic := &Icon{cfg: cfg}
	ready := make(chan error, 1)
	go ic.serve(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return ic, nil
}

// serve owns the window and the message loop.
func (ic *Icon) serve(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	activeMu.Lock()
	active = ic
	activeMu.Unlock()

	if err := ic.create(); err != nil {
		ready <- err
		return
	}
	ready <- nil

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		// Zero is WM_QUIT; -1 is an error, and looping on it would spin.
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (ic *Icon) create() error {
	inst, _, _ := procGetModuleHandleW.Call(0)
	class, err := windows.UTF16PtrFromString("GoxifierTrayWindow")
	if err != nil {
		return err
	}

	wc := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   windows.NewCallback(wndProc),
		Instance:  windows.Handle(inst),
		ClassName: class,
	}
	// A class registered by an earlier icon in this process is still there and
	// is still the right one, so that failure is not one.
	if atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		if !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
			return fmt.Errorf("register the tray window class: %w", err)
		}
	}

	// A plain overlapped window that is never shown, rather than a
	// message-only one: message-only windows are excluded from the broadcast
	// that tells applications to put their icon back after Explorer restarts.
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(class)),
		wsOverlapped,
		cwUseDefault, cwUseDefault, cwUseDefault, cwUseDefault,
		0, 0, inst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("create the tray window: %w", err)
	}
	ic.hwnd = hwnd
	ic.hicon = smallExeIcon()

	if err := ic.add(); err != nil {
		return err
	}
	procSetTimer.Call(hwnd, pollTimer, pollEvery, 0)
	return nil
}

// add registers the icon with the shell. It is also how the icon comes back
// after Explorer has restarted.
func (ic *Icon) add() error {
	data := ic.notifyData(nifMessage | nifIcon | nifTip)
	if r, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&data))); r == 0 {
		return fmt.Errorf("add the tray icon: %w", err)
	}
	return nil
}

// setTip rewrites the tooltip when the engine's state changes, so hovering the
// icon answers the only question it can be asked.
func (ic *Icon) setTip(tip string) {
	if tip == ic.tip {
		return
	}
	ic.tip = tip
	data := ic.notifyData(nifTip)
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&data)))
}

func (ic *Icon) notifyData(flags uint32) notifyIconData {
	data := notifyIconData{
		CbSize:           uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:             ic.hwnd,
		UID:              iconUID,
		UFlags:           flags,
		UCallbackMessage: trayMessage,
		HIcon:            ic.hicon,
	}
	tip := ic.tip
	if tip == "" {
		tip = ic.cfg.Title
	}
	copyUTF16(data.SzTip[:], tip)
	return data
}

// Close removes the icon and stops the message loop. Without the removal the
// shell leaves a dead icon behind until the user waves the pointer over it.
func (ic *Icon) Close() {
	if ic == nil || ic.hwnd == 0 {
		return
	}
	data := ic.notifyData(0)
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
	procPostMessageW.Call(ic.hwnd, wmClose, 0, 0)
}

// restore brings the main window back, on the tray thread. It drives the
// window with the asynchronous calls: the window belongs to Gio's thread, and
// the synchronous form would wait on that thread to pump.
func (ic *Icon) restore() {
	if ic.cfg.Owner == 0 {
		return
	}
	ic.suppress = 4
	procShowWindowAsync.Call(ic.cfg.Owner, swShow)
	procShowWindowAsync.Call(ic.cfg.Owner, swRestore)
	procSetForegroundWindow.Call(ic.cfg.Owner)
}

// poll is the timer tick: it moves a window the user has just minimised into
// the tray, and keeps the tooltip honest.
func (ic *Icon) poll() {
	state := "stopped"
	if ic.cfg.Running() {
		state = "running"
	}
	ic.setTip(ic.cfg.Title + " (" + state + ")")

	if ic.cfg.Owner == 0 {
		return
	}
	if ic.suppress > 0 {
		ic.suppress--
		return
	}
	// IsIconic only reads the window's state, so unlike most window calls it
	// is safe to make from off that window's thread.
	if r, _, _ := procIsIconic.Call(ic.cfg.Owner); r != 0 {
		procShowWindowAsync.Call(ic.cfg.Owner, swHide)
	}
}

// showMenu opens the right-click menu and acts on the choice.
func (ic *Icon) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	label := "Start proxy"
	if ic.cfg.Running() {
		label = "Stop proxy"
	}
	if !appendItem(menu, cmdToggle, label) {
		return
	}
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	if !appendItem(menu, cmdExit, "Exit") {
		return
	}

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// The menu will not close on an outside click unless its owner is the
	// foreground window, and it leaves the owner stuck unless a message is
	// posted afterwards. Both are long-standing quirks of TrackPopupMenu.
	procSetForegroundWindow.Call(ic.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu, tpmRightButton|tpmReturnCmd|tpmNonNotify,
		uintptr(pt.X), uintptr(pt.Y), 0, ic.hwnd, 0,
	)
	procPostMessageW.Call(ic.hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdToggle:
		ic.cfg.OnToggle()
	case cmdExit:
		ic.cfg.OnExit()
	}
}

func appendItem(menu uintptr, id uintptr, label string) bool {
	p, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return false
	}
	r, _, _ := procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(p)))
	return r != 0
}

// wndProc handles the icon's messages. It runs on the tray thread.
//
// Every parameter is uintptr because this is called from C: the callback
// bridge passes register-sized values, and narrowing them in the signature
// would be a lie about the calling convention.
func wndProc(hwnd, message, wparam, lparam uintptr) uintptr {
	activeMu.Lock()
	ic := active
	activeMu.Unlock()
	if ic == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, message, wparam, lparam)
		return r
	}

	switch message {
	case trayMessage:
		// The shell packs the mouse message into the low word of lParam.
		switch uint32(lparam) & 0xFFFF {
		case wmLButtonUp, wmLButtonDblClk:
			ic.restore()
		case wmRButtonUp, wmContextMenu:
			ic.showMenu()
		}
		return 0
	case wmTimer:
		if wparam == pollTimer {
			ic.poll()
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	default:
		// Explorer restarting takes every icon with it and then broadcasts
		// this, which is the only chance to put ours back.
		if taskbarCreated != 0 && message == uintptr(taskbarCreated) {
			_ = ic.add()
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wparam, lparam)
	return r
}

// smallExeIcon takes the icon rsrc embedded in the executable, so the tray
// matches the taskbar and the title bar. A failure here is not worth
// reporting: the shell falls back to a blank icon, which is still clickable.
func smallExeIcon() windows.Handle {
	exe, err := os.Executable()
	if err != nil {
		return 0
	}
	path, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0
	}
	var large, small windows.Handle
	n, _, _ := procExtractIconExW.Call(
		uintptr(unsafe.Pointer(path)), 0,
		uintptr(unsafe.Pointer(&large)),
		uintptr(unsafe.Pointer(&small)),
		1,
	)
	if n == 0 {
		return 0
	}
	if small != 0 {
		return small
	}
	return large
}

// copyUTF16 writes s into a fixed-size UTF-16 field, truncated to fit and
// always terminated.
func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	src := windows.StringToUTF16(s)
	if len(src) > len(dst) {
		src = src[:len(dst)]
		src[len(src)-1] = 0
	}
	copy(dst, src)
}
