---
kind: adr
number: 85
title: The model route is a handler of the existing gateway, not a new service
status: proposed
date: 2026-12-16
public: true
summary: "Model API traffic from agents and terminal panes goes through one route in the gateway process: egress.Passthrough for the forwarding, the agent tap's tee for measuring, the RFC 0007 wazero runtime for filters through a new on_model trigger, the one never_share matcher of RFC 0061 for the secret guard. No second proxy, no second runtime, no second list."
---

## Context

Agents and terminal panes call a model API directly with the person's own login. A terminal app built
on ahto kept its own local gateway for this: it measured calls, held them at limits, refused or masked
secrets and ran WASM filters. ahto already has every part of that except the policy: `egress.Passthrough`
forwards to one upstream with the client's own credential, `src/agenttap` tees the traffic, `src/function`
runs sandboxed WASM on wazero (RFC 0007), and PR 1732 adds the one never-share matcher. The sandbox RFC
(0061 in PR 1731) needs a model route with a per-run token.

## Decision

1. Decided 2026-12-16 (owner): model API traffic goes through a route on the existing ahto gateway, not
   a new service.
2. The route is one handler, `src/modelroute`, built from `egress.Passthrough` (forwarding), the tap's
   exchange reader (measuring) and `src/function` (filters). It adds no proxy core and no runtime.
3. Filters are functions with a new trigger, `on_model`, in RFC 0007's runtime and manifest. They are not
   a second plug-in system.
4. The secret guard's never-send list is `never_share` of RFC 0061 (PR 1732), asked through
   `p2p.Shares.Barred`. The guard keeps its own detectors and verdicts; it keeps no list.
5. Every caller presents a per-run or per-pane token that the route checks and replaces with the login on
   the gateway side. Loopback is never trust for a sandboxed caller.
6. No filter and no rule: bytes stream through unchanged, nothing is buffered, nothing is parsed on the
   agent's path. The route is benchmarked against a direct call with the existing tap benchmarks.
7. Anthropic Messages first; OpenAI and Gemini are later phases of the same route.

## Alternatives rejected

- A separate proxy process: a second server, second settings, second sign-in, second runtime to patch.
- Filters in Go inside the route: untrusted code in the gateway's address space; RFC 0007 already
  sandboxes code.
- A second never-send store in the guard: it would drift from `never_share`; PR 1732 forbids it.

## Consequences

- RFC 0045 chose a separate loopback listener for the tap so a public front never forwards it. The route
  keeps that: it is served on the tap listener and on the sandbox listener, never on the public mux
  (owner question 1 in RFC 0063).
- The runtime gains a trigger whose instance can outlive one batch (streams). RFC 0063 says how.
- The guard cannot ship before PR 1732 merges.
