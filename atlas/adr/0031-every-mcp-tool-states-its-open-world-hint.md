---
kind: adr
number: 31
title: Every MCP tool states its open-world hint; the local lake is a closed world
status: accepted
date: 2026-12-01
public: false
summary: "The MCP tool builder now sets the fourth annotation hint, openWorldHint, on every tool: false for the local lake tools (the closed world ahto works in) and true only for the few that reach the network. An unset hint defaults to open-world under the MCP spec, so stating it keeps a host from reading ahto's local tools as internet-reaching."
---

## Context

ahto's `tool()` builder (`src/protocol/mcp.go`) set three of the four MCP annotation hints —
`readOnlyHint`, `idempotentHint`, `destructiveHint` — and left `openWorldHint` unset on every
tool in `tools/list`. Under the MCP spec an omitted `openWorldHint` defaults to **true**: a
host reads the tool as reaching entities outside its local environment. So every ahto tool,
including the purely-local lake tools, advertised itself as internet-reaching — the opposite
of ahto's promise that it runs on the machine and nothing leaves it. A strict registry
(OpenAI's) also rejects a tool missing any of the four hints, and an external MCP registry
(M8ven) graded the public gateway down for the incomplete annotations (study 0036, external
check).

## Decision

Every MCP tool states its open-world hint. ahto operates on the repositories already on the
machine — a closed world — so `openWorld(rpc)` returns `false` unless the tool is one of the
few that reach past the lake to the network. Those are named in `openWorldTools` and return
`true`: adding or syncing a repository (clone/fetch a remote), syncing advisories, checking
for a new release, and running or asking an agent. `tool()` sets `OpenWorldHint` from the
config override (`protocol.mcp.tools.<tool>.open_world`) if present, else from the classifier.

The hint is a gateway-level Go classifier, not a proto field, matching how the other three
hints already fall back to a route/verb/name heuristic. A proto `open_world` method option
would force `buf generate` and regenerate the binary descriptor and the UI catalog — a large,
toolchain-sensitive diff for a one-bit hint — so it is kept out of the proto for now.

## Consequences

- Easier: a host reads ahto's local tools as the closed world they are; the annotations are
  complete, so a strict registry accepts them and the external grade rises. The override still
  lets an operator correct any tool.
- Harder: a new network-reaching tool must be added to `openWorldTools`, or it defaults to
  closed-world (false) — the safe-looking but, for that tool, wrong value. The regression test
  catches a wrong default only for the tools it lists, so a reviewer must classify a new
  network tool by hand. If the set grows unwieldy, a proto option becomes worth the churn.

## Status log

- 2026-12-01: accepted; built and tested in the same PR (`protocol_test.go`, fail-before /
  pass-after). Decision recorded here and in RFC 0002 (Addition: every MCP tool states its
  open-world hint). External trigger and residual-finding analysis in study 0036.
