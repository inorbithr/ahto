---
kind: study
number: 78
title: A second connection from the same peer reset a join in flight, because register replaced any pairing connection
status: built
date: 2026-12-12
public: true
summary: "pairing.register replaced the old pairing connection of a peer with the new one even when the old one carried a join, so the joiner's Announce failed with a stream reset; register now keeps a joining connection and refuses the newcomer, and replaces only an idle one."
---

# What was asked

Issue #1572: a second connection from the same peer resets a join in flight (PRD 0013, RFC 0051,
ADR 0008). Fix it so a phone that redials while its first attempt is still being answered
does not lose both.

# What was found

- `pairing.register` (`src/p2p/pairing.go:178`) keeps one `pairConn` per peer. For the same peer it
  built the new connection, stored it and called `finish(old)`, which closes the old connection.
  It never looked at `old.joining`, which `pairingScope.SetProtocol` sets when the join stream opens.
- The caller is the gater's `InterceptUpgraded` (`src/p2p/gater.go`), which returns `register`'s
  result. A false result makes libp2p close that one connection during the upgrade; the peer's
  other connection is not touched. So refusing the newcomer is safe for the connection that
  carries the join.
- Reached by any second connection of the peer while a join is in flight: a DHT or bootstrap dial,
  a simultaneous dial, an app retry. PR #1571 turned the test rig's DHT off for this reason.
- Reproduced 2026-12-12: the new `TestPairingSecondConnectionKeepsJoinInFlight` fails on main
  ("the second connection replaced the one with a join in flight") and passes with the fix.

# Decision

In `register`, under `p.mu`, when `old.joining` is set return false: the old connection stays and
the newcomer is closed by the gater. An idle old connection (no join stream yet) is still replaced,
as before, because a peer that redials after a dropped link must get its slot back at once.
Rejected: refusing every second connection (breaks the redial after a dead link), and queueing the
newcomer (a second pairing connection has no use while the first joins; one join stream per
connection is already the rule).

The fix does not remove the window where `joining` is set a moment after `register` read it: a
connection replaced in that window was idle when judged, and the joiner's stream on it is reset
as it was before. That window is the time between the stream's protocol negotiation and the
admin's scope call, microseconds, and closing it would need `joining` and the peers table under
one lock on the stream path, a new lock on the hot path of every pairing stream open.

# What was built

- `register` checks `old.joining.Load()` under the lock it already holds: one atomic load, no new
  lock, allocation or clock read. `BenchmarkPairingStreamOpen` and `BenchmarkJoinLimits` are
  unchanged (705 B/op, 23 allocs/op and 0 allocs/op).
- Tests in `src/p2p/join_test.go`: a second node under the joiner's key dials the admin
  (a forced dial from the joiner's own host reuses its connection, so it opens no second one);
  with a join in flight the answer arrives and the admin's pairing connection is the same one; while
  idle the second connection replaces the first.
- `atlas/specs/InviteJoin.tla` models requests, not connections: the behaviour it models is
  unchanged and the spec is not edited.

# Not proven

A real phone on a flaky link; the microsecond window above; the interaction with the idle-slot
eviction in #1570, which also edits `register` (whichever lands second merges the other).
