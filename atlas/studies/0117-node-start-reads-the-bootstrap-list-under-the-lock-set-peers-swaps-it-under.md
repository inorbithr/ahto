---
kind: study
number: 117
title: Node.Start reads the bootstrap list under the lock SetPeers swaps it under
status: done
date: 2026-12-16
public: true
summary: "TestReloadConcurrentWithSaves failed under -race (issue #1735, check-full 2026-12-16). The race is real code: Node.Start ranged over nd.n.Bootstrap without nd.mu while a later reload's SetPeers wrote the list under it. Start now copies the list under the lock."
---

## What was asked

Issue #1735: `TestReloadConcurrentWithSaves` (`cli/p2p_reload_test.go`) reports a data race under `go test -race`; fix the test or the code, whichever holds the race.

## What was found (2026-12-16, origin/main 352c1267)

- `go test -race -count=20 ./cli -run TestReloadConcurrentWithSaves` reproduced it. The read is `Node.Start` at `src/p2p/node.go:743-744` (`len(nd.n.Bootstrap)`, `range nd.n.Bootstrap`), started by `p2pRuntime.apply` (`cli/p2p.go:285`) on a goroutine for a freshly created network. The earlier write is `Node.SetPeers` (`src/p2p/node.go:1006`, `nd.n.Peers, nd.n.Bootstrap = ...` under `nd.mu`), called through `refreshNode` by a second, concurrent Reload.
- The test is not at fault: it is the case the test exists for (a create and a reload at once), and the helper goroutines only call the public API. `bootstrapInfos` (`src/p2p/dht.go:57`) already copies the list under `nd.mu`; `Start` was the one reader that did not.

## What was decided and built

`Start` copies `nd.n.Bootstrap` under `nd.mu` (`slices.Clone`) once and works on the copy. It is a one-time copy of a short list on node start, not a hot path. No test change: the existing test fails before and passes after.

## What stays unproven

- Other unlocked reads of `nd.n` fields that SetPeers does not write (`ID`) are safe by construction and were not changed.
- Only this test's schedule was exercised under -race; no soak beyond `-count=20`.
