package ui

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	user32           = windows.NewLazySystemDLL("user32.dll")
	procSetWindowPos = user32.NewProc("SetWindowPos")
	procPostMessageW = user32.NewProc("PostMessageW")

	shell32            = windows.NewLazySystemDLL("shell32.dll")
	procExtractIconExW = shell32.NewProc("ExtractIconExW")
)

const (
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1
)

// applyWindowIcon points the caption and Alt+Tab at the icon embedded in the
// executable. The taskbar finds it on its own, but a window whose class
// carries no icon shows a placeholder in its own title bar until it is told
// otherwise.
func applyWindowIcon(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	path, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return
	}
	var large, small windows.Handle
	// Group 0 is the first icon in the file, which is the one rsrc embedded.
	n, _, _ := procExtractIconExW.Call(
		uintptr(unsafe.Pointer(path)), 0,
		uintptr(unsafe.Pointer(&large)),
		uintptr(unsafe.Pointer(&small)),
		1,
	)
	if n == 0 {
		return
	}
	// Posted, not sent: this runs off the window's own thread, and a
	// synchronous send would wait for that thread to pump messages. The
	// handles are intentionally left alive for the life of the process,
	// because the window keeps referencing them.
	if large != 0 {
		procPostMessageW.Call(hwnd, wmSetIcon, iconBig, uintptr(large))
	}
	if small != 0 {
		procPostMessageW.Call(hwnd, wmSetIcon, iconSmall, uintptr(small))
	}
}

// SetWindowPos flags: change the frame without moving, resizing or restacking.
//
// swpAsyncWindowPos matters more than it looks. Without it SetWindowPos sends
// WM_NCCALCSIZE and friends synchronously to the thread that owns the window.
// Gio owns the window on its own OS thread, so calling this from the goroutine
// that reads events deadlocks the pair: this call waits for the window thread,
// which is waiting for the event loop to come back round. Posting the request
// instead keeps both sides moving.
const (
	swpNoSize         = 0x0001
	swpNoMove         = 0x0002
	swpNoZOrder       = 0x0004
	swpFrameChange    = 0x0020
	swpAsyncWindowPos = 0x4000
)

// Desktop Window Manager attributes. The dark-mode flag moved between 19 and
// 20 during Windows 10's life, so both are attempted; the unsupported one
// simply fails.
const (
	dwmUseImmersiveDarkModeOld = 19
	dwmUseImmersiveDarkMode    = 20
	dwmCaptionColor            = 35 // Windows 11 only
	dwmBorderColor             = 34 // Windows 11 only
)

// applyDarkTitleBar asks the window manager for a dark caption, so the system
// frame matches the interface instead of sitting above it as a white bar. It
// reports which attribute the running Windows build accepted, or -1 if none
// did.
func applyDarkTitleBar(hwnd uintptr) int {
	if hwnd == 0 {
		return -1
	}
	accepted := -1
	enabled := int32(1)
	for _, attr := range []uintptr{dwmUseImmersiveDarkMode, dwmUseImmersiveDarkModeOld} {
		// DwmSetWindowAttribute returns an HRESULT; S_OK is zero.
		hr, _, _ := procDwmSetWindowAttribute.Call(hwnd, attr,
			uintptr(unsafe.Pointer(&enabled)), unsafe.Sizeof(enabled))
		if hr == 0 && accepted < 0 {
			accepted = int(attr)
		}
	}

	// On Windows 11 the caption can be tinted exactly. DWM takes COLORREF,
	// which is 0x00BBGGRR.
	caption := colorRef(dark().Sidebar.R, dark().Sidebar.G, dark().Sidebar.B)
	border := colorRef(dark().Border.R, dark().Border.G, dark().Border.B)
	procDwmSetWindowAttribute.Call(hwnd, dwmCaptionColor,
		uintptr(unsafe.Pointer(&caption)), unsafe.Sizeof(caption))
	procDwmSetWindowAttribute.Call(hwnd, dwmBorderColor,
		uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))

	// The caption is only redrawn when the frame is invalidated; without this
	// the window keeps its light bar until the user resizes it.
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoZOrder|swpFrameChange|swpAsyncWindowPos)
	return accepted
}

func colorRef(r, g, b uint8) uint32 {
	return uint32(b)<<16 | uint32(g)<<8 | uint32(r)
}
