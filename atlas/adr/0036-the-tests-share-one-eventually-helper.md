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
- `src/p2p/dht_test.go` (a 200 ms sleep, then a check that b did not come back): it proves
  something stays absent, so there is nothing to wait for; Eventually cannot say it.
- Per-round dial retries and loops that do work each round: `src/vsock/forward_test.go`
  (3), `src/source` (3), `src/protocol/protocol_test.go`. Each has its own shape, so they
  stay until one of them is touched.

Update 2026-12-03 (issue 415): the two revoke waits in `src/p2p/follow_test.go` and the
cut wait in `src/p2p/p2p_test.go` now use `testwait.Eventually` (10 s, longer than the
old 5 s and `EnforceEvery/10` bounds, and a failure still says what was awaited). The
`t.Error` exception above is gone: stopping the test there is fine, the redial check that
followed needs the close first. The other p2p test waits are channel selects with their
own timeout (`service_test.go`), not sleep loops.

Update 2026-12-03 (two flaky tests, each failed once in CI on a PR that did not touch it):

- `TestWorkbenchMatchGit/derived=true` (check job of PR 476, run 47021657455 attempt 1, the
  rerun passed): "RunQuery past its timeout: 500 ... the query could not start its process:
  context deadline exceeded". The test sends a 50 ms timeout; on a loaded runner the deadline
  ran out inside `startWorker` (gob encode, `os.Executable`, `cmd.Start`), `cmd.Start` returned
  the context error, and `startWorker` wrapped every such error as `codes.Internal`. A client
  timeout is a 504, as `takePlace` already maps it with `FromContextError`. Fix in
  `src/source/isolate.go`: a context error from those steps is returned as its own status.
  `TestQueryWorkerTimeoutBeforeStart` starts a worker with an expired deadline and fails
  before the fix with the same message. No retry or longer sleep was added. The hand-rolled
  slot wait in `TestQueryWorkerBounds` (one of the three `src/source` loops listed above) now
  uses `testwait.Eventually`.
- `diffLines on a large file with one change stays quick` (`ui/app/test/diff.test.ts`) asserted
  `performance.now() - t < 2000` and took 3333 ms once in a full run under CPU load. It now
  counts work: `diffLines` takes an optional `Work` counter (line comparisons and diagonals)
  and the test asserts at most 3.5 steps per line for 200000 lines and at most 12 times the
  steps of 20000 lines. A second test bounds the steps for a spread of edits. Losing the
  head and tail trim fails the first (800003 steps against 700000); a rescan per diagonal
  fails the second (23549553 steps against 100000). TS has no shared wait helper in
  `ui/app/test`; none was needed since nothing waits.

Update 2026-12-03 (`TestIndexesThatDoNotFitLogOneLine` raced under `-race`, issue 504):

- Seen on main at 98fe9c34: 2 of 10 runs of `go test -race -count=10 -run TestIndexesThatDoNotFitLogOneLine`
  failed. The report had two stacks. The test goroutine wrote `srv.logger` and
  `srv.codeIndexes` (`searchindex_test.go`, after `serveParsed`). The warm goroutine that
  `Server.Start` launches through `refresh` read them (`posture.go` `warm`, `codeindex.go`
  `codeIndex`, `searchindex.go` `searchIndex`). The log buffer was already the locked
  `testwait.Buffer`; the fault was setting server fields after `Start`, not the buffer. Product
  code is fine: those fields are set once in `New`.
- Fix, test only: the test builds the server with `New`, sets the logger and cache, then calls
  `refresh`. Without `Start` nothing warms, so nothing reads the fields while they are set, and
  warm cannot add or evict entries in the 1000-byte cache the test counts on. `parsedLake` is
  the lake half of `serveParsed`, split out so both use one fixture setup.

Update 2026-12-03 (`TestGroupAddCert` raced leader election, issue 627):

- Seen in CI run 47125282189 on PR 583: `group_test.go:92: node is not the leader`. Reproduced
  with 4 to 12 copies of the test binary running at `GOMAXPROCS=1` under `-race`: the same
  line failed, among election timeouts caused by the starvation itself. The test picked the
  leader once, applied the frames, then called `Group.Add` on that member. The election
  timeouts of the test cluster are 150ms, so a loaded runner can move the lead in between.
  Product code is right to refuse: `Add` on a follower returns `raft.ErrNotLeader`.
- Fix, test only: each `Add` goes to the voter that leads now (`leader`), is sent again on
  `lostLead`, and the first certificate goes through the existing `install`/`propose`, which
  already handle a commit lost with the lead. A resend refused as a bad entry after an
  ambiguous loss counts as done when the log holds the entry's epoch. No new wait helper.

Update 2026-12-04 (data races in `TestSecurityRoutes` and `TestWebSocketOrigin`, issue 850):

- Asked: check-full failed now and then on races in tests the PR did not touch (seen on PRs
  841 and 781), each green on rerun.
- `TestSecurityRoutes` (`src/source/security_test.go`, added by 790): the test wrote
  `lakeSrc.settings.Security.FeedMaxAge` on a running server while the poller's
  `Server.open` copied `s.settings` (`lake.OpenAll(ctx, s.settings)`). A test-side race, and
  the product is right: settings are set in `New` and never change on a live server (the
  only reader of `FeedMaxAge` is `feedState`). It did not reproduce in 12 local `-race` runs;
  the race detector only reports it when the poll tick lands between the two writes.
- Fix, test only: the feed age is never changed on a live server. `withAge` serves a second
  and third server over the same lake with the age in its settings (`serveWith`, the one
  fixture builder), and `posture` takes the server it asks. No production code, no new lock.
- `TestWebSocketOrigin` (`src/protocol`): the CI trace was no longer retrievable (the failed
  log is replaced by the rerun), and the race did not reproduce in 20 runs plus 6 parallel
  runs of `-count=100 -cpu 1,2,48` on a 48 core host. `broker.start` and `broker.close` hold
  `broker.mu`, and `Serve` runs before the broker is published, so our start and stop order is
  sound. mochi-mqtt v2.7.9 is the latest release (proxy, 2026-12-04). Not fixed: without the
  trace a change would be a guess; the next CI occurrence should be pasted into issue 850.

Update 2026-12-04 (race 2 of issue 850, `TestWebSocketOrigin`, found in the CI trace):

- Seen in check-full run 47432350745 on PR 846: `DATA RACE` between mochi-mqtt
  `Server.Close()` (the `serveWith` cleanup, `protocol_test.go:41`, through `Gateway.Close` and
  `broker.close`) and `EstablishConnection` (`mqttHandler`, `mqtt.go:110`).
- Cause, ours and in product code. The earlier note was right that `broker.mu` orders `start`
  and `close`, but it guards only the broker pointer. The handler calls `EstablishConnection`
  after `start` returned, outside the lock. A WebSocket is hijacked, so `httptest.Server.Close`
  (and a real http server's shutdown) does not wait for its handler. `Close` could therefore
  run while a handler was still inside `attachClient`, which does `Listeners.ClientsWg.Add(1)`
  while `Server.Close` waits on the same group (`CloseAll`). That is a WaitGroup Add racing
  Wait, and `hooks.Stop` runs under it too. A gateway shutdown while a client connects hits
  the same path in production, so the fix is in product code. mochi-mqtt v2.7.9 is the latest
  release (Go proxy, 2026-12-04); it documents no safe Close during a connect, so no bump.
- Fix: `broker.start` counts the caller in a `sync.WaitGroup` (`conns`, added under `mu` while
  not closed); the handler calls `Done` when `EstablishConnection` returns; `broker.close`
  marks closed, releases `mu`, waits for `conns`, then closes the server. `Gateway.Close`
  already cancels `g.ctx` first, and the handler's context is tied to it, so every connection
  ends and the wait is short. A connection that starts after close is refused by `start`.
- Test: `TestGatewayCloseWhileMQTTConnects` dials `/mqtt` four times while `Close` runs, 20
  rounds. Result of the targeted runs is in the PR body.

