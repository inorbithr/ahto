---
kind: study
number: 96
title: Strangers that start a handshake and stop are bounded by the handshake timeout and the inbound cap, not by the per-IP cap or the rate limit
status: built
date: 2026-12-12
public: true
summary: "The half-open QUIC handshakes in the pairing soak come from the joiner's dial when it knows both a QUIC and a TCP address (the losing transport is cancelled); a stranger load of up to 2000 handshakes holds 128 at once (the resource manager's inbound cap, +515 goroutines, +14 MiB heap) and ends 3.5 to 4 s after the strangers go silent, so no limit changes."
---

# What was asked

Issue #1592, follow-up to Study 0087 (PRD 0013, RFC 0051, ADR 0008): find which client path in
`TestPairingSoak` leaves a server-side QUIC handshake half-open, measure a load of strangers that
start a handshake and stop, and say whether the handshake timeout and the connection limits bound
it. Change a limit only if the numbers show a need.

# What was found

## Which client path

Method: the pairing rig of `join_test.go` (admin plus one joiner on loopback, both transports), the
same attempt loop as the soak, a goroutine profile after every attempt, counting groups that hold
`crypto/tls.(*serverHandshakeStateTLS13).readClientCertificate` under quic-go. `-race`,
`GOMAXPROCS=2`, 12 binaries at once on a loaded Mac, 1000 attempts each, 2026-12-12.

| What the joiner knows of the admin | Attempts | Half-open handshakes seen right after an attempt |
| --- | --- | --- |
| QUIC and TCP address (the rig's `Connect`, which also uses the peerstore) | 12 000 per setting, three settings of the rig's `Connect` | 32, 47 and 29, 0.2 to 0.4 % of attempts |
| QUIC and TCP, joiner membership sync switched off | 12 000 | 36 |
| QUIC address only (peerstore cleared before each dial) | 12 000 | 0 |
| TCP address only | 6 runs of 1000 finished, the others stopped on `no addresses` | 0 |

- The joiner's address checks (`InterceptAddrDial`) fired exactly once per address and attempt: 1000
  QUIC and 1000 TCP per 1000 attempts, and no dial from the background (membership sync, bootstrap
  tick) in that window. The extra handshake is the joiner's own dial.
- In every dump the only QUIC goroutines were the listening side's (`Conn.run`, `sendQueue.Run`,
  `baseServer.handleNewConn`, the TLS handshake); the joiner held no QUIC dial at that moment. The
  client had already dropped its side.
- Reading: libp2p dials both transports, QUIC first and TCP after a short delay; under load the TCP
  dial can finish while QUIC is still in its handshake, and the QUIC dial is cancelled. The cancelled
  client never sends its certificate flight, so the server waits for it. This mechanism is inferred
  from the table (it vanishes when only one transport is known), not seen packet by packet.

Not the pairing code: no frame of `src/p2p` is in any of those goroutines, and a joiner that knows
one address leaves none.

## What a stranger load costs

`TestStrangerLoad` (opt-in, `AHTO_STRANGER_SOAK=1`, new in this PR) starts the strangers in a child
process, so the numbers are the gateway's alone. QUIC strangers complete the handshake up to the
client certificate, never send it, and after 1.5 s their socket goes silent (no close frame). TCP
strangers connect and hold (`tcphold`) or close at once (`tcpclose`). Server: both transports, the
default `max_conns_per_ip` 8, `max_conn_rate` off (0) and on (20). n = 1000 strangers per case,
a Mac, no `-race`, Go 1.27.5, go-libp2p 0.52.0, quic-go 0.64.1, 2026-12-12. LAN rows
dial the Mac's own non-loopback address, because the per-IP limit does not apply to loopback.

| Case | Source | Peak goroutines (over baseline) | Held inbound conns | Handshakes in progress | Peak heap | CPU | Back to baseline after strangers stop |
| --- | --- | --- | --- | --- | --- | --- | --- |
| QUIC, rate off | loopback | +515 | 128 | 128 | +14.3 MiB | 0.38 s | 3.5 s |
| QUIC, rate 20 | loopback | +515 | 128 | 128 | +13.7 MiB | 0.42 s | 4.5 s |
| QUIC, rate off | LAN | +515 | 128 | 128 | +13.2 MiB | 0.39 s | 3.8 s |
| QUIC, rate 20 | LAN | +515 | 128 | 128 | +12.7 MiB | 0.42 s | 3.8 s |
| TCP held, rate off | loopback | +259 | 128 | 0 | +4.3 MiB | 0.51 s | 15 s |
| TCP held, rate 20 | loopback | +83 | 40 | 0 | +3.5 MiB | 0.35 s | 15 s |
| TCP held, rate off | LAN | +19 | 8 | 0 | +3.0 MiB | 0.30 s | 14.9 s |
| TCP held, rate 20 | LAN | +19 | 8 | 0 | +3.0 MiB | 0.34 s | 15 s |
| TCP closed at once | loopback, LAN | +3 to +107 | 0 to 59 | 0 | +3 MiB | 0.05 s | 0 s |

Scaling: with n = 500, 1000 and 2000 the QUIC peak stayed at +515 goroutines and 128 handshakes in
progress; RSS rose by about 20 MiB once and did not grow with n. The goroutine count is about 4 per
half-open QUIC handshake (`Conn.run`, `sendQueue.Run`, `handleNewConn`, the TLS handshake).

- The 128 is the resource manager's system inbound-connection count (`NumConnsInbound`, read from
  the resource manager's system scope while the load ran); TCP on loopback stops at the same 128.
  It is autoscaled from the machine, so it differs on other hosts.
- TCP: the per-IP cap (8) bounds a source on a non-loopback address to 8 held connections; the rate
  limit bounds a loopback source to 40 (burst of twice 20). The held ones end at libp2p's 15 s accept
  timeout.
- QUIC: neither the per-IP cap nor `max_conn_rate` changes anything. The gater's accept check runs
  before the TCP security handshake; a QUIC handshake is in progress inside quic-go before libp2p
  sees the connection, so the numbers are the same with the limits on and off. The bound is the
  system inbound count plus quic-go's handshake idle timeout (5 s default; 3.5 to 4.5 s measured from
  the last packet).

# Decision

No limit changes. The handshake timeout ends every stranger's handshake (QUIC about 4 s, TCP 15 s),
memory and CPU are small and flat in n (a one-off +14 MiB heap, 0.4 CPU seconds per burst of 1000),
and goroutines return to the baseline in every case. The per-IP cap and the rate limit bound TCP
strangers as designed.

What the numbers do show, and this PR does not change: QUIC strangers are not limited per source, so
one host can keep the system's inbound slots (128 here) occupied by restarting a burst every few
seconds. Whether that refuses a member's new inbound connection during the burst was not measured
here (follow-up); a fix would need a per-source check before the QUIC handshake, which go-libp2p does
not offer today, not a different number in `limits`.

# What was built

- `src/p2p/stranger_soak_test.go`: `TestStrangerLoad` and its child `TestStrangerChild`, opt-in with
  `AHTO_STRANGER_SOAK=1` (`AHTO_STRANGER_N`, `AHTO_STRANGER_HOST`), following the pattern of
  `AHTO_RELAY_PERF` in `relay_perf_test.go`; it reuses `inboundConns` and `rssKiB`. Existing
  `TestStrangerSoak` (TCP only, 100 strangers per round) is unchanged.
- `go.mod`: `quic-go` moves from indirect to direct (the test dials it).
- `src/p2p/join_test.go`: the comment on the soak's wait names the path.

# What stays unproven

- The cancelled-loser mechanism is inferred, not traced per packet.
- Numbers are from one Mac on loopback and its own LAN address, not a remote host with real loss and
  round-trip times, and not under `-race`.
- A member's inbound connection during a QUIC flood; the system inbound count on other hosts.
