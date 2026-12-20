---
kind: rfc
number: 63
title: The model route on the ahto gateway
status: draft
date: 2026-12-16
public: true
summary: "Agents and terminal panes send their model API calls through one route in the ahto gateway process. The route is egress.Passthrough (forward to one fixed upstream, the client's own login passes, the traffic can be teed) plus the agent tap's reader plus a fixed pipeline of checks (token, limits that hold and ask the owner, secret guards that refuse, mask or hold) plus WASM filters on the RFC 0007 wazero runtime through a new on_model trigger with four hooks (request.before, response.head, response.body, stream). The secret guard's never-send list is the one never_share list of RFC 0061 (PR 1732), asked through Shares.Barred. A sandboxed caller gets a per-run token that is its key, checked on every route and swapped for the login only on the gateway side, a path allow-list, a fixed upstream, no redirects, a budget, and never loopback trust (RFC 0061, PR 1731). With no rule and no filter the body streams through unbuffered and unparsed on the agent's path; the existing tap benchmarks gain a direct-call case. Anthropic Messages first; OpenAI and Gemini are later phases of the same route."
---

# The model route on the ahto gateway

PRD 0001 (what ahto is for; no PRD of its own, the owner decision is below). Extends RFC 0022 (egress: the credential proxy, `Passthrough`,
the Gate) and RFC 0007 (functions: a new trigger). Builds on RFC 0045 (the agent tap), RFC 0061 in PR
1732 (the never-share list) and RFC 0061 in PR 1731 (the OS sandbox, "Model route: its authentication").
ADR 0085 records the placement. Status: draft, design only; no code in this PR.

## Asked

Decided 2026-12-16 (owner): the model API traffic of agents and of terminal panes goes through a route
on the existing ahto gateway, not a new service. It reuses the gateway's HTTP serving code, the
`egress.Passthrough` handler and the WASM function runtime, and it must work for any provider.

A terminal app built on ahto already runs a local model gateway for its panes. This RFC ports that
behaviour into ahto so the app, the sandbox and the CLI share one route. Where the old gateway and its
notes disagreed, the code was followed (read 2026-12-16): it does not drop system prompts by itself, it
does not resume a dropped stream, and it retries connect errors for 20 s before answering 503.

## What exists, and what this reuses

| Existing | Where | Used for |
|---|---|---|
| `egress.Passthrough` | `src/egress/passthrough.go` | the forwarder: one fixed https upstream (or http on loopback), the client's own login passes, `Accept-Encoding` dropped so a tee reads plain bytes, dot segments refused. The route is built on it, not beside it |
| `egress.Gate`, `egress.Mux`, per-run token helpers | `src/egress/gate.go`, `egress.go`, `token.go` | the CONNECT gate for other hosts, prefix routing on one listener, the 32-byte token and constant-time compare |
| The agent tap | `src/agenttap` (RFC 0045) | the exchange reader, SSE decoder, usage and cost fields, the ring. It already forwards `/tap/<provider>/...` through `Passthrough` on a loopback listener. The route extends it; it does not copy it |
| WASM functions | `src/function` (RFC 0007) | wazero runtime, manifest, grants, limits, compile cache, one module per function. Filters are functions |
| The never-share list | PR 1732: `p2p.Shares.Barred`, `Barring`, setting `never_share` | the one list of repositories that must not leave the node |
| Loopback serving | `src/internal/loopback` (`Serve`, `Host`) | listeners that stay on loopback |
| The sandbox listener | PR 1731 | the second place the same handler is served, with per-run tokens |
| Settings | `cli/settings.go`, `.env.example` | where the route's switches live |

Duplicates and overlaps found while writing this (resolved here, not copied):

- Two reverse-proxy cores: `egress.Handler` (credential injection) and `egress.Passthrough` (client
  login). RFC 0045 already asked for one shared `ReverseProxy` setup. The route adds no third.
- Two tees: the tap's `recorder`/`exchange` and the "tee" the first chunk of RFC 0022 left for
  `Passthrough`. The route uses the tap's.
- Two listeners that serve model routes: the tap's loopback listener and the sandbox listener of PR 1731.
  One `modelroute.Handler`, mounted on both.
- Two never-send stores: the old gateway's list and `never_share`. Only `never_share` is kept.
- RFC 0061 exists twice in open PRs (1731 and 1732) and ADR 0082 exists on main and in PR 1732 (see "Numbers").
- The tap's `AgentPacket` and the old gateway's per-request row are the same record (status, first
  byte, total time, tokens, stop reason, sizes). The route writes the tap's packet and adds fields only
  for what it decides (verdict, held, filter ids); it keeps no second table.

## Decision

1. One handler, `src/modelroute`, in the gateway process. It wraps `egress.Passthrough` per provider and
   runs the pipeline below around it.
2. Mounted on the tap listener (loopback, for terminal panes and the owner's agents, with a per-pane
   token) and on the sandbox listener (per-run token). Not on the public API mux: RFC 0045 showed that
   the UI server forwards `/api/*`, so a route there could be reached from a public front.
3. Filters are RFC 0007 functions with `trigger: on_model`. The route is a caller of the runtime and
   adds no runtime.
4. The never-send list is `never_share`, asked through `Shares.Barred`.
5. Anthropic Messages is built first. OpenAI Responses and Chat, and Gemini, are later phases that add
   a reader for the request and reply shape and a header rule; the pipeline and the filter contract do
   not change.
6. Default behaviour is the old gateway's: nothing is rewritten. Everything that acts is opt-in and
   approved by the owner.

## The route

```mermaid
sequenceDiagram
  participant A as agent or pane
  participant R as model route (gateway)
  participant F as WASM filters (on_model)
  participant U as model API
  A->>R: POST /model/anthropic/v1/messages (token, own or none)
  R->>R: token, path, size, host checks
  R->>R: limit hold (may ask the owner)
  R->>R: secret guard (refuse, hold, mask)
  R->>R: declarative changes
  R->>F: request.before (only if a rule names a filter)
  R->>R: guards and hard rules again
  R->>U: forward with the login (Passthrough)
  U-->>R: head
  R->>F: response.head (only if named)
  U-->>R: body or SSE
  R->>F: response.body or stream (only if named)
  R-->>A: bytes as they come
```

### Paths and callers

`/model/<provider>/<upstream path>`; `anthropic` first, `openai` and `gemini` later, each a fixed upstream
host in settings or in code, never taken from the request. The existing `/tap/<provider>/` paths keep
working and are served by the same handler with the pipeline off (a pane that has not turned the route
on sees today's tap).

Two caller kinds, one check:

- A terminal pane or an agent the person started: a per-pane token in the path or the key, minted by the
  gateway when the pane starts and carried in the base URL the pane is given. The login stays the
  client's own and passes through, as in RFC 0045 (`Passthrough` forwards it). The route sees no
  credential it stores.
- A sandboxed run (RFC 0061, PR 1731): the program starts with no login. Its key is a per-run token;
  the gateway swaps in the caller's login on its own side (the `egress.Route` credential path of RFC
  0022, reused for the swap) and the login never enters the run.

### Hard requirements from the sandbox RFC (PR 1731)

| Requirement | How the route meets it | Proof planned |
|---|---|---|
| A per-run token that is the program's key, checked on every route | the token is checked in the first step of every request, before the path is read; the model, MCP and CONNECT routes of the sandbox listener share one check (`egress.tokenOK`, constant time) | a missing, wrong or another run's token is refused (403) with no upstream connection, on each of the three routes |
| Swapped for the login only on the gateway side | the upstream request is built from the run's login by the gateway; the client's `Authorization`, `x-api-key`, `Proxy-Authorization` and cookies are removed first (the removal list of RFC 0022) | a fake upstream sees the login and none of the client's headers |
| Path allow-list | per provider a list of message paths (Anthropic: `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models` and `/v1/models/{id}`; out of scope and refused: batches, files and every other path); any other path 403. Percent-encoded dots and slashes are refused as in the Route's prefix check | table test of allowed, refused, encoded and doubled paths |
| Fixed upstream host | set in settings per provider; a request cannot name a host, absolute-URL targets are refused | a request with an absolute target or a `Host` of another name never reaches another host |
| Client auth headers removed | as above, for sandboxed callers; for panes the client's own login passes on purpose | both cases tested |
| No redirect to another host | the transport does not follow redirects; a 3xx is returned to the caller as is, and the route never re-sends the login to a `Location` | a fake upstream redirects to a second host that records nothing |
| A per-run token and request budget | a counter per token: requests and tokens (from `usage`); a request past either is refused with a 429 in the provider's error shape and the run's event says so | test at, below and above the budget |
| Never local or loopback trust for a sandboxed caller | the sandbox listener serves no request without the token, whatever the peer address; the loopback exemptions of the gateway API (RFC 0061, PR 1732 "the owner on loopback") do not apply to this route | a loopback peer without the token is refused |

A pane's token is a convenience for the owner's own tools on their own machine; it is not an
authorization boundary against other local users, and the route says so in `docs/security.md` when built.

## The pipeline

Stage order for each `POST` to the provider's messages path (other paths pass unchanged, with only the
path, host and token checks). When no rule, limit, guard or filter applies, nothing below the first line
runs and nothing is added to the request's time.

1. Token, path, host and size checks (64 MB body cap; CONNECT, upgrades and bad framing refused).
2. Limit hold.
3. Secret guard: refuse, mask or hold.
4. Declarative changes.
5. WASM `request.before` filters.
6. Hard rules and the guard run again on the result (a filter cannot undo them).
7. Forward.
8. `response.head` filters, then `response.body` or `stream` filters.

### Limit holds

Six limits, each with warn and hold: cost per task, per pane per day, all panes per day, agents per
folder, agents per pane, subagents per task. All off by default. At a hold the owner is asked through the
existing approval path of the app that started the pane (the route emits a `hold` event with the reason
and three answers: continue once, raise to a suggested value, stop). Stop, no answer in 120 s, the agent
gone or no asker mean not sent (a refusal): the caller gets a 403 `permission_error` in the provider's error shape
with the reason. A held request never blocks other callers (one goroutine per request). Cost uses the
tap's usage fields and a price table by longest model-name prefix (see "Measurement"); an unpriced model shows tokens and
the total reads "at least". Limits live in a limits file beside the prices file (`models.limits`), global, per layout or per pane
type, the stricter winning; warn is at most hold and a cost limit is at most $100,000.

### Secret guard

Detectors (provider key shapes, JWTs, private-key blocks, high-entropy strings) plus the never-share list.
The scan has a 400 ms budget; past it the request is "not scanned" and asks.

- The never-share list is the one list of RFC 0061 (PR 1732). The route holds a `*p2p.Shares` and calls
  `Barred(repoKey)`. Content is tied to a repository by two rules, both needing no list of their own:
  the caller's own repository (the run row's, or the pane's working folder resolved to its identity key
  through the crawl catalog) and absolute paths named in tool calls and tool results, resolved to the
  longest catalog root. `Barring()` is checked first, so a node with no list pays one atomic load.
- Secret values are the guard's detectors, not the list. Whether an owner may also name literal values
  that must never be sent, and where they would live, is owner question 3.
- A value counts as new only if no earlier request of the same caller carried it, so a long session is
  not asked again about the same value.
- Verdicts, strictest wins, by destination if the guard names one: refuse (nothing is sent; the caller
  sees the reason, never the value), mask (patch the body, scan again, refuse if anything new is left),
  hold (ask: send, send masked, do not send; 120 s).
- It reads the request body only, and only when `Barring()` is true or a guard is on, so the no-guard
  path does not read the body.

### Declarative changes

Only on the messages path, only when an approved rule matches the model, provider, type or agent. Set,
remove, append, prepend and replace (plain or linear-time regex) on the model name, a parameter, the
system text, tools and messages. Rules run in file order, all or nothing. Limits: 1 to 32 changes per
rule, 1000 patch edits, text over 4 MB is not searched. Hard rules: a message with signed or redacted
thinking is frozen; removing a tool the conversation already called needs `force`; a tool result without
its call, an empty text block, no messages, an unknown role or a request ending on the model's turn is
refused; a change may not alter `stream`; cache marks are never edited, and each edit is flagged "breaks
the prompt cache" when it touches the cached prefix (Anthropic: tools, then system, then messages up to the last
mark; OpenAI: everything except a message added at the end). A changed model, `tool_choice` or thinking
setting also counts as touching the cache. A body that is not UTF-8, not JSON or not the
provider's shape passes unchanged. A rule that fails or times out (250 ms) sends the original bytes
(fail open). Nothing is dropped or swapped on its own: no rule, no change.

### Filters (WASM, trigger `on_model`)

Filters are functions of RFC 0007 with a new trigger. The proto enum gains `TRIGGER_MODEL = 6`, the
manifest `trigger: on_model`, and a manifest block names what the filter may do:

```yaml
name: trim-tool-output
trigger: on_model
model:
  hooks: [request.before]          # request.before, response.head, response.body, stream
  reads: [system, tools, messages] # what the filter may see; credentials and masked values never
  changes: [messages]              # what a modify verdict may patch
  verdicts: [continue, modify, refuse]
  reroutes: []                     # names only, at most 8
limits: {memory: 64MiB, deadline_per_batch: 250ms}
```

The host calls the module with one request per call (the batch layout of RFC 0007 with one row; Arrow is
not used on this trigger, the neutral request shape is encoded with the existing guest codec) and gets one
verdict back. Same sandbox as every function: no network, no files, fixed clock, seeded random, memory
limit and deadline (the runtime has no instruction counting, so the bound is the deadline and memory;
the old gateway's "fuel" limits become deadlines).

| Hook | Sees | Verdicts | Limits |
|---|---|---|---|
| `request.before` | the declared `reads` of the neutral request shape (Anthropic Messages, OpenAI Responses and Chat read into one shape) | continue; modify (a patch within `changes`, plus header edits limited to `anthropic-beta`, `anthropic-version` and non-credential `x-` headers, at most 16 edits of 1024 characters); refuse (403); hold; reroute (to a named, approved target) | 250 ms, 8 MB in, 1 MB out; memory 32 or 64 MB |
| `response.head` | status and headers | continue; header change; refuse (502); retry (the same bytes after max(delay, `retry-after`), at most 10 s, at most twice, optionally to an approved fallback; never after a body byte left) | 50 ms, 64 KB out; memory 16 MB |
| `response.body` | a non-streamed, uncompressed body up to 8 MB | continue; replace whole text blocks or tool-call input; refuse | 250 ms, 1 MB out; memory 64 MB |
| `stream` | text in pieces, each tool call whole | continue; replace text, drop a piece, replace tool input; refuse (an error event, then the stream ends); hold only at a whole tool call | 20 ms per batch, one total deadline per stream; 256 KB in and out; memory 16 MB |

- A filter sees only its declared `reads`; credentials and masked values are never shown.
- Thinking, pings and start and end events pass untouched. Compressed streams are not filtered.
- After the filters the hard rules and the guard run again, so a filter cannot undo a refusal.
- Failure policy per workflow: `stop` (the default, fail closed) or `pass` (amber). Guards and filters
  fail closed; declarative changes fail open (an inconsistency of the existing gateway; see "Changes from the existing gateway"; owner question 4).
- Reroute: names only, resolved by the gateway. A target must be approved and reachable. A pane may also choose its upstream from the approved targets: Anthropic, a local server (an Anthropic-compatible local endpoint with a placeholder token) or an approved tunnel. All credential
  headers are dropped on a reroute to another provider and a placeholder bearer is sent; guards run again
  with everything counted as new; a non-Anthropic pane cannot reroute to Anthropic.
- One module per function, a fresh instance per request, head and body call, as RFC 0007 decided
  (nothing a call leaves behind is seen by the next). The `stream` hook is the one departure: one
  instance lives for one stream, so it can keep state across batches, and it is dropped when the stream
  ends. Its fixed cost (about 1.4 ms to instantiate, measured in RFC 0007) is paid once per stream, and
  only when a `stream` filter is named.
- `on_model` runs are never cached: the answer depends on a live request, so the cache key of RFC 0007
  does not apply and `Run` skips it for this trigger.

### Dry run

`ahto model dry-run <rule-set> --last 50` replays the last 50 kept requests (the tap ring, with bodies
on) through guards, changes and request filters with values masked first, and prints the verdicts and
patches. It sends nothing. There is no dry run for response filters.

### Approval of filter sets

Nothing acts until the owner approves exactly that set. A set is the rules plus, for each filter, its
function version (the sha256 of the module, RFC 0007) and its manifest grant (hooks, reads, changes,
verdicts, reroutes). The rules are in settings (`models.workflows`); the approved hashes are kept in the gateway's own state, not in settings (
`models.approved`); the route loads a set only if its hash equals the approved one. A changed file or
module asks again: an acting filter (one that may modify, refuse, hold or reroute) stays off until the
owner approves it; a read-only filter also asks again when its module changes (the hardening requirements). Approving is a settings change by the owner
through the existing owner-only path; it reaches the owner as an ask in the app that started the pane.
Filters load only from the owner's own functions folder (RFC 0007). An acting filter needs a fresh sign-in (step-up, as the terminal app already asks), see the hardening requirements.

### Reroute

A reroute names a target defined in the gateway's own state (`models.targets`, at most 8): a local model
server on loopback or an approved tunnel. A route to a peer's gateway is not built and is not a target. The route resolves the name; the request never names a host. The
route does not store keys for other providers: a reroute carries no credential beyond the target's own
placeholder, which is why a reroute to another hosted provider is a later phase.

## Provider support and phases

| Phase | Adds | Not in it |
|---|---|---|
| 1 | Anthropic Messages: path allow-list, token, passthrough with the tap's tee, retry on connect, upstream state, measurement | guards, limits, filters |
| 2 | Limit holds, secret guard (after PR 1732 merges), declarative changes, dry run | filters |
| 3 | `on_model` trigger: request.before and response.head | body and stream |
| 4 | response.body and stream, reroute, approval of sets | |
| 5 | OpenAI (Responses and Chat): the neutral shape already reads both; a path list, a header rule (`Authorization: Bearer`) and a stream decoder (the tap has one) | |
| 6 | Gemini: its own request and reply shape and decoder | |

Streaming and non-streaming both pass. Compressed responses pass unchanged and are decoded only for
display, within size and ratio bounds. Not handled in any phase: WebSocket and CONNECT on this route
(refused; the Gate carries CONNECT).

## Connection drops and resume

- Connect: 15 s timeout per resolved address. Only brief-offline errors are retried (address not
  available, network or host unreachable, network down, DNS failure) with a backoff from 250 ms doubling
  to 4 s, for at most 20 s. After that the caller gets 503 in the provider's error shape with a retry
  header. Any other connect error fails at once. A send failure or an upstream that closes with no answer
  is 502.
- Silence: 600 s with no upstream byte gives 504 when nothing has started; if it had started, the stream
  is cut and the row marked failed. The caller's hang-up closes the upstream within about 200 ms.
- No SSE resume or replay and no mid-stream retry: a stream cut after bytes reached the caller stays
  broken. The caller's own retries recover (the panes set the agent's retry count to 15).
- A connection pool for the upstream (the old gateway had none, so each request paid a TLS handshake) is
  free here: `Passthrough` uses one transport. It is a gain, and the benchmark below shows it.
- Upstream state: down on a connect failure past the window or when a turn ends on an API error with no
  answer since; up on any response below 500 other than 429; probed every 60 s while down and 15 s after
  a network change. A 429's reset is kept per caller.
- Resume after an API error is a pane behaviour, not a route behaviour. The route exposes the upstream
  state and the error class of each exchange (the tap's packet) and the pane's app decides: it gives up on
  billing errors, an account on hold or model not found; waits 1, 2, 4, 8, then 15 minutes on
  overloaded, the reset on a rate limit, the upstream's return on a server error; at most 6 per hour per
  pane and 6 h longest wait; never typed during a permission prompt or after a person has typed. It
  belongs to the app and is listed here only because it reads the route's state.
- Local limits: 300 s idle connections, 64 concurrent (the 65th gets 503), 413 above 64 MB.

## Hot path

The hot paths this design touches are the forward of every model request and the byte copy of every
reply. The rule (owner, 2026-12-12): near zero copy, nothing added without a reason.

- No filter, no rule, no limit, no guard: the request body is not read. The route checks the token, the
  path and the size from the headers (`Content-Length`), then hands the request to `Passthrough`, which
  streams it with `httputil.ReverseProxy` and `FlushInterval: -1`. The reply streams back chunk by chunk.
  The tap's tee reads the bytes after they were passed on, off the caller's path (RFC 0045). One
  switch per stage is one atomic load.
- Buffering happens only when a stage asks for the body: a guard or limit that needs the request reads it
  once, up to 4 MB, into the tap's pooled buffer and gives the same bytes back to the forward
  (`readRequest` already does so with no second copy); a `response.body` filter buffers a reply up to
  8 MB; a `stream` filter reads events in place, a whole tool call at a time.
- A request filter's input is encoded once from the bytes in hand; a `modify` verdict is applied as a
  patch on those bytes (key order kept), not as decode and re-encode of the whole body.
- No new lock, no wall-clock read per chunk (the clock is read once per exchange and once for the first
  byte), no per-request goroutine on the no-filter path.
- Copies left on the hot path, each with its reason: the kernel copy of the socket; the tap's body copy
  into its pooled buffer (up to 4 MB, only when a reading stage is on, so the forward and the reader see
  one copy); the stream filter's batch encode (only when a stream filter is named).

Benchmark plan, using the existing benches and no parallel harness: `BenchmarkPassthrough` and
`BenchmarkTap` in `src/agenttap/tap_test.go` (`benchExchange`) get a `direct` case that calls the same
loopback upstream without the route, and a `route` case for the new handler with no stage on, one with a
guard on and one with a request filter on. Reported against main and against direct: ns/op, B/op,
allocs/op, request and last-byte p99, throughput, the pprof heap (`inuse_space`, `alloc_space`) and CPU
top entries, goroutine count and RSS, and a `-race` soak under which goroutines return to baseline and the
heap is flat after GC. Target: the no-filter route within the tap's measured overhead over direct (RFC
0045: about 11 microseconds at p99 on loopback, with equal allocations) and no added allocation per
exchange over `BenchmarkPassthrough`. A function benchmark on a no-op `on_model` module reports the
per-request cost of a filter, separately.

## Security

Threat table note: the approval, limit and target controls bind confined agents (sandboxed or
`run_as`); against an unsandboxed agent running as the owner's user they are advisory (see the hardening
requirements).

- The route is not an open proxy: fixed upstream per provider, a path allow-list, no absolute targets.
- A pane's own login passes to the fixed upstream only and is shown masked, never stored (RFC 0045).
- Captured traffic is customer data: in memory, on the machine, in no log or metric label.
- Filters run with no network, no files and no credentials; a filter never sees a credential header.
- The route is served only on loopback listeners that the gateway opens; with a public or remote-allowed
  gateway the tap listener is not started (RFC 0045), and the sandbox listener serves only tokens.
- Redirects are never followed, so a login cannot be sent to another host.

## Behaviour the tests must cover

- Pass-through: byte-exact streams; a caller's cancel closes the upstream within about 200 ms; each
  compression kind passes unchanged and decodes for display with bounds; a 429's headers are kept; an
  SSE error event marks the exchange failed.
- Local safety: wrong token or host gives 403 with no upstream connection; CONNECT, upgrade, absolute
  targets, `//` paths, content-length with chunked, HTTP/1.0 and odd codings are refused; a self-signed
  upstream is refused before any request byte; no credential in any packet at any depth.
- Failures: a brief offline moment is retried inside 20 s and then 503 with a retry header; 50 concurrent
  requests leave no connection or goroutine behind.
- Changes, guards, limit holds, filters, dry run, prices: no rule means identical bytes; fail-open and fail-closed as above; hostile filters fail closed under
  `stop` and change nothing under `pass`; every verdict per hook; retry limits; stream state kept across
  batches; every reroute rule; the dry run sends nothing; a no-op stream filter over 2,000 events stays inside its
  time budget.

## Measurement

The route writes the tap's packet and adds no second row or table. Fields:

- Tokens come from `usage`; on a stream the usage fields of the events are merged. Cache read is
  `cache_read_input_tokens` plus `cached_input_tokens`; cache write is `cache_creation_input_tokens`;
  total in is input plus cache read plus cache write.
- Cost is dollars per million tokens, matched by the longest model-name prefix, cache read and the
  5-minute cache write as their own columns, and long-prompt rates past a threshold where a model has
  them. Fast, batch and regional multipliers are not applied. An owner prices file beside the limits file
  overrides the built-in table; when the agent's own record has a cost, that wins. An unpriced model shows
  tokens and the total reads "at least". Measurement off shows "not measured", never 0. No hit rate or
  savings figure is computed.
- The tap's packet is checked in phase 1 for what the old per-request row had: status, time to first byte,
  total time, stop reason, event count, request and response bytes, and the timing split (TCP, TLS, send,
  wait) and how many request parts were new. Any field the packet lacks is added to the packet, once.

## Changes from the existing gateway

The route keeps the existing gateway's behaviour except where a review required otherwise or where it is
new. Each is a change, not an accident:

| Change | Existing gateway | This route | Why |
|---|---|---|---|
| Guards, `never_share` and filters named as controls fail closed on every error, panic and timeout | rewrites failed open (the original bytes, after 250 ms plus 100 ms grace) | closed for controls; only declarative changes may fail open, if the owner keeps that split (question 4) | a control that fails open is no control (review) |
| Compressed request bodies | never changed or guarded | refused, or decoded within size and ratio bounds before scanning | a guard must not read compressed bytes as plain |
| Bodies over the scan cap | passed | held or refused when any guard or `never_share` is on | padding past the cap hid a secret |
| Bad token or Host | 403 | 403 with no upstream connection (CONNECT and upgrade 501, bad framing 400, a send failure 502 with no retry header) | unchanged |
| Path allow-list | other paths passed unchanged | only the provider's message paths; any other path 403 | a sandboxed caller must not use the route as a general proxy |
| Per-run token and budget | one pane token | a token table, a budget (requests and tokens, 429), revocation at run end, a reservation at the start | sandbox requirement |
| Sandbox login swap | the client's login passed | for a sandboxed caller the client's credential headers are stripped and the gateway sets the login | sandbox requirement |
| Redirects | not specified | never followed | a login must not go to another host |
| Paths | one route | `/model/<provider>/...` with the pipeline on; `/tap/<provider>/...` pipeline off, and closed once the route is on for a caller | no way around the guard |
| Filters | process pool with fuel | one wazero instance per call, one per stream, never cached, a context deadline, capped instances and memory | RFC 0007 runtime |
| Upstream connection | a full TLS handshake per request | a pooled transport (`Passthrough`) | speed |
| Never-send list | its own list | the one `never_share` list, matched by repository association (the caller's repository and absolute paths in tool calls), not by content | one list (PR 1732) |
| Per-request rows, limits and prices | its own copies | the tap's packet, cost and price table; the terminal app drops its copy once the route lands | one implementation |

## Hardening requirements (review round, 2026-12-16)

These are requirements of the design, each with a test in the phase that builds it.

### Where approvals and limits live (never editable by the agent)

Settings files are editable by any program running as the owner's user, including an agent. So:

- Approvals of filter sets and module hashes, raised limits, a guard turned off and new reroute targets
  are accepted only as a record signed with the owner's credential through the owner-only path, and
  are kept in the gateway's own state, not in settings. A direct file edit can only tighten (a lower
  limit, a guard turned on, a target removed); a loosening edit in a file is ignored and reported.
- A fresh sign-in (step-up) is required for approving an acting filter, adding a target and any
  loosening. The terminal app already asks for it for acting filters. Read-only filters need the owner's
  approval but no step-up.
- Any change of a module hash needs approval, read-only filters included. Filter logs and notices are
  captured traffic: in memory, owner-only, never in synced function logs.
- Who may loosen, on a machine with identity off (the default desktop). There the owner-only path is
  loopback plus the write token, a file the agents' user can read, and the state file is writable by
  that same user, so neither can be the proof. The narrow rule:
  - (a) A loosening record (an approval, a raised limit, a guard turned off, a new target) is valid
    only when signed by a key that needs the person present: the terminal app's Secure Enclave key, or
    the device key of RFC 0059 under biometrics. The public key is pinned where the agents' user cannot
    write it (see the pin below). The write token alone can only tighten.
  - (b) The route verifies that signature every time it loads a record. Trust comes from the signature,
    not from the record sitting in the state file, so a hand-edited state file loosens nothing.
  - (c) Where no such key exists (headless Linux with identity off), loosening needs identity on, or is
    refused with a clear message. Tightening stays open to the write token everywhere.
  - The pin. The state file is writable by the agents' user, so the pin cannot live there: an agent could
    swap in its own key. It lives in a place that user cannot write: on macOS a Keychain item with
    user-presence access control; on Linux a file owned by root or by the gateway's own user, outside
    the run user's reach (`agents.run_as`, ADR 0080). Any re-pin needs a signature from the currently
    pinned key. A missing or changed pin means tighten-only for every record, plus an alert to the owner.
    The first pinning happens only in the terminal app, with the person present, never by RPC with the
    write token.
  - Cross-check. The terminal app keeps its own copy of the pinned public key, in its app container or
    keychain, and compares it with the gateway's pin on every connect. A mismatch, or a pin that
    reappears as a new first run, raises an owner alert and marks loosened records untrusted.
  - Who this binds. An unsandboxed pane agent running as the owner's user can rewrite the whole state,
    so the person-present rule binds only confined agents: sandboxed runs under RFC 0061 (whose Write
    never includes the data folder) and `run_as` users. For anyone else it is advisory; such an agent
    already holds the owner's rights, so the route grants it nothing new. To make the controls bind pane
    agents, run those panes sandboxed or `run_as`. `docs/security.md` says the same when the route is
    built.
  - Test: an agent process holding the write token cannot approve a filter, raise a limit or add a
    target, either by RPC or by editing the state file; the same edits signed by the pinned key work;
    a record signed by another key, or with a changed byte, is ignored and reported. Two more cases: a
    swapped pin (the pin location edited, or a re-pin signed by another key) is refused and the gateway
    stays tighten-only with an alert; a missing pin leaves the gateway tighten-only with an alert, and
    a first pin requested over RPC with the write token is refused.
- On a shared gateway, a run uses its own person's login and budget. Logins are per person, sealed, and
  not in settings; a run without its person's login is refused. Budgets are per person as well as per run.
  The tap ring and the dry run are owner or admin only; a person sees only their own runs.

### Tokens

- Not one static token per handler: a token table. A token is minted per run (or per pane), scoped to
  that run and to the model route (a token for the MCP route is another token), carries its budget, and is
  revoked when the run ends (a later request is refused). `egress.tokenOK` stays the constant-time
  compare; the lookup is new and small.
- A token goes in the key header, not in the path. Where a client can only use a base URL (a pane), the
  path form is allowed and the path token is never written to a log, the ring or an error text.
- Test: a revoked, another run's, another route's and a missing token are each refused (403, as the
  existing gateway) with no upstream connection.

### Credentials

- `Passthrough` today strips only `Proxy-Authorization` (`src/egress/passthrough.go`), because a pane's
  own login passes on purpose. For a sandboxed caller the route is a different mode: it strips
  `Authorization`, `x-api-key`, `Cookie` and `Proxy-Authorization` from the client, then sets the login
  from a named store held by the gateway. The login is never in logs, the tap, a filter's input or an
  error (`src/internal/redact` is the one masker). RFC 0022's `Route` credential path is reused for the
  swap, so one place sets an upstream credential. RFC 0061 (PR 1731) says `egress.Route` is not the
  model path; it means the per-run, key-adding proxy is not the pane path, and this mode takes only its
  swap. Test: a fake upstream sees the login and none of the client's four headers; a filter and a log
  capture contain neither.
- A filter's header edits are an allow-list: `anthropic-beta`, `anthropic-version`, and named
  non-credential `x-` headers. `Authorization`, `x-api-key`, `Cookie` and `Proxy-Authorization` are denied
  by name, and so is any header whose name contains `key`, `token`, `secret` or `auth`. Test: each denied
  name in a modify verdict is refused.
- Claude Code with a subscription sign-in is a pane mode: the client's own login passes to the fixed
  upstream, and the profile and sign-in paths that program uses are outside the messages allow-list and
  are not forwarded by the route. Whether the program works with that path list is checked in the phase 1
  smoke test (SSE, tool use and an `anthropic-beta` header, through a real program on a scratch gateway).

### Scanning is fail closed

- The guard scans at most 4 MB and the route takes 64 MB. With any guard or `never_share` on, a body over
  the scan cap is held or refused, never passed.
- A request with `Content-Encoding` is refused, or decoded within size and ratio bounds before it is
  scanned; compressed bytes are never scanned as if plain.
- With any response filter named, the route sends `Accept-Encoding: identity` upstream (or decodes within
  bounds); it never skips the filter.
- A deadline or memory hit in a filter under a guard is a refusal, whatever the failure policy.
- What the guard cannot stop: values in base64, hex, split or reversed; image and PDF blocks; relative
  paths or a command with no path; a file copied out of a barred repository (association is by repository,
  not by content). The guard prevents accidents, not a hostile agent; the sandbox's read policy is the
  boundary.
- A value counts as "seen" only when it went out unmasked under an allow or an explicit send; a hash per
  caller is stored. A refused or masked value stays new.

### Only the pipeline's paths

- The sandbox listener mounts only `/model/`, with the pipeline forced on; `/tap/<provider>/` is never
  served there.
- On the tap listener, `/tap/` runs the same stages whenever any guard or limit applies to that caller,
  and is closed for that caller once the route is on for it.

### Budget and holds

- Reserve at the start of a request (an estimate of the input plus `max_tokens`) and settle on usage.
  Usage arrives at the end of a stream, so a stream cut early keeps its reservation. At most 4 concurrent
  requests per token. Request counts reuse the gateway's rate limits (`protocol.limits`, RFC 0032); only
  the token count is new, because that code has none.
- At most 3 holds per caller in 10 minutes; past that a request is refused without asking. A hold with no
  answer in 120 s is a refusal (403 `permission_error`), as is a stop.

### Filter resources

- The deadline is a context deadline (wazero `WithCloseOnContextDone`, `src/function/function.go`), not
  instruction counting.
- Concurrent filter instances are capped (request and head calls together at most 16, stream instances at
  most 16) and so is their total memory (a ceiling in settings, default 1 GiB); 64 instances of 64 MiB
  would be 4 GiB. A call over the cap follows the failure policy, never queued without bound.
- A fallback retry after `response.head` follows the reroute rules: credentials dropped, guards run again,
  approved targets only.
- A hostile-filter test set runs in every phase that has filters: an infinite loop, a memory blow-up, a
  patch outside `changes`, a credential header edit, an undeclared verdict, non-JSON output and many
  instances at once. Each fails closed under `stop`, changes nothing under `pass`, and releases its memory.

### The metric that decides it

Time to first token against a direct call is the headline number of the benchmark plan, beside ns/op.

2026-12-20: a model built into the operating system (Apple's on-device model first) is planned as one more kind of reroute target, see RFC 0065.

## Not decided here

- The user-interface for holds and approvals belongs to the terminal app; this RFC fixes only the events.
- Signed sharing of filters, keys for other providers and a reroute to a peer's route are not built.

## Open questions for the owner

Settled by the review and now requirements above (not open): step-up for loosening and acting filters;
approvals, limits and targets only through the owner-only path; settings owner-only in version 1; a hold
with no answer is a refusal.

1. The decision says "the gateway's HTTP server". RFC 0045 keeps the tap on its own loopback listener so a
   public front cannot forward it. This RFC serves the route there and on the sandbox listener, in the
   gateway process, not on the main API mux. Is that the intended reading, or should it also be a
   surface on the API mux behind the gateway's sign-in?
2. On a shared gateway, may an admin set limits for other people's panes?
3. May the owner name literal secret values (not repositories) that must never be sent? RFC 0061 in PR
   1732 forbids a second store; the options are a field of the same `never_share` setting, or detectors
   only until that PR lands.
4. Keep the existing split (declarative changes fail open; guards, `never_share` and filters fail
   closed), or make declarative changes fail closed too?

## Proof plan

Each phase carries: the tests above, the benchmark numbers against main and against direct, pprof heap
and CPU tops, a `-race` soak, and a smoke through a real Claude program pointed at a scratch gateway
(`ANTHROPIC_BASE_URL` at the route), with its own data folder and ports. The first phase has no
filter code and must show no change in time to first token.
