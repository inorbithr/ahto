---
title: go-libp2p limits a QUIC source before the handshake, and a member lane keeps known members connecting when the inbound pool is full
status: built
date: 2026-12-12
public: true
summary: "The reading that no per-source limit covers QUIC came from strangers that always sent from loopback; from a real address 1000 strangers hold 8 slots, not 128. What is real is many addresses filling the pool, which refuses every member (0 of 40); a lane that gives a live member's known source address go-libp2p's allowlist pool lets 7 of 8 member dials through."
---

# What was asked

Study 0096 (PR #1601) reported that the per-IP cap and `limits.max_conn_rate` do nothing for QUIC
strangers, and the owner is about to open UDP 4100 on the demo host (RFC 0051 step 5). Measure
whether a member is refused while strangers hold the inbound slots, design a per-source limit applied
before the TLS handshake with QUIC address validation, and prove it. PRD 0013, RFC 0051, ADR 0008.

# What was found

Sources: go-libp2p v0.52.0 (`go.mod:21`) and quic-go v0.64.1, read 2026-12-12; numbers from one Mac,
no `-race`, Go 1.27.5, 2026-12-12.

- **The limit exists.** `config/config.go:395-420` gives quic-go a `ConnContext` that calls the
  resource manager's `OpenConnection` before the handshake, and a `VerifySourceAddress` that asks the
  resource manager (`rcmgr.go:350-362`, `conn_limiter.go:304-330`) for QUIC Retry once a source has
  opened half its cap. `OpenConnection` (`rcmgr.go:385-395`) applies a per-source rate limit (burst 16,
  then 0.2 a second) and the per-address cap (`max_conns_per_ip`). Both skip loopback
  (`conn_rate_limiter.go:26-34`). `quicreuse` also asks for Retry past 1000 unverified sources a
  second (`connmgr.go:120-135`). `limits.max_conn_rate` is a separate gater limit that runs only for
  TCP.
- **Why 0096 read it the other way.** `TestStrangerChild` bound its QUIC socket to 127.0.0.1 whatever
  address it dialed, so its "LAN" rows changed only the destination, and loopback is not limited.
  The soak now binds to `AHTO_STRANGER_HOST`.

| Strangers (1000 per round, QUIC, silent after 1.5 s) | Inbound held at most | Handshakes at once | Goroutines | Heap | Back to baseline |
| --- | --- | --- | --- | --- | --- |
| from loopback (not limited; stands in for many addresses) | 128 | 128 | +515 | +14 MiB | 3.5 s |
| from one LAN address | 8 | 8 | +35 | +3.5 MiB | 3.7 s |
| the same, `max_conn_rate` 20 | 8 | 8 | +35 | +3.7 MiB | 3.6 s |

## Member impact (`TestStrangerMembers`)

A relay-role node (QUIC and TCP, member sessions on) and four members; 40 tries per case, each on a
fresh connection; strangers in rounds of 1000 for the whole loaded phase. Success, then p50 / p95.

| Member does | No strangers | Strangers on one LAN address | Strangers fill the pool (loopback) |
| --- | --- | --- | --- |
| QUIC dial | 40/40, 2 / 4 ms | 40/40, 3 / 13 ms | 0/40 |
| TCP fallback dial | 40/40, 2 / 4 ms | 40/40, 4 / 26 ms | 0/40 |
| relay client reserves (QUIC) | 40/40, 3 / 6 ms | 40/40, 5 / 15 ms | 0/40 |
| phone member dials a circuit | 40/40, 5 / 24 ms | see note | 0/40 |

Note: the circuit case succeeds 40 of 40 in some runs and 15 of 40 in others with no strangers at all
(the relay frees a dropped circuit a moment late, as `TestRelaySoak` notes), so it is not a load
number: in the run with strangers it was 2 of 40, with 15 of 40 without them. The refusal when the
pool is full is the system inbound count; TCP is refused with it because the count is shared.

A member's own per-source rate also bites: more than 16 new connections from one address in a
short time are refused (`rate limit exceeded`), which a test that reconnects in a loop hits.

# What was decided

The pre-handshake per-source limit and Retry already exist; building a second would duplicate them
(owner rule: extend what exists). The peer ID is learned in the handshake, so nothing before it can
tell a member from a stranger. The one pre-handshake preference go-libp2p offers is the allowlist
(a source address range with its own pool, tried when the general pool is full), so:

- **Member lane** (`src/p2p/memberlane.go`, `gater.go`, `node.go`): `InterceptUpgraded` adds the
  source address of every live member's inbound connection to the resource manager's allowlist
  (IPv4 per address, IPv6 per /64, not loopback, not a relayed address; at most 1024 addresses).
  Changed after an independent security read (2026-12-12): the address seen least recently goes
  first (a repeat sighting refreshes it, by a counter, no clock read); the new address is added
  before an old one is evicted; the node's enforce pass drops an address when no member recorded
  on it is allowed any more (revoke, ReloadLog, Follow); the allowlist pool is sized by us
  (`laneLimits`: `max_peers` inbound, 128 handshakes at once, instead of go-libp2p's memory-scaled
  defaults, because 1024 sources at 8 connections each could ask for 8192); and it is a setting,
  `limits.member_lane_sources` (default 1024, -1 off), on by default because it only adds a pool
  for addresses a handshake proved and costs 27 ns and no allocation on a known address.
- **Rejected: a higher inbound ceiling.** 1024 slots with the same 1000-stranger rounds filled to 1024
  (1022 handshakes, heap +44 MiB, RSS 174 MiB) and members were still refused; it only raises the cost.
- **Rejected: our own Retry or per-source table in `quicreuse`.** Replacing go-libp2p's QUIC
  connection manager would drop its resource manager hook; the limits it has are enough per source.

Re-run 2026-12-12 with n = 40 per case (the first run had 2). Members dial from the LAN address
(so go-libp2p's per-source limits count them and the lane learns it), strangers come from loopback
in rounds of 1000 (the stand-in for many sources) for the whole loaded phase. A source may open 16
connections in a burst and then one every 5 s, so each try waits 6 s after the last (an earlier
3.3 s pace failed 5 of 40 with no strangers, the rate limit and not the load). "Before" is the same
code with `limits.member_lane_sources: -1`; both ran at once on the one Mac. Success of 40:

| Member does | No strangers | Strangers fill the pool, lane off | Strangers fill the pool, lane on |
| --- | --- | --- | --- |
| QUIC dial | 40 | 22 | 40 (p50 2 ms, p95 6 ms) |
| TCP fallback | 40 | 11 | 40 (p50 2 ms, p95 10 ms) |
| relay client reserves | 40 | 20 | 40 (p50 2 ms, p95 4 ms) |
| phone member dials a circuit | 23 (lane off), 31 (lane on) | 12 | 28 |

The lane-off loaded counts are above zero because the strangers need a few seconds to fill the pool
(the first tries of each case run before it is full); with the pool full, every try failed (0 of 40
in the earlier run). The circuit case has a baseline of 23 and 31 of 40 with NO strangers at all, so it
is not a load number and the lane's effect on it cannot be read; it is filed as issue #1607 (it
is the phone's path). Peak inbound 132 and 133, half-open 128, goroutines +3 and +5, heap 16.2 and
13.9 MiB, RSS 73 MiB in both.

## Benchmarks (`src/p2p/memberlane_test.go`, Apple M-series, count 3)

| Hot path | ns/op | B/op | allocs/op |
| --- | --- | --- | --- |
| `InterceptUpgraded`, member, lane off (the main path plus one nil check) | 7.1 | 0 | 0 |
| `InterceptUpgraded`, member, lane on, known address | 26.9 | 0 | 0 |
| `memberLane.learn`, known address | 22.5 | 0 | 0 |
| go-libp2p `Allowlist.Allowed`, 1024 entries, hit | 2150 | 8 | 1 |
| go-libp2p `Allowlist.Allowed`, 1024 entries, miss | 2900 | 8 | 1 |

`Allowlist.Allowed` is go-libp2p's own read, a linear scan, run once per new inbound connection
only when the general pool's open fails (the pools are full), not for every connection; 2 to 3 microseconds a connection at 1024 entries, well under a handshake. The lane adds
one lock, one map read and no allocation to a member's connection (27 ns). The sighting counter
replaces a clock read. `-race` runs of `Stranger|Gater|Limit|Pairing|Join|Relay|MemberLane` x3 and
the whole package pass.

Profiles (`AHTO_STRANGER_PROF`, loaded phase, strangers filling the pool), CPU top: `syscall.rawsyscalln`
30 % before, 26 % after; `pthread_cond_wait`/`signal`, `kevent`: the socket and scheduler, not TLS;
0.43 s of CPU in 3.5 s before, 0.72 s in 4 s after (the members' own dials and the lane). Heap in
use after GC: `mallocgc` 3.1 MiB (before), 1.5 MiB (after); no entry from the lane above 100 KiB.
Goroutines returned to baseline in every case.

# What was built

`memberlane.go` and its tests (`TestMemberLane*`: IPv4, IPv6 /64, loopback, circuit, repeat, bound,
least-recently-seen eviction, eviction under churn, revoke, restart and off, an exhausted allowlist
pool with a shared-NAT stranger); the soak: `TestStrangerChild` binds to its source address and can repeat rounds,
`TestStrangerMembers` measures members with and without strangers and writes CPU and heap profiles;
docs in `docs/p2p.md` and `docs/networking.md`; the RFC 0051 "Step 5 prerequisite" section.

# What stays unproven

- Many real source addresses: loopback stands in for them; one Mac, no remote host, no packet loss.
- What a public relay still cannot withstand: a many-source flood against a first-time member, a
  phone on a new network, or a freshly restarted relay (the lane is empty until members connect;
  follow-up: seed it from the saved member-addresses file); strangers on a carrier-NAT address that
  once hosted a member (they share its lane); spoofing of known member addresses; a rogue member
  rotating IPv6 /64s (capped per member since the review fixes below); and no added capacity.
- Spoofed-source packets were not sent; Retry is read from the source, not exercised.
- No `-race` run of the load tests (the race run covers the lane's unit test and the existing suites).

# Review fixes (2026-12-13)

A review of the pull request passed it with notes. All were made in one push:

- **Per-member cap.** One member could rotate through IPv6 /64s and fill the 1024-entry table,
  pushing every other member out. A member now keeps at most 6 addresses (`laneAddrsPerMember`);
  the seventh drops that member's own least recently seen address first (`capMember`).
  `TestMemberLanePerMemberCap`: 500 rotated /64s leave 6, and another member's entry stays.
- **learn and prune.** `learn` checked the policy in the gater before taking the lane lock, so a
  member revoked in between could be re-added after `prune` and stay until the next enforce
  (up to 30 s). The lane now asks the policy again under its lock when an address or member is
  new (`memberLane.allowed`, set from the gater). `TestMemberLaneLearnAfterRevoke`.
- **enforce reaches the lane.** `TestMemberLaneEnforcePrunes` starts a node, learns a member's
  address, revokes the member in the policy, runs `enforce` and checks the address is gone and a
  late learn is refused.
- **Setting.** `limits.member_lane_sources`: 0 means the default 1024 and only -1 turns the lane
  off; the docs, `.env.example` and the `newMemberLane` comment say so.
- **Docs.** "What the node cannot withstand" in `docs/p2p.md` now names spoofing of a known
  member's address.
- **Benchmark.** `BenchmarkMemberLaneLearnNewEvict1024` (a new address from a new member at a full
  table, one eviction; Apple M-series, count 3): about 24 microseconds, 1087 B and 50 allocations
  per op, nearly all in go-libp2p's allowlist `Add` and `Remove`, which copy the list. It runs once
  per new member address, not per connection. Main has no lane, so no comparable path exists. The
  known-address benchmarks are unchanged (`learn` 22 ns, the hook 27 ns, 0 allocations).
