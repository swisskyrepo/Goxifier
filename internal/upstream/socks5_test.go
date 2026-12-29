package upstream

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"

	"goxifier/internal/config"
)

// scriptedServer replies with fixed bytes at each step and records everything
// the client sent, for the parts of SOCKS5 that a working proxy never shows.
func scriptedServer(t *testing.T, steps ...[]byte) (host string, port int, sent chan []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	sent = make(chan []byte, 1)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var seen bytes.Buffer
		for _, step := range steps {
			buf := make([]byte, 512)
			n, err := c.Read(buf)
			if err != nil {
				break
			}
			seen.Write(buf[:n])
			if _, err := c.Write(step); err != nil {
				break
			}
		}
		sent <- seen.Bytes()
		io.Copy(io.Discard, c)
	}()

	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port, sent
}

// The address type decides how many bytes the bound address occupies, and
// getting it wrong leaves those bytes at the head of the tunnel where the
// application's first read would find them.
func TestSOCKS5DrainsTheBoundAddress(t *testing.T) {
	cases := []struct {
		name  string
		reply []byte
	}{
		{"IPv4", append([]byte{5, 0, 0, 1}, []byte{127, 0, 0, 1, 0x1f, 0x90}...)},
		{"IPv6", append([]byte{5, 0, 0, 4}, make([]byte, 16+2)...)},
		{"name", append([]byte{5, 0, 0, 3, 11}, []byte("example.com\x1f\x90")...)},
	}
	for _, c := range cases {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		payload := []byte("PAYLOAD")
		go func(reply []byte) {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			io.CopyN(io.Discard, conn, 3) // greeting
			conn.Write([]byte{5, 0})
			buf := make([]byte, 512)
			conn.Read(buf) // connect request
			conn.Write(reply)
			conn.Write(payload)
			io.Copy(io.Discard, conn)
		}(c.reply)

		a := ln.Addr().(*net.TCPAddr)
		p := &config.Proxy{Type: config.ProxySOCKS5, Host: a.IP.String(), Port: a.Port}
		conn, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
		if err != nil {
			t.Errorf("%s: Dial: %v", c.name, err)
			ln.Close()
			continue
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, got); err != nil {
			t.Errorf("%s: reading the tunnel: %v", c.name, err)
		} else if string(got) != string(payload) {
			t.Errorf("%s: the tunnel starts with %q, want %q; the bound address was not drained",
				c.name, got, payload)
		}
		conn.Close()
		ln.Close()
	}
}

// An IPv6 destination goes in the request as an address, not as a name.
func TestSOCKS5SendsIPv6AsAnAddress(t *testing.T) {
	host, port, sent := scriptedServer(t,
		[]byte{5, 0},
		append([]byte{5, 0, 0, 1}, []byte{0, 0, 0, 0, 0, 0}...),
	)
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	conn, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("2606:4700::1111"), Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	req := <-sent
	// Greeting is 3 bytes, then VER CMD RSV ATYP.
	if len(req) < 8 {
		t.Fatalf("the client sent %d bytes, too few to be a request", len(req))
	}
	if req[6] != socks5AtypIPv6 {
		t.Errorf("address type = 0x%02x, want IPv6 0x%02x", req[6], socks5AtypIPv6)
	}
	want := netip.MustParseAddr("2606:4700::1111").As16()
	if !bytes.Equal(req[7:7+16], want[:]) {
		t.Errorf("address = % x, want % x", req[7:7+16], want)
	}
}

// A reply that is not SOCKS5 means the stream is not the tunnel, and the
// length that follows cannot be used to find where the payload starts.
func TestSOCKS5RejectsAReplyWithTheWrongVersion(t *testing.T) {
	host, port, _ := scriptedServer(t,
		[]byte{5, 0},
		[]byte{4, 0, 0, 1, 0, 0, 0, 0, 0, 0}, // version 4 in a SOCKS5 reply
	)
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	_, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
	if err == nil {
		t.Fatal("a connect reply with the wrong version was accepted")
	}
	if !strings.Contains(err.Error(), "version") {
		t.Errorf("error = %q, want it to name the version", err)
	}
}

// The username/password exchange has a version of its own, which is 1 and not
// the 5 of the protocol it is negotiated inside.
func TestSOCKS5RejectsABadAuthVersion(t *testing.T) {
	host, port, _ := scriptedServer(t,
		[]byte{5, 2},    // choose username/password
		[]byte{5, 0},    // ...and answer it with the wrong version
		[]byte{5, 0, 0}, // never reached
	)
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port, Username: "u", Password: "p"}
	_, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
	if err == nil {
		t.Fatal("an authentication reply with the wrong version was accepted")
	}
	if !strings.Contains(err.Error(), "version") {
		t.Errorf("error = %q, want it to name the version", err)
	}
}

// RFC 1929 allows an empty user name, so a proxy configured with only a
// password still has to be offered the method.
func TestSOCKS5OffersAuthForAPasswordAlone(t *testing.T) {
	host, port, sent := scriptedServer(t,
		[]byte{5, 0},
		append([]byte{5, 0, 0, 1}, []byte{0, 0, 0, 0, 0, 0}...),
	)
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port, Password: "secret"}
	conn, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	greeting := <-sent
	if len(greeting) < 4 || greeting[1] != 2 {
		t.Fatalf("greeting = % x, want two methods offered", greeting)
	}
	if greeting[3] != socks5UserPass {
		t.Errorf("second method = 0x%02x, want username/password 0x%02x", greeting[3], socks5UserPass)
	}
}

// A name too long for the single length byte cannot be sent, and truncating it
// would open a tunnel to somewhere else entirely.
func TestSOCKS5RefusesAnOversizedHostname(t *testing.T) {
	host, port, _ := scriptedServer(t, []byte{5, 0})
	p := &config.Proxy{Type: config.ProxySOCKS5, Host: host, Port: port}
	_, err := Dial(context.Background(), p, Target{Host: strings.Repeat("a", 256), Port: 80})
	if err == nil {
		t.Fatal("a hostname of 256 bytes was accepted")
	}
}
