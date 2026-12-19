---
kind: study
number: 125
title: the loopback bootstrap test wrote the node's dial filter while the gater read it
status: done
date: 2026-12-19
public: true
summary: "TestBootstrapLoopbackWithLANNode replaced Node.dialOK after the host was running, while the gater read the same field through a pointer on every dial, so -race flagged it (issues 1733 and 1710). The node now keeps its dial filter only in the gater's atomic pointer and the address code reads it from there, so a replacement is a safe store."
---

## What was asked

Fix the data race reported under `-race` in `TestBootstrapLoopbackWithLANNode` (PRD 0017, RFC 0014, ADR 0062; issues 1733 and 1710).

## What was found

- `src/p2p/addrs_test.go` wrote `nb.dialOK = dialableFor(...)` after `New` had started the host. The gater's `InterceptAddrDial` (src/p2p/gater.go) read `*g.addrOK.Load()`, a pointer to `&nb.dialOK`, so the write raced with any dial the running host made (CI failure, 2026-12-19).
- Production wrote `nd.dialOK` once in `New` before returning, so it did not race, but the shape (a field read through a pointer by another goroutine) allowed it. Two other tests (`addrs_test.go`, `dht_test.go`) wrote the field the same way after `New`.
- `New` already starts the host, so no option runs before dialing begins; the test cannot inject earlier.

## What was decided

The filter lives only in `g.addrOK` (atomic pointer). `Node.setDialOK` stores a fresh func; `Node.dialOK` loads it for `addrs.go`. `InterceptAddrDial` is unchanged, so the per-dial path gains nothing.

## What was built

`setDialOK` and the `dialOK` method in `src/p2p/node.go` replace the field; the three tests call `setDialOK`.

## What stays unproven

Only the local Mac run under `-race`; CI on Linux decides.
