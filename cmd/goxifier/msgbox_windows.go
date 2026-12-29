package main

import "golang.org/x/sys/windows"

// showError reports a startup failure. The GUI build has no console, so a
// message box is the only way the user would see it.
func showError(title, text string) {
	t, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	m, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	const (
		mbOK            = 0x00000000
		mbIconError     = 0x00000010
		mbSetForeground = 0x00010000
	)
	_, _ = windows.MessageBox(0, m, t, mbOK|mbIconError|mbSetForeground)
}
