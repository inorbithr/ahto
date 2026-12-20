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
