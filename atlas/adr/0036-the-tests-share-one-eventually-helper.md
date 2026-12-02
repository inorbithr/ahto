---
kind: adr
number: 36
title: The tests share one eventually helper
status: accepted
date: 2026-12-02
public: false
summary: "testwait.Eventually (src/testwait) is the one poll-until helper for tests: 10s, polled every 10ms, one check at once. It replaces three private copies in cli, src/p2p and the firecracker host test."
---

## Context

`eventually(t, what, ok)` was written three times, in `cli/p2p_multinode_test.go`,
`src/p2p/members_test.go` and `src/sandbox/firecracker/host_linux_test.go`, with different
timeouts (10s, 10s, 5s), poll intervals (10ms, 20ms, 5ms) and failure text ("timed out: %s"
twice, "still not: %s" once). Each package's other tests called its copy.

## Decision

One exported helper, `testwait.Eventually(t testing.TB, what string, ok func() bool)`, in
`src/testwait` beside `src/git/gittest`. It cannot sit under `src/internal`, because `cli`
tests use it too. It keeps the longest timeout (10s, only a failing test waits longer), the
10ms poll and the "timed out: what" text. The three copies are gone.

Plain "poll a condition, fail on timeout" loops moved to it too, mostly 5s loops with a 5ms
or 10ms poll: `src/nodestats` (1), `src/p2p/authority` (cosign, group, guardian, lease,
transport: the `leader` and `follows` helpers wait through a closure that records the member
they find), `src/egress` (2), `src/agent` (`waitClosed`). A moved loop waits up to 10s instead
of 5s and fails with "timed out: what"; no test asserted on the old text.

Loops that stayed, and why:

- Goroutine-count waits (`src/agent/cli_test.go`, `src/egress/egress_test.go`,
  `src/egress/gate_test.go`): they end quietly and a separate check then reports the
  numbers, so they are not "fail on timeout".
- `src/p2p/authority/lease_test.go` (the wait for a lease to lapse before `not_after`) and
  `guardian_test.go` (the lease under epoch 2): their timeouts are a multiple of the lease
  length used by the test, and the bound is part of what is checked.
- `src/sandbox/guest/server_test.go` `waitGone`: its failure message reports the process
  state, which the helper would drop.
- `src/p2p/p2p_test.go` (b still sees a after the cut): reports with `t.Error` and the test
  carries on, where the helper stops the test.
- Per-round dial retries and loops that do work each round: `src/vsock/forward_test.go`
  (3), `src/source` (3), `src/protocol/protocol_test.go`. Each has its own shape, so they
  stay until one of them is touched.
