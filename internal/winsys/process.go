// Package winsys wraps the Windows APIs Goxifier needs to attribute a
// connection to a process and to check its own privileges.
package winsys

import (
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Info describes a running process.
type Info struct {
	PID       uint32
	Path      string // full image path, empty when it could not be read
	Name      string // base file name
	ParentPID uint32
	// Created is the process creation time as a Windows FILETIME. It guards
	// against parent ids that Windows has since recycled.
	Created int64
	fetched time.Time
	valid   bool
}

// cacheTTL bounds how long a lookup is reused. Process identity does not
// change, but a recycled PID must not be served from a stale entry.
const cacheTTL = 15 * time.Second

// MaxAncestors caps the parent chain walk so a corrupted or cyclic parent
// relationship cannot spin forever.
const MaxAncestors = 12

// Cache memoises process lookups, which happen on every new connection.
type Cache struct {
	mu      sync.RWMutex
	entries map[uint32]Info
}

// NewCache returns an empty process cache.
func NewCache() *Cache {
	return &Cache{entries: make(map[uint32]Info)}
}

// Get returns information about pid, consulting the OS on a cache miss. The
// boolean reports whether the process could be opened at all; a false result
// still carries a usable PID so rules can match on "pid:N".
func (c *Cache) Get(pid uint32) (Info, bool) {
	now := time.Now()
	c.mu.RLock()
	e, ok := c.entries[pid]
	c.mu.RUnlock()
	if ok && now.Sub(e.fetched) < cacheTTL {
		return e, e.valid
	}

	info := query(pid)
	info.fetched = now
	c.mu.Lock()
	c.entries[pid] = info
	c.mu.Unlock()
	return info, info.valid
}

// Invalidate drops a cached entry, for use when a process is known to have
// exited.
func (c *Cache) Invalidate(pid uint32) {
	c.mu.Lock()
	delete(c.entries, pid)
	c.mu.Unlock()
}

// Sweep discards entries that have aged out, keeping the map bounded on a
// machine that churns through processes.
func (c *Cache) Sweep() {
	cutoff := time.Now().Add(-4 * cacheTTL)
	c.mu.Lock()
	for pid, e := range c.entries {
		if e.fetched.Before(cutoff) {
			delete(c.entries, pid)
		}
	}
	c.mu.Unlock()
}

// Ancestors walks the parent chain of pid and returns the ancestor ids and
// their executable names, nearest parent first. A parent created after its
// child is a recycled PID and terminates the walk.
func (c *Cache) Ancestors(pid uint32) (pids []uint32, names []string) {
	child, _ := c.Get(pid)
	seen := map[uint32]bool{pid: true}
	cur := child
	for i := 0; i < MaxAncestors; i++ {
		ppid := cur.ParentPID
		if ppid == 0 || ppid == cur.PID || seen[ppid] {
			return
		}
		seen[ppid] = true
		parent, ok := c.Get(ppid)
		if !ok {
			return
		}
		// A parent that started after the child cannot be the real parent.
		if parent.Created != 0 && cur.Created != 0 && parent.Created > cur.Created {
			return
		}
		pids = append(pids, ppid)
		names = append(names, parent.Name)
		cur = parent
	}
	return
}

func query(pid uint32) Info {
	info := Info{PID: pid}
	if pid == 0 {
		return info
	}
	const access = windows.PROCESS_QUERY_LIMITED_INFORMATION
	h, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		return info
	}
	defer func() { _ = windows.CloseHandle(h) }()

	info.valid = true
	if p, err := imagePath(h); err == nil {
		info.Path = p
		info.Name = filepath.Base(p)
	}
	info.ParentPID = parentPID(h)
	info.Created = creationTime(h)
	return info
}

func imagePath(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func parentPID(h windows.Handle) uint32 {
	var pbi windows.PROCESS_BASIC_INFORMATION
	var retLen uint32
	err := windows.NtQueryInformationProcess(
		h,
		windows.ProcessBasicInformation,
		unsafe.Pointer(&pbi),
		uint32(unsafe.Sizeof(pbi)),
		&retLen,
	)
	if err != nil {
		return 0
	}
	return uint32(pbi.InheritedFromUniqueProcessId)
}

func creationTime(h windows.Handle) int64 {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0
	}
	return creation.Nanoseconds()
}

// ListProcesses enumerates the running processes, for the application picker.
// Entries the caller cannot open still appear, with an empty Path.
func ListProcesses() []Info {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}
	var out []Info
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if name != "" {
			out = append(out, Info{
				PID:       entry.ProcessID,
				Name:      name,
				ParentPID: entry.ParentProcessID,
			})
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

// SelfPID is the current process id, used to keep Goxifier's own upstream
// connections out of the tunnel.
var SelfPID = windows.GetCurrentProcessId()

// SelfName is the executable file name of the running process.
var SelfName = func() string {
	if exe, err := exePath(); err == nil {
		return filepath.Base(exe)
	}
	return "goxifier.exe"
}()

func exePath() (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetModuleFileName(0, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// EqualName compares two executable names case-insensitively.
func EqualName(a, b string) bool { return strings.EqualFold(a, b) }
