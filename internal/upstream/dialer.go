// Package upstream opens tunnels through SOCKS5, SOCKS4, SOCKS4a and HTTP
// CONNECT proxies.
//
// The three SOCKS dialects are not interchangeable. SOCKS4 carries a four byte
// IPv4 address and nothing else; SOCKS4a adds host names by a convention that
// a plain SOCKS4 server cannot detect and will misread; SOCKS5 has an address
// type field, so it carries IPv4, IPv6 and names, and an authentication
// exchange the others have no equivalent of. Which one a proxy speaks is a
// setting rather than something to probe for, because the failure mode of
// guessing wrong is a tunnel to the wrong place rather than an error.
package upstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"goxifier/internal/config"
)

// DialTimeout bounds both the TCP connection to the proxy and the handshake.
var DialTimeout = 20 * time.Second

// Target is the final destination of a tunnelled connection. When Host is set
// it is sent to the proxy verbatim so the proxy performs the name lookup.
type Target struct {
	Host string
	IP   netip.Addr
	Port uint16
}

// Address renders the target as host:port for logging and HTTP CONNECT.
func (t Target) Address() string {
	h := t.Host
	if h == "" {
		h = t.IP.String()
	}
	return net.JoinHostPort(h, strconv.Itoa(int(t.Port)))
}

// Dial connects to the proxy and asks it to open a tunnel to the target.
func Dial(ctx context.Context, p *config.Proxy, t Target) (net.Conn, error) {
	if p == nil {
		return nil, errors.New("no proxy configured for this rule")
	}
	if t.Port == 0 {
		return nil, errors.New("target port is zero")
	}
	d := net.Dialer{Timeout: DialTimeout}
	conn, err := d.DialContext(ctx, "tcp", p.Address())
	if err != nil {
		return nil, fmt.Errorf("connect to proxy %s: %w", p.Address(), err)
	}

	deadline := time.Now().Add(DialTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	switch p.Type {
	case config.ProxySOCKS5:
		err = handshakeSOCKS5(conn, p, t)
	case config.ProxySOCKS4:
		err = handshakeSOCKS4(conn, p, t)
	case config.ProxySOCKS4A:
		err = handshakeSOCKS4A(conn, p, t)
	case config.ProxyHTTPS:
		err = handshakeHTTPConnect(conn, p, t)
	default:
		err = fmt.Errorf("unsupported proxy type %q", p.Type)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	// Clear the handshake deadline; the relay manages its own idle timeouts.
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// ---------------------------------------------------------------- SOCKS5 ---

const (
	socks5Version   = 0x05
	socks5NoAuth    = 0x00
	socks5UserPass  = 0x02
	socks5NoAccept  = 0xFF
	socks5CmdConn   = 0x01
	socks5AtypIPv4  = 0x01
	socks5AtypFQDN  = 0x03
	socks5AtypIPv6  = 0x04
	socks5AuthVer   = 0x01
	socks5AuthOK    = 0x00
	socks5ReplyOKay = 0x00
)

var socks5Errors = map[byte]string{
	1: "general SOCKS server failure",
	2: "connection not allowed by ruleset",
	3: "network unreachable",
	4: "host unreachable",
	5: "connection refused",
	6: "TTL expired",
	7: "command not supported",
	8: "address type not supported",
}

func handshakeSOCKS5(conn net.Conn, p *config.Proxy, t Target) error {
	// A password with no user name is a legal RFC 1929 exchange, so what
	// decides whether to offer the method is having either.
	useAuth := p.Username != "" || p.Password != ""

	greeting := []byte{socks5Version, 1, socks5NoAuth}
	if useAuth {
		greeting = []byte{socks5Version, 2, socks5NoAuth, socks5UserPass}
	}
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 greeting: %w", err)
	}

	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return fmt.Errorf("socks5 method reply: %w", err)
	}
	if resp[0] != socks5Version {
		return fmt.Errorf("socks5: bad version %d in method reply", resp[0])
	}
	switch resp[1] {
	case socks5NoAuth:
	case socks5UserPass:
		if !useAuth {
			return errors.New("socks5: proxy requires credentials but none are configured")
		}
		if err := socks5Auth(conn, p.Username, p.Password); err != nil {
			return err
		}
	case socks5NoAccept:
		return errors.New("socks5: proxy rejected all offered authentication methods")
	default:
		return fmt.Errorf("socks5: unsupported authentication method 0x%02x", resp[1])
	}

	req := []byte{socks5Version, socks5CmdConn, 0x00}
	switch {
	case t.Host != "":
		if len(t.Host) > 255 {
			return errors.New("socks5: hostname too long")
		}
		req = append(req, socks5AtypFQDN, byte(len(t.Host)))
		req = append(req, t.Host...)
	case t.IP.Is4() || t.IP.Is4In6():
		a := t.IP.Unmap().As4()
		req = append(req, socks5AtypIPv4)
		req = append(req, a[:]...)
	case t.IP.Is6():
		a := t.IP.As16()
		req = append(req, socks5AtypIPv6)
		req = append(req, a[:]...)
	default:
		return errors.New("socks5: no valid destination address")
	}
	req = append(req, byte(t.Port>>8), byte(t.Port))
	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("socks5 connect request: %w", err)
	}

	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return fmt.Errorf("socks5 connect reply: %w", err)
	}
	// Checked before the reply code: a wrong version means the bytes being
	// read are not the reply, so neither the code nor the length that follows
	// it can be believed.
	if head[0] != socks5Version {
		return fmt.Errorf("socks5: bad version %d in connect reply", head[0])
	}
	if head[1] != socks5ReplyOKay {
		if msg, ok := socks5Errors[head[1]]; ok {
			return fmt.Errorf("socks5: %s", msg)
		}
		return fmt.Errorf("socks5: connect failed with code 0x%02x", head[1])
	}
	// Drain the bound address so the stream starts at the payload.
	var skip int
	switch head[3] {
	case socks5AtypIPv4:
		skip = 4
	case socks5AtypIPv6:
		skip = 16
	case socks5AtypFQDN:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return fmt.Errorf("socks5 bound address: %w", err)
		}
		skip = int(l[0])
	default:
		return fmt.Errorf("socks5: unknown address type 0x%02x in reply", head[3])
	}
	if _, err := io.CopyN(io.Discard, conn, int64(skip)+2); err != nil {
		return fmt.Errorf("socks5 bound address: %w", err)
	}
	return nil
}

func socks5Auth(conn net.Conn, user, pass string) error {
	if len(user) > 255 || len(pass) > 255 {
		return errors.New("socks5: credentials exceed 255 bytes")
	}
	buf := make([]byte, 0, 3+len(user)+len(pass))
	buf = append(buf, socks5AuthVer, byte(len(user)))
	buf = append(buf, user...)
	buf = append(buf, byte(len(pass)))
	buf = append(buf, pass...)
	if _, err := conn.Write(buf); err != nil {
		return fmt.Errorf("socks5 auth: %w", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return fmt.Errorf("socks5 auth reply: %w", err)
	}
	// RFC 1929 has its own version number, which is 1 and not the 5 of the
	// protocol it is negotiated inside.
	if resp[0] != socks5AuthVer {
		return fmt.Errorf("socks5: bad version %d in authentication reply", resp[0])
	}
	if resp[1] != socks5AuthOK {
		return errors.New("socks5: proxy rejected the username or password")
	}
	return nil
}

// ------------------------------------------------------------ SOCKS4/4a ---

// SOCKS4 carries a four byte IPv4 address and nothing else: no host names, no
// IPv6, and no password. The user id field is not authentication either, it is
// the caller naming itself for the server's identd check.
//
// SOCKS4a adds host names by a convention rather than a new field. The address
// is set to 0.0.0.x, which cannot be a real destination, and the name follows
// the user id. A server that does not implement the extension has no way to
// know that, which is why the two are separate choices here: it would read the
// marker as the destination and connect to 0.0.0.1.
const (
	socks4Version   = 0x04
	socks4CmdConn   = 0x01
	socks4Granted   = 90
	socks4NullReply = 0x00
)

// socks4aMarker is the invalid address that means "the name follows".
var socks4aMarker = [4]byte{0, 0, 0, 1}

var socks4Errors = map[byte]string{
	91: "request rejected or failed",
	92: "proxy cannot reach the client identd",
	93: "client and identd report different user ids",
}

func handshakeSOCKS4(conn net.Conn, p *config.Proxy, t Target) error {
	return socks4Connect(conn, p, t, false)
}

func handshakeSOCKS4A(conn net.Conn, p *config.Proxy, t Target) error {
	return socks4Connect(conn, p, t, true)
}

// socks4Connect writes the request both protocols share. withNames selects the
// 4a form when a host name is what there is to send.
func socks4Connect(conn net.Conn, p *config.Proxy, t Target, withNames bool) error {
	name := "socks4"
	if withNames {
		name = "socks4a"
	}
	// A user id with a NUL in it would end the field early and leave the rest
	// of it to be read as the next part of the request.
	if strings.ContainsRune(p.Username, 0) {
		return fmt.Errorf("%s: the user id must not contain a NUL byte", name)
	}

	var (
		addr     [4]byte
		hostname string
	)
	switch {
	case t.IP.Is4() || t.IP.Is4In6():
		// An address is what both protocols were built to carry, so it is used
		// whenever there is one, name or no name.
		addr = t.IP.Unmap().As4()
	case withNames && t.Host != "":
		addr, hostname = socks4aMarker, t.Host
	case t.IP.Is6():
		return fmt.Errorf("%s: IPv6 destinations need SOCKS5 or HTTPS", name)
	case t.Host != "":
		// Plain SOCKS4 with only a name: it has no field to put one in.
		return fmt.Errorf("socks4: %s can only be reached by name, which needs SOCKS4a, SOCKS5 or HTTPS", t.Host)
	default:
		return fmt.Errorf("%s: no destination address", name)
	}

	req := []byte{socks4Version, socks4CmdConn, byte(t.Port >> 8), byte(t.Port)}
	req = append(req, addr[:]...)
	req = append(req, p.Username...)
	req = append(req, 0x00)
	if hostname != "" {
		req = append(req, hostname...)
		req = append(req, 0x00)
	}
	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("%s connect request: %w", name, err)
	}

	resp := make([]byte, 8)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return fmt.Errorf("%s connect reply: %w", name, err)
	}
	// The reply version is 0 in the specification. Some servers answer 4, and
	// that is harmless; anything else means the stream is not what it claims
	// and the bytes after it cannot be trusted as the tunnel.
	if resp[0] != socks4NullReply && resp[0] != socks4Version {
		return fmt.Errorf("%s: bad version %d in connect reply", name, resp[0])
	}
	if resp[1] != socks4Granted {
		if msg, ok := socks4Errors[resp[1]]; ok {
			return fmt.Errorf("%s: %s", name, msg)
		}
		return fmt.Errorf("%s: connect failed with code %d", name, resp[1])
	}
	return nil
}

// errIneligibleBuffered should never escape: HTTP proxies must not send tunnel
// payload before the caller writes. It exists so the condition is explicit
// rather than silently dropping bytes.
type errIneligibleBuffered struct {
	br   *bufio.Reader
	conn net.Conn
}

func (errIneligibleBuffered) Error() string {
	return "http connect: proxy sent unexpected data before the tunnel opened"
}
