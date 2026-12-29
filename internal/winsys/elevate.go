package winsys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// IsElevated reports whether the process is running with administrator rights,
// which WinDivert requires in order to load its driver.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// RelaunchElevated starts a new copy of this executable through the UAC
// prompt and returns once the request has been handed to the shell. The
// caller should exit afterwards.
func RelaunchElevated(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the executable: %w", err)
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var params *uint16
	if len(args) > 0 {
		params, err = windows.UTF16PtrFromString(strings.Join(args, " "))
		if err != nil {
			return err
		}
	}
	cwd, err := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return err
	}
	const swShowNormal = 1
	if err := windows.ShellExecute(0, verb, file, params, cwd, swShowNormal); err != nil {
		return fmt.Errorf("request administrator rights: %w", err)
	}
	return nil
}
