package upstream

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"goxifier/internal/config"
)

// HTTP CONNECT asks the proxy to open a tunnel and then gets out of the way.
// Authentication is the only complicated part of it, because two of the
// schemes are not a header the client can work out on its own: they are an
// exchange, and one that authenticates the connection rather than the request.
//
// So the request may have to be sent more than once down the same socket, each
// time carrying the answer to what the proxy said last. maxConnectAttempts
// bounds that: NTLM takes three legs, Negotiate can take a little more, and
// anything past this is a proxy that will never be satisfied.
const maxConnectAttempts = 6

// newWindowsAuth starts an exchange with a Windows security package. It is a
// variable so that the loop carrying the tokens can be tested without a domain
// to authenticate against: what the tokens contain is the operating system's
// business, but the exchange around them is this package's.
var newWindowsAuth = sspiAuth

// connectAuth carries out one authentication exchange on one connection.
//
// The token from the proxy is empty on the first call, which is what a scheme
// that starts the conversation needs, and carries the challenge on the calls
// after that.
type connectAuth interface {
	// scheme names it in the Proxy-Authorization header.
	scheme() string
	// next answers the token the proxy sent. Returning a nil token means the
	// exchange is over and the proxy has still not let us through.
	next(challenge []byte) ([]byte, error)
	// close releases whatever the operating system was holding for it.
	close()
}

func handshakeHTTPConnect(conn net.Conn, p *config.Proxy, t Target) error {
	br := bufio.NewReader(conn)
	addr := t.Address()

	var (
		auth  connectAuth
		token []byte
		err   error
	)
	defer func() {
		if auth != nil {
			auth.close()
		}
	}()

	// Basic is sent before being asked for: it saves a round trip, and a proxy
	// that wants something else says so and the exchange starts properly.
	if wantsPreemptiveBasic(p) {
		auth = &basicAuth{user: p.Username, pass: p.Password}
		if token, err = auth.next(nil); err != nil {
			return err
		}
	}

	for attempt := 0; attempt < maxConnectAttempts; attempt++ {
		req := buildConnect(addr, p, auth, token)
		if _, err := io.WriteString(conn, req); err != nil {
			return fmt.Errorf("http connect request: %w", err)
		}

		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			return fmt.Errorf("http connect reply: %w", err)
		}

		if resp.StatusCode/100 == 2 {
			// The tunnel begins immediately after the headers, so resp.Body
			// must not be touched: to ReadResponse this looks like a body that
			// runs to the end of the connection, and reading it would consume
			// the tunnel and block until the deadline.
			if br.Buffered() > 0 {
				// A well-behaved proxy sends nothing before the tunnel opens;
				// if it did, hand those bytes back through a wrapper.
				return errIneligibleBuffered{br, conn}
			}
			return nil
		}

		challenge, offered := proxyChallenge(resp)
		drainBody(resp)

		if resp.StatusCode != http.StatusProxyAuthRequired {
			return fmt.Errorf("http connect: proxy returned %s", resp.Status)
		}

		// From here the proxy wants authentication and the question is only
		// whether this connection can still carry the rest of the exchange.
		if resp.Close {
			return fmt.Errorf("http connect: %s and closed the connection, so the exchange cannot be completed",
				wants(offered))
		}
		if auth == nil {
			if auth, err = chooseAuth(p, offered); err != nil {
				return err
			}
		}
		if token, err = auth.next(challenge[auth.scheme()]); err != nil {
			return err
		}
		if token == nil {
			return fmt.Errorf("http connect: the proxy rejected the %s credentials", auth.scheme())
		}
	}
	return fmt.Errorf("http connect: the proxy asked for authentication %d times without accepting it",
		maxConnectAttempts)
}

// wantsPreemptiveBasic reports whether to lead with a Basic header rather than
// waiting to be asked.
func wantsPreemptiveBasic(p *config.Proxy) bool {
	switch p.Auth {
	case config.ProxyAuthBasic:
		return true
	case config.ProxyAuthAuto:
		return p.Username != "" || p.Password != ""
	default:
		return false
	}
}

// buildConnect renders the request. The tunnel is named in the request line
// and in Host because a proxy may look at either.
func buildConnect(addr string, p *config.Proxy, auth connectAuth, token []byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\n", addr)
	fmt.Fprintf(&b, "Host: %s\r\n", addr)
	// Keep-Alive matters beyond politeness here: NTLM and Negotiate
	// authenticate the connection, so losing it loses the exchange.
	b.WriteString("Proxy-Connection: Keep-Alive\r\n")
	// Always sent, so that the request does not stand out for the absence of a
	// header every other client has.
	ua := strings.TrimSpace(p.UserAgent)
	if ua == "" {
		ua = config.DefaultUserAgent
	}
	fmt.Fprintf(&b, "User-Agent: %s\r\n", headerSafe(ua))
	if auth != nil && token != nil {
		fmt.Fprintf(&b, "Proxy-Authorization: %s %s\r\n",
			auth.scheme(), base64.StdEncoding.EncodeToString(token))
	}
	b.WriteString("\r\n")
	return b.String()
}

// drainBody reads the error page a refusal comes with, so that the next reply
// is read from where it starts.
//
// Only when its length is known. A response with neither a length nor chunked
// framing is one that ends when the connection does, and reading it would sit
// there until the deadline; a proxy that means to keep the connection for the
// rest of an authentication exchange cannot have meant that, so the safe
// reading is that there is no body.
func drainBody(resp *http.Response) {
	defer resp.Body.Close()
	if resp.ContentLength > 0 || isChunked(resp) {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
}

func isChunked(resp *http.Response) bool {
	for _, e := range resp.TransferEncoding {
		if strings.EqualFold(e, "chunked") {
			return true
		}
	}
	return false
}

// wants describes what the proxy asked for, in a form that reads whether or
// not it bothered to name a scheme.
func wants(offered []string) string {
	if len(offered) == 0 {
		return "the proxy requires authentication (407) but named no scheme"
	}
	return "the proxy requires " + strings.Join(offered, " or ") + " authentication"
}

// headerSafe strips what would end the header early and let the rest be read
// as headers of its own.
func headerSafe(v string) string {
	return strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(v)
}

// proxyChallenge takes the schemes out of a 407, as a map from the scheme name
// to its token and the list of names in the order they were offered.
func proxyChallenge(resp *http.Response) (map[string][]byte, []string) {
	tokens := map[string][]byte{}
	var offered []string
	for _, v := range resp.Header.Values("Proxy-Authenticate") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		name, rest, _ := strings.Cut(v, " ")
		name = canonicalScheme(name)
		if _, seen := tokens[name]; !seen {
			offered = append(offered, name)
		}
		rest = strings.TrimSpace(rest)
		// Basic and Digest carry parameters here rather than a token; only the
		// connection-based schemes send something to decode.
		if rest == "" || strings.Contains(rest, "=") && strings.Contains(rest, ",") {
			tokens[name] = nil
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			tokens[name] = nil
			continue
		}
		tokens[name] = raw
	}
	return tokens, offered
}

// canonicalScheme spells a scheme the way the header field wants it, since
// proxies are inconsistent about the capitals.
func canonicalScheme(s string) string {
	switch strings.ToLower(s) {
	case "basic":
		return "Basic"
	case "ntlm":
		return "NTLM"
	case "negotiate":
		return "Negotiate"
	case "kerberos":
		return "Kerberos"
	case "digest":
		return "Digest"
	}
	return s
}

// chooseAuth settles what to answer a challenge with.
//
// A configured choice is honoured whether or not the proxy listed it, because
// a proxy that offers nothing usable is a misconfiguration worth seeing as the
// error it causes rather than as a silent fallback to something weaker.
func chooseAuth(p *config.Proxy, offered []string) (connectAuth, error) {
	switch p.Auth {
	case config.ProxyAuthBasic:
		return &basicAuth{user: p.Username, pass: p.Password}, nil
	case config.ProxyAuthNTLM:
		return newWindowsAuth("NTLM", p)
	case config.ProxyAuthKerberos:
		return newWindowsAuth("Kerberos", p)
	case config.ProxyAuthNegotiate:
		return newWindowsAuth("Negotiate", p)
	}

	// Automatic: the strongest of what was offered and can be spoken.
	for _, want := range []string{"Negotiate", "NTLM"} {
		for _, got := range offered {
			if got != want {
				continue
			}
			auth, err := newWindowsAuth(want, p)
			if err == nil {
				return auth, nil
			}
			// Windows could not start it; the next scheme may still work.
		}
	}
	for _, got := range offered {
		if got == "Basic" && (p.Username != "" || p.Password != "") {
			return &basicAuth{user: p.Username, pass: p.Password}, nil
		}
	}
	if len(offered) == 0 {
		return nil, errors.New("http connect: the proxy requires authentication (407) but named no scheme")
	}
	return nil, fmt.Errorf("http connect: %s, which is not configured for it", wants(offered))
}

// ------------------------------------------------------------------ Basic ---

type basicAuth struct {
	user, pass string
	sent       bool
}

func (a *basicAuth) scheme() string { return "Basic" }
func (a *basicAuth) close()         {}

func (a *basicAuth) next(_ []byte) ([]byte, error) {
	if a.sent {
		// The credentials went and the proxy asked again, which is its way of
		// saying they were wrong. Repeating them would only loop.
		return nil, nil
	}
	a.sent = true
	return []byte(a.user + ":" + a.pass), nil
}
