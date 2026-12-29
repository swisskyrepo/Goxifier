//go:build windows

package upstream

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"goxifier/internal/config"
)

// NTLM and Kerberos are carried out by Windows rather than reimplemented here.
//
// The alternative is writing NTLMv2 by hand, which means shipping MD4 and DES
// and keeping a domain password in the configuration file to feed them with.
// SSPI instead uses the credentials the user is already logged in with, so
// nothing is stored anywhere; and where a different account is wanted, the
// same call takes one. Kerberos in particular is not worth reimplementing at
// all: on a domain-joined machine the ticket-granting ticket is already there
// and the operating system knows where the KDC is.
//
// Goxifier is a Windows program that already talks to the kernel through
// golang.org/x/sys/windows, so this adds a dependency it already has, and no
// cgo, which the build does not allow.

var (
	secur32                       = windows.NewLazySystemDLL("secur32.dll")
	procAcquireCredentialsHandle  = secur32.NewProc("AcquireCredentialsHandleW")
	procInitializeSecurityContext = secur32.NewProc("InitializeSecurityContextW")
	procDeleteSecurityContext     = secur32.NewProc("DeleteSecurityContext")
	procFreeCredentialsHandle     = secur32.NewProc("FreeCredentialsHandle")
	procQuerySecurityPackageInfo  = secur32.NewProc("QuerySecurityPackageInfoW")
	procFreeContextBuffer         = secur32.NewProc("FreeContextBuffer")
)

// Return codes. The ones that are not failures say the exchange has another
// leg to go.
const (
	secEOK                  = 0x00000000
	secIContinueNeeded      = 0x00090312
	secICompleteNeeded      = 0x00090313
	secICompleteAndContinue = 0x00090314
)

const (
	secpkgCredOutbound   = 2
	secbufferVersion     = 0
	secbufferToken       = 2
	securityNativeDrep   = 0x10
	sspiWinntAuthUnicode = 2

	// What the context is asked to provide. These are the flags an HTTP client
	// asks for: the token travels in a header, so nothing here is protecting a
	// channel, but the packages expect to be told what the caller wants.
	iscReqConfidentiality = 0x00000010
	iscReqReplayDetect    = 0x00000004
	iscReqSequenceDetect  = 0x00000008
	iscReqConnection      = 0x00000800
)

type secHandle struct{ lower, upper uintptr }

type secBuffer struct {
	cbBuffer   uint32
	bufferType uint32
	pvBuffer   *byte
}

type secBufferDesc struct {
	ulVersion uint32
	cBuffers  uint32
	pBuffers  *secBuffer
}

type secWinntAuthIdentity struct {
	user           *uint16
	userLength     uint32
	domain         *uint16
	domainLength   uint32
	password       *uint16
	passwordLength uint32
	flags          uint32
}

type secPkgInfo struct {
	fCapabilities uint32
	wVersion      uint16
	wRPCID        uint16
	cbMaxToken    uint32
	name          *uint16
	comment       *uint16
}

// windowsAuth is one security context, which is one authentication exchange on
// one connection.
type windowsAuth struct {
	name     string
	cred     secHandle
	ctx      secHandle
	haveCtx  bool
	target   *uint16
	maxToken uint32
	done     bool
}

// newWindowsAuth starts an exchange with the named package.
//
// With no credentials configured it authenticates as the account Goxifier is
// running under, which is the reason to use these schemes at all. Credentials,
// where given, are passed to the package rather than used here: this code
// never sees a hash or a ticket.
func sspiAuth(pkg string, p *config.Proxy) (connectAuth, error) {
	name, err := windows.UTF16PtrFromString(pkg)
	if err != nil {
		return nil, err
	}

	info, err := packageInfo(name)
	if err != nil {
		return nil, fmt.Errorf("%s authentication is not available on this machine: %w", pkg, err)
	}
	a := &windowsAuth{name: pkg, maxToken: info}

	var identity *secWinntAuthIdentity
	if p.Username != "" || p.Password != "" {
		id, err := authIdentity(p.Username, p.Password)
		if err != nil {
			return nil, err
		}
		identity = id
	}

	var expiry int64
	r, _, _ := procAcquireCredentialsHandle.Call(
		0, // use the logon session's own principal
		uintptr(unsafe.Pointer(name)),
		secpkgCredOutbound,
		0,
		uintptr(unsafe.Pointer(identity)),
		0, 0,
		uintptr(unsafe.Pointer(&a.cred)),
		uintptr(unsafe.Pointer(&expiry)),
	)
	if r != secEOK {
		return nil, fmt.Errorf("%s: could not acquire credentials: %s", pkg, sspiError(r))
	}

	// Kerberos needs to know who it is getting a ticket for. The convention
	// for a proxy is HTTP/<host>, and a host given as an address has no name
	// to build one from, which is why Kerberos against an address does not
	// work anywhere.
	if pkg != "NTLM" {
		spn := "HTTP/" + strings.TrimSuffix(p.Host, ".")
		if a.target, err = windows.UTF16PtrFromString(spn); err != nil {
			a.close()
			return nil, err
		}
	}
	return a, nil
}

func (a *windowsAuth) scheme() string { return a.name }

func (a *windowsAuth) next(challenge []byte) ([]byte, error) {
	if a.done {
		// The exchange finished and the proxy asked again, which means it did
		// not accept what the package produced.
		return nil, nil
	}

	out := make([]byte, a.maxToken)
	outBuf := secBuffer{cbBuffer: uint32(len(out)), bufferType: secbufferToken, pvBuffer: &out[0]}
	outDesc := secBufferDesc{ulVersion: secbufferVersion, cBuffers: 1, pBuffers: &outBuf}

	var (
		inDesc *secBufferDesc
		inBuf  secBuffer
	)
	if len(challenge) > 0 {
		inBuf = secBuffer{cbBuffer: uint32(len(challenge)), bufferType: secbufferToken, pvBuffer: &challenge[0]}
		inDesc = &secBufferDesc{ulVersion: secbufferVersion, cBuffers: 1, pBuffers: &inBuf}
	}

	var (
		ctxIn   *secHandle
		attrs   uint32
		expiry  int64
		reqFlag = uintptr(iscReqConfidentiality | iscReqReplayDetect | iscReqSequenceDetect | iscReqConnection)
	)
	if a.haveCtx {
		ctxIn = &a.ctx
	}

	r, _, _ := procInitializeSecurityContext.Call(
		uintptr(unsafe.Pointer(&a.cred)),
		uintptr(unsafe.Pointer(ctxIn)),
		uintptr(unsafe.Pointer(a.target)),
		reqFlag,
		0,
		securityNativeDrep,
		uintptr(unsafe.Pointer(inDesc)),
		0,
		uintptr(unsafe.Pointer(&a.ctx)),
		uintptr(unsafe.Pointer(&outDesc)),
		uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&expiry)),
	)
	switch r {
	case secEOK, secICompleteNeeded:
		a.haveCtx, a.done = true, true
	case secIContinueNeeded, secICompleteAndContinue:
		a.haveCtx = true
	default:
		return nil, fmt.Errorf("%s: %s", a.name, sspiError(r))
	}
	if outBuf.cbBuffer == 0 {
		return nil, nil
	}
	return out[:outBuf.cbBuffer], nil
}

func (a *windowsAuth) close() {
	if a.haveCtx {
		procDeleteSecurityContext.Call(uintptr(unsafe.Pointer(&a.ctx)))
		a.haveCtx = false
	}
	if a.cred.lower != 0 || a.cred.upper != 0 {
		procFreeCredentialsHandle.Call(uintptr(unsafe.Pointer(&a.cred)))
		a.cred = secHandle{}
	}
}

// packageInfo asks how large a token the package can produce, so the buffer
// handed to it is the size it expects rather than a guess.
func packageInfo(name *uint16) (uint32, error) {
	var info *secPkgInfo
	r, _, _ := procQuerySecurityPackageInfo.Call(
		uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&info)),
	)
	if r != secEOK {
		return 0, errors.New(sspiError(r))
	}
	max := info.cbMaxToken
	procFreeContextBuffer.Call(uintptr(unsafe.Pointer(info)))
	if max == 0 || max > 128<<10 {
		max = 48 << 10
	}
	return max, nil
}

// authIdentity splits DOMAIN\user or user@domain the way the packages expect,
// so that a domain account can be given in either of the forms people write.
func authIdentity(user, pass string) (*secWinntAuthIdentity, error) {
	domain := ""
	if d, u, ok := strings.Cut(user, `\`); ok {
		domain, user = d, u
	} else if u, d, ok := strings.Cut(user, "@"); ok {
		user, domain = u, d
	}

	id := &secWinntAuthIdentity{flags: sspiWinntAuthUnicode}
	set := func(s string, p **uint16, n *uint32) error {
		if s == "" {
			return nil
		}
		w, err := windows.UTF16FromString(s)
		if err != nil {
			return err
		}
		*p = &w[0]
		*n = uint32(len(w) - 1) // the package wants the length without the NUL
		return nil
	}
	if err := set(user, &id.user, &id.userLength); err != nil {
		return nil, err
	}
	if err := set(domain, &id.domain, &id.domainLength); err != nil {
		return nil, err
	}
	if err := set(pass, &id.password, &id.passwordLength); err != nil {
		return nil, err
	}
	return id, nil
}

// sspiError names the common failures, because their numbers say nothing to
// anyone reading a log.
func sspiError(code uintptr) string {
	switch uint32(code) {
	case 0x80090300:
		return "not enough memory"
	case 0x80090301:
		return "the security package could not be reached"
	case 0x80090302:
		return "the requested function is not supported"
	case 0x80090304:
		return "the security package could not carry out the request"
	case 0x8009030C:
		return "logon denied: the credentials were not accepted"
	case 0x8009030E:
		return "no credentials are available; this account has no logon session for the package to use"
	case 0x80090308:
		return "the token supplied to the package was invalid"
	case 0x80090322:
		return "the proxy's service principal name is wrong or unknown, which is what a proxy named by address gives"
	case 0x8009030F:
		return "the message was altered in transit"
	}
	return fmt.Sprintf("the security package returned 0x%08x", uint32(code))
}
