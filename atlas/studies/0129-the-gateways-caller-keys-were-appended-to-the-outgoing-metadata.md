---
kind: study
number: 129
title: the gateway's caller keys were appended to the outgoing metadata, not set
status: done
date: 2026-12-19
public: true
summary: "Caller.outgoing added the caller keys with AppendToOutgoingContext, while FromGateway reads the first value of a key, so a value already in the outgoing metadata would have been read ahead of the gateway's. The keys are now set on a copy of the outgoing metadata, and a key the gateway sends nothing for is removed."
---

## What was asked

Issue 1884: make the gateway's caller keys authoritative in `Caller.outgoing`.

## What was found (2026-12-19, main at 3a4c0e5 era)

- `src/protocol/principal.go` `outgoing` built a key/value list and called `metadata.AppendToOutgoingContext`, which appends to whatever the context already holds.
- `FromGateway` returns `ValueFromIncomingContext(ctx, key)[0]`, the first value.
- The keys the gateway owns are the `MD*` constants it writes there: `ahto-origin`, `ahto-client`, `ahto-person`, `ahto-surface`, `ahto-addr`, `ahto-session-id`, `ahto-loopback`. `ahto-set-session` is a backend-to-gateway answer header and is not written by `outgoing`.
- The only caller is `Invoke` (`src/protocol/invoke.go`); no surface copies a caller's metadata into the outgoing context, so nothing was affected in practice.
- Other places that build identity metadata: none in src. Tests build incoming metadata directly; `src/agent/dispatch_test.go` and `src/bench/history/fix.go` append `ahto-person` and the write header for their own purposes; `clientidem` appends the write header and idempotency key on the client side (a different direction).

## What was decided

Set each owned key on a copy of the outgoing metadata (`FromOutgoingContext` returns a copy), delete the optional ones the gateway sends nothing for, keep other keys. One backing array holds the values, so the allocation count equals the append version.

## What was built

`outgoing` as above; test `TestOutgoingCallerKeysReplaceAnyValue` (fails before: 13 wrong reads; passes after) and `BenchmarkCallerOutgoing`. Bench, main vs change (Apple M4 Pro): empty context 283 ns, 712 B, 7 allocs vs 253 ns, 720 B, 7 allocs; with a trace key 288 ns, 736 B, 7 allocs vs 291 ns, 736 B, 8 allocs.

## What stays unproven

A real backend over a socket with a surface that copies metadata: none exists yet.
