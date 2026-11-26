---
kind: rfc
number: 12
title: "Pages for agents: llms.txt and a page with no JavaScript"
status: accepted
date: 2026-11-26
public: false
summary: "The gateway serves /llms.txt, /llms-full.txt and a no-JavaScript /agent page built on each request from the live catalog, and its OpenAPI document names the proxy prefix, so an agent can find and call every rpc over plain HTTP."
---

## Problem

Asked (owner, 2026-11-26): a proposal for an "agent discovery layer": `llms.txt`,
`llms-full.txt`, `openapi.json` and an HTML page with no JavaScript, built from the live
catalog, bounded, public-safe, and checked over plain HTTP. The demo UI is a single-page app,
so an agent that fetches a page without running JavaScript sees almost nothing.

What existed (read in `src/protocol`, 2026-11-26):

- `/openapi.json`: OpenAPI 3.1 of every REST route (`openapi.go`).
- `rpc.discover` on `/rpc`: an OpenRPC document (`jsonrpc.go`).
- MCP `tools/list` on `/mcp`, with a JSON Schema per tool.
- The UI's own static `/llms.txt` at the site root, the index of its docs (ahto-ui, agreed
  2026-11-26: the root file stays the UI's and links to the gateway's pages under `/api/`).

What was missing:

- A plain-text or plain-HTML guide to the calls themselves.
- **A bug:** behind Caddy the gateway is at `/api/`, but the OpenAPI paths had no prefix and
  no `servers` entry. A client resolved `/v1/base/ping` against the site root and got the
  single-page app's `index.html` instead of the call.

## Proposal

Three more built-in surfaces in `src/protocol/discovery.go`. Each one can be turned off or
moved like the others:

| Surface | Path | What |
|---|---|---|
| `llms` | `/llms.txt` | llms.txt format: title, summary, surfaces, curl examples, one line per call grouped by backend |
| `llms-full` | `/llms-full.txt` | Adds each call's JSON-RPC method, comment and fields (name, type, first sentence); `?backend=` keeps one backend, an unknown one is a 404 |
| `agent` | `/agent` | The same content as HTML: no script, CSP `default-src 'none'; style-src 'unsafe-inline'`, `<details>` per call |

- **Built per request from `g.Rpcs()`,** the catalog after allow and deny. A denied rpc is on
  no page, and a moved REST mount shows its new path. Nothing is cached, and nothing is
  written to disk.
- **Proxy prefix.** `ForwardedPrefix(r)` reads `X-Forwarded-Prefix`. It accepts one to four
  segments of `[A-Za-z0-9._~-]`, at most 64 bytes, with no `.` or `..` segment; anything else
  is ignored, never echoed. Pages put the prefix in front of every path. `/openapi.json` adds
  `servers: [{url: <prefix>}]`.
- **Host.** The examples use `scheme://Host` only when the Host matches a strict pattern.
  `html/template` escapes everything on the page.
- **Bounded.** Only GET and HEAD are allowed (405 otherwise). A page holds one line per call;
  fields only appear in the full form. Responses send `Cache-Control: no-cache`,
  `Vary: X-Forwarded-Prefix` and `nosniff`.
- **Demo.** `scripts/demo-server.sh` adds `header_up X-Forwarded-Prefix /api` to the
  `/api/*` proxy. The pages are at `https://demo.ahto.dev/api/llms.txt`,
  `/api/llms-full.txt` and `/api/agent`.
- **Public-safe.** The pages show only what the catalog already shows on every other
  surface: names, paths, comments from the protos, field names. No hosts, paths on disk,
  authors or settings. Public mode adds one line that says some calls are refused.

## Alternatives considered

- **Static files written at build time.** They go stale when the config denies an rpc or
  moves a surface, and they would need a build step. Rejected.
- **The UI renders the call list.** An agent without JavaScript sees nothing. The UI keeps
  its own docs index at the root instead.
- **A new JSON format.** OpenAPI, OpenRPC and MCP already cover machine-readable discovery.
  The missing piece was text a model reads directly.

## Trade-offs

- Each request walks the catalog. That costs microseconds for a few dozen rpcs and is
  bounded by the catalog's size.
- `X-Forwarded-Prefix` is trusted from anyone who can reach the port. Because of the
  pattern, a bad value can change a path but cannot inject markup or a host.

## Open questions

- Should `/agent` also be linked from the UI's header? (The UI's call, ahto-ui.)

## Decision

Built as proposed, 2026-11-26.

Proof:

- `go test ./src/protocol/`: `TestDiscoveryPages` and `TestFirstSentence`. They cover the
  index and full text, a denied rpc absent, `?backend=` and 404, POST 405, the prefix
  applied, five bad prefixes dropped, a bad Host kept out, and OpenAPI `servers` with and
  without a prefix.
- `TestSurfaces` lists the new surfaces in order.

## Status log

- 2026-11-26: opened with `iohr atlas new`.
- 2026-11-26: built and accepted. The Caddy header was added to `demo-server.sh`.
