// Package engine intercepts outbound connections with WinDivert, decides what
// to do with them using the active profile, and tunnels the ones that match a
// proxy rule.
//
// Redirection works by rewriting a packet rather than by hooking the
// application. An outbound SYN to a remote host has its destination port
// replaced with the local redirector's port and its source and destination
// addresses swapped, then it is reinjected as an inbound packet. The local
// redirector therefore accepts a connection that appears to come from the
// original destination address, which is exactly the information needed to
// reconstruct where the application wanted to go. Replies travel the same path
// in reverse.
package engine

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/divert"
	"goxifier/internal/logx"
	"goxifier/internal/winsys"
)

// Stats are the counters shown on the status bar.
type Stats struct {
	Active      atomic.Int64
	Established atomic.Int64
	Failed      atomic.Int64
	Blocked     atomic.Int64
	Direct      atomic.Int64
	BytesUp     atomic.Int64
	BytesDown   atomic.Int64
	DNSQueries  atomic.Int64
	DNSFailed   atomic.Int64
}

// snapshot is an immutable view of the configuration, swapped atomically so
// the packet path never takes a lock to read settings.
type snapshot struct {
	matcher     *config.Matcher
	proxies     map[string]*config.Proxy
	settings    config.Settings
	profileName string
	// proxyAddrs holds the upstream proxy endpoints, which must never be
	// tunnelled through themselves.
	proxyAddrs map[netip.AddrPort]bool
}

// Engine owns the divert handles, the redirector and the flow tables.
type Engine struct {
	log   *logx.Log
	procs *winsys.Cache

	snap atomic.Pointer[snapshot]

	nat      *natTable
	udpNAT   *natTable
	dnsNames *dnsCache
	sockPIDs *portPIDCache
	conns    *connSet

	netHandle  *divert.Handle
	sockHandle *divert.Handle
	dnsSniff   *divert.Handle

	listener   net.Listener
	listenPort uint16
	dnsConn    *net.UDPConn
	dnsPort    uint16
	dnsSem     chan struct{}

	lifeMu  sync.Mutex
	stopped chan struct{}
	running atomic.Bool

	wg    sync.WaitGroup
	stats Stats
}

// New creates a stopped engine.
func New(log *logx.Log) *Engine {
	return &Engine{
		log:      log,
		procs:    winsys.NewCache(),
		nat:      newNATTable(),
		udpNAT:   newNATTable(),
		dnsNames: newDNSCache(8192),
		sockPIDs: newPortPIDCache(),
		conns:    newConnSet(),
	}
}

// Running reports whether traffic is currently being intercepted.
func (e *Engine) Running() bool { return e.running.Load() }

// Stats exposes the live counters.
func (e *Engine) Stats() *Stats { return &e.stats }

// ProfileName is the profile the engine is currently enforcing.
func (e *Engine) ProfileName() string {
	if s := e.snap.Load(); s != nil {
		return s.profileName
	}
	return ""
}

// Apply installs a new configuration. It is safe to call while running, in
// which case rules take effect for connections opened from that point on.
func (e *Engine) Apply(cfg *config.Config) {
	proxies := make(map[string]*config.Proxy, len(cfg.Proxies))
	addrs := make(map[netip.AddrPort]bool, len(cfg.Proxies))
	for i := range cfg.Proxies {
		p := cfg.Proxies[i]
		proxies[p.ID] = &p
		if ip, err := netip.ParseAddr(p.Host); err == nil {
			addrs[netip.AddrPortFrom(ip.Unmap(), uint16(p.Port))] = true
		}
	}
	profile := cfg.Active()
	name := ""
	if profile != nil {
		name = profile.Name
	}
	e.snap.Store(&snapshot{
		matcher:     config.Compile(profile),
		proxies:     proxies,
		settings:    cfg.Settings,
		profileName: name,
		proxyAddrs:  addrs,
	})
}

func (e *Engine) settings() config.Settings {
	if s := e.snap.Load(); s != nil {
		return s.settings
	}
	return config.Settings{}
}

func (e *Engine) proxyByID(id string) *config.Proxy {
	s := e.snap.Load()
	if s == nil {
		return nil
	}
	return s.proxies[id]
}

func (e *Engine) sendHostnames() bool { return true }

func (e *Engine) dnsUpstream() string {
	s := e.settings().DNSServer
	if strings.TrimSpace(s) == "" {
		return config.DefaultDNSServer
	}
	if !strings.Contains(s, ":") {
		return s + ":53"
	}
	return s
}

func (e *Engine) stopping() bool {
	e.lifeMu.Lock()
	ch := e.stopped
	e.lifeMu.Unlock()
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Start begins intercepting. The caller must have applied a configuration
// first, or pass one here.
func (e *Engine) Start(cfg *config.Config) error {
	if e.running.Load() {
		return errors.New("the engine is already running")
	}
	if cfg != nil {
		e.Apply(cfg)
	}
	if e.snap.Load() == nil {
		return errors.New("no configuration has been applied")
	}
	if err := divert.Load(); err != nil {
		return err
	}

	e.lifeMu.Lock()
	e.stopped = make(chan struct{})
	e.lifeMu.Unlock()

	set := e.settings()

	if err := e.startListener(set); err != nil {
		e.teardown()
		return err
	}
	if set.ResolveViaProxy {
		if err := e.startDNSServer(); err != nil {
			e.teardown()
			return err
		}
		e.log.Infof("DNS queries are tunnelled to %s over the proxy (local resolver on port %d)", e.dnsUpstream(), e.dnsPort)
	}
	if err := e.startSocketLayer(); err != nil {
		// Not fatal: the connection table still identifies the owning process.
		e.log.Warnf("process attribution will use the connection table only: %v", err)
	}
	if err := e.startNetworkLayer(set); err != nil {
		e.teardown()
		return err
	}
	if set.SniffDNS {
		if err := e.startDNSSniffer(); err != nil {
			e.log.Warnf("hostname rules may not match: %v", err)
		}
	}

	e.running.Store(true)
	e.wg.Add(1)
	go e.housekeeping()

	e.log.Infof("Engine started on profile %q, redirector listening on port %d", e.ProfileName(), e.listenPort)

	// Last, so that the packet filter is already diverting by the time the
	// applications reopen what this closes.
	if set.CloseExisting {
		e.closePreexisting(e.snap.Load())
	}
	return nil
}

func (e *Engine) startListener(set config.Settings) error {
	addr := ":" + strconv.Itoa(set.ListenPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("bind redirector on %s: %w", addr, err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		ln.Close()
		return fmt.Errorf("redirector bound an unexpected address type %T", ln.Addr())
	}
	e.listener = ln
	e.listenPort = uint16(tcpAddr.Port)
	e.wg.Add(1)
	go e.runListener(ln)
	return nil
}

func (e *Engine) startNetworkLayer(set config.Settings) error {
	filters := e.networkFilters(set)
	h, used, err := openWithFallback(divert.LayerNetwork, 0, 0, filters)
	if err != nil {
		return err
	}
	if used != 0 {
		e.log.Warnf("the driver rejected the preferred packet filter and fell back to %q; UDP is no longer inspected, so DNS tunnelling and UDP blocking are inactive", filters[used])
	}
	e.netHandle = h

	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	} else if workers > 8 {
		workers = 8
	}
	for i := 0; i < workers; i++ {
		e.wg.Add(1)
		go e.runNetworkWorker()
	}
	e.log.Infof("Packet filter active with %d workers: %s", workers, filters[used])
	return nil
}

// networkFilters returns candidate WinDivert filters, most capable first.
func (e *Engine) networkFilters(set config.Settings) []string {
	base := "outbound and not loopback"
	if !set.EnableIPv6 {
		base += " and ip"
	}
	var out []string
	switch {
	case set.BlockProxiedUDP:
		// Every datagram has to be seen so proxied applications cannot slip
		// traffic past the tunnel over QUIC.
		out = append(out, base+" and (tcp or udp)")
	case set.ResolveViaProxy:
		out = append(out, fmt.Sprintf(
			"%s and (tcp or (udp and (udp.DstPort == 53 or udp.SrcPort == %d)))",
			base, e.dnsPort))
	}
	out = append(out, base+" and tcp")
	out = append(out, "outbound and tcp")
	return out
}

func (e *Engine) startSocketLayer() error {
	h, _, err := openWithFallback(
		divert.LayerSocket, 100,
		divert.FlagSniff|divert.FlagRecvOnly,
		[]string{"tcp or udp", "true"},
	)
	if err != nil {
		return err
	}
	e.sockHandle = h
	e.wg.Add(1)
	go e.runSocketLayer()
	return nil
}

func (e *Engine) startDNSSniffer() error {
	h, _, err := openWithFallback(
		divert.LayerNetwork, -100,
		divert.FlagSniff|divert.FlagRecvOnly,
		[]string{"inbound and udp.SrcPort == 53", "udp.SrcPort == 53"},
	)
	if err != nil {
		return err
	}
	e.dnsSniff = h
	e.wg.Add(1)
	go e.runDNSSniffer()
	return nil
}

// openWithFallback tries each filter in turn, returning the handle and the
// index of the filter that worked.
func openWithFallback(layer divert.Layer, priority int16, flags uint64, filters []string) (*divert.Handle, int, error) {
	var firstErr error
	for i, f := range filters {
		h, err := divert.Open(f, layer, priority, flags)
		if err == nil {
			return h, i, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, 0, firstErr
}

// Stop tears everything down and waits for the workers to finish. Packets
// still queued in the driver are reinjected when the handles close, so
// applications keep their connectivity.
func (e *Engine) Stop() {
	if !e.running.Swap(false) {
		return
	}
	e.teardown()
	e.log.Infof("Engine stopped")
}

func (e *Engine) teardown() {
	e.lifeMu.Lock()
	if e.stopped != nil {
		select {
		case <-e.stopped:
		default:
			close(e.stopped)
		}
	}
	e.lifeMu.Unlock()

	// Shutting a handle down unblocks the goroutines sitting in Recv.
	for _, h := range []*divert.Handle{e.netHandle, e.sockHandle, e.dnsSniff} {
		if h != nil {
			_ = h.Shutdown(divert.ShutdownBoth)
		}
	}
	if e.listener != nil {
		_ = e.listener.Close()
	}
	if e.dnsConn != nil {
		_ = e.dnsConn.Close()
	}
	e.conns.closeAll()

	e.wg.Wait()

	for _, h := range []*divert.Handle{e.netHandle, e.sockHandle, e.dnsSniff} {
		if h != nil {
			_ = h.Close()
		}
	}
	e.netHandle, e.sockHandle, e.dnsSniff = nil, nil, nil
	e.listener, e.dnsConn = nil, nil

	// Everything below describes the run that just ended. Carrying it into the
	// next run is what made a stop/start cycle stop proxifying: flows were
	// matched against a redirector port that no longer existed, and ports were
	// attributed to processes observed in the previous session.
	e.nat.reset()
	e.udpNAT.reset()
	e.sockPIDs.reset()
	e.listenPort, e.dnsPort = 0, 0

	e.running.Store(false)
}

// ------------------------------------------------------------ packet path ---

// maxPacket is large enough for a jumbo frame plus headers.
const maxPacket = 65535 + 64

func (e *Engine) runNetworkWorker() {
	defer e.wg.Done()
	buf := make([]byte, maxPacket)
	var addr divert.Address
	for {
		n, err := e.netHandle.Recv(buf, &addr)
		if err != nil {
			if errors.Is(err, divert.ErrNoData) || e.stopping() {
				return
			}
			e.log.Errorf("packet capture failed: %v", err)
			return
		}
		e.handlePacket(buf[:n], &addr)
	}
}

func (e *Engine) handlePacket(pkt []byte, addr *divert.Address) {
	snap := e.snap.Load()
	v, ok := divert.Parse(pkt)
	if !ok || snap == nil {
		e.reinject(pkt, addr)
		return
	}
	switch {
	case v.IsTCP():
		e.handleTCP(&v, pkt, addr, snap)
	case v.IsUDP():
		e.handleUDP(&v, pkt, addr, snap)
	default:
		e.reinject(pkt, addr)
	}
}

func (e *Engine) handleTCP(v *divert.View, pkt []byte, addr *divert.Address, snap *snapshot) {
	srcPort, dstPort := v.SrcPort(), v.DstPort()
	dstIP := v.DstIP().Unmap()
	isV6 := v.IsIPv6

	// Reply from the local redirector on its way back to the application.
	if srcPort == e.listenPort {
		if ent := e.nat.get(natKey(isV6, dstPort)); ent != nil && ent.dstIP == dstIP {
			ent.touch()
			v.SetSrcPort(ent.dstPort)
			v.SwapIPs()
			e.injectInbound(pkt, addr)
			return
		}
		e.reinject(pkt, addr)
		return
	}

	key := natKey(isV6, srcPort)
	if ent := e.nat.get(key); ent != nil {
		if ent.dstIP == dstIP && ent.dstPort == dstPort {
			ent.touch()
			v.SetDstPort(e.listenPort)
			v.SwapIPs()
			e.injectInbound(pkt, addr)
			return
		}
		// The ephemeral port has been recycled for a different destination.
		if v.IsSyn() {
			e.nat.delete(key)
		} else {
			e.reinject(pkt, addr)
			return
		}
	}

	if !v.IsSyn() {
		e.reinject(pkt, addr)
		return
	}

	meta, dec := e.evaluate(srcPort, dstIP, dstPort, divert.ProtoTCP, snap)
	switch dec.Action {
	case config.ActionBlock:
		e.stats.Blocked.Add(1)
		e.logDecision(meta, dec, "blocked", nil)
		return // dropping the SYN blocks the connection

	case config.ActionProxy:
		proxy := snap.proxies[dec.ProxyID]
		if proxy == nil {
			e.stats.Direct.Add(1)
			e.logDecision(meta, dec, "sent direct", errors.New("the rule selects a proxy that no longer exists"))
			e.reinject(pkt, addr)
			return
		}
		ent := &natEntry{
			key: key, isIPv6: isV6,
			srcIP: v.SrcIP().Unmap(), srcPort: srcPort,
			dstIP: dstIP, dstPort: dstPort,
			pid: meta.pid, app: meta.app, host: meta.host,
			proxyID: dec.ProxyID, rule: dec.Rule,
		}
		e.nat.put(ent)
		v.SetDstPort(e.listenPort)
		v.SwapIPs()
		e.injectInbound(pkt, addr)

	default:
		e.stats.Direct.Add(1)
		if snap.settings.LogConnections {
			e.logDecision(meta, dec, "sent direct", nil)
		}
		e.reinject(pkt, addr)
	}
}

// handleUDP tunnels DNS and, when asked, blocks the UDP traffic that cannot be
// tunnelled. There is no SOCKS UDP relay, so a proxied application's non-DNS
// datagrams would otherwise travel outside the tunnel.
func (e *Engine) handleUDP(v *divert.View, pkt []byte, addr *divert.Address, snap *snapshot) {
	tunnelDNS := snap.settings.ResolveViaProxy && e.dnsPort != 0
	blockUDP := snap.settings.BlockProxiedUDP
	if !tunnelDNS && !blockUDP {
		e.reinject(pkt, addr)
		return
	}

	srcPort, dstPort := v.SrcPort(), v.DstPort()
	dstIP := v.DstIP().Unmap()
	isV6 := v.IsIPv6

	// Answer travelling from the local resolver back to the application.
	if tunnelDNS && srcPort == e.dnsPort {
		if ent := e.udpNAT.get(natKey(isV6, dstPort)); ent != nil && ent.dstIP == dstIP {
			ent.touch()
			v.SetSrcPort(ent.dstPort)
			v.SwapIPs()
			e.injectInbound(pkt, addr)
			return
		}
		e.reinject(pkt, addr)
		return
	}

	isDNS := dstPort == dnsPort
	if isDNS && !tunnelDNS && !blockUDP {
		e.reinject(pkt, addr)
		return
	}

	key := natKey(isV6, srcPort)
	ent := e.udpNAT.get(key)
	if ent == nil || ent.dstIP != dstIP || ent.dstPort != dstPort {
		meta, dec := e.evaluate(srcPort, dstIP, dstPort, divert.ProtoUDP, snap)
		ent = &natEntry{
			key: key, isIPv6: isV6,
			srcIP: v.SrcIP().Unmap(), srcPort: srcPort,
			dstIP: dstIP, dstPort: dstPort,
			pid: meta.pid, app: meta.app,
			proxyID: dec.ProxyID, rule: dec.Rule,
		}
		switch {
		case dec.Action == config.ActionBlock:
			ent.blocked = true
		case dec.Action != config.ActionProxy || snap.proxies[dec.ProxyID] == nil:
			// Direct, or a rule pointing at a proxy that is gone.
		case isDNS && tunnelDNS:
			ent.redirect = true
			if snap.settings.LogConnections {
				e.logDecision(meta, dec, "DNS query tunnelled", nil)
			}
		case !isDNS && blockUDP:
			ent.blocked = true
			e.logDecision(meta, dec, "UDP blocked (SOCKS cannot relay it; the application should fall back to TCP)", nil)
		}
		e.udpNAT.put(ent)
	}
	ent.touch()

	switch {
	case ent.blocked:
		e.stats.Blocked.Add(1)
	case ent.redirect:
		v.SetDstPort(e.dnsPort)
		v.SwapIPs()
		e.injectInbound(pkt, addr)
	default:
		e.reinject(pkt, addr)
	}
}

// injectInbound reinjects a rewritten packet in the inbound direction, which
// is what makes the local stack deliver it to the redirector.
func (e *Engine) injectInbound(pkt []byte, addr *divert.Address) {
	addr.SetOutbound(false)
	if err := divert.CalcChecksums(pkt, addr, 0); err != nil {
		e.log.Errorf("checksum calculation failed, dropping packet: %v", err)
		return
	}
	if _, err := e.netHandle.Send(pkt, addr); err != nil && !e.stopping() {
		e.log.Errorf("packet injection failed: %v", err)
	}
}

// reinject passes a packet through untouched.
func (e *Engine) reinject(pkt []byte, addr *divert.Address) {
	if _, err := e.netHandle.Send(pkt, addr); err != nil && !e.stopping() {
		e.log.Errorf("packet passthrough failed: %v", err)
	}
}

// ---------------------------------------------------------------- rules ---

// connMeta carries the process and hostname facts gathered while deciding.
type connMeta struct {
	pid    uint32
	app    string
	host   string
	target string
}

func (e *Engine) evaluate(srcPort uint16, dstIP netip.Addr, dstPort uint16, proto uint8, snap *snapshot) (connMeta, config.Decision) {
	return e.decide(e.lookupPID(srcPort, proto), dstIP, dstPort, snap)
}

// decide applies the profile to a connection whose owner is already known. The
// packet path finds the owner from the source port; the start-up sweep reads it
// straight out of the connection table.
func (e *Engine) decide(pid uint32, dstIP netip.Addr, dstPort uint16, snap *snapshot) (connMeta, config.Decision) {
	meta := connMeta{
		pid:    pid,
		host:   e.dnsNames.lookup(dstIP),
		target: netip.AddrPortFrom(dstIP, dstPort).String(),
	}

	// Resolve the process before any early return, so that every decision the
	// log records names the application it applied to.
	info := config.ConnInfo{PID: pid, DstIP: dstIP, DstPort: dstPort, Host: meta.host}
	if pid != 0 {
		if pi, ok := e.procs.Get(pid); ok {
			info.Exe = pi.Path
			info.Base = pi.Name
			meta.app = pi.Name
		}
	}
	if meta.app == "" {
		if pid == 0 {
			// The owner could not be determined, so no application rule can
			// match and the connection falls through to the default action.
			// Name it plainly: seeing this in the log is the signal that a
			// leak was a lookup failure rather than a rule that did not match.
			meta.app = "unidentified process"
		} else {
			meta.app = "pid " + strconv.FormatUint(uint64(pid), 10)
		}
	}

	// Never tunnel the engine's own traffic: doing so would loop the proxy
	// connection back into the redirector.
	if pid == winsys.SelfPID {
		return meta, config.Decision{Action: config.ActionDirect, Rule: "Goxifier itself"}
	}
	if snap.settings.ExcludeLoopback && (dstIP.IsLoopback() || dstIP.IsUnspecified()) {
		return meta, config.Decision{Action: config.ActionDirect, Rule: "Loopback"}
	}
	if snap.proxyAddrs[netip.AddrPortFrom(dstIP, dstPort)] {
		return meta, config.Decision{Action: config.ActionDirect, Rule: "Upstream proxy"}
	}

	if pid != 0 && snap.matcher.NeedsAncestors() {
		info.AncestorPIDs, info.AncestorNames = e.procs.Ancestors(pid)
	}
	return meta, snap.matcher.Match(&info)
}

func (e *Engine) lookupPID(port uint16, proto uint8) uint32 {
	if proto == divert.ProtoTCP {
		// The socket layer usually reports a connect before its first packet
		// arrives, which wins the race against the connection table. Trust it
		// only while the process it names is still alive: ephemeral ports are
		// recycled quickly, and a dead owner means the entry is stale.
		if pid, ok := e.sockPIDs.get(port); ok {
			if _, alive := e.procs.Get(pid); alive {
				return pid
			}
			e.sockPIDs.delete(port)
		}
		if pid, ok := winsys.LookupTCPPID(port); ok {
			e.sockPIDs.put(port, pid)
			return pid
		}
		return 0
	}
	if pid, ok := winsys.LookupUDPPID(port); ok {
		return pid
	}
	return 0
}

func (e *Engine) logDecision(meta connMeta, dec config.Decision, what string, err error) {
	target := meta.target
	if meta.host != "" {
		target = meta.host + " [" + meta.target + "]"
	}
	rec := logx.Record{
		App: meta.app, PID: meta.pid, Target: target,
		Rule: dec.Rule, Action: dec.Action.String(), Text: what,
	}
	if err != nil {
		rec.Text = what + ": " + err.Error()
	}
	e.log.Conn(rec)
}

// ------------------------------------------------------- auxiliary loops ---

func (e *Engine) runSocketLayer() {
	defer e.wg.Done()
	var addr divert.Address
	for {
		if _, err := e.sockHandle.Recv(nil, &addr); err != nil {
			if errors.Is(err, divert.ErrNoData) || e.stopping() {
				return
			}
			e.log.Warnf("socket event capture stopped: %v", err)
			return
		}
		switch addr.Event() {
		case divert.EventSocketConnect:
			// Only outbound connects are recorded. Bind events would map a
			// listening socket's port to its process, and when that port is
			// later recycled as some other process's ephemeral port the flow
			// would be attributed to the wrong application.
			if p := addr.LocalPort(); p != 0 {
				e.sockPIDs.put(p, addr.ProcessID())
			}
		case divert.EventSocketClose:
			if p := addr.LocalPort(); p != 0 {
				e.sockPIDs.delete(p)
			}
		}
	}
}

func (e *Engine) runDNSSniffer() {
	defer e.wg.Done()
	buf := make([]byte, maxPacket)
	var addr divert.Address
	for {
		n, err := e.dnsSniff.Recv(buf, &addr)
		if err != nil {
			if errors.Is(err, divert.ErrNoData) || e.stopping() {
				return
			}
			e.log.Warnf("DNS observation stopped: %v", err)
			return
		}
		if v, ok := divert.Parse(buf[:n]); ok && v.IsUDP() {
			if payload := v.UDPPayload(); len(payload) >= 12 {
				e.dnsNames.observe(payload)
			}
		}
	}
}

func (e *Engine) housekeeping() {
	defer e.wg.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	e.lifeMu.Lock()
	stop := e.stopped
	e.lifeMu.Unlock()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			e.nat.sweep(10*time.Minute, relayGrace)
			e.udpNAT.sweep(60*time.Second, 10*time.Second)
			e.sockPIDs.sweep()
			e.procs.Sweep()
		}
	}
}

// ----------------------------------------------------------- connections ---

// ConnRow is one line in the GUI's live connection view.
type ConnRow struct {
	App       string
	PID       uint32
	Target    string
	Rule      string
	Proxy     string
	Age       time.Duration
	BytesUp   int64
	BytesDown int64
}

// Connections returns the flows currently mapped, newest first.
func (e *Engine) Connections() []ConnRow {
	entries := e.nat.snapshot()
	rows := make([]ConnRow, 0, len(entries))
	now := time.Now()
	for _, ent := range entries {
		proxy := ""
		if p := e.proxyByID(ent.proxyID); p != nil {
			proxy = p.Display()
		}
		rows = append(rows, ConnRow{
			App: ent.app, PID: ent.pid, Target: ent.targetString(),
			Rule: ent.rule, Proxy: proxy,
			Age:       now.Sub(ent.created).Round(time.Second),
			BytesUp:   ent.bytesUp.Load(),
			BytesDown: ent.bytesDown.Load(),
		})
	}
	return rows
}

// ------------------------------------------------------------- utilities ---

// portPIDCache remembers which process owns a local port, populated from the
// socket layer where each connect is reported before its first packet.
type portPIDCache struct {
	mu sync.RWMutex
	m  map[uint16]portPIDEntry
}

type portPIDEntry struct {
	pid  uint32
	when time.Time
}

func newPortPIDCache() *portPIDCache {
	return &portPIDCache{m: make(map[uint16]portPIDEntry, 512)}
}

// portPIDTTL bounds how long an observed port-to-process mapping is trusted.
// Windows recycles ephemeral ports quickly, so this is deliberately short: a
// stale entry attributes a connection to the wrong application, which is worse
// than paying for a connection-table lookup.
const portPIDTTL = 30 * time.Second

func (c *portPIDCache) get(port uint16) (uint32, bool) {
	c.mu.RLock()
	e, ok := c.m[port]
	c.mu.RUnlock()
	if !ok || time.Since(e.when) > portPIDTTL {
		return 0, false
	}
	return e.pid, true
}

func (c *portPIDCache) put(port uint16, pid uint32) {
	c.mu.Lock()
	c.m[port] = portPIDEntry{pid: pid, when: time.Now()}
	c.mu.Unlock()
}

func (c *portPIDCache) delete(port uint16) {
	c.mu.Lock()
	delete(c.m, port)
	c.mu.Unlock()
}

// reset clears every observation, so a restarted engine does not attribute new
// connections using ports it watched during the previous run.
func (c *portPIDCache) reset() {
	c.mu.Lock()
	c.m = make(map[uint16]portPIDEntry, 512)
	c.mu.Unlock()
}

func (c *portPIDCache) sweep() {
	c.mu.Lock()
	for port, e := range c.m {
		if time.Since(e.when) > portPIDTTL {
			delete(c.m, port)
		}
	}
	c.mu.Unlock()
}

// connSet tracks live relay connections so Stop can close them promptly
// instead of waiting for idle applications to hang up.
type connSet struct {
	mu sync.Mutex
	m  map[net.Conn]struct{}
}

func newConnSet() *connSet { return &connSet{m: make(map[net.Conn]struct{})} }

func (s *connSet) add(c net.Conn) {
	s.mu.Lock()
	s.m[c] = struct{}{}
	s.mu.Unlock()
}

func (s *connSet) remove(c net.Conn) {
	s.mu.Lock()
	delete(s.m, c)
	s.mu.Unlock()
}

func (s *connSet) closeAll() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.m))
	for c := range s.m {
		conns = append(conns, c)
	}
	s.m = make(map[net.Conn]struct{})
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}
