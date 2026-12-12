---
kind: study
number: 76
title: A stranger could hold the pairing slots, and an invite holder the join-request slots
status: built
date: 2026-12-12
public: true
summary: "While an invite was live, 8 strangers held every pairing slot for 5 s each with no proof of an invite, and three made-up peer ids from one host filled an invite's 3 request slots; a newcomer now takes the oldest idle slot after 1 s, one invite lists one request per source IP, a relayed connection no longer shares the relay's IP bucket, and the forwarder and relayed-stranger cases have tests."
---

# What broke

Found in the security read of #1548 (RFC 0051 step 6d), issue #1562.

1. `pairing.register` (`src/p2p/pairing.go`) refused the ninth pairing connection. A stranger
   that connected while an invite was live held one of the `MaxPairingConns` (8) slots until
   `PairingFirstMessage` (5 s), proving nothing, so 8 strangers every 5 s kept the phone out.
2. `pairing.add` capped an invite at `MaxJoinPerInvite` (3) pending requests and let one peer id
   replace its own. Peer ids are free, so a holder of the live invite filled all 3 with made-up
   ids and the real device got `join_requests_full` until they expired (10 min) or were dismissed.
3. No test had a forwarder between phone and admin, or a stranger on a relayed (Limited)
   connection.

Reading the code for item 3 found a fourth thing: `handleJoin` keyed the per-IP failed-check
bucket by `ipKey(conn.RemoteMultiaddr())`. For a relayed connection that address begins with the
relay's IP, so every relayed peer shared one budget of `JoinFailedPerIPPerSecond` (2 per second)
and one stranger over the relay could close the checks of the real phone behind it.

# Decision

1. Keep the 5 s first-message window and make slots scarce-proof instead. A shorter window
   hurts exactly the device that must not be hurt: the window starts after the secured
   handshake, and a phone on mobile data or a relay may need several round trips with
   retransmits before the first frame. Reserving slots for peers that sent a join frame does not
   help either: the frame is the first thing a stranger can send, and it costs it nothing. So a
   newcomer to a full table takes the slot of the oldest connection that has opened no join
   stream and has held its slot for `PairingMinHold` (1 s). A connection that is joining is
   never taken (its own deadlines bound it: 5 s to the first frame, `PairingLife` in all). With
   no such slot the newcomer is refused, as before. The clock is read only when the table is full.
2. One invite lists one request per sender, and a sender is a peer id or a source (the remote
   IP bucket key `ipKey` already gives: IPv4 per address, IPv6 per /64). A new request replaces
   the sender's earlier one, so a host fills one slot however many ids it makes up, and the other
   two stay for the device. The limits keep their intent (3 per invite, 16 per network, 1
   announce per peer per 10 s, failed checks per node and per IP), and `cellLimit` stays the one
   limiter: nothing parallel was added. The source is stored in the request as a `[16]byte` and
   a length, copied once from the key the handler already holds.
3. A relayed connection has no source: `pairSource` returns nil for `Stat().Limited`, so it uses
   neither the per-IP failed bucket nor the per-source rule.
4. Tests (`src/p2p/pairslots_test.go`): eviction and its refusals; one request per source and the
   three-host residual; the relayed source; the gater registering a relayed stranger whose scope
   still refuses every protocol but join and identify; a forwarder replaying the phone's first
   message over its own connection (the proof names the phone's peer id, so it is refused with
   `signing_proof_invalid`, nothing is listed, and the device's own join then works).

The TLA+ spec `InviteJoin.tla` is unchanged: it caps requests per invite and per network, and
both caps still hold; the replacement only lists fewer requests.

# Not proven, and residual

- Three hosts (three IPs) holding a live invite still fill its 3 slots; the answer stays
  "revoke the invite" (RFC 0051 F10). A device behind the same NAT address as the holder
  replaces, or is replaced by, the holder's request: newest wins.
- Requests over relayed connections have no source, so only the per-peer rule and the cap of 3
  bound them.
- A real stranger over a relay is stopped by the relay's ACL before it reaches the admin
  (`TestRelayRefusesNonMembers`), so the relayed case is tested at the gater and the table, not
  through a live circuit.
- Not run against a live gateway; this is a library limit.
