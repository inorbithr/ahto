---
kind: study
number: 105
title: A joining computer had no call to send a join request and no way to learn it was declined
status: built
date: 2026-12-13
public: true
summary: "Issue 1626: a desktop client could show six digits for a phone but a second computer had to have its peer id pasted. AnnounceJoin on P2PService now calls Node.announce, and GetJoinStatus tells the joiner pending, admitted, declined or expired."
---

# What was asked

Issue 1626 (PRD 0013, RFC 0051, ADR 0008): one rpc `AnnounceJoin{network, invite, name, device_kind}` returning `{compare_code, admin_peer_id}` that calls `Node.Announce`, with the join reasons as typed errors, a status the joiner can read to see a decline, the same grant as `JoinNetwork`, and the restart case handled.

# What was found

Read on 2026-12-13 against main `5d71ab05`.

- `Node.Announce` (`src/p2p/join.go`) is the only joiner path; its callers were tests and the phone library. `JoinNetworkRequest` has no compare code.
- The admin lists a request in `ListJoinRequests` and `WatchJoinRequests` (`src/p2p/joinservice.go`). `DeviceKind` had phone, tablet, laptop and server: no computer.
- `JoinNetwork` calls `Server.Reconfigure`, which saves the settings and reloads the node list in process, so the network runs when it answers; `restart_required` is true only when the reload failed (`src/p2p/reload.go`, `reconfigured`).
- No call declines a request. The admin's decision lives in its log: `ActRevoke` of a peer the log never named is a valid entry (`members.go`, `apply`), and `Policy.decided` already treats it as settling the request.
- A decline could not reach the joiner: the pairing connection closes after the exchange, and a revoked peer is refused at the gater unless an invite is live, when it is let in as a pairing peer (`gater.go` `InterceptSecured`, `InterceptUpgraded`). The joiner's own log never receives the entry. So a status that shows declined needs a question to the admin, on the join stream, while the gate is open.
- The pairing resource manager allows one join stream per pairing connection and only `join` and identify, so the question rides the join protocol (a kind byte of 255 in the first message) instead of a new protocol.
- The grant table is generated from the `needs` option (`docs/grants.md`, `TestGrantsDoc`); `TestEveryRpcAuthorize` checks every rpc against its need.

# What was decided

- `AnnounceJoin` and `GetJoinStatus` on `P2PService`, both `NEED_ADMIN` like `JoinNetwork` (`network.admin`); `AnnounceJoin` is `secret` (the invite).
- `GetJoinStatus` rather than a field on `ListNetworks`: it may ask the admin over the network, which a list read must not, and it needs the request the node announced, which a network view does not keep. Not a watch: a person polls, and the admin limits a peer to one question per 10 seconds.
- `DEVICE_KIND_COMPUTER = 5` added at the end of the enum; no renumbering.
- Declined means the admin's log revokes the peer. No new decline rpc; the log is already the record and `Policy.decided` the check.
- The joiner finds the admin in the invite's bootstrap addresses (`InviteInfo.Bootstrap`, set by the CLI's `openInviteInfo`).
- Restart: the in-process reload already runs the network; for a saved, not started network the typed `network_not_running` with `restart_required` metadata, then it works after the restart.

# What was built

`proto/ahto/p2p/v1/p2p.proto` (two rpcs, messages, `JoinState`, `DEVICE_KIND_COMPUTER`), generated SDKs and docs; `src/p2p/join.go` (`announce`, `JoinStatus`, `queryJoin`, `answerJoinQuery`), `src/p2p/joinservice.go` (the two handlers, `joinReasonStatus`), `src/p2p/gater.go` (`Policy.standing`), `src/p2p/pairing.go` (reasons), `cli/p2p_invite.go` (bootstrap in `InviteInfo`), `docs/p2p.md`, RFC 0051 status log, `InviteJoin.tla` comment.

# Proof

Tests in `src/p2p/invite/announce_test.go` and `src/identity/needs_test.go` (none compiled before the change, as the rpcs did not exist): a computer announces and the admin lists name, kind computer and the same code; pending, declined and admitted reach the status; wrong, expired, revoked invite, a bidi name, no device kind and an already member give typed reasons; a saved network not started gives `network_not_running`; a gone admin gives `admin_unreachable`; a member, network reader or phone link is refused both rpcs.

Numbers on loopback (Apple M-series, 14 cores, `-benchtime=200x`): `BenchmarkAnnounceJoin` about 1.4 ms/op, 317 KB/op, 3508 allocs/op (dial, join exchange, compare code); `BenchmarkGetJoinStatus` (the cached read between admin questions) about 1.6 us/op, 489 B/op, 7 allocs/op.

# What stays unproven

- Against a real second gateway process and over a relay; only loopback was run.
- An admin client with a Decline button: until one signs the revoke entry, declined is reached by `ahto p2p revoke <peer id>`.
- A decline after the invite ended: the joiner reports expired.

# Review fixes (2026-12-13)

- A wire `JoinAdmitted` is refused in `queryJoin`: an admitted peer is no pairing peer, so the admin never answers it, and admitted comes only from the joiner's own log. Test `TestJoinStatusRefusesWireAdmitted` (a peer that answers admitted).
- `JoinStatus` no longer holds `nd.join.mu` across the network query: it sets `checked`, copies the admin, unlocks, queries, locks again and stores the answer only if the record is still the same one. Test `TestJoinStatusDoesNotHoldLockDuringQuery`: a second status and a new announce return while a query waits for the admin.
- `AnnounceJoin` tries at most four bootstrap addresses (`maxAnnounceAddrs`) under one `context.WithTimeout(ctx, PairingLife)`. Test `TestAnnounceJoinTriesFourAddresses`.
- The status query has its own rate cell on the admin (`joinLimits.status`, one per peer per `JoinPeerInterval`), charged after the kind byte is read; an announce is charged only when it is one. Test `TestStatusQueryDoesNotSpendAnnounce` (fails against the single cell with join_rate_limited).
- A formerly revoked or expired member that announces again reads declined at once; documented on `JOIN_STATE_DECLINED` in the proto (comparing revoke time with announce time was not done: the log entry's time is the CA's clock, the announce is the joiner's).
- `queryJoin` no longer calls `ClosePeer` (which drops every stream to the admin): `closeIdleConns` closes only connections whose streams are all the finished join stream. Test `TestJoinStatusKeepsOtherStreamsToAdmin`.
- `joinReasonStatus`: no other code or phone path maps a joiner's refusal reason to a gRPC code (`JoinNetwork` uses `Coded` on settings errors only), so there was nothing to fold it into.
- Still open: the joiner record and the admin's request table are in memory, so a gateway restart loses the record (`GetJoinStatus` answers unspecified and the compare code is gone); tests not added: a code mismatch by a man in the middle, a wrong-network invite, status expired by time, a flood on the query branch, a restart; the public-mode refusal for the two rpcs and a real relay were not run. Exposure of AnnounceJoin as an MCP tool is left as it is.

# Flaky TestJoinStatusKeepsOtherStreamsToAdmin (2026-12-14, issue #1670)

- Seen: CI on two unrelated PRs (main 6eec19da and 369b9b91) failed once each with "the query closed a connection that carries another stream" (`joinstatus_test.go`, the `conn.IsClosed()` check).
- Cause: the test raced its own setup, not the joiner's `closeIdleConns` (`src/p2p/join.go`, which skips any connection holding a stream other than the join protocol; it read a registered stream and kept the connection in every run). The test opens its extra stream from the admin and checked `conn.IsClosed()` (the admin-side object of that connection) after `JoinStatus` returned. By then the joiner had closed its join stream, the admin's `handleJoin` drain read ended, and its `defer nd.pair.finish(pc)` (`src/p2p/join.go:112`, `src/p2p/pairing.go` finish) closed every connection of the pairing slot, including the one carrying the test's stream. That close is the intended end of a join exchange; whether it ran before the check depended on scheduling.
- Evidence: 600 runs of the old test (6 parallel processes x 100, `GOMAXPROCS=2`, `-race`, plus the whole package running) did not fail; the same old test with a 300 ms sleep before the check failed 5 of 5 runs with the same message. The race is the check's timing against the admin's close.
- Fix (test only, no product change): the admin's join handler in the test holds its answer back; the test checks the connection while the query is in flight (after `closeIdleConns` and the new join stream reached the admin), then releases the answer and checks the state. A mutant of `closeIdleConns` that closes every connection fails the new test 5 of 5, so it still guards the rule. New test: 50 runs `-race -count=50 GOMAXPROCS=2` pass, and 6 parallel processes x 50 plus the package run pass.
- Not changed: the admin closes a pairing peer's other connections when a join exchange ends. A pairing peer is no member and gets no other service from the admin, so nothing live is cut; stated here so it is not mistaken for the cause.
- Open PR #1678 (pairing.go keep/gone/register and pairslots_test.go) touches no file of this change; it does not alter `finish` timing at the end of the exchange, so it needs no rebase onto this.

# Decline and re-announce (issue 1650, 2026-12-16)

Read on main `06d29de5`. Two gaps a desktop client found: the admin could only admit (declining meant `ahto p2p revoke` by hand), and a joiner that restarted lost its record and was refused `join_rate_limited` for 10 s when it announced the same request again.

Found: `answerJoinQuery` (`src/p2p/join.go`) already reads a revoked peer as declined, and `signEntry` (`cli/p2p_members.go`) is the one implementation of admit and revoke, so a decline is a revoke through the existing code plus dropping the request. The limit sits in `joinExchange` before the invite is opened.

Decided and built: `DeclineJoinRequest` (proto, `src/p2p/joinservice.go`) calls the new `Ops.Revoke`, which the gateway fills with `signEntry` (`cli/p2p_invite.go`). The announce limit is kept for every peer without a waiting request under the same name (a map read, before any signature check); a peer with one passes the limit, and the invite id must also match once the invite is opened. The new exchange replaces the waiting request through `pairing.add`, so the admin lists one request and both sides show the new compare code. The issue asked for the same code: that is not possible without keeping the joiner's nonce, so the request is replaced instead. Flood limits for new requests and the failed-check buckets are unchanged.

Tests: `src/p2p/joindecline_test.go` (decline end to end to the joiner reading declined, typed refusals, re-announce replaces the request, another name or invite stays limited); `TestJoinPeerRate` now uses another name for its second announce.

Not proven live; not built: the optional file that keeps the joiner's record across a restart.
