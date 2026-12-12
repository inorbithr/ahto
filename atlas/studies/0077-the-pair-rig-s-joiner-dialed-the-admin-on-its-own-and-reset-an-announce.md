---
kind: study
number: 77
title: The pair test rig's joiner dialed the admin through its DHT and reset an announce in flight
status: built
date: 2026-12-12
public: true
summary: "newPairRig listed the admin as a bootstrap peer of a joiner whose DHT was on, so the DHT dialed the admin on its own schedule; the admin keeps one pairing connection per peer, so such a dial replaced the one Announce used and reset its stream (CI: stream reset, want invite_revoked); the rig's joiner now has no DHT and announce and the admit rig share one settle helper."
---

# What broke

On CI (check-full, Linux, `go test -race` of the whole package, 2026-12-12)
`TestPairingRefusesRevokedAndExpiredInvites` failed with `p2p join: stream reset: connection closed:
EOF, want invite_revoked` after 5.31 s, and `TestAdmitMemberChecksThePendingRequest/empty_key` failed
with `EOF`. Both pass locally; both use `newPairRig` in `src/p2p/join_test.go`.

# Evidence

The rig lists the admin as a bootstrap peer of the joiner (its own gater only dials listed peers) and
the joiner's DHT is on by default. `newDHT` (`src/p2p/dht.go`) hands the bootstrap list to the DHT,
which dials it on its own schedule. A temporary `println` in `pairing.register` (`src/p2p/pairing.go`)
and in `announce` showed, on a quiet machine (2026-12-12): a connection from the joiner registered
before the first announce in every test run, so the first announce waited the 5 s first-message window
(`PairingFirstMessage`) for that stray connection to close (the test took 5.2 s); and in one run two
registrations 10 ms apart. `register` replaces a peer's earlier connection and closes it, so a DHT dial
landing while an Announce is in flight closes the Announce's connection: the failure above. Under CI
load the dial and the announce interleave. Node `Start` is not called by the rig, so it is not the
dialer; the 30 s `expire` ticker is too slow to matter.

The second failure: with the stray dial gone the exchanges finish faster, and `newAdmitRig` then set
`pair.now` while the admin's `handleJoin` goroutine could still be in `pairing.add` (the race detector
reported it). Announce returns when the joiner has the answer, not when the admin's handler is done.

# Decision and fix

Test code only; the admin's one-connection-per-peer rule is the intended pairing behaviour. The rig's
joiner has `DHT` off, keeping the bootstrap entry its gater needs. `announce` and `newAdmitRig` share
`pairRig.settle`, which waits for the pairing connection to be gone (the handler's last step) before
a test reads or swaps admin state. `TestPairingRefusesRevokedAndExpiredInvites` went from 5.2 s to
0.14 s.

# Not proven

The CI failure itself was not reproduced; the stray dial and the replace are shown directly, the
interleaving that makes CI fail is inferred. `TestServerDrainEndsWatchers` failed once in a full
package run in the same session (`NotFound` instead of `Unavailable`), passed 30 of 30 alone, and
does not use the rig: a separate flake.

# Where it landed

The test fix reached main with the phone link hub (PR #1560, which carried it); this study is
the record of the cause. The product side of the same finding, a second connection from the same
peer resetting a join in flight, is issue #1572.
