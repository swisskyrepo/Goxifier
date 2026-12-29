package ui

import (
	"errors"
	"image"
	"os"
	"strings"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"goxifier/internal/config"
	"goxifier/internal/divert"
	"goxifier/internal/engine"
	"goxifier/internal/logx"
	"goxifier/internal/tray"
)

type page int

const (
	pageDashboard page = iota
	pageRules
	pageProxies
	pageConnections
	pageLog
	pageSettings
)

type navItem struct {
	label string
	icon  *widget.Icon
	page  page
	click widget.Clickable
}

// rowClicks are the per-row buttons in the rules and proxies lists. They live
// in a pool that grows to match the number of rows, because an immediate-mode
// UI rebuilds the list every frame but the click state must persist.
type rowClicks struct {
	row    widget.Clickable
	edit   widget.Clickable
	remove widget.Clickable
	up     widget.Clickable
	down   widget.Clickable
	toggle widget.Clickable
	extra  widget.Clickable
}

// modalView is a dialog drawn over the main content.
type modalView interface {
	layout(gtx layout.Context, a *App) layout.Dimensions
}

// App owns the window and all interface state.
type App struct {
	cfg *config.Config
	eng *engine.Engine
	lg  *logx.Log
	th  *Theme
	win *app.Window

	nav     []*navItem
	current page

	power *powerButton

	profileClick   widget.Clickable
	ipClick        widget.Clickable
	manageProfiles widget.Clickable

	addRule   widget.Clickable
	addProxy  widget.Clickable
	clearLog  widget.Clickable
	exportLog widget.Clickable
	ruleRows  []rowClicks
	proxyRows []rowClicks

	lists [6]widget.List

	modal    modalView
	scrim    widget.Clickable
	modalPad widget.Clickable

	set settingsUI

	// Guarded state written from background goroutines.
	mu       sync.Mutex
	conns    []engine.ConnRow
	logs     []logx.Record
	directIP string
	proxyIP  string
	// directCC and proxyCC are the ISO country codes of the two addresses,
	// empty when the country is not known. They drive the flags beside them.
	directCC string
	proxyCC  string
	// noProxy records that the active profile names no proxy, so the address
	// shown on the exit side is the machine's own rather than one reached
	// through anything.
	noProxy  bool
	ipStatus string
	// world caches the dashboard's dot map and animFrom is where its dashes
	// count time from. Both belong to the interface goroutine, not to the
	// fields above that a check writes from its own.
	world     worldMap
	animFrom  time.Time
	busy      bool
	proxyTest map[string]string
	// ipGen identifies the newest address check, so an older one that is still
	// waiting on an unreachable proxy cannot publish a stale result.
	ipGen uint64
	// startErr carries a failed start from the worker goroutine to the next
	// frame, which is the only place the interface may be moved about. It is
	// the error rather than its text, because what is done with it depends on
	// what kind of failure it was.
	startErr error
	// driverErr is a driver failure the settings page is showing. It stays
	// until the driver is installed or the engine starts, so that the reason
	// the user was sent there is still on screen when they arrive.
	driverErr string
	// lastCheck is the address-check settings as of the last frame. The tray
	// menu can start the engine from its own thread, where reading the
	// configuration the frame draws from would be a race; this is the snapshot
	// it uses instead.
	lastCheck addressCheck

	unsubscribe func()

	// tray is the notification-area icon, nil if it could not be created.
	tray *tray.Icon

	// refreshAddresses replaces the real address check in tests. Nil in the
	// running application.
	refreshAddresses func(addressCheck)
}

// Run opens the window and blocks until it closes.
func Run(cfg *config.Config, eng *engine.Engine, lg *logx.Log) error {
	a := &App{cfg: cfg, eng: eng, lg: lg, th: NewTheme(), power: newPowerButton()}
	a.buildNav()
	a.initSettings()
	for i := range a.lists {
		a.lists[i].Axis = layout.Vertical
	}

	a.logs = lg.Snapshot()
	a.unsubscribe = lg.Subscribe(func(r logx.Record) {
		a.mu.Lock()
		a.logs = append(a.logs, r)
		if len(a.logs) > 4000 {
			a.logs = append(a.logs[:0], a.logs[len(a.logs)-3000:]...)
		}
		a.mu.Unlock()
	})

	go a.loop()
	app.Main()
	return nil
}

func (a *App) buildNav() {
	mk := func(label string, data []byte, p page) *navItem {
		ic, _ := widget.NewIcon(data)
		return &navItem{label: label, icon: ic, page: p}
	}
	a.nav = []*navItem{
		mk("Dashboard", icons.ActionDashboard, pageDashboard),
		mk("Rules", icons.EditorFormatListBulleted, pageRules),
		mk("Proxies", icons.ActionDNS, pageProxies),
		mk("Connections", icons.ActionTimeline, pageConnections),
		mk("Log", icons.ActionDescription, pageLog),
		mk("Settings", icons.ActionSettings, pageSettings),
	}
}

func (a *App) loop() {
	a.win = new(app.Window)
	a.win.Option(
		app.Title("Goxifier"),
		app.Size(unit.Dp(1180), unit.Dp(780)),
		app.MinSize(unit.Dp(960), unit.Dp(640)),
	)

	// Repaint on a timer so the live views and counters stay current.
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(700 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if a.eng.Running() {
					rows := a.eng.Connections()
					a.mu.Lock()
					a.conns = rows
					a.mu.Unlock()
				}
				a.win.Invalidate()
			}
		}
	}()

	if a.cfg.Settings.AutoStartEngine {
		// As in toggleEngine, the engine is given its snapshot from here.
		a.save()
		go a.startEngine(a.addressCheckParams())
	}

	a.lg.Infof("Interface ready")

	var ops op.Ops
	for {
		switch e := a.win.Event().(type) {
		case app.DestroyEvent:
			close(stop)
			if a.unsubscribe != nil {
				a.unsubscribe()
			}
			// Removed before anything else: the shell leaves a dead icon
			// behind until the pointer next crosses it.
			a.tray.Close()
			a.save()
			a.eng.Stop()
			os.Exit(0)
		case app.Win32ViewEvent:
			// Arrives once the native window exists, which is the first
			// moment the caption can be restyled. Done off the event loop:
			// window-manager calls reach into the thread that owns the
			// window, and this goroutine must stay free to keep reading
			// events or the two block each other.
			if e.Valid() {
				hwnd := e.HWND
				go func() {
					applyWindowIcon(hwnd)
					if attr := applyDarkTitleBar(hwnd); attr < 0 {
						a.lg.Warnf("this Windows build kept the light window caption")
					}
				}()
				a.startTray(hwnd)
			}
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			a.frame(gtx)
			e.Frame(gtx.Ops)
		}
	}
}

func (a *App) frame(gtx layout.Context) layout.Dimensions {
	paint.Fill(gtx.Ops, a.th.C.Bg)

	// Surface a failed start. Without this the button simply appears to do
	// nothing, which is exactly how it looks when the driver cannot be loaded.
	a.mu.Lock()
	failure := a.startErr
	if failure != nil && a.modal == nil {
		a.startErr = nil
	} else {
		failure = nil
	}
	a.mu.Unlock()
	if failure != nil {
		a.reportStartFailure(failure)
	}

	// Navigation and page content.
	layout.Flex{}.Layout(gtx,
		layout.Rigid(a.sidebar),
		layout.Flexed(1, a.content),
	)

	if a.modal != nil {
		a.layoutModal(gtx)
	}

	// Left for the tray menu, which cannot read the configuration itself.
	// Taken after the page has drawn, so an edit made this frame is included.
	params := a.addressCheckParams()
	a.mu.Lock()
	a.lastCheck = params
	a.mu.Unlock()

	return layout.Dimensions{Size: gtx.Constraints.Max}
}

// ---------------------------------------------------------------- sidebar ---

func (a *App) sidebar(gtx layout.Context) layout.Dimensions {
	t := a.th
	w := gtx.Dp(228)
	gtx.Constraints.Min.X = w
	gtx.Constraints.Max.X = w

	paint.FillShape(gtx.Ops, t.C.Sidebar, clip.Rect{Max: image.Pt(w, gtx.Constraints.Max.Y)}.Op())

	for _, n := range a.nav {
		if n.click.Clicked(gtx) {
			a.current = n.page
		}
	}

	return layout.Inset{Top: 22, Bottom: 18, Left: 14, Right: 14}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			children := []layout.FlexChild{
				layout.Rigid(a.brand),
				spacer(26),
			}
			for _, n := range a.nav {
				children = append(children, layout.Rigid(a.navRow(n)))
				children = append(children, spacer(4))
			}
			children = append(children,
				layout.Flexed(1, layout.Spacer{}.Layout),
				layout.Rigid(a.sidebarFooter),
			)
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		})
}

func (a *App) brand(gtx layout.Context) layout.Dimensions {
	t := a.th
	return layout.Inset{Left: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(t.logo(28)),
			hspacer(11),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				l := t.text(17, t.C.Text, "Goxifier")
				l.Font.Weight = 600
				return l.Layout(gtx)
			}),
		)
	})
}

func (a *App) navRow(n *navItem) layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		active := a.current == n.page
		bg := a.th.C.Sidebar
		fg := t.C.TextMuted
		switch {
		case active:
			bg, fg = alpha(t.C.Accent, 0x24), t.C.Accent
		case n.click.Hovered():
			bg, fg = alpha(t.C.Text, 0x0E), t.C.Text
		}
		return n.click.Layout(gtx, background(bg, 9, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 10, Bottom: 10, Left: 10, Right: 10}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							sz := gtx.Dp(19)
							gtx.Constraints = layout.Exact(image.Pt(sz, sz))
							return n.icon.Layout(gtx, fg)
						}),
						hspacer(12),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							l := t.text(14, fg, n.label)
							if active {
								l.Font.Weight = 600
							}
							return l.Layout(gtx)
						}),
					)
				})
		}))
	}
}

func (a *App) sidebarFooter(gtx layout.Context) layout.Dimensions {
	t := a.th
	st := a.eng.Stats()
	running := a.eng.Running()
	state := "Stopped"
	if running {
		state = "Running"
	}
	return layout.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(t.hairline),
			spacer(12),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				col := t.C.Amber
				if running {
					col = t.C.Green
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(t.stateDot(running)),
					hspacer(9),
					layout.Rigid(t.text(13, col, state).Layout),
				)
			}),
			spacer(14),
			layout.Rigid(t.eyebrow("Session").Layout),
			spacer(6),
			layout.Rigid(t.muted("Sent "+humanBytes(st.BytesUp.Load())).Layout),
			spacer(2),
			layout.Rigid(t.muted("Received "+humanBytes(st.BytesDown.Load())).Layout),
		)
	})
}

// ---------------------------------------------------------------- content ---

func (a *App) content(gtx layout.Context) layout.Dimensions {
	return layout.Inset{Top: 26, Bottom: 22, Left: 28, Right: 28}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			switch a.current {
			case pageRules:
				return a.rulesPage(gtx)
			case pageProxies:
				return a.proxiesPage(gtx)
			case pageConnections:
				return a.connectionsPage(gtx)
			case pageLog:
				return a.logPage(gtx)
			case pageSettings:
				return a.settingsPage(gtx)
			default:
				return a.dashboardPage(gtx)
			}
		})
}

// header draws a page title with optional right-aligned actions.
func (a *App) header(title, subtitle string, actions ...layout.Widget) layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(t.title(title).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if subtitle == "" {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 4}.Layout(gtx, t.muted(subtitle).Layout)
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				children := make([]layout.FlexChild, 0, len(actions)*2)
				for i, w := range actions {
					if i > 0 {
						children = append(children, hspacer(10))
					}
					children = append(children, layout.Rigid(w))
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
			}),
		)
	}
}

// ------------------------------------------------------------------ modal ---

func (a *App) openModal(m modalView) { a.modal = m }

func (a *App) closeModal() { a.modal = nil }

func (a *App) layoutModal(gtx layout.Context) {
	t := a.th
	// Scrim: dims the page and swallows clicks aimed at what is behind it.
	if a.scrim.Clicked(gtx) {
		a.closeModal()
		return
	}
	a.scrim.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		paint.FillShape(gtx.Ops, t.C.Shade, clip.Rect{Max: gtx.Constraints.Max}.Op())
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})

	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X-gtx.Dp(80), gtx.Dp(680))
		gtx.Constraints.Max.Y -= gtx.Dp(80)
		gtx.Constraints.Min = image.Point{}
		// A second clickable under the panel keeps scrim clicks from closing
		// the dialog when the press lands on the dialog itself.
		a.modalPad.Clicked(gtx)
		return a.modalPad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return background(t.C.Surface, 16, func(gtx layout.Context) layout.Dimensions {
				return layout.UniformInset(24).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return a.modal.layout(gtx, a)
				})
			})(gtx)
		})
	})
}

// ---------------------------------------------------------------- helpers ---

// scrollable wraps a page body in a vertical list with a themed scrollbar.
// reportStartFailure decides what a failed start looks like.
//
// A missing or unusable driver is not news the user has to acknowledge: it is
// a job with one button, and that button is on the settings page. So instead of
// a dialog that says what went wrong and leaves them to find the fix, the page
// changes to the one holding the fix, scrolled to it, with the reason shown
// beside it. Everything else is still a dialog, because there is nowhere more
// useful to send someone.
func (a *App) reportStartFailure(err error) {
	if !errors.Is(err, divert.ErrDriverUnavailable) {
		a.openModal(newNoticeModal("Could not start proxifying", err.Error()))
		return
	}
	// Without the sentinel's own words the message reads as one sentence
	// rather than as "not available: not found".
	reason := strings.TrimPrefix(err.Error(), divert.ErrDriverUnavailable.Error()+": ")
	a.mu.Lock()
	a.driverErr = reason
	a.mu.Unlock()

	a.current = pageSettings
	// The driver box is the last section, so the page arrives scrolled to it
	// rather than at the top with the point of the visit off screen.
	a.lists[pageSettings].Position.First = driverSection
	a.lists[pageSettings].Position.Offset = 0
}

func (a *App) scrollable(p page, count int, item layout.ListElement) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := material.List(a.th.Theme, &a.lists[p])
		l.AnchorStrategy = material.Overlay
		l.Indicator.Color = alpha(a.th.C.Text, 0x40)
		l.Indicator.HoverColor = alpha(a.th.C.Text, 0x70)
		l.Indicator.CornerRadius = 3
		l.Indicator.MinorWidth = 6
		return l.Layout(gtx, count, item)
	}
}

func ensureRows(s *[]rowClicks, n int) {
	for len(*s) < n {
		*s = append(*s, rowClicks{})
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// save persists the configuration and pushes it to the engine so that rule
// edits take effect on the next connection.
func (a *App) save() {
	if err := a.cfg.Save(); err != nil {
		a.lg.Errorf("could not save the configuration: %v", err)
	}
	a.eng.Apply(a.cfg)
}

// startEngine takes the settings for the check that follows, gathered by the
// caller on the UI goroutine.
func (a *App) startEngine(c addressCheck) {
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
		if a.win != nil {
			a.win.Invalidate()
		}
	}()

	// The configuration was saved and handed to the engine on the UI goroutine
	// before this one started, so nothing here reads a.cfg while the frame
	// goroutine is drawing from it.
	if err := a.eng.Start(nil); err != nil {
		a.lg.Errorf("start failed: %v", err)
		// Reported through the frame rather than from here: opening a modal
		// touches interface state the UI goroutine owns.
		a.mu.Lock()
		a.startErr = err
		a.mu.Unlock()
		return
	}
	// A start that worked settles any driver complaint still on the settings
	// page, whatever put it there.
	a.mu.Lock()
	a.driverErr = ""
	a.mu.Unlock()
	a.checkAddressesVia(c)
}

func (a *App) stopEngine() {
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	a.eng.Stop()
	a.mu.Lock()
	a.busy = false
	a.forgetProxyAddressLocked()
	a.mu.Unlock()
	if a.win != nil {
		a.win.Invalidate()
	}
}

// restartEngine brings the engine back up on the configuration it has now.
// The busy flag is held across both halves so the ring reads as one operation
// rather than blinking through stopped on the way past.
func (a *App) restartEngine(c addressCheck) {
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	a.invalidate()

	a.eng.Stop()
	a.mu.Lock()
	a.forgetProxyAddressLocked()
	a.mu.Unlock()

	// startEngine clears busy when it is done, whether it worked or not, and
	// takes the address comparison again on its way out.
	a.startEngine(c)
}

// forgetProxyAddressLocked drops the exit the dashboard is showing. Whatever
// the proxy answered belonged to the profile that has just stopped being
// enforced, and the map and the flag beside it would otherwise go on claiming
// an exit that is no longer in use. a.mu must be held.
func (a *App) forgetProxyAddressLocked() {
	a.proxyIP = ""
	a.proxyCC = ""
}

func (a *App) toggleEngine() {
	// A second click while the engine is still coming up or going down would
	// run start and stop concurrently and leave it half torn down.
	a.mu.Lock()
	busy := a.busy
	a.mu.Unlock()
	if busy {
		return
	}
	if a.eng.Running() {
		go a.stopEngine()
		return
	}
	// Persists the configuration and hands the engine its snapshot. This and
	// resolving the proxy both read a.cfg, so they belong here on the UI
	// goroutine rather than in the worker.
	a.save()
	go a.startEngine(a.addressCheckParams())
}

// activateProfile switches the enforced profile.
func (a *App) activateProfile(name string) {
	if a.cfg.ActiveProfile == name {
		return
	}
	a.cfg.ActiveProfile = name
	a.save()
	a.enforceProfileChange()
}

// profileSwitchAction is what selecting a different profile has to do about an
// engine that may already be running.
type profileSwitchAction int

const (
	// switchCheckOnly: nothing is being intercepted, so the new profile is
	// already in force for the next start. Only the address comparison, which
	// was made through the old profile's proxy, is out of date.
	switchCheckOnly profileSwitchAction = iota
	// switchRestart: the engine is carrying traffic under the profile that was
	// in force when it started.
	switchRestart
	// switchLeaveAlone: the engine is part way through starting or stopping.
	// Interrupting that would run the two against each other; the profile is
	// saved and applied either way, and whichever operation is in flight
	// finishes on the configuration it was given.
	switchLeaveAlone
)

// profileSwitch decides between them.
func profileSwitch(running, busy bool) profileSwitchAction {
	switch {
	case busy:
		return switchLeaveAlone
	case running:
		return switchRestart
	default:
		return switchCheckOnly
	}
}

// enforceProfileChange puts a newly selected profile into effect.
//
// Handing the engine a new configuration while it runs changes what the rules
// say about the next connection, and nothing else. The redirector, the local
// resolver and the packet filters were all built from the settings in force at
// the last start, and the connections already open were let through under the
// old profile and go on using it for as long as their application keeps them
// alive. Choosing a different profile is a deliberate act with a different
// answer expected, so the engine is taken down and brought straight back up:
// that rebuilds everything from the new configuration and gives the connections
// that are already open the same treatment a normal start gives them.
func (a *App) enforceProfileChange() {
	a.mu.Lock()
	busy := a.busy
	a.mu.Unlock()

	switch profileSwitch(a.eng.Running(), busy) {
	case switchRestart:
		// The check that follows the restart uses the new profile's proxy.
		go a.restartEngine(a.addressCheckParams())
	case switchCheckOnly:
		a.checkAddresses()
	case switchLeaveAlone:
		a.lg.Warnf("the profile changed while the engine was still starting or stopping; "+
			"stop and start it to enforce %s", a.cfg.ActiveProfile)
	}
}

// checkAddresses starts an address check for the proxy the active profile
// would use. It must be called from the interface goroutine, because gathering
// the settings reads the configuration the frame draws from.
func (a *App) checkAddresses() { a.checkAddressesVia(a.addressCheckParams()) }

// checkAddressesVia is the same for settings the caller has already gathered.
func (a *App) checkAddressesVia(c addressCheck) {
	// refreshAddresses is only set by tests, which need to observe the check
	// without making network requests.
	if a.refreshAddresses != nil {
		a.refreshAddresses(c)
		return
	}
	go a.refreshIPs(c)
}
