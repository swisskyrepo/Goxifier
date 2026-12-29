package ui

import (
	"gioui.org/io/system"

	"goxifier/internal/tray"
)

// startTray puts the icon in the notification area, once the native window
// exists and can be handed over as the one to hide and restore.
//
// A failure here is logged and nothing more: without an icon the application
// still works, it simply minimises to the taskbar like anything else.
func (a *App) startTray(hwnd uintptr) {
	if a.tray != nil {
		return
	}
	ic, err := tray.Run(tray.Config{
		Owner:    hwnd,
		Title:    "Goxifier",
		Running:  a.eng.Running,
		OnToggle: a.toggleFromTray,
		OnExit:   a.exitFromTray,
	})
	if err != nil {
		a.lg.Warnf("could not create the notification icon: %v", err)
		return
	}
	a.tray = ic
	if a.cfg.Settings.StartMinimized {
		// Minimised rather than hidden outright, and through Gio rather than
		// behind its back: Gio is still bringing the window up at this point
		// and would undo a hide. The tray's own watch takes it the rest of the
		// way a moment later, exactly as it would for a click on minimise.
		a.win.Perform(system.ActionMinimize)
	}
}

// toggleFromTray is the menu's Start/Stop item. It runs on the tray's thread,
// so unlike toggleEngine it must not read the configuration the frame draws
// from; it uses the snapshot the last frame left behind instead.
//
// It does not save first, either. Every edit in the interface saves as it is
// made and hands the engine its snapshot, so by the time the menu is open the
// engine already has the current rules; the save in toggleEngine only covers a
// change made in the very frame the button was clicked.
func (a *App) toggleFromTray() {
	a.mu.Lock()
	busy := a.busy
	params := a.lastCheck
	a.mu.Unlock()
	if busy {
		return
	}
	if a.eng.Running() {
		go a.stopEngine()
		return
	}
	go a.startEngine(params)
}

// exitFromTray closes the window rather than tearing things down here, so
// shutdown takes the one path that already saves the configuration and stops
// the engine on the goroutine that owns them.
func (a *App) exitFromTray() {
	if a.win != nil {
		a.win.Perform(system.ActionClose)
	}
}
