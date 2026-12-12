---
title: go-libp2p limits a QUIC source before the handshake, and a member lane keeps known members connecting when the inbound pool is full
status: built
date: 2026-12-12
public: true
summary: "The reading that no per-source limit covers QUIC came from strangers that always sent from loopback; from a real address 1000 strangers hold 8 slots, not 128. What is real is many addresses filling the pool, which refuses every member (0 of 40); a lane that gives a live member's known source address go-libp2p's allowlist pool lets 7 of 8 member dials through."
---

# What was asked

Study 0091 (PR #1601) reported that the per-IP cap and `limits.max_conn_rate` do nothing for QUIC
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
- **Why 0091 read it the other way.** `TestStrangerChild` bound its QUIC socket to 127.0.0.1 whatever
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
  (IPv4 per address, IPv6 per /64, not loopback, not a relayed address; at most 1024 addresses, the
  oldest goes first). No setting: it only ever adds a second pool for addresses already proven.
- **Rejected: a higher inbound ceiling.** 1024 slots with the same 1000-stranger rounds filled to 1024
  (1022 handshakes, heap +44 MiB, RSS 174 MiB) and members were still refused; it only raises the cost.
- **Rejected: our own Retry or per-source table in `quicreuse`.** Replacing go-libp2p's QUIC
  connection manager would drop its resource manager hook; the limits it has are enough per source.

| Strangers fill the general pool; members from a known address | Before | After |
| --- | --- | --- |
| QUIC dial | 0/2 | 2/2, 2 ms |
| TCP fallback | 0/2 | 2/2, 2 ms |
| reserve | 0/2 | 2/2, 2 ms |
| circuit | 0/2 | 1/2 (circuit note above), 4 ms |

Two runs after gave the same counts. n is small because a member address may open only 16 new
connections in a burst.

Profiles (`AHTO_STRANGER_PROF`, loaded phase, strangers filling the pool), CPU top: `syscall.rawsyscalln`
30 % before, 26 % after; `pthread_cond_wait`/`signal`, `kevent`: the socket and scheduler, not TLS;
0.43 s of CPU in 3.5 s before, 0.72 s in 4 s after (the members' own dials and the lane). Heap in
use after GC: `mallocgc` 3.1 MiB (before), 1.5 MiB (after); no entry from the lane above 100 KiB.
Goroutines returned to baseline in every case.

# What was built

`memberlane.go` and its test (`TestMemberLane`: IPv4, IPv6 /64, loopback, circuit, repeat, bound
and eviction); the soak: `TestStrangerChild` binds to its source address and can repeat rounds,
`TestStrangerMembers` measures members with and without strangers and writes CPU and heap profiles;
docs in `docs/p2p.md` and `docs/networking.md`; the RFC 0051 "Step 5 prerequisite" section.

# What stays unproven

- Many real source addresses: loopback stands in for them; one Mac, no remote host, no packet loss.
- A first-time member, or a phone that changed network, has no lane and waits for the pool.
- Spoofed-source packets were not sent; Retry is read from the source, not exercised.
- A stranger behind the same NAT as a member shares the lane.
- No `-race` run of the load tests (the race run covers the lane's unit test and the existing suites).
