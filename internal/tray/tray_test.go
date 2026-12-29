package tray

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

// The shell reads cbSize to decide which version of the structure it has been
// handed, so a field in the wrong place is not a compile error, it is an icon
// that never appears. These are the sizes the Windows SDK declares on a 64-bit
// build.
func TestStructuresMatchTheWindowsLayout(t *testing.T) {
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"NOTIFYICONDATAW", unsafe.Sizeof(notifyIconData{}), 976},
		{"WNDCLASSEXW", unsafe.Sizeof(wndClassEx{}), 80},
		{"MSG", unsafe.Sizeof(msg{}), 48},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("sizeof(%s) = %d, want %d", c.name, c.got, c.want)
		}
	}

	// The two fields the shell reads first have to be where it looks.
	var d notifyIconData
	base := uintptr(unsafe.Pointer(&d))
	if off := uintptr(unsafe.Pointer(&d.HWnd)) - base; off != 8 {
		t.Errorf("hWnd is at offset %d, want 8", off)
	}
	if off := uintptr(unsafe.Pointer(&d.SzTip)) - base; off != 40 {
		t.Errorf("szTip is at offset %d, want 40", off)
	}
}

// A tooltip longer than the field must be cut down rather than overrun it, and
// must still end in a terminator or the shell reads past the end.
func TestCopyUTF16TruncatesAndTerminates(t *testing.T) {
	var dst [8]uint16
	copyUTF16(dst[:], "abcdefghijklmnop")
	if dst[len(dst)-1] != 0 {
		t.Error("a truncated string was not terminated")
	}
	if got := decode(dst[:]); got != "abcdefg" {
		t.Errorf("got %q, want the first seven runes", got)
	}

	var room [16]uint16
	copyUTF16(room[:], "Goxifier")
	if got := decode(room[:]); got != "Goxifier" {
		t.Errorf("got %q, want Goxifier", got)
	}

	// An empty destination must not panic.
	copyUTF16(nil, "anything")
}

func decode(b []uint16) string {
	var sb strings.Builder
	for _, c := range b {
		if c == 0 {
			break
		}
		sb.WriteRune(rune(c))
	}
	return sb.String()
}

// Explorer's restart broadcast is the only way the icon comes back after the
// shell has been restarted, so failing to register for it is worth catching.
func TestTaskbarCreatedIsRegistered(t *testing.T) {
	if taskbarCreated == 0 {
		t.Error("the TaskbarCreated message was not registered")
	}
}

// The menu cannot work without these, and a nil call would panic on the tray
// thread where there is nothing to recover it.
func TestRunRequiresItsCallbacks(t *testing.T) {
	cases := map[string]Config{
		"no Running":  {OnToggle: func() {}, OnExit: func() {}},
		"no OnToggle": {Running: func() bool { return false }, OnExit: func() {}},
		"no OnExit":   {Running: func() bool { return false }, OnToggle: func() {}},
	}
	for name, cfg := range cases {
		if _, err := Run(cfg); err == nil {
			t.Errorf("%s: Run succeeded, want an error", name)
		}
	}
}

// The real thing: register a window class, create the window and hand the icon
// to the shell. Owner is left at zero so no window is hidden or restored, and
// the icon is removed straight away.
func TestRunCreatesAndRemovesARealIcon(t *testing.T) {
	var polled atomic.Int64
	ic, err := Run(Config{
		Title: "Goxifier test",
		Running: func() bool {
			polled.Add(1)
			return false
		},
		OnToggle: func() {},
		OnExit:   func() {},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ic.hwnd == 0 {
		t.Fatal("Run returned an icon with no window")
	}

	// The timer drives both the minimise watch and the tooltip, so seeing it
	// tick proves the message loop is running.
	deadline := time.Now().Add(3 * time.Second)
	for polled.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if polled.Load() == 0 {
		t.Error("the tray message loop never ticked")
	}

	ic.Close()

	// Close destroys the window, which ends the loop, which stops the timer.
	time.Sleep(400 * time.Millisecond)
	settled := polled.Load()
	time.Sleep(400 * time.Millisecond)
	if got := polled.Load(); got != settled {
		t.Errorf("the tray thread kept polling after Close: %d then %d", settled, got)
	}
}

// Close runs on the interface goroutine during shutdown, where the icon may
// never have been created because Run failed.
func TestCloseIsSafeWithoutAnIcon(t *testing.T) {
	var nilIcon *Icon
	nilIcon.Close()
	(&Icon{}).Close()
}
