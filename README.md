# Goxifier

[![build](https://github.com/swisskyrepo/Goxifier/actions/workflows/build.yml/badge.svg)](https://github.com/swisskyrepo/Goxifier/actions/workflows/build.yml)

Goxifier routes selected applications through a **SOCKS5**, **SOCKS4/4a** or **HTTPS
(HTTP CONNECT)** proxy without configuring those applications. Programs with no proxy
support of their own, such as `curl`, `git`, a game or an installer, go through the
tunnel because the connection is redirected underneath them.

![Dashboard](docs/ui-dashboard.png)

## How it works

Proxifier injects a DLL into every process and hooks Winsock. Goxifier takes a different
route that needs no code injection: it intercepts packets with the
[WinDivert](https://reqrypt.org/windivert.html) driver and rewrites them.

When an application sends a `SYN` to a remote host:

1. The **socket layer** of WinDivert has already reported which process owns that local
   port, so the connection is attributed before its first packet is seen. The Windows
   connection table (`GetExtendedTcpTable`) is the fallback.
2. The active profile's rules are evaluated against the process, the destination address
   or host name, and the port. The first matching rule wins, exactly as in Proxifier.
3. If the action is **Proxy**, the packet's destination port is replaced with the local
   redirector's port and its source and destination addresses are **swapped**, then it is
   reinjected as an *inbound* packet.

That swap is the trick worth understanding. The redirector ends up accepting a connection
that appears to come *from the original destination address*, which is precisely the
information needed to reconstruct where the application wanted to go. There is no
separate lookup table for addresses, and no loopback special-casing. The redirector then
opens the tunnel through the proxy and splices the two connections. Replies travel the
same path in reverse.

**Direct** reinjects the packet untouched. **Block** drops the `SYN`, so the connection
never opens.

### Connections that are already open

Only the handshake that *opens* a connection can be diverted, and applications reuse
connections between requests rather than opening one each time. A connection established
before proxifying started therefore has no `SYN` left to rewrite and would carry on
outside the tunnel for as long as its application kept it alive — which is very visible: a
shell that fetched a page beforehand goes on reporting the same address afterwards, and so
does one that fetched a page while the engine was stopped.

So on start Goxifier closes the established connections its rules say must be tunnelled,
by deleting their transmission control block, and the applications reopen them through the
proxy. Connections it accepted rather than dialled are left alone, as are those belonging
to a process that serves one of the configured proxies, which is what a local `ssh -D`
forwarder looks like from here. The toggle is on the **Traffic** settings page.

### Name resolution

Because interception happens at the IP layer, the application has normally already
resolved the host name itself, which leaks the lookup onto the local network. Two
settings address this:

- **Resolve host names through the proxy** redirects proxied applications' DNS queries to
  a local resolver, which forwards them over the proxy using DNS-over-TCP.
- **Watch DNS replies** records which name produced which address. That lets rules match
  `*.example.com`, and lets the SOCKS handshake send the **host name** instead of a bare
  address, so the proxy performs the final lookup.

> **The Windows DNS Client service is the catch.** Most programs, `curl` included, do
> not resolve names themselves; they call `getaddrinfo`, and the query goes out from
> **`svchost.exe`**, not from the application. A rule about `curl.exe` therefore proxies
> the connection but not the lookup that preceded it.
>
> Every profile therefore ships with a rule for it, **switched off**:
>
> | Field | Value |
> | --- | --- |
> | Name | `System DNS (svchost)` |
> | Applications | `svchost.exe` |
> | Ports | `53` |
> | Action | Proxy |
>
> Switch it on with the toggle at the left of the row to route system lookups through
> the proxy as well. It sits at the top of the list, above the "Local Network" rule,
> because your resolver is almost certainly inside `192.168.0.0/16` or `10.0.0.0/8` and
> that rule would otherwise match the query first and send it direct.
>
> It ships off rather than on because it applies to the whole machine, not just to the
> applications the profile covers: *every* lookup goes through the proxy, and name
> resolution stops working whenever the proxy does. That is the right trade when you
> want no names in the clear, and the wrong one to make for someone silently. A profile
> created in the interface opens with the same rule.

## The interface

![Rules](docs/ui-rules.png)

Every pixel is drawn by the application through [Gio](https://gioui.org): there are no
native Windows controls, so the dark theme is consistent rather than a dark frame around
light widgets. The dashboard is deliberately shaped like a VPN client: one large ring
that carries the engine's state in its colour (amber stopped, green running), the active
profile, and the address comparison.

The ring stands on a dot map of the world carrying the route your traffic takes: a grey
pin on the country you are in, a coloured one on the country you come out of, and a
dashed line between them. The line runs from one to the other while the engine is
carrying traffic and stands still when it is not, and the far pin is green when it is lit
and amber when it is not, which is the same language the ring and the pill speak. An
address check that has not run, or that could not reach the proxy, leaves that end off
rather than guessing at it.

Placing that route takes some care. The ring sits in the middle of the card and would
cover a pin as often as not, so the map is drawn about whichever meridian brings the pair
out from behind it — longitude wraps, so that is a choice of projection centre rather
than a distortion, and the map turns when you connect. A pair too wide to fit beside the
ring is placed across the card instead, with the line running behind the button. Two
neighbouring countries are a few degrees apart, which at world scale is one dot, so the
map is also scaled up until the pins read as two places; the grid is stored three times
finer than it is ever drawn, and zooming in takes more of it rather than spreading the
same dots further apart.

The land comes from Natural Earth's 1:110m data, which is in the public domain, sampled
once into a grid of bits. Only the window that shows is baked, into an image the size of
the card, because thousands of dots redrawn as discs on every frame would cost far more
than one textured rectangle — and while the dashes are moving there is a frame every 33
milliseconds to pay for.

That address row is the most useful thing on the screen. The refresh button beside it
fetches your public address twice, once straight out of the machine and once through the
proxy the active profile would use. Two different values is direct proof the tunnel is carrying traffic;
two identical values means it is not. Both requests come from Goxifier's own process,
which the engine never intercepts, so the direct figure stays honest while proxifying is
running.

Each address carries the flag of the country it is registered in, which is usually what
you actually wanted to know: an exit in the right country is the point of choosing the
proxy. The country comes from `api.country.is`, falling back to `ipinfo.io`, and each
lookup travels the same way the address it describes was found, so nothing about the
proxy is asked over the direct path. Flags are drawn rather than written, because the
interface uses the Go fonts and Windows renders a regional indicator pair as two letters
anyway; a country with no drawing shows its code in a chip instead, and a lookup that
fails shows nothing at all. It is decoration, so it never delays or comments on the
addresses themselves.

Six public services can answer the address question: `checkip.amazonaws.com`, `icanhazip.com`,
`api.ipify.org`, `ipinfo.io/ip`, `httpbin.org/ip` and `ipecho.net/plain`. Settings →
**Address check** picks which one is asked first; the default is Amazon. Any of them can
be down, rate limiting, or blocked by the proxy you are testing, so a lookup that gets no
answer falls through to the rest of the list in turn and notes in the log which service
ended up answering. Changing the choice, or switching profile, takes the comparison again
straight away.

The logo lives in `assets/`: a multi-size `.ico` that `rsrc` embeds in the executable, and
`internal/ui/logo.go`, which redraws the same shape with Gio for the sidebar. A single
path arrives from the left and splits at the turn: the bright branch is diverted upwards,
the dim branch carries straight on. That is the whole application in one picture. The
right angles are deliberate: axis-aligned strokes stay crisp at the 16 pixels Windows uses
in a title bar.

Two notes on how it got here:

- **Gio rather than a WebView.** An embedded WebView2 UI was tried first and abandoned:
  the Go bindings embed `WebView2Loader.dll` and map it into memory at runtime, and
  Microsoft Defender quarantines the resulting binary at build time as
  `Trojan:Win32/Bearfoos.B!ml`. That is a false positive, but shipping a network
  interception tool that needs an antivirus exclusion to run is not a reasonable ask. Gio
  is pure Go, needs no C toolchain, and raises no such flag.
- **The window caption stays light on Windows 10.** Goxifier asks the window manager for
  a dark caption through the documented `DWMWA_USE_IMMERSIVE_DARK_MODE` attribute, which
  works on Windows 11. Windows 10 ignores it here. Drawing a custom caption instead would
  mean giving up window resizing, since Gio only exposes a move action for undecorated
  windows, so the system frame is kept.

## Requirements

- 64-bit Windows 8.1 or later
- Administrator rights, because WinDivert loads a kernel driver
- Go 1.21+ to build (no C compiler needed; everything is cgo-free)

## Build

```powershell
.\build.ps1 -Test
```

This embeds the application manifest, builds `bin\goxifier.exe`, and downloads WinDivert
2.2.2 into `bin\` after verifying its SHA-256. Then run `bin\goxifier.exe` as
Administrator.

To build by hand:

```powershell
go run github.com/akavel/rsrc@latest -manifest cmd\goxifier\goxifier.manifest -arch amd64 -o cmd\goxifier\rsrc_windows_amd64.syso
go build -ldflags "-H windowsgui -s -w" -o bin\goxifier.exe .\cmd\goxifier
```

`WinDivert.dll` and `WinDivert64.sys` must sit next to `goxifier.exe`. If they are
missing, pressing start takes you to **Settings → Driver and files**, where **Install or
repair WinDivert** fetches them. Pressing start again then works: the library is looked
for afresh on every attempt, so there is nothing to restart.

That page also says whether the two files are the ones the pinned release published. The
archive checksum is only checked at the moment of the download and says nothing about what
is on disk afterwards, so the SHA-256 of each extracted file is pinned as well and both
are hashed whenever the page is drawn:

| Badge | Meaning |
| --- | --- |
| **Checksum verified** | Both files are byte for byte the ones published in WinDivert 2.2.2. |
| **Checksum does not match** | A file is present but is not that build: another version, a build from elsewhere, or one that has been altered. **Install or repair** replaces it. |
| **Could not be checked** | The files are there but could not be read. |

This is a statement about provenance rather than about safety, and it is worth making
because loading a driver hands it the kernel.

## Proxy protocols

Three choices, and the differences between them decide what a rule can reach through one.

| Protocol | Destinations | Host names | Credentials |
| --- | --- | --- | --- |
| **SOCKS5** | IPv4 and IPv6 | Yes, sent as a name for the proxy to resolve | Username and password (RFC 1929) |
| **SOCKS4** | IPv4 only | Only with the 4a extension | None. The user id is for the server's identd check |
| **HTTPS (CONNECT)** | Anything the proxy can reach | Yes | Basic, NTLM, Kerberos |

Choosing SOCKS4 reveals a switch for the **SOCKS4a extension**, which is how that protocol
carries a host name: the impossible address `0.0.0.x` goes in the address field and the
name follows the user id. It is off unless the server implements it, and that is not a
preference — a server without the extension has no way to know what happened and reads
`0.0.0.1` as the destination, connecting somewhere nobody asked for. Silently, which is
why the switch says so.

With it off, the proxy is only ever sent addresses. That costs nothing: the engine took
the address off the `SYN` it diverted and always has one. A destination that is *only* a
name — the upstream DNS server given by name, say — is refused with an explanation rather
than sent as something the server will misread.

The two forms are written to the configuration as `socks4` and `socks4a`, so the file says
which one a server actually gets.

SOCKS4 has no password, with or without the extension, so **the editor shows no password
box when it is selected** — a field that cannot do anything is worse than its absence,
even with a note beside it. The **User ID** it does show is sent for the server's identd
check, which is not authentication; a proxy that wants credentials wants SOCKS5 or HTTPS.
Saving a proxy as SOCKS4 drops any password it had, so the file never carries one that
nothing will send.

### Authenticating to an HTTP CONNECT proxy

Choosing **HTTPS (CONNECT)** adds an authentication choice, because that protocol is the
only one of the four with more than one way to do it:

| Choice | What happens |
| --- | --- |
| **Automatic** | Basic when credentials are set, otherwise whichever scheme the proxy asks for and this build can speak, strongest first. |
| **Basic** | The user name and password, base64 encoded and sent before the proxy asks. |
| **Negotiate** | Kerberos where the proxy supports it, NTLM where it does not. |
| **Kerberos** | Kerberos only, failing rather than falling back. |
| **NTLM** | NTLM only. |

The last three are carried out by Windows through SSPI rather than reimplemented here.
That is worth being deliberate about: the alternative is shipping MD4 and DES to do NTLMv2
by hand and keeping a domain password in `config.toml` to feed them with. **Leave the
credentials empty and the exchange authenticates as the Windows account Goxifier is
running under**, so nothing is stored anywhere; fill them in and that account is used
instead, which is what you want when the proxy expects a different one.

Two things worth knowing. Kerberos needs the proxy's service principal name, built as
`HTTP/<host>` — a proxy configured by address rather than by name has no name to build one
from, so Kerberos cannot apply and **Negotiate** is the setting that copes. And both
NTLM and Negotiate authenticate the *connection*: the CONNECT request goes down the same
socket up to three times, carrying each answer, which is why the request Goxifier sends
says `Proxy-Connection: Keep-Alive` and why a proxy that closes the connection mid-exchange
is reported as exactly that.

**User agent** is a per-proxy string sent on the CONNECT request. It reaches the proxy and
stops there: what follows is an opaque tunnel, usually TLS, so this does **not** change the
user agent your browser or `curl` sends.

Left empty, the request carries a current Firefox one rather than nothing, since a request
with no user agent at all is the one that stands out to a proxy that logs or filters by it:

```
Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:153.0) Gecko/20100101 Firefox/153.0
```

## Profiles

Three profiles ship out of the box, selectable from the toolbar:

| Profile | Behaviour |
| --- | --- |
| **Terminals** | Proxies `cmd.exe`, `powershell.exe`, `pwsh.exe`, Windows Terminal **and everything they launch**. Everything else goes direct. |
| **All Applications** | Proxies everything except loopback and the local network. |
| **Web Browsers** | Proxies `firefox.exe`, `chrome.exe`, `msedge.exe` and `opera.exe`. Chromium browsers do their networking from a child process, but it runs the same executable, so matching on the name covers it. |

![Profiles](docs/ui-profiles.png)

Click the profile on the dashboard, or the amber button naming it on the Rules page, to
open the manager. From there you can switch the active profile, create one, rename it or delete it.
A new profile starts with the same two rules the stock ones open with. Only one profile is
enforced at a time.

Switching profile while the engine is running **restarts it**. Handing it a new
configuration on its own would only change what the rules say about the next connection:
the redirector, the local resolver and the packet filters are all built from the settings
in force at the last start, and the connections already open were let through under the
old profile and would go on using it for as long as their application kept them alive.
The restart rebuilds all of that and gives those connections the same treatment a normal
start gives them, so the profile you picked is the one actually in effect. Creating a
profile makes it the active one and counts as a switch; renaming the active one does not,
since nothing about the routing changed.

### Rules

A rule matches when **all three** of its criteria match, and the first matching rule in the
list wins. Use **Move up** / **Move down** to order them, and the checkbox to disable one
without deleting it.

- **Applications**: semicolon-separated. Wildcards are allowed against the executable
  name or the full path (`firefox.exe`, `C:\Tools\*.exe`). Use `pid:1234` to pin a rule to
  one running process. **Add process...** lists what is running so you can pick by name or
  by PID. Empty matches every application.
- **Also match processes started by these applications**: extends the match to the whole
  descendant tree, which is what makes `curl` launched from PowerShell get proxied. The
  parent chain is verified against process creation times so a recycled PID cannot cause a
  false match.
- **Target hosts**: IP addresses, CIDR subnets (`10.0.0.0/8`) or name wildcards
  (`*.example.com`). Empty matches any host.
- **Target ports**: `80,443,8000-8100`. Empty matches any port.
- **Action**: Proxy (through a named server), Direct or Block.

The **Default** action at the top of the tab is what happens when nothing matches.

## Settings worth knowing

![Settings](docs/ui-settings.png)

**Block UDP from proxied applications** is on by default and matters more than it sounds.
SOCKS and HTTPS proxies cannot relay UDP, so without it a browser would happily carry
traffic over QUIC straight past the tunnel while appearing to be proxied. Blocking those
datagrams makes the application fall back to TCP, which *is* tunnelled. Turn it off only
if a proxied application genuinely needs UDP and you accept that this traffic will not go
through the proxy.

**Never proxy loopback traffic** should stay on; turning it off will generally break the
machine.

Changes to name resolution, IPv6, UDP blocking and the redirector port take effect the
next time the engine starts. Rule and proxy changes apply immediately.

## Exporting the log

The Log page has an export button beside **Clear**. It writes everything currently
retained to `goxifier-log-<date>-<time>.csv` in the configuration folder and opens
Explorer on it, ready to attach to a bug report. The connection fields are separate
columns rather than folded into the message, so the export can be sorted and filtered
somewhere else:

```
time,kind,message,application,pid,target,rule,action,proxy
2026-08-02T20:15:31+02:00,CONN,tunnelled,curl.exe,4321,example.com:443,Command Shells,Proxy,SSH (socks5 127.0.0.1:1080)
```

Timestamps carry the date and the offset they were recorded at, so a log read on another
machine still says when things happened.

## Notification area

Minimising takes the window off the taskbar and leaves Goxifier as an icon in the
notification area, which is where a proxifier belongs once it is running. Click the icon
to bring the window back. Right-click it for the two things worth doing without opening
it:

- **Start proxy** / **Stop proxy**, whichever applies
- **Exit**

The tooltip says whether the engine is running. **Start minimised**, on the Settings page,
sends Goxifier straight there on launch.

## Configuration file

Settings live in `config.toml` beside `goxifier.exe`, so a copied folder carries its
proxies and profiles with it and the file is easy to find and hand edit. Settings →
**Open configuration folder** shows you exactly which file is in use. If that directory
turns out to be read only, which is what happens under `Program Files` with UAC
virtualisation off, Goxifier falls back to `%APPDATA%\Goxifier\config.toml` rather than
failing every save.

The interface rewrites the file whenever a setting changes, so edit it with Goxifier
closed or your change will be overwritten. The `version` key at the top records the
build that wrote the file; nothing reads it yet, and this release makes no attempt to
convert a document written by anything else, because nothing else has been released.

The shipped file is two worked examples of the two proxy kinds:

| Proxy | Type | Address | Used by |
| --- | --- | --- | --- |
| SSH | SOCKS5 | `127.0.0.1:1080` | every stock rule |
| Burp | HTTPS (CONNECT) | `192.168.1.85:8080` | named by **Terminals**, not yet used by a rule |

`127.0.0.1:1080` is where `ssh -D 1080` puts a dynamic forward, which is why the stock
rules point at it. The Burp entry is the worked example of an intercepting proxy on
another machine: the terminals profile names it as its default server, so pointing the
shells at Burp instead of the tunnel is one edit on the Rules page. Neither is expected
to be live; edit them on the Proxies page.

Every stock profile opens with the resolver rule described under [Name
resolution](#name-resolution), then a **Local Network** rule sending `localhost`,
`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `169.254.0.0/16`, `fc00::/7` and
`fe80::/10` direct. Without the second, proxifying costs you your own LAN. Profiles you
create in the interface open with both.

```toml
[[profiles]]
  name = "Terminals"
  default_action = "direct"
  default_proxy_id = "proxy-2"

  [[profiles.rules]]
    name = "System DNS (svchost)"
    enabled = false
    applications = ["svchost.exe"]
    ports = "53"
    action = "proxy"
    proxy_id = "proxy-3"

  [[profiles.rules]]
    name = "Local Network"
    enabled = true
    target_hosts = ["localhost", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "fc00::/7", "fe80::/10"]
    action = "direct"

  [[profiles.rules]]
    name = "Command Shells"
    enabled = true
    applications = ["cmd.exe", "powershell.exe", "pwsh.exe", "WindowsTerminal.exe", "conhost.exe"]
    match_children = true
    action = "proxy"
    proxy_id = "proxy-3"
```

The whole file as a first run writes it is in
[`internal/config/testdata/default.toml`](internal/config/testdata/default.toml), which a
test compares the defaults against so the two cannot drift apart.

## Command line

```
goxifier.exe -console                    run without the window, start the engine immediately
goxifier.exe -profile "Web Browsers"     activate a profile on startup
goxifier.exe -config C:\path\config.toml use a specific configuration file
goxifier.exe -install-windivert          download the driver and exit
```

`-config` takes the file literally: a path ending in `.json` is read as JSON, anything
else as TOML.

## Limitations

These are real, and worth reading before relying on it.

- **UDP is not tunnelled.** Only DNS is, and that by translating it to TCP. Everything
  else is blocked (by default) rather than proxied. Applications that need UDP end to
  end, most games and VoIP among them, will not work through a proxied profile.
- **Name lookups leak unless you switch on the `svchost.exe` rule** described under [Name
  resolution](#name-resolution), because Windows resolves on the application's behalf from
  a different process. The rule is in every profile but ships off, so this is the state
  you are in until you turn it on.
- **The application's `connect()` succeeds before the proxy is contacted.** The local
  redirector completes the TCP handshake first, so a proxy that refuses the connection
  surfaces as a reset shortly afterwards rather than as a connect failure. Proxifier does
  better here because it hooks the socket call itself.
- **All outbound TCP passes through user space while the engine runs.** The driver filter
  cannot select by process, so non-matching traffic is inspected and reinjected untouched.
  Throughput is good but not free.
- **An IPv6 connection that is already open cannot be closed.** Windows has no IPv6
  counterpart to `SetTcpEntry`, so an IPv6 connection that predates the engine keeps
  flowing outside the tunnel until its application closes it. The log reports how many
  were left that way.
- **No proxy chains**, which Proxifier supports.
- **NTLM and Kerberos authenticate the connection, not the request**, so every tunnelled
  connection pays two extra round trips to the proxy for the exchange. On a proxy across
  the room that is nothing; on a distant one it is noticeable.
- Traffic from the Goxifier process itself is never proxied, which is what stops the
  upstream connection looping back into the redirector.

## Layout

```
cmd/goxifier         entry point, elevation, manifest and icon resource
assets               application icon and logo
internal/config      profiles, rules, and the rule matcher
internal/divert      cgo-free WinDivert binding and packet rewriting
internal/engine      interception, rule evaluation, redirector, DNS tunnel
internal/upstream    SOCKS5, SOCKS4/4a and HTTP CONNECT clients
internal/ui          custom-drawn dark interface (Gio)
internal/setup       verified WinDivert download
internal/winsys      process attribution, connection table, elevation
```

## Tests and linting

```powershell
go test ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run ./...
```

Both run in CI on every push. The suite covers rule matching and ordering, packet parsing
and the reversibility of the redirect rewrite, the `WINDIVERT_ADDRESS` memory layout, the
connection-table lookup that attributes a flow to the process that opened it, all three
proxy handshakes against in-process servers, the log's bounded buffer and subscriber
fan-out, extraction of the driver archive, the settings round trip, and the redirector end
to end: a connection is accepted, matched to its flow, tunnelled through a SOCKS5 server
and spliced to a real origin. The parts that need the kernel driver are the only ones not
exercised.

Note that nothing in `cmd/goxifier` can be tested directly. The package links the
elevation manifest, so its test binary would demand administrator rights and refuse to
run; anything that needs coverage belongs in an `internal` package instead.

Linting is configured in `.golangci.yml`: the standard set (errcheck, govet, ineffassign,
staticcheck, unused) plus `bodyclose`, `errorlint`, `misspell`, `unconvert` and `nilerr`.
`noctx` is deliberately off, because it objects to the `net.Listen` and `net.Dial` calls
that are the substance of this program.

## Verified behaviour

Measured against a real SOCKS5 proxy on the LAN, with the stock **Terminals** profile
active. The machine's direct address was a Paris ISP; the proxy exits in Dublin.

| Test | Result |
| --- | --- |
| `curl ipinfo.io` from PowerShell, no proxy flags | exits in Dublin (proxied) |
| Same command spawned via `Win32_Process.Create`, so its parent is `WmiPrvSE.exe` rather than a shell | exits in Paris (direct) |
| `nslookup ipinfo.io 192.0.2.1` (an unroutable TEST-NET address) | answers correctly, proving the query was diverted to the local resolver and tunnelled |
| `svchost.exe` DNS with the rule above switched on | logged as `(System DNS (svchost)/Proxy) DNS query tunnelled` |
| UDP datagram to `8.8.8.8:443` from a proxied shell | logged as `UDP blocked`, not leaked |
| Goxifier's own connection to the proxy | logged as `Goxifier itself/Direct`, so there is no redirection loop |

The two `curl` runs are the load-bearing pair: same binary, same argument, seconds apart,
different exit address purely because of which process launched it.

## Licence notes

WinDivert is by Basil Fierz, distributed under the LGPL v3 / GPL v2. It is **not** bundled
in this repository; the build script and the in-app installer download the official
release and verify its checksum before use.
