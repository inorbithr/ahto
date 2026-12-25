---
kind: rfc
number: 22
title: A credential proxy and a CONNECT gate for agent egress
status: accepted
date: 2026-11-30
public: false
summary: "Package src/egress runs a Route: a listener on 127.0.0.1 that forwards plain HTTP to one fixed https upstream, serves only a client that sends the route's per-run token, drops every auth header the client sent and sets the real one on the way out. The claude and codex drivers in API key mode start one per run, give the CLI the route's URL as its base URL and the run's token as its key, and close it when the run ends, so the real key never enters the CLI's environment. Codex in API key mode is pinned to its built-in OpenAI provider and needs codex-cli 0.167.0 or newer. The package knows nothing about agents; it is the first piece of the egress path for agents in a microVM. The same package runs a Gate: a CONNECT proxy on a loopback address that serves only a client holding its per-run token, opens a tunnel only to a listed host and port, resolves the name itself and dials only a checked public address, so neither the allow list nor a DNS answer can reach loopback, the local network or a cloud metadata address."
---

## Problem

In API key mode the claude driver put `ANTHROPIC_API_KEY` into the CLI's environment
(RFC 0016, "The drivers"). The allow list in "Process" keeps every other secret out, but the
key itself was there for anything the agent runs to read: a tool call, a hook, a shell
command, a crash dump, `/proc/<pid>/environ` on Linux. An agent that is told to print its
environment, or that runs code from the repository it works on, could hand the key on.

The same problem comes back larger once agents run in a microVM: nothing inside the VM
should hold a credential, and every request out of it should pass one place that adds the
credential and decides what may leave.

## Design

### The Route (`src/egress`)

```go
type Route struct {
	Upstream  string            // https base URL; its path is joined in front of the request's
	Header    string            // the header that carries the credential, such as "x-api-key"
	Value     string            // the credential; never logged
	Prefix    string            // when set, the only request path forwarded ("/v1/"); others get 403
	Transport http.RoundTripper // nil: a clone of http.DefaultTransport, closed with the route
}

func Start(ctx context.Context, r Route) (*Server, error)
func (s *Server) URL() string // http://127.0.0.1:<port>
func (s *Server) Close()      // idempotent; also runs when ctx ends
```

- `Start` refuses an upstream that is not `https://host...`, and a route without a header
  or a value.
- It listens on `127.0.0.1:0`, so the port is random and only local processes reach it.
- An `httputil.ReverseProxy` with `Rewrite` sends every request to the upstream host. It
  deletes `Authorization`, `X-Api-Key`, `Proxy-Authorization` and the route's own header
  from the client's request, then sets the route's header to the real value. `Rewrite`
  (unlike `Director`) adds no `X-Forwarded-*` headers.
- `FlushInterval: -1` writes every chunk as it comes, so server-sent events stream.
- A WebSocket handshake passes through: `ReverseProxy` forwards the `Upgrade` request with
  the route's header set, and after the upstream's 101 copies bytes both ways.
- A path with a `.` or `..` segment, or one outside `Prefix`, is refused with 403 before
  anything goes upstream.
- Logs name the method, the path and the error, never a header value. An upstream failure
  answers 502.
- `Close` closes the server (ending requests in flight), waits for `Serve` to return and
  closes the idle connections of the route's own transport. Two goroutines run per route:
  `Serve` and one that waits for the context; both end on `Close`.

The package has no idea what an agent is. Anything that talks HTTP to one API can sit
behind a Route.

### The Gate (`src/egress/gate.go`, `src/egress/public.go`)

A Route covers one API whose credential the host adds. The rest of an agent's traffic
(package registries, git over https, docs) needs a way out that decides where it may go
without reading it. The Gate is that: an HTTP CONNECT proxy that a client uses through
`HTTPS_PROXY`.

```go
type Gate struct {
	Hosts       []string      // "api.example.com", "*.example.com", or an IP listed as is
	Ports       []uint16      // empty: 443 only
	Listen      string        // empty: 127.0.0.1:0; any other value must be loopback
	MaxTunnels  int           // 0: 64; one more is refused with 503
	IdleTimeout time.Duration // 0: 5 minutes with no byte either way
	DialTimeout time.Duration // 0: 10 seconds for the lookup and the dial together
	Resolver    Resolver      // nil: net.DefaultResolver
	Dial        func(ctx context.Context, network, address string) (net.Conn, error) // nil: net.Dialer with a Control check
}

type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

func StartGate(ctx context.Context, g Gate) (*Server, error) // the same Server as a Route
func (s *Server) Token() string    // the per-run secret a client must present; never logged
func (s *Server) ProxyURL() string // http://ahto:<token>@127.0.0.1:<port>, for HTTPS_PROXY
```

`StartGate` refuses a `Listen` that is not a loopback address (`loopback.Addr` from
`src/internal/loopback`, the check every other loopback-only listener uses), so the gate is
never an open proxy on the network. Each start draws a fresh token: 32 bytes from
`crypto/rand`, base64url without padding (43 characters). A client puts `ProxyURL()` in
`HTTPS_PROXY`; curl and Go send its user and password as `Proxy-Authorization: Basic`.

A request goes through these steps, in order. The first one that fails answers and ends it.

| Step | Refused with |
|---|---|
| `Proxy-Authorization` is `Basic` with the gate's token as the password (any user name), compared in constant time (`crypto/subtle`). It comes first, so a client without the token cannot learn the allow list, the ports or the method rule. | 407, `Proxy-Authenticate: Basic realm="ahto"` |
| The method is CONNECT. | 405, `Allow: CONNECT` |
| The request line's target is `host:port` (a `Host` header does not stand in for it). | 400 |
| The port is in `Ports`. | 403, before any lookup |
| The host is listed: an exact name, a name below a `*.` pattern (`*.example.com` matches `api.example.com`, not `example.com` or `badexample.com`), or an IP address listed as is. | 403, before any lookup |
| A tunnel slot is free and the gate is open. | 503 |
| A name resolves (an IP target is not looked up). | 502 |
| At least one address is public unicast (see below). | 403 |
| A public address answers the dial. Addresses are tried in the resolver's order. | 502 |

Then the gate answers `200 Connection established` and splices bytes both ways. The gate
dials the exact address it checked, written as `ip:port`, so nothing resolves the name a
second time between the check and the connect (the DNS rebinding gap). An IPv4-mapped
answer (`::ffff:a.b.c.d`) is judged and dialed as the IPv4 address inside it. A listed IP
target skips the lookup but must still pass the address check: listing `127.0.0.1` does not
open loopback. The default dialer checks the address once more in `net.Dialer.Control`, on
the socket address it is about to connect to.

The splice copies each direction in its own loop with a read and a write deadline of
`IdleTimeout`. A read that times out while the other direction moved a byte within
`IdleTimeout` goes on, so a long download with a quiet upload is not cut. When one side
ends, the gate half-closes the other side's write, so a reply in flight still arrives; the
tunnel ends when both directions have. Bytes the client sent after the CONNECT line, before
the answer, are forwarded first.

`Close` (and the end of the start context) closes the listener, cancels lookups and dials
in flight, closes both ends of every tunnel and waits for every handler to return. Per
tunnel there are two goroutines: the handler and the second copy loop.

Logs carry the host, the port, the decision (`allow` or `refuse`), the reason and the dialed
address, never the token or a header value. They never carry bytes from the tunnel; the closing line at debug level has byte
counts only.

### Addresses the gate never dials

`refusal` in `src/egress/public.go` names the reason an address is not public unicast, or
says nothing. It uses `net/netip`. It refuses a zoned address, unmaps an IPv4-mapped one,
refuses every range below, and refuses any IPv6 address outside `2000::/3`.

| Range | Why | Source |
|---|---|---|
| `0.0.0.0/8` | this network, holds `0.0.0.0` | RFC 791, RFC 1122 |
| `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` | private use | RFC 1918 |
| `100.64.0.0/10` | shared address space (carrier-grade NAT) | RFC 6598 |
| `127.0.0.0/8` | loopback | RFC 1122 |
| `168.63.129.16/32` | a cloud host's own services, on a public address | Microsoft Azure documentation |
| `169.254.0.0/16` | link-local, holds the cloud metadata address `169.254.169.254` | RFC 3927 |
| `192.0.0.0/24` | IETF protocol assignments | RFC 6890 |
| `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24` | documentation | RFC 5737 |
| `192.88.99.0/24` | deprecated 6to4 relay anycast | RFC 7526 |
| `198.18.0.0/15` | benchmarking | RFC 2544 |
| `224.0.0.0/4` | multicast | RFC 5771 |
| `240.0.0.0/4` | reserved, holds the limited broadcast `255.255.255.255` | RFC 1112, RFC 919 |
| `::/128`, `::1/128` | unspecified, loopback | RFC 4291 |
| `::ffff:0:0/96` | IPv4-mapped: judged by the IPv4 address inside | RFC 4291 |
| `64:ff9b::/96`, `64:ff9b:1::/48` | IPv4/IPv6 translation; can carry a private IPv4 address | RFC 6052, RFC 8215 |
| `100::/64`, `100:0:0:1::/64` | discard-only, dummy prefix | RFC 6666, RFC 9780 |
| `2001::/23` | IETF protocol assignments, holds Teredo `2001::/32` and benchmarking `2001:2::/48` | RFC 2928, RFC 4380, RFC 5180 |
| `2001:db8::/32`, `3fff::/20` | documentation | RFC 3849, RFC 9637 |
| `2002::/16` | 6to4; carries an IPv4 address | RFC 3056 |
| `5f00::/16` | segment routing SIDs | RFC 9602 |
| `fc00::/7` | unique-local | RFC 4193 |
| `fe80::/10` | link-local | RFC 4291 |
| `ff00::/8` | multicast | RFC 4291 |
| outside `2000::/3` | not IPv6 global unicast; holds the deprecated IPv4-compatible `::a.b.c.d` | RFC 4291 |

The list is the IANA IPv4 and IPv6 Special-Purpose Address Registries
(`iana.org/assignments/iana-ipv4-special-registry`, `iana-ipv6-special-registry`, read on
2026-11-30) plus multicast and the one cloud host address above. A few registry entries are marked globally reachable but sit
inside a larger range refused here (`192.0.0.9`, `192.0.0.10`, `2001:1::1` to `2001:1::3`,
`2001:3::/32`, `2001:4:112::/48`, `2001:20::/28`, `2001:30::/28`, and `64:ff9b::/96`); they
are anycast and translation services no allow-listed name should point at, so they are
refused with the range. The AS112 blocks (`192.31.196.0/24`, `192.175.48.0/24`,
`2620:4f:8000::/48`) and AMT (`192.52.193.0/24`) are globally reachable and pass.

### The claude driver (`src/agent/claude.go`)

In API key mode, with a key set and the agent switched on, `Run` starts a Route to
`https://api.anthropic.com` with header `x-api-key` and prefix `/v1/`, and gives the CLI:

- `ANTHROPIC_BASE_URL` = the route's URL,
- `ANTHROPIC_API_KEY` = `ahto-egress-placeholder` (the CLI wants a key to start in
  `--bare` mode; the route replaces it),
- `NO_PROXY` and `no_proxy` with `127.0.0.1` in front of any inherited value, so a
  configured HTTP proxy is not asked to reach a local address.

The route's `Close` is handed to the process runner as the run's cleanup. It runs on every
way a run ends: the process exits, the context ends, or the start fails early (agent
switched off, no key, binary missing, temp dir not created). Subscription mode is unchanged.

### The codex driver (`src/agent/codex.go`)

The same, with a route to `https://api.openai.com`, header `Authorization`, value
`Bearer <key>` and prefix `/v1/`. The CLI gets:

- `-c openai_base_url="<route URL>/v1"` on its command line,
- `CODEX_API_KEY` = `ahto-egress-placeholder`,
- `NO_PROXY` and `no_proxy` with `127.0.0.1` in front, as for claude.

### Shared by both drivers (`src/agent/cli.go`)

- `cliAgentBase.api` is the provider's route without a value; each driver sets it in its
  constructor, and tests point it at a fake upstream.
- `cliAgentBase.keyProxy(ctx, value)` starts the run's route in API key mode (key set,
  agent on) and returns its URL and its `Close`; it returns nothing in other modes.
- `proxyEnv(keyVar)` returns the placeholder under the CLI's key variable and the
  `NO_PROXY` pair.
- `apiKeyPlaceholder` is the one placeholder string.

## Chunk 1 (2026-11-30)

### Asked (2026-11-30)

In API key mode `ANTHROPIC_API_KEY` must not reach the claude process. Build a reusable
credential proxy package that knows nothing about agents, so it can later sit in front of a
microVM; wire it into the claude driver for API key mode only. A CONNECT proxy, a host
allow list and DNS rebinding guards are out of scope for this chunk.

### Found (code read 2026-11-30)

- `src/agent/claude.go` set `ANTHROPIC_API_KEY` to the real key in API key mode, through
  `childEnv` (the allow list from `src/childenv`).
- `src/agent/process.go` `runProcess` already had one cleanup hook (the temp dir), run on
  every exit path; it was the right place to close a per-run resource.
- No reverse proxy or request forwarding code existed in the repository
  (`git grep -n -E 'ReverseProxy|httputil|RoundTrip'` found only a test RoundTripper in
  `src/source/review_test.go`). Nothing to fold in.
- `childenv.Proxy` passes `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` to the child, so a
  user's proxy setting could send the CLI's local request to the proxy.
- Go's `ReverseProxy` already flushes `text/event-stream` and unknown-length responses at
  once; `FlushInterval: -1` makes that true for every response.

### Decided

1. One fixed upstream per Route, no CONNECT. The CLI talks plain HTTP to 127.0.0.1, the
   route speaks TLS upstream. This needs no CA in the client and no TLS interception.
2. Remove every auth header a client may send, not only the one the route sets, so a
   placeholder in `Authorization` cannot reach the upstream alongside the real key.
3. Refuse paths outside a prefix and any dot segment, so the route is not a general
   gateway to the upstream host.
4. One route per run, closed with the run, rather than one long-lived route: no shared
   state, nothing open while no agent runs.
5. The placeholder is a fixed string, not a random one: it carries no secret and the route
   ignores it.
6. The upstream of the claude driver is a field of the driver (`api egress.Route`), so the
   agent test can point it at a fake TLS server.

### Built (2026-11-30)

- `src/egress/egress.go`: `Route`, `Start`, `Server.URL`, `Server.Close`.
- `src/egress/egress_test.go`: tests against `httptest.NewTLSServer`.
- `src/agent/claude.go`: the route in API key mode, the placeholder, the base URL and
  `NO_PROXY`.
- `src/agent/cli.go`, `process.go`, `codex.go`: `start` and `proc` take a `done` func that
  runs when the run ends or its start fails; codex passes nil.
- `src/agent/cli_test.go`: `TestClaudeAPIKeyThroughProxy`, and the existing environment
  tests updated for the placeholder and the base URL.
- `src/agent/live_test.go`: `TestLiveClaudeAPIKey`.

### Proof (2026-11-30)

- `go test -race -count=3 ./src/egress/`: passes.
  - `TestRouteSetsTheRealHeader`: the upstream gets `x-api-key: real-key`, no
    `Authorization`, the joined path and its own host.
  - `TestRouteRefusesOtherPaths`: `/admin`, `/v1/../admin`, `/v1/./x`, `/v2/messages` answer
    403 and never reach the upstream.
  - `TestRouteStreamsEvents`: each event reaches the client before the upstream sends the
    next one.
  - `TestStartRefusesBadRoutes`: http upstream, empty host, no header, no value.
  - `TestCloseStopsTheListener`: a double `Close` and a cancelled context both stop the
    listener, and the goroutine count returns to where it was.
- `TestClaudeAPIKeyThroughProxy` (`src/agent`): a fake CLI checks that no variable holds
  the real key, that `ANTHROPIC_BASE_URL` is `http://127.0.0.1:*` and the key is the
  placeholder, then sends a request through the route with curl. The fake upstream
  receives the real key and the reply reaches the run's result; after the run the route no
  longer answers.
- On the old code (the four driver files reverted, the test kept) the same test fails with
  `fake: exit status 4`: the real key was in the CLI's environment.
- A manual run of the real `claude` CLI 2.1.332 in API key mode, pointed through a route at
  a fake TLS upstream that answered 401, showed the upstream receiving
  `POST /v1/messages` with the real key and no `Authorization`. So the CLI honours
  `ANTHROPIC_BASE_URL` over plain http to 127.0.0.1, and `/v1/` is the right prefix.
- `TestLiveClaudeAPIKey` runs the real CLI against the real API when
  `AHTO_AGENT_LIVE_CLI` names `claude` and `ANTHROPIC_API_KEY` is set. It was not run on
  2026-11-30: no API key was available on the machine that built this.

### Not done

- Any local process could use the route while it was open, since it listened on 127.0.0.1
  without a token of its own. Fixed in "The route's token, and codex pinned to its
  provider" below.
- `Close` ends streams in flight; a run that ends normally has none left.
- The claude upstream is fixed to `https://api.anthropic.com`; a configurable base URL
  (for a gateway in front of the API) is not offered yet.

## Codex behind the Route (2026-11-30)

### Asked (2026-11-30)

Make the codex driver in API key mode work like the claude driver: a route per run, a base
URL on 127.0.0.1 and the placeholder key for the CLI, and the route setting
`Authorization: Bearer <key>` toward `https://api.openai.com` with prefix `/v1/`.
Subscription mode (ChatGPT login) stays as it is. Fold what the two drivers share into one
helper rather than copying it.

### Found (2026-11-30)

- Code read: `src/agent/codex.go` put the real key into `CODEX_API_KEY`. The claude driver
  held the route start, the placeholder constant, the `NO_PROXY` loop and the `api` field
  in its own file, ready to be shared.
- codex-cli 0.167.0 (`codex --version`, the npm package `@openai/codex` with its native
  binary), probed on 2026-11-30 against a logging server on 127.0.0.1:
  - The environment variable `OPENAI_BASE_URL` is ignored. With it set, the CLI still went
    to `wss://api.openai.com/v1/responses` and `https://api.openai.com/v1/responses`.
  - The config key `openai_base_url`, given as `-c openai_base_url="http://127.0.0.1:<port>/v1"`,
    is honoured. The logging server saw `GET /v1/responses` with `Upgrade: websocket` and
    `POST /v1/responses`, each with `Authorization: Bearer <the CODEX_API_KEY value>`.
  - The CLI tries a WebSocket first and falls back to HTTPS when it fails. Every path is
    under `/v1/`.
- Go's `httputil.ReverseProxy` forwards an `Upgrade` request and, after a 101, copies
  bytes both ways, so the route needed no change for the WebSocket path.

### Decided

1. Pass the base URL as a `-c` config override, not an environment variable: it is the
   setting the CLI honours, and it overrides the user's `config.toml` for this run only.
2. The route's value is `Bearer <key>` in `Authorization`. The route already drops the
   client's `Authorization`, so the placeholder never travels upstream.
3. Move the route start, the placeholder, the `NO_PROXY` pair and the `api` field into
   `cliAgentBase` and `cli.go`. Each driver keeps only its upstream, header, key variable and
   the way it hands the URL to its CLI.
4. Leave `src/egress/egress.go` unchanged; add a test that proves the WebSocket path.

### Built (2026-11-30)

- `src/agent/cli.go`: `apiKeyPlaceholder`, `cliAgentBase.api`, `keyProxy`, `proxyEnv`.
- `src/agent/claude.go`: uses them; its own constant, field and route start are gone.
- `src/agent/codex.go`: the route in API key mode, the `-c openai_base_url` argument and the
  placeholder in `CODEX_API_KEY`.
- `src/agent/cli_test.go`: `TestCodexArgsAndEnv` covers both modes,
  `TestCodexAPIKeyThroughProxy`, `TestProxyClosesWhenStartFails`, and `waitClosed` shared
  with `TestClaudeAPIKeyThroughProxy`.
- `src/agent/live_test.go`: `TestLiveClaudeAPIKey` became `TestLiveAPIKey` with a claude
  case (`ANTHROPIC_API_KEY`) and a codex case (`OPENAI_API_KEY`).
- `src/egress/egress_test.go`: `TestRouteUpgradesWebSocket`.

### Proof (2026-11-30)

- `go test -race ./src/agent ./src/egress`: passes.
  - `TestCodexArgsAndEnv`: in API key mode no variable holds the real key,
    `CODEX_API_KEY` is the placeholder, the arguments carry
    `-c openai_base_url="http://127.0.0.1:1/v1"`, and `NO_PROXY` and `no_proxy` start with
    `127.0.0.1` and keep the inherited value. In subscription mode the arguments and
    `NO_PROXY` are as before and neither `OPENAI_API_KEY` nor `CODEX_API_KEY` reaches the
    CLI.
  - `TestCodexAPIKeyThroughProxy`: a fake codex checks its environment and its
    `openai_base_url` argument, then posts to `<base>/responses` with curl. The fake upstream
    receives `POST /v1/responses` with `Bearer real-key`; after the run the route no longer
    answers.
  - `TestProxyClosesWhenStartFails`: both drivers with a missing binary and with a script
    whose interpreter does not exist. Each start fails and the goroutine count returns to
    where it was, so no route stays open.
  - `TestRouteUpgradesWebSocket`: the upstream gets `Bearer real-key` (the client sent a
    placeholder), answers 101, and a line sent after the upgrade comes back.
- A manual run of the real codex-cli 0.167.0 through the driver, with the route pointed at
  a fake TLS upstream: the upstream received `GET /v1/responses` with `Upgrade: websocket`
  and `Authorization: Bearer <the real key>`.
- `AHTO_AGENT_LIVE_CLI=codex go test -run TestLiveCLI ./src/agent` (subscription mode,
  ChatGPT login): passes, the CLI answered "pong".
- `TestLiveAPIKey` was not run for codex on 2026-11-30: no OpenAI API key was available on
  the machine that built this.

### Not done

- A codex version older than the one checked might not know `openai_base_url`, and a user
  `config.toml` that picks another `model_provider` sent the run elsewhere. Both are fixed
  in "The route's token, and codex pinned to its provider" below.
- The live API key run for codex is still to be done with a real key.

## Chunk 2: the Gate (2026-11-30)

### Asked (2026-11-30)

A sandboxed agent run, later inside a microVM, must reach only named hosts. Build a CONNECT
forward proxy in `src/egress` with a host allow list and allowed ports (443 by default),
that refuses loopback, private, link-local and other non-public addresses at dial time,
after its own DNS lookup, so DNS rebinding and a public name that points at `10.x` or
`169.254.169.254` are refused. Local and in process; no VM and no vsock yet.

### Found (code read 2026-11-30)

- `src/egress` (chunk 1) had `Route`, `Start`, `Server` with `URL` and `Close`, and the rule
  that logs never carry a header value. The listen, serve and close-on-context code was
  inside `Start`.
- The only address classification in the repository is `src/internal/loopback`: whether a
  host is this machine, for listeners that must stay on loopback and for the gateway's Host
  and Origin checks. It answers a different question (is this address local, so allow it)
  with `net.ParseIP` and `IsLoopback`, and accepts the name `localhost`. It is not a
  duplicate of a public-address check, and folding them would mix an allow rule with a
  deny rule.
- No CONNECT handling, `Hijack`, `net.Resolver` or custom `net.Dialer` existed in the
  repository (`git grep -n -E 'MethodConnect|Hijack|LookupNetIP|LookupIP|Dialer\{'`).
- `httptest`'s certificate covers `example.com` and `*.example.com`, so a test client can
  verify TLS for `api.example.com` through the gate.

### Decided

1. The gate checks the address and dials that exact `ip:port`, instead of trusting a
   `Control` hook alone. The check happens once, before the dial, with a reason to log;
   `Control` on the default dialer repeats it at the socket.
2. Host and port are checked before any lookup, so a name that is not listed never reaches
   DNS (no lookups as a side channel, no wasted slots).
3. An IP target must be listed as is and is still checked: an allow list entry cannot open
   loopback or the local network.
4. One `Server` type for Route and Gate. `Start` and `StartGate` share `serve` (listen,
   serve, close on context); `Server.stop` closes what each owns (the route's transport,
   the gate's tunnels).
5. A full gate answers 503 at once rather than queueing, so a runaway client cannot hold
   handlers.
6. The globally reachable anycast entries inside refused ranges stay refused: simpler
   ranges, nothing an agent needs.
7. The tests may not name a real public address, so an unexported field (`Gate.refuse`)
   lets them treat TEST-NET-3 (`203.0.113.0/24`) as public. The default check, which
   refuses TEST-NET-3, is tested on its own (`TestRefusal`) and through `control`.
8. A Route reachable through the gate (one listener for both) is left out: CONNECT carries
   TLS the gate cannot read, so it would need a second, plain-HTTP path on the same
   listener. Not needed until the vsock forwarder exists.

### Built (2026-11-30)

- `src/egress/gate.go`: `Gate`, `Resolver`, `StartGate`, the request steps, the splice.
- `src/egress/public.go`: the refused ranges and `refusal`.
- `src/egress/egress.go`: `serve` holds the server lifecycle for both; `Server.own` became
  `Server.stop`.
- `src/egress/gate_test.go`: tests with a fake resolver and a fake network that sends every
  dial to a local `httptest` TLS server and records the address asked for.

### Proof (2026-11-30)

`go test -race -count=3 ./src/egress` passes. The gate tests:

| Test | What it proves |
|---|---|
| `TestGateTunnelsToAllowedHost` | A Go client with the gate as proxy posts to `https://api.example.com` and gets the echo back over verified TLS. The only dial is `203.0.113.10:443`. The log has host, port, decision and address, and not the body or the reply. |
| `TestGateRefusesUnlistedHostsBeforeLookup` | `example.com` (under `*.example.com` only), `badexample.com`, `a.example.net` (with `example.net` exact), `example.org`, `example.com.evil.test`: 403 with zero lookups. |
| `TestGateRefusesNonPublicAddresses` | A listed name resolving to `127.0.0.1`, `::1`, `10.0.0.1`, `192.168.1.1`, `172.16.0.1`, `100.64.0.1`, `169.254.169.254`, `fe80::1`, `fc00::1`, `::ffff:127.0.0.1`, `::ffff:169.254.169.254`, `0.0.0.0`, `::`, multicast, broadcast, benchmarking, documentation, NAT64 and 6to4 addresses: 403, no dial. |
| `TestGateDialsOnlyThePublicAddress` | An answer of `10.0.0.1`, `::ffff:203.0.113.10`, `169.254.169.254` dials only `203.0.113.10:443`. |
| `TestGateRefusesOtherPortsMethodsAndTargets` | Ports 22 and 80: 403. No port, or a path target with a listed `Host` header: 400. No lookups. GET, POST and an absolute-URL proxy GET: 405 with `Allow: CONNECT`. |
| `TestGateIPTargets` | An unlisted IP: 403. A listed public IP: tunnel, no lookup. Listed `127.0.0.1` and `::1`: 403. |
| `TestGateCapsTunnels` | With `MaxTunnels: 1` a second tunnel gets 503; the slot comes back when the first closes. |
| `TestGateIdleTimeoutEndsTunnel` | A tunnel with no traffic ends after `IdleTimeout`. |
| `TestGateCloseEndsTunnels` | `Close` (twice) and a cancelled context end an open tunnel (the client reads EOF), stop the listener, and the goroutine count returns to where it was. |
| `TestGateWithCurl` | The real `curl` with only `HTTPS_PROXY` set reaches the allowed host and gets the echo; an unlisted host fails. Skipped when `curl` is missing. |
| `TestStartGateRefusesBadConfig` | No hosts, `*`, `*.`, a space, `*.*.example.com`, `[::1]`, `example.com:443`. |
| `TestRefusal` | 43 addresses across every range are refused, the zero address too; AS112 addresses pass, also IPv4-mapped. |
| `TestControlChecksTheSocketAddress` | The `Control` hook refuses loopback, link-local, mapped private and unparsable addresses, passes a public one, and a dialer using it does not reach a loopback listener. |

With the address check removed from `open`, `TestGateRefusesNonPublicAddresses`,
`TestGateDialsOnlyThePublicAddress` and `TestGateIPTargets` fail. With the allow list
check removed, `TestGateRefusesUnlistedHostsBeforeLookup` and `TestGateIPTargets` fail.
The chunk 1 route tests pass unchanged. `GOOS=windows go build ./src/egress` builds.

### Not done

- The gate had no client authentication, and `Listen` accepted any address. Both are fixed
  in "The gate's token and a loopback listen" below.
- A Route is not reachable through the gate; an agent gets two URLs (the Route as its API
  base URL, the gate as `HTTPS_PROXY`).
- Plain HTTP proxying (absolute-URL GET) is refused, not forwarded: http-only hosts cannot
  be reached.
- The gate does not look into the tunnel: it cannot check the TLS server name against the
  CONNECT host, or limit paths. A listed host is reachable in full.
- Resolver answers are used in their order; there is no happy-eyeballs race between IPv4
  and IPv6.
- No agent driver uses the gate yet.

## The gate's token and a loopback listen (2026-11-30)

### Asked (2026-11-30)

Close two holes in the Gate before it is used. Any local process could open tunnels
through it, because it had no client authentication; and a non-loopback `Listen` made it
an open proxy on the network. Give each Gate a per-run random token (at least 32 bytes,
URL-safe, from `crypto/rand`), require it as `Proxy-Authorization: Basic` (any user name,
the password compared in constant time), answer 407 with `Proxy-Authenticate` before any
check that reveals the allow list, and refuse a non-loopback `Listen` at `StartGate`. Put
the token generation and the compare in one helper the Route will use too.

### Found (2026-11-30)

- A credential proxy is safe only when it refuses by default a request that carries no
  secret of the client's, and serving such a request takes an explicit opt-in. The gate
  takes that default and has no opt-in: no token, no tunnel.
- RFC 9110 (sections 11.6.2, 11.7.1 and 15.5.8) defines `Proxy-Authorization`,
  `Proxy-Authenticate` and 407; RFC 7617 defines Basic. curl 8.7.1 sends the user and
  password of `HTTPS_PROXY` as `Proxy-Authorization: Basic` on the CONNECT; Go's
  `http.Transport` does the same for a proxy URL with a user.
- Code read: `src/internal/loopback` (`Host`, `Addr`) is the one check behind every
  listener that must stay on loopback (`protocol.listen`, `--pprof-listen`,
  `--otlp-listen`). `serve` in `src/egress/egress.go` is where both the Route and the Gate
  listen, so the check goes there.
- Code read: random secrets elsewhere (`src/identity/service.go`, `invites.go`,
  `src/agent/chat.go`) each call `crypto/rand.Read` inline for their own format; the one
  constant-time compare is in `src/identity/service.go` for one-time codes. None is a
  reusable helper in a package `src/egress` may import, so the egress helper is new and
  small, and nothing was folded.
- `net/http` parses Basic only from `Authorization` (`Request.BasicAuth`). The gate hands
  it the proxy header under that name instead of writing a second parser.

### Decided

1. The token is per Gate start, not configured: nothing outside the process holds it until
   the caller hands `ProxyURL()` to its client.
2. `src/egress/token.go` holds `newToken` and `tokenOK` (empty never matches,
   `subtle.ConstantTimeCompare`), for the Gate now and the Route next.
3. The token check runs before the method check, so every answer a client without the
   token can get is the same 407. That also covers an unlisted host, a bad port and a GET.
4. The loopback check sits in `serve`, so any listener the package opens must be loopback.
   The Route always listens on `127.0.0.1:0` and has no listen option.
5. `Server.URL()` stays free of the secret and may be logged; `ProxyURL()` carries it.

### Built (2026-11-30)

- `src/egress/token.go`: `newToken`, `tokenOK`.
- `src/egress/egress.go`: `Server.token`, `Token()`, `ProxyURL()`; `serve` refuses a
  non-loopback address with `loopback.Addr`.
- `src/egress/gate.go`: `gate.token`, `authorized`, the 407 step first.
- `src/egress/gate_test.go`: every helper sends the token; `TestGateRequiresToken`,
  `TestStartGateRefusesNonLoopbackListen`; `TestGateWithCurl` uses `ProxyURL()` and checks
  407 without the token and with another one.

### Proof (2026-11-30)

`go test -race -count=3 ./src/egress` passes.

| Test | What it proves |
|---|---|
| `TestGateRequiresToken` | Ten wrong `Proxy-Authorization` values (none, an empty password, another gate's token, a prefix, one character more, the token as the user name, `Bearer`, no colon, not base64, broken base64) each get 407 with `Proxy-Authenticate: Basic realm="ahto"` for a listed host, an unlisted host, port 22 and a proxy GET, with zero lookups and zero dials. The token with user `ahto`, an empty user or any other user gets 200. Two gates get different tokens of 43 URL-safe characters. Neither token is in the log. |
| `TestStartGateRefusesNonLoopbackListen` | `0.0.0.0:0`, `:0`, `[::]:0`, `192.0.2.1:0` and `example.com:0` are refused at `StartGate`; `127.0.0.1:0` and `localhost:0` start. |
| `TestGateWithCurl` | The real curl with `HTTPS_PROXY=http://ahto:<token>@127.0.0.1:<port>` reaches the allowed host (CONNECT 200). With `HTTPS_PROXY` holding no user, or another token, curl gets CONNECT 407 and the gate does no lookup. |
| `TestGateTunnelsToAllowedHost` | Also checks that the token is not in the log. |

With `authorized` changed to accept anything, `TestGateRequiresToken` and
`TestGateWithCurl` fail. With the loopback check removed from `serve`,
`TestStartGateRefusesNonLoopbackListen` fails. `GOOS=windows` and `GOOS=linux` builds of
`./src/egress` pass.

## The route's token, and codex pinned to its provider (2026-11-30)

### Asked (2026-11-30)

Close the matching hole in the Route, and two gaps in the codex driver. Any local process
could send requests through a run's route, which adds the real key, because the route
took any client. Give each Route a per-run token from the same helper as the Gate, forward
only a request whose route header carries it (`Bearer <token>` for an `Authorization`
route, the token itself for `x-api-key`), answer anything else with 401, and pass the token
to the CLI as its API key in place of the fixed placeholder. For codex, also pass
`-c model_provider="openai"`, check it against codex-cli 0.167.0 with a `config.toml` that
picks another provider, and refuse API key mode with a clear error on an older codex.

### Found (2026-11-30)

- codex-cli 0.167.0, probed on 2026-11-30 with two logging servers on 127.0.0.1 and a
  temporary `CODEX_HOME` whose `config.toml` sets `model_provider = "other"` with a
  `[model_providers.other]` `base_url` on the second server:
  - With `-c openai_base_url="http://127.0.0.1:<port>/v1"` alone, the run went to the
    other provider: `POST /v1/responses` with that provider's key. The route saw nothing.
  - With `-c model_provider="openai"` added, the run went to the route: `GET` and
    `POST /v1/responses`, each with `Authorization: Bearer <the CODEX_API_KEY value>`.
    The other provider saw nothing.
- Code read: `version` in `src/agent/process.go` already runs `<binary> --version` and
  returns the first line (`codex-cli 0.167.0`); `Check` uses it. It is reused, and the
  result is kept per agent. `golang.org/x/mod/semver` is already a dependency, used by
  `src/upgrade` and `src/deps`, so the compare uses it.
- The route header is the same header the CLI already sends its key in: `x-api-key` for
  claude, `Authorization: Bearer` for codex. So the token needs no new header and no change
  in either CLI.

### Decided

1. `Start` makes a token with `newToken` and checks it with `tokenOK` before anything else
   in the handler. A request without it gets 401 and is never forwarded; the log line has
   the method and path, never a header value.
2. The route still drops every auth header the client sent, so the token never travels
   upstream.
3. `keyProxy` returns a `keyRoute` (URL and token). The drivers put the token in
   `ANTHROPIC_API_KEY` or `CODEX_API_KEY`. `apiKeyPlaceholder` is gone.
4. Codex in API key mode gets `-c model_provider="openai"` before `-c openai_base_url=...`,
   so the user's `config.toml` cannot send the run to another provider.
5. `cliAgentBase.minKey` names the oldest release API key mode was checked with
   (`codexMinKey` = `0.167.0`; claude has none). `keyProxy` checks it before it starts the
   route; an older release, or a version line it cannot read, returns `ErrNotReady` with a
   message that names both versions. `Check` reports the same, so the settings page shows
   it. The version is read once per agent; a CLI that is not found is left to `start`,
   which already reports it.

### Built (2026-11-30)

- `src/egress/egress.go`: `Start` checks the token first and answers 401; package and
  `Route.Header` docs describe the token.
- `src/agent/cli.go`: `keyRoute`, `keyProxy` returns it, `proxyEnv(keyVar, token)`,
  `minKey`, `keyVersion`, `keyVersionOK`, and `Check` uses `keyVersionOK`.
- `src/agent/claude.go`, `src/agent/codex.go`: `env` takes the `keyRoute`; codex `args`
  adds `model_provider`; `codexMinKey`.

### Proof (2026-11-30)

`go test -race -count=1 ./src/egress ./src/agent` passes; `golangci-lint` reports 0 issues.

| Test | What it proves |
|---|---|
| `TestRouteRequiresToken` | For an `x-api-key` route and an `Authorization` route, ten wrong values (none, empty, another token, `Bearer` with another token, a prefix, one character more, the wrong form, lowercase `bearer`, the token in `Proxy-Authorization`, the token in the other header) each get 401, and a real curl without the token gets 401. The upstream sees none of them. The right token gets 200 with one upstream hit. The token is not in the log. |
| `TestClaudeAPIKeyThroughProxy`, `TestCodexAPIKeyThroughProxy` | A fake CLI holds a 43-character key that is not the real one, a request from it without the key (or with another) is refused, and with it the upstream gets the real key. Two runs get two different tokens. The codex fake also requires `model_provider="openai"`. |
| `TestCodexArgsAndEnv` | The API key arguments are `... -c model_provider="openai" -c openai_base_url="http://127.0.0.1:1/v1" -`, and `CODEX_API_KEY` is the run's token. |
| `TestCodexAPIKeyNeedsVersion` | `0.166.0`, `0.9.99`, `dev` and an empty line are refused with `ErrNotReady` naming 0.167.0; the CLI never runs and `Check` is not ready. `0.167.0`, `0.170.1` and `1.0.0` run. `--version` runs once for two runs. Subscription mode is not checked. |

With the token check removed from `Start`, `TestRouteRequiresToken` and both
through-proxy tests fail. With the provider argument removed, `TestCodexArgsAndEnv` and
`TestCodexAPIKeyThroughProxy` fail. With the version check removed from `keyProxy`,
`TestCodexAPIKeyNeedsVersion` fails. With a fixed 43-character key in place of the token,
both through-proxy tests fail. `GOOS=windows` and `GOOS=linux` builds of `./src/egress` and
`./src/agent` pass.

### Not done

- The live API key runs for claude and codex are still to be done with real keys.

## Next chunks

1. Done in chunk 2: a CONNECT proxy with a host allow list (the Gate).
2. Done in chunk 2: loopback, link-local, private and other non-public addresses are
   refused at dial time, after the gate's own lookup.
3. A vsock forwarder: the VM's guest connects to a vsock port, the host side hands the
   connection to a Route or the Gate.
4. Done on 2026-11-30: codex in API key mode through a Route (see "Codex behind the
   Route").
5. Run an agent with `HTTPS_PROXY` set to a Gate, with an allow list from its settings.

## Status log

- 2026-11-30: opened and built (chunk 1). Package and agent tests pass, the agent test
  fails on the old code, the real CLI was seen going through the route; the live test was
  not run for lack of a key.
- 2026-11-30: codex behind the Route. Unit and package tests pass, the real codex CLI was
  seen sending the real key through the route, subscription mode passed live; the live
  API key test was not run for lack of an OpenAI key.
- 2026-11-30: chunk 2, the Gate. Package tests pass with the race detector, a real curl
  went through it with `HTTPS_PROXY`, and the guard tests fail with the guards removed.
- 2026-11-30: the gate's token and a loopback listen. Package tests pass with the race
  detector, a real curl went through with the token in `HTTPS_PROXY` and got 407 without
  it, and the new tests fail with the checks removed.
- 2026-11-30: the route's token, codex pinned to its provider, and the codex version
  check. Package tests pass with the race detector, codex-cli 0.167.0 was seen honouring
  the provider override over a user `config.toml`, and each new test fails with its check
  removed.
- 2026-12-04: issue #796 (found in the review of #793). The rule "https, or http to a
  loopback host" was written three times (egress.UpstreamURL, upgrade, decide). It is now
  one function, `loopback.HTTPSOrLocal`, next to `loopback.Host`, so upgrade and decide do
  not import egress; `egress.UpstreamURL` is gone. Each caller keeps its own wording and
  extra checks (decide still refuses credentials in `parseURL`). One table test covers
  `http://127.0.0.1@evil`, `127.0.0.1.example.test`, an empty host, ftp and `[::1]`. Known
  copies left: `bundle/fetch.go` (own `isLoopback`) and `agent/settings.go` peerURL.
- 2026-12-04: issue #813 (the copies #796 left). `bundle/fetch.go` `checkScheme` and
  `agent/settings.go` `peerURL` now call `loopback.HTTPSOrLocal`; the bundle `isLoopback`
  is gone. Each keeps its own error text and extra checks (peerURL still refuses a path,
  login, query). `agent/dispatch.go` `dialPeer` only picks TLS by scheme after `peerURL`,
  so it needed no change. Found by search and left alone on purpose: `decide` base_url
  (any scheme, loopback host only), `function/service.go` download (https, or http while
  the gateway takes no remote clients, a server-mode flag and not a host rule),
  `agent/settings.go` mcp url and `decide/settings.go` (http or https, any host, config
  shape checks). Tests: bundle fetch refuses plain http to a remote host and a redirect to
  one, peer settings refuse it, and a new `dialPeer` test refuses it before dialling.
- 2026-12-07: `newProxy` (the route and the passthrough share it) sets a `BufferPool`, a
  `sync.Pool` of 32 KB `*[]byte`, so a response no longer allocates httputil's default copy
  buffer. `BenchmarkTap`, `TapInline` and `Passthrough` (count 10): B/op 148 KiB to 116 KiB
  (-21.6%), allocs/op unchanged at 117, sec/op -2.3% geomean. It is the only ReverseProxy in
  `src/`. Test: `TestProxyUsesBufferPool`.
