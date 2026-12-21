---
kind: rfc
number: 32
title: A time and concurrency bound per SQL query, rate limits and idempotency keys
status: accepted
date: 2026-11-30
public: true
summary: "In public mode a client's SQL query runs at most lake.limits.query_time (10s) and at most lake.limits.query_running (4) run at once; one more waits lake.limits.query_wait (2s) for a place, then gets 429. Every protocol surface limits each client with token buckets (protocol.limits: 20 requests and 20 calls a second, bursts of 200, and 1000 calls a second for all clients together), answering 429 with Retry-After or resource_exhausted. A write sent with an Idempotency-Key header runs once: a repeat within 24h gets the first answer, another request under the key 400, a key still running 409."
---

## What was asked

On 2026-11-30 the owner picked, from a list of next steps for the public demo, "a time
limit for each SQL query on the public demo". The list said that there is an overall
memory cap for the database, but nothing stops a single slow or heavy query, that this is
the biggest abuse risk on a public site, and that it is on the "Not done" list of
[study 0007](../studies/0007-demo-server.md). The owner added: "yeah thgis is needed and we
should as well add impodentency keys and on top of that rate limiting to the protocols so
we can limit to something gracious but avoid spams".

So the change has three parts:

1. A bound on each SQL query a client sends to the public demo.
2. Idempotency keys on the protocol surfaces.
3. Generous per-client rate limits on every surface.

## What was found

All of this was read in the code of `main` at 1038629 on 2026-11-30.

- **Query time.** `RunQuery`, the streaming query and the Arrow route take a client's
  timeout through `query.SelectArgs` (`src/query/workbench.go`). The default is 10s and
  the most is 60s (`DefaultSelectTime`, `MaxSelectTime`). Public mode did not change it.
  A function that reads the lake through Arrow (`src/source/function.go`) had no timeout at
  all.
- **Query count.** Nothing limited how many queries run at once. The only engine bound
  is `lake.limits.query_memory` (50% of RAM, `src/lake/settings.go`), DuckDB's memory
  limit for the whole engine. One heavy query can take all of it, and so can four mid-sized
  ones.
- **Rate limits.** `src/protocol` had no rate limit, no 429 and no `Retry-After`. Every
  surface reached its rpc as fast as a client could send.
- **Idempotency.** No surface read an `Idempotency-Key`. A retried write ran twice. MCP
  tools already carry an `idempotent` hint from the proto (`docs/gateway.md`, the MCP
  section), but that tells an agent what is safe to retry. It does not make a retry safe.
- **Who the client is.** The demo runs Cloudflare, then Caddy on the same host, then
  ahto on 127.0.0.1:8080 (`scripts/demo-server.sh`, the Caddyfile). Every request ahto
  sees comes from loopback. The client's address is only in the headers that Cloudflare
  (`CF-Connecting-IP`) and Caddy (`X-Forwarded-For`) add.
- **Where calls meet.** Every surface except the gRPC passthrough calls an rpc through
  one path, `Gateway.invoke` (`src/protocol/invoke.go`). It looks up the rpc, authorizes
  the person and opens the call. One HTTP guard wraps the whole router (`src/protocol/http.go`).
  MQTT carries calls over one connection, with its own loop (`src/protocol/mqtt.go`).

## What was decided, and why

### The query bound lives in the source service, in public mode only

`admitQuery` (`src/source/workbench.go`) starts every query a client sends: `RunQuery`,
the streaming query, the Arrow route and an Arrow function read. In public mode it does
two things:

- It cuts the timeout to `lake.limits.query_time`, whatever the client asks for. A query
  that runs past it ends with 504.
- It takes one of `lake.limits.query_running` places. One more query waits up to
  `query_wait` for a place, then gets 429 `too many queries are running`. A query gives its
  place back when it ends. An Arrow read gives it back when its reader is released.

Off public mode nothing changes: a query keeps the timeout it asks for, and as many run as
the person at the machine starts. Their own laptop is not a public site.

The places matter more than the time. DuckDB limits memory for the engine, not per query,
so four places with 50% of RAM give each running query a fair share. A fifth heavy query
waits instead of pushing the others out of memory.

### Rate limits are token buckets per client, on every surface

`protocol.limits` has three buckets:

| Bucket | Default | Counts |
|---|---|---|
| `requests` | 20 a second, burst 200 | every HTTP request on any surface, in the guard |
| `calls` | 20 a second, burst 200 | every rpc call, in `invoke` and the MQTT loop |
| `global` | 1000 a second, burst 2000 | every rpc call of all clients together |

Two per-client buckets are needed because one request can carry many calls: a JSON-RPC
batch, a GraphQL query with several fields, a WebSocket or an MQTT connection. The
global bucket is the backstop for many addresses at once.

The numbers are generous on purpose, as the owner asked. The demo's web app makes a few
calls per page, and a burst of 200 covers an agent that walks the API. A script that
loops on a call without pause is held to 20 a second.

Each surface refuses in its own way:

- REST, gRPC-Web and other plain HTTP get 429 with `Retry-After`.
- JSON-RPC, GraphQL, WebSocket, MQTT and MCP get `resource_exhausted`, with the wait in
  the message.

The client is the address that connects. When that address is loopback, the client is the
first of `CF-Connecting-IP`, `X-Real-IP` and the last `X-Forwarded-For` hop. The last
hop is the one the proxy on this host added. Earlier hops come from the client, which can
write any of them.

An IPv6 client is its /64, since one host commonly gets the whole /64. A loopback call
with none of those headers is the person at the machine, and it is never limited.

A bucket map that grows past 100,000 clients drops its full buckets first. Those are
clients that have been idle long enough to refill, so nobody is cut short by the drop.

### An idempotency key covers one write by one client and person

A key is read from the `Idempotency-Key` header on REST, JSON-RPC, GraphQL, gRPC and MCP.
On WebSocket it is the `idempotency_key` field of a call frame, and on MQTT the
`Idempotency-Key` user property of the request (the name is matched without case, like the
header). The header of a WebSocket upgrade or an MQTT connection names no key. It is 1 to 255 printable ASCII characters, the same range the IETF draft for the header
allows (draft-ietf-httpapi-idempotency-key-header).

The store keys an entry by client, signed-in person and key, so two clients never see
each other's answers. The entry also keeps a fingerprint: SHA-256 of the full method name
and the request, marshalled deterministically.

| Case | Answer |
|---|---|
| Same key, same request, first call finished | the first answer; `Idempotency-Replayed: true` over REST and gRPC |
| Same key, another request | 400 `this Idempotency-Key was used for another request` |
| Same key while the first call runs | 409 (`aborted`) `a request with this Idempotency-Key is still running` |
| A second call under the key in one request | 400 `an Idempotency-Key covers one call, and this request makes more` |
| The first call failed | nothing kept; the retry runs |

Some calls are never keyed:

- Reads, since running one twice changes nothing.
- Streams, since an answer to replay would be a whole stream.
- The session service, since it signs people in.
- A WebSocket call in a binary format (a frame with `format` and a key is refused with
  `invalid_argument`), since there is no answer to replay.
- A WebSocket or MQTT call without a key in its own frame or property. One header covers a
  whole connection of calls, so the key of the upgrade request is not used.

Entries live `ttl` (24h, as in the IETF draft's examples). Together they use at most
`max_bytes` (64 MiB). An answer larger than a sixteenth of that is not kept, so one huge
answer cannot push out every other key. The oldest entries go first.

```mermaid
flowchart LR
  A[HTTP request] --> B{requests bucket}
  B -- empty --> R1[429 Retry-After]
  B -- ok --> C[surface decodes calls]
  C --> D{calls bucket and global}
  D -- empty --> R2[429 or resource_exhausted]
  D -- ok --> E[authorize]
  E --> F{Idempotency-Key}
  F -- none or read --> G[run the rpc]
  F -- seen, done --> H[replay the answer]
  F -- seen, running --> R3[409]
  F -- new --> G
  G --> I{source query in public mode}
  I --> J[take a place, cut to query_time]
```

## What was built

- `src/lake/settings.go`: `lake.limits.query_time`, `query_running` and `query_wait`,
  with defaults and validation.
- `src/source/workbench.go`: `admitQuery`, `takePlace` and `errBusy`. They are used by
  `RunQuery`, the streaming query (`workbench.go`), the Arrow route (`arrow.go`) and the
  Arrow function read (`function.go`).
- `src/protocol/limit.go`, new: the settings, the per-request visit, the bucket limiter,
  the client key, and the idempotency store with its claim, finish, drop and eviction.
- `src/protocol/http.go`: the guard builds the visit, takes from the requests bucket and
  checks the key's form.
- `src/protocol/invoke.go`: `invoke` takes from the calls and global buckets after the
  lookup, and claims the key after authorization. A replay answers from the store. A
  unary call that ends well finishes the claim, and any other end drops it.
- `src/protocol/mqtt.go`: an MQTT connection keeps the client key of the request that
  opened it, so its publishes count against that client. A publish carries its key in the
  `Idempotency-Key` user property (matched without case).
- `src/protocol/limit.go`, `callVisit`: the one place that builds the visit of a call on a
  connection that carries many (client of the connection, key of the call, key checked
  with the same rule as a header). WebSocket and MQTT both call it.
- `src/protocol/ws.go`: a call frame has the field `idempotency_key`. A key with a
  binary `format` is refused with `invalid_argument` and the call does not run.
- `docs/configuration.md` and `docs/gateway.md`: the settings and how each surface
  refuses.

## Proof

Run on 2026-11-30 with `-race`:

```sh
GOFLAGS='-mod=readonly -tags=duckdb_arrow' go test -race -count=1 \
  ./src/protocol/ ./src/source/ ./src/lake/ ./src/config/... ./src/settings/...
```

All five packages pass, `go vet ./src/...` is clean and `gofmt -l src/` lists nothing.

- `TestPublicQueryBounds` (`src/source/limits_test.go`):
  - With the gate full, RunQuery and the Arrow route answer 429 in public mode and 200 off it.
  - A query that asks for a minute ends at 504 within 10s, against a query_time of 300ms.
  - No place is left taken.
- `TestTakePlaceWaits`: a query waits for a place that comes back, and a client that leaves stops waiting.
- `TestLakeSettings`: the new defaults and validation messages.
- `TestLimitSettings`, `TestClientOf` and `TestLimiter` (`src/protocol/limit_test.go`): the defaults, the validation and how a client is named, including:
  - a mapped IPv4 address;
  - an IPv6 /64 and its zone;
  - a network peer that sends a forged header;
  - the last forwarded hop.
- `TestRequestLimit`:
  - The fourth request of a client with a burst of 3 gets 429 with `Retry-After`.
  - Another client and the person at the machine do not.
  - Two addresses in one /64 share a bucket.
- `TestCallLimit`: the third call over a burst of 2 is refused on REST, JSON-RPC, WebSocket, MQTT and MCP, each in its own way. The global bucket holds a fourth client but not the machine's own calls.
- `TestIdempotencyREST`:
  - A replay returns the same body.
  - Another body under the key gets 400, while another client and the machine may use the same key.
  - A failed call runs again.
  - A read ignores the key.
  - Bad keys get 400, and a 255-character key is fine.
- `TestIdempotencyBatch`: a JSON-RPC batch of two writes under one key runs the first and refuses the second.
- `TestIdempotencyClaim`:
  - A key still running gets `aborted`, and a finished one replays.
  - A WebSocket or MQTT call is keyed by the key of its own frame (2026-12-02).
  - A too-large answer is not kept, and an expired key is free again.
  - 5,000 failed keyed calls do not grow the store's order past twice its live entries.

## Not done

- (Done 2026-12-02, issue 293.) Idempotency for single calls on WebSocket and MQTT. The key
  travels in the call frame (`idempotency_key`) or the MQTT user property `Idempotency-Key`,
  not the connection's header. It uses the same store, key check, size limits, expiry and
  scope (client, person, key) as HTTP; `TestIdempotencyWS` and `TestIdempotencyMQTT` send
  the same keyed write twice and see one effect. The WebSocket test also dials with a key in
  the upgrade request and sees two keyless calls run twice; `TestWebSocketBinary` sees a
  binary format with a key refused; the MQTT test sends the property in lower case.
- The gRPC passthrough is not tested on its own for the calls bucket. It shares the
  `invoke` path that REST tests.
- A client that can reach ahto's loopback port can claim any address through
  `CF-Connecting-IP`. On the demo only Caddy can, since ahto listens on 127.0.0.1. The
  global bucket still bounds all of them together.
- Limits are per process. Two gateways behind one balancer each give a client its full
  rate.

## Update (2026-12-11): the CLI sends keys

When this RFC was built no client sent a key. The `ahto` CLI now does (the owner asked that every write command send one). What was found: the CLI has one gRPC dial
(`gatewayConn`, `protocol.Dial`), and wrote the `Ahto-Write` token by hand in two places
(`callGateway` and the p2p admin call); `src/retry` was used elsewhere but not on calls.
What was decided: one client interceptor pair on that dial (the exported package `src/protocol/clientidem`, which knows nothing of the CLI so the Go SDK can reuse it; the CLI wires it into `gatewayConn`) sends the
write token as before (same rules for when) and, for a unary rpc that
`protocol.KeyedMethod` says the gateway keys (its own `keyed` rule, so no second list of
reads), one `Idempotency-Key` of 128 random bits per call, or the value of
`--idempotency-key` / `AHTO_IDEMPOTENCY_KEY` (checked with the gateway's rule before any
call). It tries a keyed write 3 times, 250 ms and 500 ms apart through `src/retry`, with the
same key, but (security read, 2026-12-11) only when the gateway itself said it did not take the call: `Unavailable`
with a `RetryInfo` detail (`stillReading`, `src/source/flight.go`). A dropped connection or a bare `Unavailable` has an
unknown outcome, and the key store is still in memory, so a retry after a gateway restart could apply the write twice;
there the CLI does not retry, prints that the change may or may not have been applied with the key to run it again
with, and exits non-zero. The wider retry (every `Unavailable`) comes with the stored record (RFC 0049, chunk 2), and
the dropped-connection test then turns back into a retry test. With `--idempotency-key` a command that makes several
keyed writes sends the key as given on the first and the hex SHA-256 of `key/n` on the nth, so the gateway does not
refuse the second as a reused key and a re-run replays each write. Refusals and `Aborted` are final. The gateway keys no
stream, so the CLI sends no key on a stream and does not retry one. A replay (the
`Idempotency-Replayed` header, which the gRPC path already sets) prints
`already applied; showing the first result` on stderr and `"replayed": true` in `-o json`.
Not done: keys kept on disk by the gateway, SDK and web app support, peer-to-peer.
Tests: `cli/idempotency_test.go` (replay through a real gateway, retry after a cut
connection (now: no second attempt, message, exit code), two writes under one key run twice, reads send no key, flag and env, a bad key, token timing, nothing logged) and
`TestKeyedMethod`.

## Continued in RFC 0049 (2026-12-11)

The key store here is in memory and no client sends a key. RFC 0049 stores the record with a crash rule, marks a replay with a reason on every surface, makes a replay free of the call limit and of a journal line (the per-request token is still taken), adds limits per person, and has every client send keys. The CLI chunk adds an Update section to this RFC.

## Update, chunk 2 built (2026-12-11)

The in-memory key store is replaced by a stored record (RFC 0049, chunk 2, ADR 0074). Differences from the text above: keys survive a restart; the scope also holds a keyed hash of the write token when sign-in is off; an answer past `ttl` or too large is no longer forgotten with its key: the key is remembered for `key_ttl` (7 days, `forever` allowed) and a repeat answers `answer_expired` and is never applied again; a call a stopped process left running answers `operation_in_progress` (aborted) for `settle_window` (30 s) after the start, then `operation_outcome_unknown`. `ttl` and `key_ttl` accept `forever`. The 5,000-failed-keys test is now "dropped keys leave no row". Settings: `protocol.limits.idempotency.{ttl,key_ttl,max_bytes,max_keys,max_keys_per_caller,settle_window,path}`. A call that ended with an outcome nobody knows (a deadline, `unavailable`, `internal`) keeps its key and a repeat answers `operation_outcome_unknown`; only a refusal before the service acted frees the key. At `max_keys` rows (default 1,000,000, a setting; each caller may hold `max_keys_per_caller`, default a quarter) a new key is refused (`resource_exhausted`) and no key inside `key_ttl` is evicted; `key_ttl` must be at least `ttl`.

## Update (2026-12-17): a tester tier

A signed-in person who may only read is counted by person at `protocol.limits.tester` (ten times the
client's rates by default), chosen by `Options.Tester`; the global limit still caps all callers. See PRD 0017
and ADR 0090.

## Update (2026-12-21): a temporary password-protected tester link on the demo

Asked by the owner (2026-12-21): testers open `<demo>/tester`, pass a basic-auth password and get the tester rate, until the
signed-in area (the ahto.dev account, study 0005) replaces it. Decided: the password never reaches an agent (a random one is made
on the host into a root-only file the owner reads once over ssh and deletes, the pattern of the admin invite token); the path is
`/tester` on the existing demo host name.

Built: `protocol.limits.tester_proxy {header, secret_file}`, off by default (unset changes nothing). A request whose socket peer is
loopback and whose header equals the secret (read once from the file; `crypto/subtle` compare; never logged or echoed; the header is
deleted after the check) is classed as a tester and counted per client address inside the tester tier (`tester-link:<client>`), not as
one shared bucket, so one tester cannot starve another; wrong value, no header or another peer keep the client tier. Setting it turns
the whole tier on, so signed-in testers (`Options.Tester`) get it too on that gateway (intended). The Caddyfile (only with `ahto_tester_link: true`) strips the header from every client first, asks `/tester` for
basic auth, sets the cookie `ahto_tester` (Secure, HttpOnly, SameSite=Strict, 7 days; value: the secret, read from a file by Caddy)
and the `/api` proxy passes the cookie's value as the header. Chosen over basic auth on a whole path tree (the UI and its API live
at `/`) and over a Caddy cookie matcher that sets the header (Caddy runs matcher-ed `request_header` before an unmatched one, so a set
would run before the strip; found by running Caddy). The ansible step `ahto_tester_link` makes the secret and password on the host
(`no_log`, no register); `ahto_tester_link: false` removes the route, the setting and the files. Docs: `docs/identity.md`
"Temporary tester link (demo)". Follow-up: remove all of it when the signed-in area ships.

Diagram: art-4bcbc7a3d18c1b369c57

