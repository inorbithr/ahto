---
kind: study
number: 100
title: A circuit dial fails after sixteen tries because go-libp2p rate-limits circuits by the relay's address
status: built
date: 2026-12-13
public: true
summary: "The member soak's circuit dial that succeeded 15 of 40 times was go-libp2p's per-source connection rate limit (16 in a burst, then 1 per 5 s) counting every circuit under the relay's own IP address at the node reached; the relay and its reservations were fine. The node now leaves its bootstrap peers' addresses out of that limit."
---

# What was asked

Issue 1607: in `TestStrangerMembers` the case "phone member dials a circuit (QUIC to the relay)" succeeded 15 of 40 times with no strangers, 40 of 40 in other runs. Does the relay refuse a client that reconnects within a second of dropping a circuit, or does the test race its own cleanup?

# What was found

Measured 2026-12-13, one Mac, go-libp2p v0.52.0, `AHTO_STRANGER_SOAK=1`, no strangers. The test now logs every failed try with the relay and connection state.

- Neither of the two guesses. In 32 runs before the fix, 7 ended at exactly 15/40: tries 0 to 14 succeed, every later try fails, in the loaded phase too. It is a count, not a timing race, and a wait after the drop does not help.
- The first failure is `failed to negotiate security protocol: stream reset (remote)` from the node reached (the NAT node); after it the relay answers `CONNECTION_FAILED (203)`, because its stop stream to that node is reset (circuitv2/relay/relay.go, `error reading stop response`, then `handleError(CONNECTION_FAILED)`; the dial is `WithNoDial`, so it needs the existing connection, which was there: the diagnostic showed `relay to NAT node: Connected`, 2 reservations).
- Cause: the node reached accepts a circuit through its upgrader listener, which calls `rcmgr.OpenConnection(DirInbound, ..., remoteMultiaddr)` (p2p/net/upgrader/listener.go:198). The remote address of a circuit is the relay's (`/ip4/<relay>/tcp/<port>/p2p/<relay>/p2p-circuit`), so the resource manager's connection rate limiter charges every circuit to the relay's IP (p2p/host/resource-manager/rcmgr.go:371-388). Its default is 16 in a burst, then 0.2 a second per IPv4 /32, and only loopback is free (conn_rate_limiter.go:10-13, 24-31). The 17th request is refused. The dialing side is charged the same way (p2p/protocol/circuitv2/client/transport.go:64).
- Why only some runs: the test's NAT node bootstraps from one of the relay's addresses, loopback or the machine's LAN address. Over loopback the limit does not apply (40/40); over the LAN address it does (15/40, the first token went to the node's own connection to the relay).
- Not the member lane (study 0095): the lane changes nothing for loopback or circuits, and the failure does not depend on it.

This is a product problem, not only a test one: a phone or a node behind a router receives all its circuits through its relay, so after 16 in a burst it accepts one every 5 seconds, for every member and phone together.

# What was decided

Fix in product, smallest: pass `rcmgr.WithConnRateLimiters` a limiter equal to go-libp2p's default but with the IP of each bootstrap peer exempt (`src/p2p/relayrate.go`). The per-IP connection cap and the gater's `max_conn_rate` stay. Alternatives not taken: switching the limiter off (strangers lose their per-source bound), a setting (more surface for one number).

# What was built

- `src/p2p/relayrate.go`, one line in `src/p2p/node.go`.
- `TestConnRateLimiterExemptsBootstrapRelay`: without the list the relay's address gets 16 of 100 (the behaviour that failed); with it, 100 of 100, another address still 16, loopback free.
- The soak logs each failed try (`failed try N after T: error [relay and node state]`), replacing the last error only.

# Numbers

Phone-circuit case, no strangers, 40 tries a run: before 7 of 32 runs at 15/40 (the rest 40/40); after: 30 of 30 runs at 40/40 (chance of that with the old rate of 7 in 32 is under 0.1 percent).

# Not proven, and left

- A relay found after start (not in the bootstrap list) is still limited; a relay's own address in a DNS name is not exempted (no IP to read).
- The defaults of go-libp2p's limiter are copied into `connRateLimiter` because they are unexported; a version bump should re-check them.
- Nothing was run on a real phone or a remote relay.
