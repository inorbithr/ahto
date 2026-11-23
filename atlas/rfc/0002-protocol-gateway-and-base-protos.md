---
kind: rfc
number: 2
title: Protocol gateway and base protos
status: draft
date: 2026-11-23
public: false
summary: "ahto serve is a local gateway with no authentication: every rpc of every registered gRPC backend is an MCP tool and a REST route, built from proto descriptors; proto/ holds the base protos."
---

# Protocol gateway and base protos

## What was asked

Owner, 2026-11-23: "we need protocol and base protos fully implemented into this system. One
thing tho, this should not use authentication. Idea is that you locally start and connect mcp
to your whatever needed". The message pointed at two crates of a private Rust codebase: a
protocol gateway and its generated proto code. The same day: "always make sure that we use
latest up to date packages from go".

## What was found (read 2026-11-23)

- The Rust gateway is 19,203 lines. It has eight surfaces (REST, MCP, WebSocket, multiplexed
  WebSocket, MQTT, GraphQL, gRPC passthrough, server-sent events) over one core: it reads proto
  descriptors, binds a request to a message and forwards it over gRPC to a backend.
- Its protos are 42 packages with 816 rpcs; 693 carry a `google.api.http` rule and 16 are
  streaming. They are private. Nothing in that codebase is called "base protos" and no shared
  base package exists.
- Much of the gateway keys on a verified caller: principal, scopes, the MCP guard and OAuth
  metadata, metering, stream leases, client version policy. The backends authorize on a
  header the gateway signs.
- Go libraries, latest on proxy.golang.org on 2026-11-23: `google.golang.org/protobuf`
  v1.36.12, `google.golang.org/grpc` v1.85.0, `github.com/modelcontextprotocol/go-sdk` v1.8.0,
  `google.golang.org/genproto/googleapis/api` v0.0.0-20261118221215-c8830f628b3f; buf 1.75.0,
  protoc-gen-go 1.36.12, protoc-gen-go-grpc 1.6.2.

## What was decided, and why

1. **"Base protos" is the proto foundation of this repo**: a `proto/` tree with buf, the three
   `google/api` files (from googleapis, Apache-2.0), Go code generation, an embedded
   descriptor set, and one new package, `ahto.base.v1`. The private packages are not copied:
   this repo is public. This reading is an assumption; the question could not be put to the
   owner at the time.
2. **Two surfaces now: MCP and REST with server-sent events.** They cover the stated use
   (start locally, connect an MCP client). The others sit on the same core and are not built.
3. **No authentication, and nothing that depends on a caller.** No token is read; no identity
   header is sent to a backend. Principal, scopes, the MCP guard, metering, leases and client
   policy are left out. The existing Rust services expect the signed header, so they are not
   a target of this gateway.
4. **Local by default.** `listen` defaults to `127.0.0.1:8080`. A non-loopback address fails
   validation unless `allow_remote` is true. Without it, a request whose `Host` or `Origin`
   is not loopback gets 403: a page on another site can otherwise reach a loopback server
   through the browser (DNS rebinding, cross-site requests). This is not access control.
5. **Descriptors drive everything.** A backend is described by gRPC reflection (default), a
   descriptor set file, or the embedded set. No Go code is generated per backend.
6. **One call path.** REST and MCP both go through `Gateway.Invoke`, which writes one log line
   per call: surface, backend, rpc, tool, code, items, duration. Arguments and answers are
   never logged.
7. **The official MCP Go SDK** serves `/mcp` (streamable HTTP, stateless, JSON answers), so
   the protocol version handling is not ours.
8. **Dependencies stay at the latest release.** Every direct module is checked against the
   proxy before a commit.

## What was built

- `proto/`: `buf.yaml`, `buf.gen.yaml`, `google/api/{http,annotations,httpbody}.proto`,
  `ahto/base/v1/base.proto` (`BaseService`: `Ping`, `GetInfo`, `ListServices`, `Watch`).
- `src/pb/`: generated Go, `descriptor.binpb` (embedded), `Files()` and `ParseFiles()`.
- `src/base/`: `BaseService` in the process, registered as backend `base` on an in-memory
  connection, so the gateway works with no config.
- `src/protocol/transcode/`: path templates, request binding (path, query, body), JSON Schema
  per message, the rpc table.
- `src/protocol/`: `Settings` (`protocol:` config section), the backend registry, `Invoke`,
  the REST router with `/healthz` and `/readyz`, the MCP server, `Problem` errors, `Serve`.
- `cli/`: `Settings` (the base config plus `protocol`), commands `serve` and `mcp-tools`.
- mise: tools buf, protoc-gen-go, protoc-gen-go-grpc; tasks `proto`, `proto:lint`,
  `proto:check` (regenerates and fails if `src/pb` changed); `check` runs the last two.

Behaviour worth knowing:

- A tool is `<backend>_<method in snake case>`. Its description is the proto comment, its
  input schema comes from the request message, and a GET route marks it read-only. Config can
  override title, description and hints, and allow or deny tools by glob.
- An rpc without a `google.api.http` rule is still an MCP tool; it has no REST route.
- A server stream over MCP is collected into `{items, truncated, reason}` up to
  `max_stream_items` (default 100) or `stream_timeout` (default 30 s).
- A failed tool call is a tool result with `isError` and a `Problem` body, not a protocol error.
- JSON uses proto field names. All integer kinds map to JSON Schema `integer`.
- Two backends can serve the same REST path; the first registered one answers it. MCP tools
  are told apart by the backend prefix.

## Proof (2026-11-23, macOS arm64, Go 1.27.4)

- `mise run ci` exits 0: format, tidy, module verify, buf lint, proto check, vet,
  golangci-lint (0 issues), tests with the race detector, govulncheck (no vulnerabilities),
  gitleaks, build.
- Tests: REST unary, errors (400, 403, 404, 405) and SSE; MCP through the SDK client (list,
  call, overrides, deny, stream collection, both limits); a second backend read through gRPC
  reflection, one from the embedded set and one that is down (`/readyz` 503); settings
  validation; `mcp-tools`; `serve` refusing `0.0.0.0` without `allow_remote`. The gateway
  tests passed 30 times in a row with the race detector.
- By hand: `ahto serve`, then `claude mcp add --transport http` and `claude mcp list`
  reported the server connected, with no credentials.
- `go list -m -u` shows no direct dependency behind. 16 modules in the wider module graph
  (pulled by grpc and others, not in `go.mod`, not built into the binary) have newer releases.

## Not built, and limits

- WebSocket, multiplexed WebSocket, MQTT, GraphQL, gRPC passthrough; OpenAPI generation.
- TLS to backends or on the listener; any authentication or per-caller limit.
- Client-streaming and bidirectional rpcs are skipped.
- Reflection v1 only. A backend's descriptors are read once; a backend that changes its
  protos needs a gateway restart. A backend that was down at start is retried on later
  requests.
- A connection that was never used counts as ready until its first call.
- No CI workflow. Not run on Linux. A tool call from inside a Claude Code session was not
  made; only the connection was checked.
