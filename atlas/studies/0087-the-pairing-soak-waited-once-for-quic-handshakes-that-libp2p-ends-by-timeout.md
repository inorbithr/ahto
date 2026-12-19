---
kind: study
number: 87
title: The pairing soak checked goroutines once, while refused QUIC handshakes were still ending by timeout
status: built
date: 2026-12-12
public: true
summary: "TestPairingSoak failed under load with 12 extra goroutines that were three server-side QUIC handshakes waiting for a client certificate; libp2p ends them by its handshake timeout, so the test now waits, bounded, for the baseline instead of reading it once."
---

# What was asked

Main CI failed on `TestPairingSoak` with `goroutines 63 -> 75` after 300 attempts (PRD 0013, RFC 0051,
ADR 0008). Find out whether it is a goroutine leak in ahto or a settle-time flake.

# What was found

- Reproduced 2026-12-12 on a loaded Mac with the race detector, GOMAXPROCS=2, six test binaries at
  once, six runs each: 11 of 36 runs failed (`62 -> 70`, `74`, `78`). Without `-race`, 0 of 80;
  `-race -count=30` on an idle machine, 0 of 30.
- The same test at e3a39a2c, before #1570 and #1573: 4 of 36 under the same load. So those changes
  did not introduce it; the check was already a one-shot read.
- A goroutine dump taken at the failing assert (`runtime/pprof` goroutine profile) shows the extra
  goroutines in groups of four, three groups: `quic-go Conn.run`, `sendQueue.Run`,
  `baseServer.handleNewConn` and `crypto/tls.(*Conn).HandshakeContext` blocked in
  `serverHandshakeStateTLS13.readClientCertificate`. None is in `src/p2p`: no pairing register,
  evict or join handler frame. Pairing connections were already 0 (`pair.conns`).
- These are the listening side of a handshake whose client was refused or reset. libp2p's QUIC
  transport ends such a handshake by its handshake idle timeout (a few seconds), so the count
  falls back to the baseline later.

# Decision

Not a leak in ahto. After the attempts, `TestPairingSoak` waits for the goroutines to come back to
the baseline plus 5 with `testwait.Eventually` (10 s bound, longer than the handshake timeout)
around the existing `settledGoroutines` helper, then runs the same assert. A real leak still
fails: it never returns within the bound. The heap check is unchanged.

# What was built

`src/p2p/join_test.go`: the wait. With it, 0 of 36 failed under the same load and race settings.

# What stays unproven

The test cannot say which client path leaves each half-open handshake; that is inside libp2p and
quic-go and is bounded by their timeout. A leak below the 10 s bound would be missed.

# 2026-12-13: a second failure of the same test, a different cause (main at 2bbf3d51)

Main CI failed on `TestPairingSoak` again, at attempt 9 of the warm-up, 0.80 s into the test:
`p2p join: stream reset: stream reset: connection closed: EOF` (CI run 49142219145). This is a
join that failed, not a goroutine count, so it is not the handshake timeout of the first section.

- Suspect checked: #1641 (AnnounceJoin, `closeIdleConns`, the status query). The soak calls
  `Announce`, which never reaches `queryJoin` or `closeIdleConns`; `git diff` of #1641 over
  `pairing.go`, `gater.go` and `node.go` changes nothing on the path an announce takes. #1641 did
  not introduce it. #1615 (the connection rate limiter) and #1602 (member lane) touch no pairing code.
- The error text names `connection closed: EOF`, with no QUIC application error code in it, which
  is how a TCP (yamux) stream reports a connection closed under it. The rig's joiner dials the
  admin with a QUIC and a TCP address, so a dial can end with two connections of one peer.
- Cause, `src/p2p/pairing.go` `register` (since #1570, "idle pairing slots go to a newcomer"): a
  second connection of the same peer replaced the first one whenever no join stream had opened on
  it yet, and `finish(old)` closes the first connection. The joiner's `Announce` opens its stream
  right after `Connect` returns, so a second connection that registers between the two resets the
  stream. `TestPairingSecondConnectionReplacesIdle` pinned that replacement. A real joiner (a
  phone with a QUIC and a TCP address) can lose a join the same way.
- Reproduction: the new `TestPairingSecondConnectionKeepsYoungFirst` makes it deterministic: 5 of
  5 runs fail on 2bbf3d51. The flake itself did not reproduce on this Mac: `-race -count=50` idle
  (50 of 50 passed, 491 s), 15 runs `-short` beside the full package, and 70 runs `-short` in 14
  processes at GOMAXPROCS=1 (all passed). A debug build counting a second connection in the soak
  saw none, so the CI interleaving was not observed; the cause rests on the error text, the code
  and the deterministic test.
- Fix: `register` keeps the first connection and refuses the newcomer (the gater closes only the
  newcomer) when the first has been held for less than `PairingMinHold` (1 s), as it already does
  when a join is in flight. An idle connection held longer is still replaced, for a peer that
  restarted and left a dead connection. The clock is read only when a peer has a second connection.
- Stays unproven: that the CI failure was exactly this interleaving; a second connection that
  arrives after 1 s on a slower machine still replaces an idle first one.
- A second failure on another branch with main merged (run 49145085869, attempt 193,
  `connection failed`) fits the same cause: a connection of the same peer closed by the other one's
  registration while a dial or stream was starting. Checked and ruled out: #1615's rate limiter
  keeps loopback free (`relayrate_test.go:31`, and the soak passes 300 loopback attempts, far over
  its burst of 16); #1641 is not on the announce path (above); #1602 touches the member lane, not
  the pairing table. The flake did not reproduce at any of the three merge commits on this Mac, so
  no merge was bisected to a guilty one; the rule from #1570 is the one that is deterministic.
- After the fix: `go test -race ./src/p2p/...` passes; the soak passed 70 of 70 `-short` runs in 14
  processes at GOMAXPROCS=1 (main: 70 of 70, so the flake rate is below what this host shows).

## 2026-12-13: the refusal rule itself made the soak fail with `connection failed`

- Failures since #1656 merged: `attempt 114`, `attempt 204` (`connection failed`) and `attempt 140`
  (`connection closed (remote): code: 0x1007`, the gater's close code). Reproduced on this Mac
  with the main test binary (`-race`, GOMAXPROCS=2, the full package running beside it): 1 of 20
  soak runs failed at attempt 314 with `connection failed`. Instrumented builds changed the timing
  and did not fail again, so the sequence below rests on the code, the error text and a
  deterministic test.
- `connection failed` is go-libp2p's `BasicHost.NewStream` answer to `ErrNoConn`
  (`basic_host.go`, v0.52.0): `Connect` returned, and no connection was left when the stream
  opened. The joiner's dial can end with a QUIC and a TCP connection. The admin keeps one pairing
  connection per peer; since #1656 it refuses the second one while the first is younger than
  `PairingMinHold`. The connection the admin kept can be the one the joiner dropped (the
  loser of its own dial), while the one `Connect` returned is the one the admin refused and closed
  (0x1007). The joiner then has no connection, and the admin's table still holds the dropped
  one (nothing removes a pairing entry on disconnect; its 5 s timer does), so an immediate
  re-dial is refused too.
- Ruled out: the previous attempt's entry (the soak's `settle` waits for the table to be empty),
  #1602, #1615 and #1641 (none touches this path).
- Fix: the joiner's `openJoin` dials once more after `PairingMinHold` plus 100 ms when `NewStream`
  fails with no connection left to the admin (the admin then gives the dead slot to the newcomer). `TestPairingClosedYoungConnectionDoesNotBlockRedial`
  fails on main (`connection failed`) and passes with the fix.
- After the fix (the closed-connection replacement below was dropped: it made TestJoinStatusDoesNotHoldLockDuringQuery panic, which only passed on main because the refusal hid a second query): 6 processes x 8 runs of the soak, TestPairingRefusesRevokedAndExpiredInvites and TestJoinStatusDoesNotHoldLockDuringQuery (`-race`, GOMAXPROCS=2) passed 48 of 48; the main binary under the same load failed the soak 14 times in 48 and the revoked-invite test twice, and hung once in the JoinStatus test.
- Stays unproven: two live connections with no join yet are still handled by refusing the
  newcomer (the retry covers the joiner, at the cost of about 1.1 s on that race); keeping both under one slot, or removing a pairing entry when its connection closes, is a follow-up. Under load main also failed `TestPairingRefusesRevokedAndExpiredInvites` (0x1007) the same way.

## 2026-12-14: the "double close" of #1664 is in the test handler; the table closes a connection more than once

- Reproduced: with `register` treating a closed old connection as replaceable (`!old.conn.IsClosed() &&` in front of the refusal), 6 processes x 8 runs of `TestJoinStatusDoesNotHoldLockDuringQuery` (`-race`, GOMAXPROCS=2) panicked in all 6 with `close of closed channel` at `src/p2p/joinstatus_test.go:51`: the test's own admin stream handler runs `close(in)`. The stack is the handler under go-libp2p's `newStreamHandler`, not `pairing.go`.
- Path: the test's last `JoinStatus` reads the record of the second announce, which was never checked, so it queries the admin again. On main the admin refuses the redial (the connection is younger than `PairingMinHold`, #1656) and the handler never runs a second time; with the variant the newcomer replaces the closed entry, the handler runs again and closes `in` a second time.
- The pairing table has no channel it closes twice (`changed` is closed and replaced under `mu`). It did call `finish` for one connection from several paths (join exchange defer, the two timers, replacement, eviction, `close`), each running `Stop` and `conn.Close` again. Closing a libp2p connection twice is harmless, but nothing guaranteed it.
- Fix: the handler closes `in` through a `sync.Once`; `pairConn.end` (`sync.Once`) makes the timer stops and `conn.Close` run once. `TestPairingConnClosesOnce` (16 concurrent `finish` plus `close` on one connection) fails on main (17 closes) and passes (1). With the variant applied and the fix, the JoinStatus test passed 48 of 48.
- Stays unproven: the #1665 register rule (replacing a closed old connection) is not changed here.

## 2026-12-14: the gateway holds both live connections of a peer under its one slot (#1665)

- Failure before: the refusal of #1656 (a second connection of a peer is refused while the first
  is younger than `PairingMinHold`) gates the connection the joiner uses whenever the admin kept
  the one the joiner dropped; `NewStream` then ends with `connection failed` or the gater's
  `0x1007`. #1663's joiner retry hides it for ahto's own joiners only. Reproduced on this Mac
  with main's test binary, the joiner's retry disabled, `-race`, GOMAXPROCS=2, 6 processes x 8 runs
  of the soak and the two JoinStatus tests beside 3 copies of the full package: 1 of 48 failed
  (`attempt 2: connection closed (remote): code: 0x1007`); an earlier pass with 2 copies was 48 of 48
  (the rate is load dependent; the issue measured 14 of 48 on a busier host before #1663).
- Rule (`src/p2p/pairing.go`, `register`): a peer's pairing slot (`pairConn`) holds up to two live
  connections. A second connection of the same peer joins the slot whatever its age; it is
  refused only when the slot holds two already or carries a join in flight; no live connection is
  replaced. `handleJoin` (`join.go`) closes the slot's other connection once the join stream is
  open on one (`pairing.keep`). The network's Disconnected notification (`node.go`) calls
  `pairing.gone`, which takes a closed connection out of its slot at once and ends an empty slot,
  so no dead entry holds the peer's slot. The caps are unchanged: `MaxPairingConns` counts slots,
  and the per-invite, per-network and per-IP limits are on the requests and the resource manager,
  not on the slot.
- Tests: `TestPairingHoldsBothConnectionsUntilJoinOpens` (join on either connection completes, the
  other closes) and `TestPairingClosedConnectionLeavesSlotAtOnce` and `TestPairingOneSlotHoldsTwoConnections`
  fail to compile or fail on main and pass now; `TestPairingSoak` now runs with the joiner's retry
  off (`pairing.redial = 0`). Soak under the load above with the fix: 0 of 48 failed (soak, `TestJoinStatusDoesNotHoldLockDuringQuery`,
  `TestJoinStatusKeepsOtherStreamsToAdmin`, 48 each).
- #1670 (`TestJoinStatusKeepsOtherStreamsToAdmin` flake) did not fail on main in these runs either, so this change is not proven to fix it.
- Benchmark `BenchmarkPairingRegister` (new in this change, run on main and here; the Mac was
  loaded by the soak): new peer 326-398 ns, 352 B, 5 allocs on main against 280-303 ns, 400 B, 5 allocs here;
  second connection 43 ns, 0 allocs (refusal) against 23 ns, 0 allocs (join of the slot).
- Stays unproven: a real phone library without the retry on a real network; the two connections' close order on a relay path.

## 2026-12-14: follow-up to #1675, four notes of its review (#1665)

- (a) Cap. A known peer's second connection skipped the table-full check (`register`), so with 8 slots held a second connection per slot took the live connections to 16 (2x `MaxPairingConns`). Now `pairing.liveConns` (guarded by `mu`, kept by `register`, `gone`, `removeLocked`) counts live connections over all slots, and the cap is stated: **a node holds at most `MaxPairingConns` (8) live pairing connections in all, a second connection of a slot included, so also at most 8 slots.** At the cap a newcomer (new peer or second connection) takes the oldest other slot with no join stream held for `PairingMinHold`, and is refused when there is none. Test `TestPairingCapsLiveConnections`; `TestPairingOneSlotHoldsTwoConnections` now checks four peers with two connections fit and a fifth does not.
- (b) Replace rule. #1675 removed the rule that a dead or half-open entry gives way: a restarted joiner's two dials met an entry holding two dead connections (or a join flag on a closed one) and the second was refused until the 5 s timer. `register` now replaces a slot that cannot take the connection (two held, or a join in flight) when it is dead: every connection closed, or no join in flight and held past `PairingMinHold`. A live slot with a join in flight, or two live connections younger than `PairingMinHold`, still refuses. Test `TestPairingReplacesADeadOrIdleSlot`.
- (c) `gone` finds the slot under `RLock` and takes `Lock` only when the connection is in it (looked up again under `Lock`). Benchmark `BenchmarkPairingGone` (new, 6 runs each, Mac, `-benchtime=1s`, 0 B/op and 0 allocs/op before and after): miss 11.3-11.9 ns (main, one outlier pair 18-23 ns) against 10.0-10.8 ns here; hit (register of the slot's second connection plus gone) 22-41 ns against 33-35 ns here (one more lock round trip on the hit path, a hit is a connection that was in a slot, rare). Parallel miss (`RunParallel`, 14 cores): 66-100 ns on main against 73-134 ns here, noisy and no win measured on this Mac: the gain is only that a miss no longer excludes the readers of `lookup` (stream opens), not shown by this benchmark.
- (d) `keep(pc, c)` closed every connection of the slot when `c` was not in it (it left already); it now closes nothing then. Test `TestPairingKeepNeedsMembership`.
- Proof: with the joiner's retry off, `-race`, GOMAXPROCS=2, 3 copies of the full package beside the runs, 6 processes x 8 runs each: `TestPairingSoak` 48 of 48, `TestJoinStatusDoesNotHoldLockDuringQuery` 48 of 48, `TestJoinStatusKeepsOtherStreamsToAdmin` 48 of 48; the 3 full-package copies passed.
- Hot paths: the gater's `register` (new peer and second connection: no new allocation, the clock is read only on a refusal or at the cap) and the Disconnected notifee `gone`. Unchanged copies: none on a data path.
- Stays unproven: the new tests were not run against main (they use `liveConns`); a real phone library on a real network; the relay path's close order.
