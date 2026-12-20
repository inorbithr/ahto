---
kind: study
number: 134
title: a node never retried its bootstrap peers after start
status: done
date: 2026-12-20
public: true
summary: "Node.Start dialed each bootstrap peer once. A bootstrap peer that did not answer was not a log member, so the expire-tick dial loop never tried it, and the node stayed cut off until a restart. The loop now dials unconnected bootstrap peers with a capped backoff."
---

## What was asked

Issue 1904 (PRD 0017, RFC 0008, ADR 0062): retry bootstrap peers that are not connected, with capped backoff, until one answers; keep the relay reservation when the relay connection drops; a test that fails on main.

## What was found (2026-12-20, main at b13c44cf)

- Seen on a gateway started while its relay's port was closed: `p2p: started without a bootstrap peer`; the port opened about six minutes later; two minutes after that there was still no connection and no new dial. Only a restart recovered it.
- `Node.Start` (`src/p2p/node.go`) dials each `nd.n.Bootstrap` peer once. `goDialMembers`/`dialMembers` (`src/p2p/dht.go`) run on every expire tick but dial only live members of the log; a bootstrap peer that never answered is not one, and a dropped bootstrap connection to a non-member was not redialed either.
- Relay reservation: `relayClientOption` (`src/p2p/relay.go`) uses AutoRelay with a peer source (`relayPeers`, from `relayEntries`, which reads the bootstrap addresses). AutoRelay holds its own candidates, a one-minute backoff and re-reserves when a relay connection drops. No code of ours was missing there.

## What was decided

Extend the dial loop, not a new dialer: `goDialMembers` runs `dialBootstrap` before `dialMembers`, and no longer returns early without a log or DHT (the members step and `saveAddrs` keep their own guards). Backoff reuses `dialTry`, via `failedWithin`, from 30 s up to 2 minutes (`bootRetryMax`), shorter than the 10 minutes for members because a node with no bootstrap peer is cut off. A peer that is connected is only checked; the dials of one run go out at once. Start and the loop share one dial helper (`dialBootstrapPeers`: dial, `nd.boot` record, backoff, `startSync`), and Start's failed dials seed the backoff, so the first loop run does not dial again at once. `bootTried` is guarded by `nd.mu`.

## What was built

`dialBootstrap` and `bootRetryMax` in `src/p2p/dht.go`; `bootTried` and `bootMin` on `Node`. `TestBootstrapRetriedAfterStart` starts a client with its bootstrap peer down (Start fails), brings the peer up on the same address, and waits for the connection through `goDialMembers`, with no restart. With the `dialBootstrap` call removed it times out (the behaviour of main); with it, it passes under `-race -count=5`. `BenchmarkDialBootstrapConnected` measures the tick with every peer connected: 57 ns/op, 0 B/op, 0 allocs/op (the parsed list is cached until SetPeers changes it; an uncached first version cost 3077 ns/op, 1568 B/op, 32 allocs/op). Main has no bootstrap work per tick, so its baseline is zero.

## What stays unproven

Not run against a live gateway and relay. The libp2p swarm has its own dial backoff, so a retry right after a failure can be refused by it; at a 30 s to 2 minute cadence this settles on its own.

## Relay link dropped after start (2026-12-20, second half of issue 1904)

Asked: prove in an in-process lab that a node whose relay connection drops gets a new reservation without a restart.

Found: `TestRelayReservationRenewedAfterLinkDrops` (`src/p2p/relay_test.go`, built on `newRelayMesh`) waits for the NAT node's reservation, closes its connections to the relay, sees the relay drop the reservation (`RelayStats().Reservations` 0) and a member fail to dial the node through the circuit, then waits for a new reservation and a working circuit. It passes on main with no code change, about 10 s per run (AutoRelay's `WithMinInterval(10s)` paces the new reservation), with and without the dial loop (`goDialMembers`) running in the wait: AutoRelay alone re-reserves, because `relayPeers` reads the bootstrap addresses afresh. `-race -count=5` passes. No fix was needed.

Not proven: a relay that is down for longer than AutoRelay's one-minute backoff, and a real network drop. The test does not read the node's announced circuit address: the mesh's NAT node sets `announce`, which replaces the address list (Study 0128 covers the circuit address and identify's disconnect handler).


## The swarm's dial backoff hid a due retry (2026-12-20, main at d7f703f8)

**Found.** Main CI on d7f703f8 failed in `TestBootstrapRetriedAfterStart`: "timed out: the node reaches its bootstrap peer after Start" after 10.1 s. The test passed on the pull request and on main at 61a172b5, but on main it took 5.1 to 7.5 s locally, close to the wait's 10 s limit. The time went into go-libp2p's swarm dial backoff. After Start's failed dial and the loop's first try, the swarm refuses to dial that peer for 5 s and up, whatever `bootTried` says. That backoff grows with each failure to five minutes, longer than `bootRetryMax` (2 min). In a real outage, retries that our backoff found due would still be refused by the swarm, so a peer that came back could wait up to five minutes, not two.

**Built.** `dialBootstrapPeers` clears the swarm's backoff for the peer just before its own paced dial, as `stranger_soak_test.go` does. `bootTried` alone sets the pace now. The test takes 0.05 s (three runs; it was 5.1 to 7.5 s). The test and `TestRelayReservationRenewedAfterLinkDrops` pass with `-race -count=8`, `./src/p2p` passes in full, and `BenchmarkDialBootstrapConnected` gives 66.9 ns/op, 0 B/op, 0 allocs/op (a connected peer is never dialed, so the clear never runs on the tick).
