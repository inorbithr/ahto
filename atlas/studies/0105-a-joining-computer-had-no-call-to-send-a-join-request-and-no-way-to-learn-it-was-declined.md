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
