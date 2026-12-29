package engine

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/logx"
)

// ------------------------------------------------------------- test rigs ---

func echoServer(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

// socks5Echo is a minimal SOCKS5 server that connects to whatever it is asked
// for and splices the two connections together.
func socks5Echo(t *testing.T, seen chan<- string) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				head := make([]byte, 2)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				io.ReadFull(c, make([]byte, head[1]))
				c.Write([]byte{0x05, 0x00})

				req := make([]byte, 4)
				if _, err := io.ReadFull(c, req); err != nil {
					return
				}
				var host string
				switch req[3] {
				case 0x01:
					b := make([]byte, 4)
					io.ReadFull(c, b)
					host = net.IP(b).String()
				case 0x03:
					l := make([]byte, 1)
					io.ReadFull(c, l)
					b := make([]byte, l[0])
					io.ReadFull(c, b)
					host = string(b)
				case 0x04:
					b := make([]byte, 16)
					io.ReadFull(c, b)
					host = net.IP(b).String()
				}
				pb := make([]byte, 2)
				io.ReadFull(c, pb)
				target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(pb))))
				if seen != nil {
					select {
					case seen <- target:
					default:
					}
				}
				up, err := net.DialTimeout("tcp", target, 5*time.Second)
				if err != nil {
					c.Write([]byte{0x05, 0x04, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

// freePort reserves and releases a port so the caller can bind it as the
// source of a test connection, which is how the relay identifies the flow.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// newTestEngine starts only the redirector, which is the part that does not
// need the WinDivert driver.
func newTestEngine(t *testing.T, cfg *config.Config) *Engine {
	t.Helper()
	e := New(logx.New(200))
	e.Apply(cfg)
	e.stopped = make(chan struct{})
	if err := e.startListener(cfg.Settings); err != nil {
		t.Fatalf("start redirector: %v", err)
	}
	t.Cleanup(func() {
		close(e.stopped)
		e.listener.Close()
		e.conns.closeAll()
		e.wg.Wait()
	})
	return e
}

func testConfig(proxyPort uint16) *config.Config {
	return &config.Config{
		Proxies: []config.Proxy{{
			ID: "p1", Label: "test", Type: config.ProxySOCKS5,
			Host: "127.0.0.1", Port: int(proxyPort),
		}},
		Profiles: []config.Profile{{
			Name:          "test",
			DefaultAction: config.ActionDirect,
		}},
		ActiveProfile: "test",
		Settings:      config.Settings{ExcludeLoopback: true},
	}
}

// ------------------------------------------------------------------ tests ---

// The full redirected path: a connection arriving at the redirector is matched
// to its flow, tunnelled through the proxy and spliced to the real server.
func TestRedirectedConnectionIsTunnelled(t *testing.T) {
	originPort := echoServer(t)
	seen := make(chan string, 1)
	proxyPort := socks5Echo(t, seen)

	cfg := testConfig(proxyPort)
	e := newTestEngine(t, cfg)

	appPort := freePort(t)
	e.nat.put(&natEntry{
		key:   natKey(false, uint16(appPort)),
		srcIP: netip.MustParseAddr("127.0.0.1"), srcPort: uint16(appPort),
		dstIP: netip.MustParseAddr("127.0.0.1"), dstPort: originPort,
		app: "test.exe", pid: 4321, proxyID: "p1", rule: "test rule",
	})

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: appPort}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.listenPort))))
	if err != nil {
		t.Fatalf("connect to redirector: %v", err)
	}
	defer conn.Close()

	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != "hello" {
		t.Fatalf("got %q, want %q", buf, "hello")
	}

	// The proxy must have been asked for the application's original target.
	select {
	case got := <-seen:
		want := "127.0.0.1:" + strconv.Itoa(int(originPort))
		if got != want {
			t.Errorf("proxy was asked for %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the proxy never received a request")
	}

	if n := e.stats.Established.Load(); n != 1 {
		t.Errorf("Established = %d, want 1", n)
	}
}

// When a rule recorded a hostname, that name is what should reach the proxy,
// so the proxy performs the lookup rather than the local machine.
func TestHostnameIsForwardedToProxy(t *testing.T) {
	originPort := echoServer(t)
	seen := make(chan string, 1)
	proxyPort := socks5Echo(t, seen)

	e := newTestEngine(t, testConfig(proxyPort))

	appPort := freePort(t)
	e.nat.put(&natEntry{
		key:   natKey(false, uint16(appPort)),
		srcIP: netip.MustParseAddr("127.0.0.1"), srcPort: uint16(appPort),
		dstIP: netip.MustParseAddr("127.0.0.1"), dstPort: originPort,
		host: "localhost", app: "test.exe", proxyID: "p1", rule: "r",
	})

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: appPort}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.listenPort))))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte("x"))
	io.ReadFull(conn, make([]byte, 1))

	select {
	case got := <-seen:
		want := "localhost:" + strconv.Itoa(int(originPort))
		if got != want {
			t.Errorf("proxy was asked for %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the proxy never received a request")
	}
}

// A connection with no matching flow must be dropped rather than forwarded
// somewhere arbitrary.
func TestUnknownFlowIsRejected(t *testing.T) {
	proxyPort := socks5Echo(t, nil)
	e := newTestEngine(t, testConfig(proxyPort))

	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.listenPort))), 5*time.Second)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the redirector should have closed a connection it cannot attribute")
	}
	if n := e.stats.Established.Load(); n != 0 {
		t.Errorf("Established = %d, want 0", n)
	}
}

// A flow whose rule names a proxy that no longer exists must fail closed.
func TestMissingProxyFailsClosed(t *testing.T) {
	originPort := echoServer(t)
	proxyPort := socks5Echo(t, nil)
	e := newTestEngine(t, testConfig(proxyPort))

	appPort := freePort(t)
	e.nat.put(&natEntry{
		key:   natKey(false, uint16(appPort)),
		srcIP: netip.MustParseAddr("127.0.0.1"), srcPort: uint16(appPort),
		dstIP: netip.MustParseAddr("127.0.0.1"), dstPort: originPort,
		app: "test.exe", proxyID: "does-not-exist", rule: "r",
	})

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: appPort}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.listenPort))))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the connection should have been closed")
	}
}

// A flow pointing at an unreachable proxy must be counted as a failure and
// closed, not left hanging.
func TestUnreachableProxyIsCounted(t *testing.T) {
	originPort := echoServer(t)
	cfg := testConfig(1) // port 1 is not listening
	e := newTestEngine(t, cfg)

	appPort := freePort(t)
	e.nat.put(&natEntry{
		key:   natKey(false, uint16(appPort)),
		srcIP: netip.MustParseAddr("127.0.0.1"), srcPort: uint16(appPort),
		dstIP: netip.MustParseAddr("127.0.0.1"), dstPort: originPort,
		app: "test.exe", proxyID: "p1", rule: "r",
	})

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: appPort}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.listenPort))))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	conn.Read(make([]byte, 1))

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.stats.Failed.Load() == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("Failed = %d, want 1", e.stats.Failed.Load())
}

// -------------------------------------------------------------- NAT table ---

// IPv4 and IPv6 can hand out the same ephemeral port at the same time, so the
// key must keep the two families apart.
func TestNATKeySeparatesAddressFamilies(t *testing.T) {
	if natKey(false, 51000) == natKey(true, 51000) {
		t.Error("the same port on IPv4 and IPv6 must produce different keys")
	}
	tbl := newNATTable()
	tbl.put(&natEntry{key: natKey(false, 51000), dstPort: 80})
	tbl.put(&natEntry{key: natKey(true, 51000), dstPort: 443})
	if got := tbl.get(natKey(false, 51000)); got == nil || got.dstPort != 80 {
		t.Error("the IPv4 entry was overwritten")
	}
	if got := tbl.get(natKey(true, 51000)); got == nil || got.dstPort != 443 {
		t.Error("the IPv6 entry was overwritten")
	}
}

func TestNATSweepHonoursGraceForFinishedFlows(t *testing.T) {
	tbl := newNATTable()

	live := &natEntry{key: 1}
	tbl.put(live)
	live.lastSeen.Store(time.Now().Add(-time.Minute).UnixNano())

	finished := &natEntry{key: 2}
	tbl.put(finished)
	finished.relayDone.Store(true)
	finished.lastSeen.Store(time.Now().Add(-time.Minute).UnixNano())

	// An idle window longer than a minute keeps the live flow; the finished
	// flow is past its much shorter grace period.
	removed := tbl.sweep(10*time.Minute, 30*time.Second)
	if removed != 1 {
		t.Errorf("removed %d entries, want 1", removed)
	}
	if tbl.get(1) == nil {
		t.Error("the live flow should have been kept")
	}
	if tbl.get(2) != nil {
		t.Error("the finished flow should have been swept")
	}
}

// ------------------------------------------------------------- DNS cache ---

func TestDNSCacheRecordsAnswers(t *testing.T) {
	// A response for example.com with one A record, built by hand.
	msg := []byte{
		0x12, 0x34, // id
		0x81, 0x80, // response, recursion available
		0x00, 0x01, // qdcount
		0x00, 0x01, // ancount
		0x00, 0x00, 0x00, 0x00,
		// question: example.com A IN
		7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0,
		0x00, 0x01, 0x00, 0x01,
		// answer: pointer to the name, A IN, ttl 300, 4 bytes, 93.184.216.34
		0xC0, 0x0C,
		0x00, 0x01, 0x00, 0x01,
		0x00, 0x00, 0x01, 0x2C,
		0x00, 0x04,
		93, 184, 216, 34,
	}
	c := newDNSCache(16)
	c.observe(msg)

	if got := c.lookup(netip.MustParseAddr("93.184.216.34")); got != "example.com" {
		t.Errorf("lookup = %q, want %q", got, "example.com")
	}
	if got := c.lookup(netip.MustParseAddr("1.2.3.4")); got != "" {
		t.Errorf("unknown address returned %q, want empty", got)
	}
}

func TestDNSCacheIgnoresJunk(t *testing.T) {
	c := newDNSCache(16)
	for _, junk := range [][]byte{nil, {}, {0x00}, make([]byte, 12), []byte("not a dns message at all")} {
		c.observe(junk) // must not panic
	}
	if c.len() != 0 {
		t.Errorf("cache holds %d entries after junk input, want 0", c.len())
	}
}

// ------------------------------------------------------- port/PID cache ---

func TestPortPIDCacheExpires(t *testing.T) {
	c := newPortPIDCache()
	c.put(51000, 4321)
	if pid, ok := c.get(51000); !ok || pid != 4321 {
		t.Fatalf("get = %d, %v; want 4321, true", pid, ok)
	}
	c.m[51000] = portPIDEntry{pid: 4321, when: time.Now().Add(-2 * portPIDTTL)}
	if _, ok := c.get(51000); ok {
		t.Error("an expired entry should not be returned")
	}
	c.sweep()
	if len(c.m) != 0 {
		t.Errorf("sweep left %d entries", len(c.m))
	}
}
