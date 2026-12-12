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
