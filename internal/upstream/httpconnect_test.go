package upstream

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"goxifier/internal/config"
)

// connectExchange is one CONNECT request as the proxy saw it.
type connectExchange struct {
	requestLine string
	headers     http.Header
}

func (e connectExchange) authorization() (scheme string, token []byte) {
	v := e.headers.Get("Proxy-Authorization")
	if v == "" {
		return "", nil
	}
	name, rest, _ := strings.Cut(v, " ")
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	return name, raw
}

// scriptedProxy answers each CONNECT with the next reply in the list, on one
// connection, and records what it was asked. The last reply is reused if the
// client keeps asking.
func scriptedProxy(t *testing.T, replies ...string) (host string, port int, seen *[]connectExchange) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make([]connectExchange, 0, 4)
	seen = &got
	done := make(chan struct{})
	t.Cleanup(func() { <-done })

	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		for i := 0; ; i++ {
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			got = append(got, connectExchange{
				requestLine: req.Method + " " + req.RequestURI,
				headers:     req.Header.Clone(),
			})
			reply := replies[len(replies)-1]
			if i < len(replies) {
				reply = replies[i]
			}
			if _, err := io.WriteString(c, reply); err != nil {
				return
			}
			if strings.Contains(reply, " 200 ") {
				io.Copy(io.Discard, br) // the tunnel, such as it is
				return
			}
		}
	}()

	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port, seen
}

// stubAuth stands in for a Windows security package: it produces the tokens
// the test wants and records the challenges it was given.
type stubAuth struct {
	name       string
	tokens     [][]byte
	challenges [][]byte
	closed     bool
}

func (s *stubAuth) scheme() string { return s.name }
func (s *stubAuth) close()         { s.closed = true }

func (s *stubAuth) next(challenge []byte) ([]byte, error) {
	s.challenges = append(s.challenges, challenge)
	if len(s.tokens) == 0 {
		return nil, nil
	}
	tok := s.tokens[0]
	s.tokens = s.tokens[1:]
	return tok, nil
}

// useStubAuth points the Windows schemes at a stub for the duration of a test.
func useStubAuth(t *testing.T, s *stubAuth) {
	t.Helper()
	restore := newWindowsAuth
	newWindowsAuth = func(pkg string, _ *config.Proxy) (connectAuth, error) {
		s.name = pkg
		return s, nil
	}
	t.Cleanup(func() { newWindowsAuth = restore })
}

const connectOK = "HTTP/1.1 200 Connection established\r\n\r\n"

func challenge407(scheme, token string) string {
	v := scheme
	if token != "" {
		v += " " + base64.StdEncoding.EncodeToString([]byte(token))
	}
	return "HTTP/1.1 407 Proxy Authentication Required\r\n" +
		"Proxy-Authenticate: " + v + "\r\n" +
		"Content-Length: 0\r\n\r\n"
}

// NTLM takes three legs down one connection: the request that is refused, the
// negotiate token, and the answer to the challenge.
func TestNTLMExchangeRunsOverOneConnection(t *testing.T) {
	stub := &stubAuth{tokens: [][]byte{[]byte("NEGOTIATE"), []byte("AUTHENTICATE")}}
	useStubAuth(t, stub)

	host, port, seen := scriptedProxy(t,
		challenge407("NTLM", ""),
		challenge407("NTLM", "SERVER-CHALLENGE"),
		connectOK,
	)
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, Auth: config.ProxyAuthNTLM}

	conn, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	if len(*seen) != 3 {
		t.Fatalf("the proxy saw %d requests, want the three legs of NTLM", len(*seen))
	}
	if s, _ := (*seen)[0].authorization(); s != "" {
		t.Errorf("the first request already carried %s authorization", s)
	}
	if s, tok := (*seen)[1].authorization(); s != "NTLM" || string(tok) != "NEGOTIATE" {
		t.Errorf("second leg sent %s %q, want NTLM NEGOTIATE", s, tok)
	}
	if s, tok := (*seen)[2].authorization(); s != "NTLM" || string(tok) != "AUTHENTICATE" {
		t.Errorf("third leg sent %s %q, want NTLM AUTHENTICATE", s, tok)
	}
	// The challenge from the proxy has to reach the package, or the answer it
	// produces cannot be an answer to anything.
	if len(stub.challenges) != 2 || string(stub.challenges[1]) != "SERVER-CHALLENGE" {
		t.Errorf("the package was given %q, want the server's challenge", stub.challenges)
	}
	if !stub.closed {
		t.Error("the security context was not released")
	}
}

// Basic goes out ahead of the challenge, which saves a round trip against a
// proxy that wants it.
func TestBasicIsSentWithoutBeingAsked(t *testing.T) {
	host, port, seen := scriptedProxy(t, connectOK)
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, Username: "u", Password: "p"}

	conn, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	if len(*seen) != 1 {
		t.Fatalf("the proxy saw %d requests, want one", len(*seen))
	}
	s, tok := (*seen)[0].authorization()
	if s != "Basic" || string(tok) != "u:p" {
		t.Errorf("sent %s %q, want Basic u:p", s, tok)
	}
}

// Credentials the proxy refuses must not be sent again for ever.
func TestBasicIsNotRepeatedAfterARefusal(t *testing.T) {
	host, port, seen := scriptedProxy(t, challenge407("Basic", ""))
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, Username: "u", Password: "wrong"}

	_, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err == nil {
		t.Fatal("a refused password was reported as success")
	}
	if !strings.Contains(err.Error(), "rejected") {
		t.Errorf("error = %q, want it to say the credentials were rejected", err)
	}
	if len(*seen) != 1 {
		t.Errorf("the proxy saw %d requests, want the credentials sent once", len(*seen))
	}
}

// Automatic takes the strongest scheme the proxy offers.
func TestAutomaticPrefersNegotiateThenNTLMThenBasic(t *testing.T) {
	cases := []struct {
		offered []string
		want    string
	}{
		{[]string{"Basic", "NTLM", "Negotiate"}, "Negotiate"},
		{[]string{"Basic", "NTLM"}, "NTLM"},
		{[]string{"Basic"}, "Basic"},
	}
	for _, c := range cases {
		stub := &stubAuth{tokens: [][]byte{[]byte("T")}}
		useStubAuth(t, stub)
		p := &config.Proxy{Username: "u", Password: "p"}
		auth, err := chooseAuth(p, c.offered)
		if err != nil {
			t.Errorf("%v: %v", c.offered, err)
			continue
		}
		if auth.scheme() != c.want {
			t.Errorf("offered %v: chose %s, want %s", c.offered, auth.scheme(), c.want)
		}
	}
}

// A scheme this build cannot speak has to be named in the error, or there is
// nothing to act on.
func TestAnUnsupportedSchemeIsNamed(t *testing.T) {
	host, port, _ := scriptedProxy(t, challenge407("Digest", ""))
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port}

	_, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err == nil {
		t.Fatal("a Digest challenge was accepted")
	}
	if !strings.Contains(err.Error(), "Digest") {
		t.Errorf("error = %q, want it to name the scheme the proxy asked for", err)
	}
}

// A proxy that never accepts must not be argued with for ever.
func TestTheExchangeGivesUp(t *testing.T) {
	tokens := make([][]byte, maxConnectAttempts+2)
	for i := range tokens {
		tokens[i] = []byte(fmt.Sprintf("T%d", i))
	}
	useStubAuth(t, &stubAuth{tokens: tokens})

	host, port, seen := scriptedProxy(t, challenge407("NTLM", "C"))
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, Auth: config.ProxyAuthNTLM}

	_, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err == nil {
		t.Fatal("an endless challenge was accepted")
	}
	if len(*seen) > maxConnectAttempts {
		t.Errorf("the proxy saw %d requests, want at most %d", len(*seen), maxConnectAttempts)
	}
}

// The user agent reaches the proxy, and only when one is configured.
func TestCustomUserAgent(t *testing.T) {
	host, port, seen := scriptedProxy(t, connectOK)
	p := &config.Proxy{Type: config.ProxyHTTPS, Host: host, Port: port, UserAgent: "Goxifier/1.0"}
	conn, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()
	if got := (*seen)[0].headers.Get("User-Agent"); got != "Goxifier/1.0" {
		t.Errorf("User-Agent = %q, want the configured one", got)
	}

	// With none configured the request still carries one: a request with no
	// user agent at all is the one that stands out.
	host2, port2, seen2 := scriptedProxy(t, connectOK)
	p2 := &config.Proxy{Type: config.ProxyHTTPS, Host: host2, Port: port2}
	conn2, err := Dial(context.Background(), p2, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn2.Close()
	if got := (*seen2)[0].headers.Get("User-Agent"); got != config.DefaultUserAgent {
		t.Errorf("User-Agent = %q, want the default %q", got, config.DefaultUserAgent)
	}
}

// A user agent carrying a line ending would let whatever follows be read as
// headers of its own.
func TestAUserAgentCannotInjectHeaders(t *testing.T) {
	host, port, seen := scriptedProxy(t, connectOK)
	p := &config.Proxy{
		Type: config.ProxyHTTPS, Host: host, Port: port,
		UserAgent: "UA\r\nProxy-Authorization: Basic bm9wZQ==",
	}
	conn, err := Dial(context.Background(), p, Target{Host: "example.com", Port: 443})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	if got := (*seen)[0].headers.Get("Proxy-Authorization"); got != "" {
		t.Errorf("a header was injected through the user agent: %q", got)
	}
}

// Reading the challenge is what decides which scheme answers it, so the header
// has to be taken apart correctly whatever shape the proxy sends it in.
func TestProxyChallengeParsing(t *testing.T) {
	raw := "HTTP/1.1 407 Proxy Authentication Required\r\n" +
		"Proxy-Authenticate: negotiate " + base64.StdEncoding.EncodeToString([]byte("TOKEN")) + "\r\n" +
		"Proxy-Authenticate: NTLM\r\n" +
		`Proxy-Authenticate: Basic realm="corp", charset="UTF-8"` + "\r\n" +
		"Content-Length: 0\r\n\r\n"
	resp, err := http.ReadResponse(bufio.NewReader(strings.NewReader(raw)), &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	tokens, offered := proxyChallenge(resp)

	want := []string{"Negotiate", "NTLM", "Basic"}
	if strings.Join(offered, ",") != strings.Join(want, ",") {
		t.Errorf("offered = %v, want %v in the order the proxy listed them", offered, want)
	}
	if string(tokens["Negotiate"]) != "TOKEN" {
		t.Errorf("Negotiate token = %q, want the decoded one", tokens["Negotiate"])
	}
	if tokens["NTLM"] != nil {
		t.Errorf("NTLM token = %q, want none", tokens["NTLM"])
	}
	// Basic's parameters are not a token and must not be decoded as one.
	if tokens["Basic"] != nil {
		t.Errorf("Basic token = %q, want none", tokens["Basic"])
	}
}
