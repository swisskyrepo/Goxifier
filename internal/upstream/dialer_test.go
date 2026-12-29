package upstream

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"goxifier/internal/config"
)

// echoServer accepts one connection and echoes everything back.
func echoServer(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln
}

// socks5Server implements just enough of RFC 1928 to test the client.
type socks5Server struct {
	ln net.Listener
	// requireAuth makes the server demand username/password.
	requireAuth bool
	user, pass  string
	// lastTarget records what the client asked for, so tests can assert that
	// a hostname was forwarded rather than an address.
	lastTarget chan string
	// failWith, when non-zero, is returned as the reply code.
	failWith byte
}

func newSOCKS5(t *testing.T, s *socks5Server) *socks5Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s.ln = ln
	s.lastTarget = make(chan string, 4)
	go s.serve()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *socks5Server) addr() (string, int) {
	a := s.ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func (s *socks5Server) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

func (s *socks5Server) handle(c net.Conn) {
	defer c.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(c, head); err != nil {
		return
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}

	if s.requireAuth {
		c.Write([]byte{0x05, 0x02})
		v := make([]byte, 2)
		if _, err := io.ReadFull(c, v); err != nil {
			return
		}
		user := make([]byte, v[1])
		io.ReadFull(c, user)
		pl := make([]byte, 1)
		io.ReadFull(c, pl)
		pass := make([]byte, pl[0])
		io.ReadFull(c, pass)
		if string(user) != s.user || string(pass) != s.pass {
			c.Write([]byte{0x01, 0x01})
			return
		}
		c.Write([]byte{0x01, 0x00})
	} else {
		c.Write([]byte{0x05, 0x00})
	}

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
	port := binary.BigEndian.Uint16(pb)
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	select {
	case s.lastTarget <- target:
	default:
	}

	if s.failWith != 0 {
		c.Write([]byte{0x05, s.failWith, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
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
}

func targetOf(t *testing.T, ln net.Listener) Target {
	t.Helper()
	a := ln.Addr().(*net.TCPAddr)
	ip, _ := netip.AddrFromSlice(a.IP)
	return Target{IP: ip.Unmap(), Port: uint16(a.Port)}
}

func roundTrip(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write through tunnel: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read through tunnel: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echoed %q, want %q", buf, "ping")
	}
}

func TestSOCKS5NoAuth(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{})
	host, port := srv.addr()

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	conn, err := Dial(context.Background(), p, targetOf(t, echo))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestSOCKS5WithCredentials(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{requireAuth: true, user: "alice", pass: "s3cret"})
	host, port := srv.addr()

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port, Username: "alice", Password: "s3cret"}
	conn, err := Dial(context.Background(), p, targetOf(t, echo))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestSOCKS5WrongPasswordIsReported(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{requireAuth: true, user: "alice", pass: "s3cret"})
	host, port := srv.addr()

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port, Username: "alice", Password: "wrong"}
	_, err := Dial(context.Background(), p, targetOf(t, echo))
	if err == nil {
		t.Fatal("expected an authentication failure")
	}
	if !strings.Contains(err.Error(), "username or password") {
		t.Errorf("error should name the credentials, got %v", err)
	}
}

func TestSOCKS5MissingCredentialsIsReported(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{requireAuth: true, user: "a", pass: "b"})
	host, port := srv.addr()

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	_, err := Dial(context.Background(), p, targetOf(t, echo))
	if err == nil || !strings.Contains(err.Error(), "requires credentials") {
		t.Fatalf("expected a clear message about missing credentials, got %v", err)
	}
}

// A hostname must be forwarded to the proxy verbatim so the proxy resolves it,
// which is what keeps name lookups off the local network.
func TestSOCKS5SendsHostname(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{})
	host, port := srv.addr()
	echoPort := uint16(echo.Addr().(*net.TCPAddr).Port)

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	conn, err := Dial(context.Background(), p, Target{Host: "localhost", Port: echoPort})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	select {
	case got := <-srv.lastTarget:
		want := "localhost:" + strconv.Itoa(int(echoPort))
		if got != want {
			t.Errorf("proxy received %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the proxy never recorded a target")
	}
}

func TestSOCKS5ErrorCodesAreTranslated(t *testing.T) {
	echo := echoServer(t)
	srv := newSOCKS5(t, &socks5Server{failWith: 5}) // connection refused
	host, port := srv.addr()

	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	_, err := Dial(context.Background(), p, targetOf(t, echo))
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("expected the reply code to be translated, got %v", err)
	}
}

// ---------------------------------------------------------------- SOCKS4 ---

func socks4Server(t *testing.T) (string, int) {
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
				head := make([]byte, 8)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				br := bufio.NewReader(c)
				userID, err := br.ReadString(0)
				if err != nil {
					return
				}
				_ = userID
				port := binary.BigEndian.Uint16(head[2:4])
				ip := net.IP(head[4:8])
				host := ip.String()
				// SOCKS4a: 0.0.0.x means a hostname follows.
				if head[4] == 0 && head[5] == 0 && head[6] == 0 && head[7] != 0 {
					name, err := br.ReadString(0)
					if err != nil {
						return
					}
					host = strings.TrimSuffix(name, "\x00")
				}
				up, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))), 5*time.Second)
				if err != nil {
					c.Write([]byte{0x00, 91, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				c.Write([]byte{0x00, 90, 0, 0, 0, 0, 0, 0})
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func TestSOCKS4(t *testing.T) {
	echo := echoServer(t)
	host, port := socks4Server(t)

	p := &config.Proxy{Type: config.ProxySOCKS4, Host: host, Port: port, Username: "tester"}
	conn, err := Dial(context.Background(), p, targetOf(t, echo))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestSOCKS4aHostname(t *testing.T) {
	echo := echoServer(t)
	host, port := socks4Server(t)
	echoPort := uint16(echo.Addr().(*net.TCPAddr).Port)

	p := &config.Proxy{Type: config.ProxySOCKS4A, Host: host, Port: port}
	conn, err := Dial(context.Background(), p, Target{Host: "localhost", Port: echoPort})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestSOCKS4RejectsIPv6(t *testing.T) {
	host, port := socks4Server(t)
	p := &config.Proxy{Type: config.ProxySOCKS4, Host: host, Port: port}
	_, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("2001:db8::1"), Port: 80})
	if err == nil || !strings.Contains(err.Error(), "SOCKS5") {
		t.Fatalf("expected a message pointing at SOCKS5, got %v", err)
	}
}

// ----------------------------------------------------------- HTTP CONNECT ---

func httpProxy(t *testing.T, requireAuth bool) (string, int) {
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
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				fields := strings.Fields(line)
				if len(fields) < 2 || fields[0] != "CONNECT" {
					c.Write([]byte("HTTP/1.1 405 Method Not Allowed\r\n\r\n"))
					return
				}
				hasAuth := false
				for {
					h, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(strings.ToLower(h), "proxy-authorization:") {
						hasAuth = true
					}
					if strings.TrimSpace(h) == "" {
						break
					}
				}
				if requireAuth && !hasAuth {
					c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
					return
				}
				up, err := net.DialTimeout("tcp", fields[1], 5*time.Second)
				if err != nil {
					c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
					return
				}
				defer up.Close()
				c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func TestHTTPConnect(t *testing.T) {
	echo := echoServer(t)
	host, port := httpProxy(t, false)

	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port}
	conn, err := Dial(context.Background(), p, targetOf(t, echo))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestHTTPConnectWithCredentials(t *testing.T) {
	echo := echoServer(t)
	host, port := httpProxy(t, true)

	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, Username: "u", Password: "p"}
	conn, err := Dial(context.Background(), p, targetOf(t, echo))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	roundTrip(t, conn)
}

func TestHTTPConnectReports407(t *testing.T) {
	echo := echoServer(t)
	host, port := httpProxy(t, true)

	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port}
	_, err := Dial(context.Background(), p, targetOf(t, echo))
	if err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("expected a 407 to be reported clearly, got %v", err)
	}
}

func TestUnreachableProxyIsReported(t *testing.T) {
	// Port 1 on loopback is not listening.
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: "127.0.0.1", Port: 1}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := Dial(ctx, p, Target{IP: netip.MustParseAddr("1.1.1.1"), Port: 80})
	if err == nil || !strings.Contains(err.Error(), "connect to proxy") {
		t.Fatalf("expected a clear connect failure, got %v", err)
	}
}
