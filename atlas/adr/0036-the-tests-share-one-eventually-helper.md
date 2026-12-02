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

Other hand-rolled poll loops in tests have other shapes (a deadline loop with its own
failure text, a goroutine-count wait, a retry that dials each round). They stay until one
of them is touched; folding them is a follow-up, not part of this change.
