---
kind: study
number: 98
title: A revoked peer is told with the signed revoke entry before its connection is closed
status: built
date: 2026-12-13
public: true
summary: "The cut of a revoked peer now sends it the CA-signed revoke entry on the connection it already has (at most 2 s), so a phone learns 'revoked' in milliseconds and can verify it; the path opens no other protocol or data."
---

# What was asked

Issue 1596 (PRD 0013, RFC 0051, ADR 0008): when an admin revokes a member, `cutIfDenied`
(`src/p2p/node.go`) closes the peer's connections before it can sync the entry that revokes it. The
peer's log still says admitted, so the cut looks like a lost network: a phone waits, retries for
about 40 s and never learns why. Pick the smallest safe fix, state and test that it opens nothing
else to a revoked peer.

# What was found

Read 2026-12-13 on main `bad06374`:

- `enforce` and the connect event call `cutIfDenied`, which calls `ClosePeer` (`node.go`, `cutIfDenied`).
  `handleSync` does the same for a sync from a denied peer, so a revoked peer cannot pull the log
  first today.
- A reconnect is refused at `InterceptSecured` (`gater.go`) before any stream, so after the close
  there is no path to tell the peer anything.
- The members log keeps the revoke as an entry signed by the CA or an admin key (`Entry.verify`,
  `members.go`); `Member.Since` is its index. One entry is about 400 bytes and checks without the
  rest of the chain, against the CA key the phone pinned at join.

Options:

| Option | What it opens to the revoked peer | Verifiable | Verdict |
| --- | --- | --- | --- |
| (a) let it pull the log once before the cut | a sync stream, and every entry past its own head, including admits made after the revoke (member names, roles) | yes, it appends the entries | larger: needs a cut-off at the revoke index, a second inbound path and a second window on a connection the gater was meant to refuse |
| (b1) end the phone stream with a reason word | nothing | no: a bare word from whoever closed it | refused by the issue |
| (b2) the node sends the signed revoke entry on the connection the peer has, then closes | nothing inbound: the node writes, the peer sends nothing the node reads but its close | yes, against the CA key | chosen |

# Decision

(b2). In `cutIfDenied`, a peer the log names as revoked gets one stream of the new protocol
`/ahto/<network>/revoked/1.0.0` opened by the node itself on the existing connection (no dial, relayed
connections allowed through the existing `limitedProtocols` list), carrying one JSON entry. The node
waits at most `RevokedNoticeTimeout` (2 s) for the peer to close its side, then `ClosePeer`. A peer
that does not speak the protocol answers "not supported" at once, so it is closed without delay.

What it opens, and the test that shows it (`src/p2p/revoked_test.go`):

- No inbound protocol: the node registers no handler for it unless the program asks
  (`Node.OnRevoked`, for a phone or a node that wants the notice); the node never reads from the
  revoked peer except its close, one byte at most.
- No data: the peer gets one entry it already could have held (its own revoke). During the window
  the log, the phone stream and other protocols are refused as before (`TestRevokedWindowOpensNothingElse`).
- The window itself was a hole the first version had: `changed` pushes the log to every connected peer after `enforce`, and the peer being told was still connected, so the test found the whole log on the revoked phone in 1 run of about 3. `goSync` now skips a peer with a notice in flight; `TestRevokedWindowOpensNothingElse` passes 20 of 20 under `-race`.
- Bounded: 2 s, measured 2.04 s from the revoke to the close with a peer that never answers; the
  connection is gone after and a reconnect is refused. One notice per peer in flight.
- A stranger gets nothing: no entry exists for a peer the log does not name as revoked, and a
  stranger's own notice is dropped (`TestRevokedNoticeRefusesWhatIsNotASignedRevoke`: a forged
  signature, another peer, a non-revoke, another network, a signer that is not the CA or an admin the
  log knows, an entry older than the node's latest admission, and an oversize body).
- Over the relay: the same stream crosses a circuit (`TestRevokedPhoneLearnsOverTheRelay`). Every
  node that cuts the peer sends the notice, so a relay that cuts first tells the phone too; the relay
  ACL and the reservation cut are unchanged.

Time to learn, Mac, in process: 4.4 ms direct and 2.6 ms over a circuit from the revoke being applied
to the phone holding a verified entry; bound 2 s.

Perf: no hot path changed. `Allowed` runs first and is untouched; the notice is on the denied path
only. `BenchmarkGaterSecured` main and branch: 62 ns/op member, 52 ns/op stranger, 32 and 16 B/op, 2
and 1 allocs/op, both.

# What was built

`src/p2p/revoked.go` (`tellRevoked`, `OnRevoked`, `Log.VerifyRevoked`, `Log.revokeEntry`), a call in
`cutIfDenied`, `"revoked"` in `limitedProtocols`, the tests, and a dated section in RFC 0051.

# Review fixes (2026-12-13)

1. "Opens nothing else" was only partly proven: the authority, fetch and lease refusals in the window
   test were vacuous (no such handlers in that rig), and the lease, co-sign and raft handlers gated on
   `voter(remote)`, the certificate's key set, not on membership. `authority.Layer.Gate` now makes the
   node's `Allowed` a second condition of `voter` (the one place all three ask), wired in
   `cli/identity.go`. `TestGateRefusesARevokedVoter` registers the real lease and co-sign handlers and
   the authority listener, shows each answers the peer while it is allowed and none does once it is not.
   The vacuous loop is removed from the window test.
2. Replay: an old revoke verifies on a phone re-admitted but not yet synced. Rule for clients, in
   `docs/p2p.md` and RFC 0051: the notice is a hint; re-sync the log before logging out or wiping, and
   never delete or replace a key on the notice alone.
3. `goSync` checked the window in the caller, before the goroutine that starts the sync; a window
   marked in between was missed. The check now runs inside the held func, under `nd.mu`, the lock
   `tellRevoked` marks the window under. `TestRevokedWindowOpenedAfterGoSyncStopsTheSync` marks the
   window after `goSync` returned and sees no sync start. A sync whose stream was already open when
   the window began is not stopped.
4. `TestRevokedManyPhonesLeaveNothingBehind`: 20 phones revoked at once, half take the notice, half
   hold it to the bound: all cut and told in 2.02 s, no notice left in flight, goroutines 1045 before
   and 875 after (Mac, -race).
5. `servePhone` refuses a revoked peer at `src/p2p/phonestream.go:97`.

# What stays unproven

- A phone that was offline when it was revoked, or whose connection dropped before the cut, still
  learns nothing: the gater refuses it before a stream. That needs a bounded notice-only connection
  and is a follow-up (RFC 0051).
- The v2 log: its revokes (`KindRevokeNode`) are not sent; a v2-only network cuts as before.
- A delegated admin's revoke verifies only when the phone's log already holds the delegation;
  otherwise the notice is dropped and the phone behaves as before.
- A real phone and a real mobile network; the app must register the handler.
