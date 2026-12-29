package upstream

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"

	"goxifier/internal/config"
)

// request is what a SOCKS4 or 4a client sent, taken apart.
type socks4Request struct {
	version, command byte
	port             uint16
	addr             [4]byte
	userID           string
	hostname         string // empty unless the 4a form was used
}

// recordSOCKS4 accepts one connection, reads the request, replies with the
// given code, and hands the request back. Nothing is proxied: these tests are
// about what goes on the wire.
func recordSOCKS4(t *testing.T, reply byte) (host string, port int, got chan socks4Request) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got = make(chan socks4Request, 1)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		head := make([]byte, 8)
		if _, err := io.ReadFull(br, head); err != nil {
			return
		}
		var r socks4Request
		r.version, r.command = head[0], head[1]
		r.port = uint16(head[2])<<8 | uint16(head[3])
		copy(r.addr[:], head[4:8])

		id, err := br.ReadString(0)
		if err != nil {
			return
		}
		r.userID = strings.TrimSuffix(id, "\x00")
		// The 4a marker: an address that cannot be a destination.
		if head[4] == 0 && head[5] == 0 && head[6] == 0 && head[7] != 0 {
			name, err := br.ReadString(0)
			if err != nil {
				return
			}
			r.hostname = strings.TrimSuffix(name, "\x00")
		}
		got <- r
		c.Write([]byte{0x00, reply, 0, 0, 0, 0, 0, 0})
	}()

	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port, got
}

// SOCKS4 carries an address and only an address. Given a target that has both,
// the address is what goes on the wire and the name is not appended, because a
// server that does not implement 4a would read whatever followed the user id
// as the start of the next request.
func TestSOCKS4SendsTheAddressAndNoName(t *testing.T) {
	host, port, got := recordSOCKS4(t, 90)
	p := &config.Proxy{Type: config.ProxySOCKS4, Host: host, Port: port, Username: "goxifier"}

	conn, err := Dial(context.Background(), p, Target{
		IP: netip.MustParseAddr("203.0.113.9"), Host: "example.com", Port: 8080,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	r := <-got
	if r.version != 4 || r.command != 1 {
		t.Errorf("version/command = %d/%d, want 4/1", r.version, r.command)
	}
	if r.port != 8080 {
		t.Errorf("port = %d, want 8080", r.port)
	}
	if r.addr != [4]byte{203, 0, 113, 9} {
		t.Errorf("address = %v, want the target's own", r.addr)
	}
	if r.hostname != "" {
		t.Errorf("a host name was sent to a plain SOCKS4 proxy: %q", r.hostname)
	}
	if r.userID != "goxifier" {
		t.Errorf("user id = %q, want the configured one", r.userID)
	}
}

// 4a uses the marker address and appends the name, but only when a name is the
// thing to send. With an address in hand it is an ordinary SOCKS4 request.
func TestSOCKS4AUsesTheMarkerOnlyForNames(t *testing.T) {
	host, port, got := recordSOCKS4(t, 90)
	p := &config.Proxy{Type: config.ProxySOCKS4A, Host: host, Port: port}

	conn, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	r := <-got
	if r.addr != [4]byte{0, 0, 0, 1} {
		t.Errorf("address = %v, want the 0.0.0.x marker", r.addr)
	}
	if r.hostname != "example.com" {
		t.Errorf("hostname = %q, want example.com", r.hostname)
	}

	// The same proxy, given an address, sends it plainly.
	host2, port2, got2 := recordSOCKS4(t, 90)
	p2 := &config.Proxy{Type: config.ProxySOCKS4A, Host: host2, Port: port2}
	conn2, err := Dial(context.Background(), p2, Target{IP: netip.MustParseAddr("198.51.100.7"), Port: 80})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn2.Close()

	r2 := <-got2
	if r2.addr != [4]byte{198, 51, 100, 7} {
		t.Errorf("address = %v, want the target's own", r2.addr)
	}
	if r2.hostname != "" {
		t.Errorf("the marker form was used for a target that has an address: %q", r2.hostname)
	}
}

// What each protocol cannot do, refused before anything is written rather than
// sent as something the server will misread.
func TestSOCKS4RefusesWhatItCannotCarry(t *testing.T) {
	host, port, _ := recordSOCKS4(t, 90)

	cases := []struct {
		name  string
		kind  config.ProxyType
		t     Target
		about string
	}{
		{
			name:  "socks4 with only a name",
			kind:  config.ProxySOCKS4,
			t:     Target{Host: "example.com", Port: 80},
			about: "SOCKS4a",
		},
		{
			name:  "socks4 to IPv6",
			kind:  config.ProxySOCKS4,
			t:     Target{IP: netip.MustParseAddr("2606:4700::1111"), Port: 443},
			about: "IPv6",
		},
		{
			name:  "socks4a to IPv6 with no name",
			kind:  config.ProxySOCKS4A,
			t:     Target{IP: netip.MustParseAddr("2606:4700::1111"), Port: 443},
			about: "IPv6",
		},
	}
	for _, c := range cases {
		p := &config.Proxy{Type: c.kind, Host: host, Port: port}
		_, err := Dial(context.Background(), p, c.t)
		if err == nil {
			t.Errorf("%s: was accepted, want a refusal", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.about) {
			t.Errorf("%s: error %q does not mention %s", c.name, err, c.about)
		}
	}
}

// A user id with a NUL in it would end the field early and leave the rest to
// be read as the next part of the request.
func TestSOCKS4RejectsANulInTheUserID(t *testing.T) {
	host, port, _ := recordSOCKS4(t, 90)
	p := &config.Proxy{Type: config.ProxySOCKS4, Host: host, Port: port, Username: "go\x00xifier"}

	_, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
	if err == nil {
		t.Fatal("a user id containing a NUL was accepted")
	}
	if !strings.Contains(err.Error(), "NUL") {
		t.Errorf("error = %q, want it to name the problem", err)
	}
}

// The refusal codes have to come back as words rather than numbers.
func TestSOCKS4ReportsTheRefusalCode(t *testing.T) {
	for code, want := range map[byte]string{
		91: "rejected",
		92: "identd",
		93: "user ids",
	} {
		host, port, _ := recordSOCKS4(t, code)
		p := &config.Proxy{Type: config.ProxySOCKS4, Host: host, Port: port}
		_, err := Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
		if err == nil {
			t.Errorf("code %d: the connection was reported as opened", code)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("code %d: error = %q, want it to mention %q", code, err, want)
		}
	}
}

// A reply that is not a SOCKS4 reply means the bytes after it are not the
// tunnel either, so it must not be treated as one.
func TestSOCKS4RejectsAReplyFromAnotherProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.CopyN(io.Discard, c, 9)
		// A SOCKS5 method reply, from a server that is not speaking SOCKS4.
		c.Write([]byte{0x05, 0x00, 0, 0, 0, 0, 0, 0})
	}()

	a := ln.Addr().(*net.TCPAddr)
	p := &config.Proxy{Type: config.ProxySOCKS4, Host: a.IP.String(), Port: a.Port}
	_, err = Dial(context.Background(), p, Target{IP: netip.MustParseAddr("203.0.113.9"), Port: 80})
	if err == nil {
		t.Fatal("a reply with the wrong version was accepted")
	}
	if !strings.Contains(err.Error(), "version") {
		t.Errorf("error = %q, want it to name the version", err)
	}
}

// The engine knows the address of every connection it diverts, so a SOCKS4
// proxy is never the reason a connection cannot be made. This is the property
// that makes the refusals above unreachable from the relay.
func TestSOCKS4IsUsableForEveryDivertedConnection(t *testing.T) {
	if config.ProxySOCKS4.SendsHostNames() {
		t.Error("SOCKS4 is described as able to send host names, which it cannot")
	}
	for _, k := range []config.ProxyType{config.ProxySOCKS4A, config.ProxySOCKS5, config.ProxyHTTPS} {
		if !k.SendsHostNames() {
			t.Errorf("%s is described as unable to send host names", k)
		}
	}
}
