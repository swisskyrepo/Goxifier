package ui

import (
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/widget"

	"goxifier/internal/config"
	"goxifier/internal/publicip"
	"goxifier/internal/setup"
	"goxifier/internal/winsys"
)

// settingsUI holds the widget state behind the settings page and the rules
// page's default-action strip.
type settingsUI struct {
	resolveViaProxy widget.Bool
	sniffDNS        widget.Bool
	blockUDP        widget.Bool
	closeExisting   widget.Bool
	excludeLoopback widget.Bool
	enableIPv6      widget.Bool
	logConnections  widget.Bool
	autoStart       widget.Bool
	startMinimized  widget.Bool

	dnsServer  widget.Editor
	listenPort widget.Editor

	ipProvider    *segment
	defaultAction *segment
	defaultProxy  widget.Clickable

	installWD  widget.Clickable
	openFolder widget.Clickable
}

func (a *App) initSettings() {
	s := &a.set
	c := a.cfg.Settings

	s.resolveViaProxy.Value = c.ResolveViaProxy
	s.sniffDNS.Value = c.SniffDNS
	s.blockUDP.Value = c.BlockProxiedUDP
	s.closeExisting.Value = c.CloseExisting
	s.excludeLoopback.Value = c.ExcludeLoopback
	s.enableIPv6.Value = c.EnableIPv6
	s.logConnections.Value = c.LogConnections
	s.autoStart.Value = c.AutoStartEngine
	s.startMinimized.Value = c.StartMinimized

	s.dnsServer.SingleLine = true
	dns := c.DNSServer
	if dns == "" {
		dns = config.DefaultDNSServer
	}
	s.dnsServer.SetText(dns)

	s.listenPort.SingleLine = true
	s.listenPort.SetText(strconv.Itoa(c.ListenPort))

	provNames := make([]string, len(publicip.Providers))
	provIdx := 0
	for i, p := range publicip.Providers {
		provNames[i] = p.Short
		if p.ID == c.IPProvider {
			provIdx = i
		}
	}
	s.ipProvider = newSegment(provNames, provIdx)

	names := make([]string, len(config.AllActions))
	idx := 0
	for i, act := range config.AllActions {
		names[i] = act.String()
	}
	if p := a.cfg.Active(); p != nil {
		for i, act := range config.AllActions {
			if act == p.DefaultAction {
				idx = i
			}
		}
	}
	s.defaultAction = newSegment(names, idx)
}

// syncSettings copies widget state back into the configuration and reports
// whether anything changed.
func (a *App) syncSettings() bool {
	s := &a.set
	c := &a.cfg.Settings
	before := *c

	c.ResolveViaProxy = s.resolveViaProxy.Value
	c.SniffDNS = s.sniffDNS.Value
	c.BlockProxiedUDP = s.blockUDP.Value
	c.CloseExisting = s.closeExisting.Value
	c.ExcludeLoopback = s.excludeLoopback.Value
	c.EnableIPv6 = s.enableIPv6.Value
	c.LogConnections = s.logConnections.Value
	c.AutoStartEngine = s.autoStart.Value
	c.StartMinimized = s.startMinimized.Value
	c.DNSServer = strings.TrimSpace(s.dnsServer.Text())
	c.IPProvider = publicip.Providers[s.ipProvider.index].ID

	if v, err := strconv.Atoi(strings.TrimSpace(s.listenPort.Text())); err == nil && v >= 0 && v <= 65535 {
		c.ListenPort = v
	}
	return before != *c
}

// The sections of the settings page, in order. driverSection is named because
// a failed start scrolls the page to it.
const (
	dnsSectionIdx = iota
	trafficSectionIdx
	addressSectionIdx
	startupSectionIdx
	driverSection
	settingsSections
)

func (a *App) settingsPage(gtx layout.Context) layout.Dimensions {
	// Taken before syncSettings so the new choice is saved in this same frame.
	providerChanged := a.set.ipProvider.update(gtx)
	if a.syncSettings() {
		a.save()
	}
	if providerChanged {
		// The addresses on the dashboard came from the previous service.
		a.checkAddresses()
	}
	if a.set.openFolder.Clicked(gtx) {
		// The folder holding the file actually in use, which -config may have
		// pointed somewhere other than the default.
		if p := a.cfg.Path(); p != "" {
			_ = exec.Command("explorer.exe", "/select,", p).Start()
		} else if dir, err := config.Dir(); err == nil {
			_ = exec.Command("explorer.exe", dir).Start()
		}
	}
	if a.set.installWD.Clicked(gtx) {
		go a.installWinDivert()
	}

	restartNote := ""
	if a.eng.Running() {
		restartNote = "The engine is running. Name resolution, IPv6, UDP blocking and the redirector port take effect the next time it starts."
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Settings", "Engine-wide options. Rules and proxies live on their own pages.")),
		spacer(18),
		layout.Flexed(1, a.scrollable(pageSettings, settingsSections, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Inset{Bottom: 14, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				switch i {
				case dnsSectionIdx:
					return a.dnsSection()(gtx)
				case trafficSectionIdx:
					return a.trafficSection()(gtx)
				case addressSectionIdx:
					return a.addressSection()(gtx)
				case startupSectionIdx:
					return a.startupSection()(gtx)
				default:
					return a.maintenanceSection(restartNote)(gtx)
				}
			})
		})),
	)
}

func (a *App) section(title, help string, rows ...layout.Widget) layout.Widget {
	t := a.th
	return t.card(20, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(t.strong(title).Layout),
		}
		if help != "" {
			children = append(children, spacer(5), layout.Rigid(t.muted(help).Layout))
		}
		children = append(children, spacer(6), layout.Rigid(t.hairline))
		for _, r := range rows {
			children = append(children, layout.Rigid(r))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func (a *App) dnsSection() layout.Widget {
	t := a.th
	return a.section("Name resolution", "",
		t.toggleRow(&a.set.resolveViaProxy, "Resolve host names through the proxy",
			"Redirects proxied applications' DNS queries to a local resolver that forwards them over the proxy using DNS over TCP."),
		func(gtx layout.Context) layout.Dimensions {
			if !a.set.resolveViaProxy.Value {
				return layout.Dimensions{}
			}
			return layout.Inset{Top: 4, Bottom: 12, Right: 260}.Layout(gtx,
				t.field(&a.set.dnsServer, "Upstream DNS server", "1.1.1.1:53"))
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: 10}.Layout(gtx, t.text(12, t.C.Amber,
				"Most Windows programs do not resolve names themselves: the query leaves from svchost.exe, so it is matched by rules about svchost.exe rather than about the application. "+
					"Add a rule for svchost.exe on port 53, above any rule that sends the local network direct, to tunnel those too.").Layout)
		},
		t.toggleRow(&a.set.sniffDNS, "Watch DNS replies so rules can match host names",
			"Lets rules use patterns like *.example.com, and lets the proxy handshake carry the host name instead of a bare address."),
	)
}

func (a *App) trafficSection() layout.Widget {
	t := a.th
	return a.section("Traffic", "",
		t.toggleRow(&a.set.blockUDP, "Block UDP from proxied applications",
			"SOCKS and HTTPS proxies cannot relay UDP, so without this a browser could carry traffic over QUIC straight past the tunnel. Blocking it makes those applications fall back to TCP."),
		t.toggleRow(&a.set.closeExisting, "Close matching connections that are already open when proxifying starts",
			"Only the handshake that opens a connection can be diverted. Without this, an application that keeps a connection alive between requests, such as a shell or a browser, carries on using the one it opened beforehand and appears to ignore the proxy."),
		t.toggleRow(&a.set.excludeLoopback, "Never proxy loopback traffic",
			"Recommended. Turning this off will generally break the machine."),
		t.toggleRow(&a.set.enableIPv6, "Handle IPv6 connections", ""),
		t.toggleRow(&a.set.logConnections, "Log connections sent direct as well as proxied ones", ""),
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 10, Bottom: 6, Right: 380}.Layout(gtx,
				t.field(&a.set.listenPort, "Redirector port", "0 chooses one automatically"))
		},
	)
}

// addressSection chooses which service the dashboard asks for the public
// address.
func (a *App) addressSection() layout.Widget {
	t := a.th
	return a.section("Address check",
		"The service the dashboard asks for your public address. If it does not answer, the others are tried in turn.",
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(t.segment(a.set.ipProvider)),
				)
			})
		},
		func(gtx layout.Context) layout.Dimensions {
			p := publicip.Providers[a.set.ipProvider.index]
			return layout.Inset{Bottom: 8}.Layout(gtx, t.muted("Asking "+p.Name+" first.").Layout)
		},
	)
}

func (a *App) startupSection() layout.Widget {
	t := a.th
	return a.section("Startup", "",
		t.toggleRow(&a.set.autoStart, "Start proxifying as soon as Goxifier launches", ""),
		t.toggleRow(&a.set.startMinimized, "Start minimised", ""),
	)
}

// driverState turns the verdict into the line at the top of the box and the
// badge beside it.
//
// The badge is the point of the exercise: a driver is handed the kernel, so
// whether the files are the ones the pinned release published is worth saying
// out loud rather than leaving to be assumed from their being present.
func driverState(c setup.Check) (state string, stateCol color.NRGBA, badge string, badgeCol color.NRGBA) {
	p := dark()
	switch c.Verdict {
	case setup.Verified:
		return "WinDivert " + setup.Version + " is installed.", p.Green, "Checksum verified", p.Green
	case setup.Mismatch:
		return "WinDivert is installed, but not the build Goxifier pins.", p.Amber,
			"Checksum does not match", p.Amber
	case setup.Unreadable:
		return "WinDivert " + setup.Version + " is installed.", p.Text,
			"Could not be checked", p.Amber
	default:
		return "WinDivert is missing. The engine cannot start without it.", p.Danger, "", p.Danger
	}
}

// driverDetail is the sentence under it, naming what was compared and which
// file failed when one did.
func driverDetail(c setup.Check) string {
	switch c.Verdict {
	case setup.Verified:
		return "Both files match the SHA-256 published for WinDivert " + setup.Version + "."
	case setup.Mismatch:
		return c.Files() + " does not match the SHA-256 published for WinDivert " + setup.Version +
			". Install or repair to replace it with the pinned release."
	case setup.Unreadable:
		return c.Files() + " could not be read, so it has not been checked against the published SHA-256."
	default:
		return "Goxifier downloads it from the pinned release and checks its SHA-256 before installing it."
	}
}

// driverButtonKind colours the install button. It carries the state, in the
// same amber the stopped engine speaks in: installing or repairing the driver
// is the one thing to do when it is missing, is not the pinned build, or would
// not load, and nothing to shout about when it is working.
func driverButtonKind(c setup.Check, driverErr string) buttonKind {
	if c.OK() && driverErr == "" {
		return btnGhost
	}
	return btnAmber
}

func (a *App) maintenanceSection(note string) layout.Widget {
	t := a.th
	dir := exeDir()

	a.mu.Lock()
	driverErr := a.driverErr
	a.mu.Unlock()

	// Hashing both files is well under a millisecond and this page redraws a
	// few times a second, so it is done every time rather than cached: a badge
	// that says the driver was verified must not be answering for a file that
	// has since been replaced.
	check := setup.Verify(dir)
	install := driverButtonKind(check, driverErr)
	state, stateCol, badge, badgeCol := driverState(check)

	return a.section("Driver and files", "",
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(t.text(13, stateCol, state).Layout),
							layout.Flexed(1, layout.Spacer{Width: 12}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if badge == "" {
									return layout.Dimensions{}
								}
								return t.badge(badge, badgeCol)(gtx)
							}),
						)
					}),
					// What was compared against what, so that "verified" is a
					// claim the user can check rather than a reassuring word.
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 6}.Layout(gtx,
							t.muted(driverDetail(check)).Layout)
					}),
					// What the engine said when it could not start, kept until
					// the driver is installed or a start works, so that the
					// reason for arriving here is still on screen.
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if driverErr == "" {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 6}.Layout(gtx,
							t.text(12, t.C.Amber, "Proxifying could not start: "+driverErr).Layout)
					}),
					spacer(4),
					layout.Rigid(t.muted(dir).Layout),
					spacer(10),
					// The file normally sits beside the binary, but falls back
					// to the per-user directory when that one is read only, so
					// where it actually ended up is worth showing.
					layout.Rigid(t.text(13, t.C.Text, "Configuration").Layout),
					spacer(4),
					layout.Rigid(t.muted(a.cfg.Path()).Layout),
					spacer(6),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if !winsys.IsElevated() {
							return layout.Inset{Bottom: 6}.Layout(gtx,
								t.text(12, t.C.Amber, "Goxifier is not running as Administrator, so it cannot load the driver or install it.").Layout)
						}
						return layout.Dimensions{}
					}),
					spacer(6),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{}.Layout(gtx,
							layout.Rigid(t.button(&a.set.installWD, install, "Install or repair WinDivert")),
							hspacer(10),
							layout.Rigid(t.button(&a.set.openFolder, btnGhost, "Open configuration folder")),
						)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if note == "" {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 12}.Layout(gtx, t.muted(note).Layout)
					}),
				)
			})
		},
	)
}

func (a *App) installWinDivert() {
	if !winsys.IsElevated() {
		a.lg.Errorf("installing the driver needs administrator rights")
		a.invalidate()
		return
	}
	if err := setup.Install(exeDir(), func(m string) { a.lg.Infof("%s", m) }); err != nil {
		a.lg.Errorf("WinDivert installation failed: %v", err)
	} else {
		a.lg.Infof("WinDivert %s installed in %s", setup.Version, exeDir())
		// The complaint that sent the user here has been answered.
		a.mu.Lock()
		a.driverErr = ""
		a.mu.Unlock()
	}
	a.invalidate()
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	return filepath.Dir(exe)
}
