---
kind: rfc
number: 22
title: A credential proxy that keeps API keys out of agent processes
status: accepted
date: 2026-11-30
public: false
summary: "Package src/egress runs a Route: a listener on 127.0.0.1 that forwards plain HTTP to one fixed https upstream, drops every auth header the client sent and sets the real one on the way out. The claude and codex drivers in API key mode start one per run, give the CLI the route's URL as its base URL and a placeholder key, and close it when the run ends, so the real key never enters the CLI's environment. The package knows nothing about agents; it is the first piece of the egress path for agents in a microVM."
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

- Any local process can use the route while it is open, since it listens on 127.0.0.1
  without a token of its own. A per-run token in the placeholder, checked by the route,
  would close that.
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

- A codex version older than the one checked may not know `openai_base_url`. It would send
  the placeholder to `api.openai.com` and get 401; the real key still stays out.
- A user `config.toml` that picks another `model_provider` does not use `openai_base_url`,
  so such a run would not reach the route. The driver does not override the provider.
- The live API key run for codex is still to be done with a real key.

## Next chunks

1. A CONNECT proxy with a host allow list for the microVM, so an agent's other traffic
   (package registries, git) leaves through one place that decides what may go out.
2. Refuse loopback, link-local and private addresses at dial time (after DNS), so neither
   the allow list nor a DNS answer can point the proxy at the host or the local network.
3. A vsock forwarder: the VM's guest connects to a vsock port, the host side hands the
   connection to a Route or the CONNECT proxy.
4. Done on 2026-11-30: codex in API key mode through a Route (see "Codex behind the
   Route").

## Status log

- 2026-11-30: opened and built (chunk 1). Package and agent tests pass, the agent test
  fails on the old code, the real CLI was seen going through the route; the live test was
  not run for lack of a key.
- 2026-11-30: codex behind the Route. Unit and package tests pass, the real codex CLI was
  seen sending the real key through the route, subscription mode passed live; the live
  API key test was not run for lack of an OpenAI key.
