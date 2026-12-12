---
kind: study
number: 79
title: the phone stream's lows, streams before hello, a stale gateway id and the per-frame admission
status: built
date: 2026-12-12
public: true
summary: "The security read of the phone stream (RFC 0052 step 3) left four lows: streams opened before the hello were not counted, a hub kept across a Reload named the gateway id it was made with, the admission ran three or four times per frame at about 800 ns and 8 allocations, and the per-stream limiter was a second GCRA; each is fixed or measured here, with tests for the cap races, a peer that never reads and a relayed stream."
---

# What was asked

Issue 1565 (lows from the security read of PR 1563, read 2026-12-12): count streams before
`Attach`; refresh the hub's gateway id on `Swap`; measure and, if the numbers justify it, cache the
per-frame admission; add the missing tests; and fold the per-stream limiter into the node's one
GCRA (owner rule: one implementation of one thing).

# What was found

- `servePhone` (`src/p2p/phonestream.go`) held a goroutine for every stream a member opened until
  the 10 s hello timeout; the caps (2 per peer, 16 in all) were checked only in `Attach`, after the
  hello. libp2p negotiates the protocol lazily, so the handler runs at the stream's first byte.
- `PhoneLink.Follow` kept an existing hub and only set the stream handler; `hub.gateway` stayed the
  id of the node the hub was created with, so a node rebuilt with another key said the old id.
- `peerconn.Wrap` asks the admission before and after each read and before each write: for one frame
  (a 4-byte length, then the body) that is four asks. Measured with the new
  `BenchmarkPhoneFrameRead` on main (Apple M4 Pro, 2026-12-12, count 5, a busy machine): 800 to 945
  ns and 192 B, 8 allocations a frame (`Policy.Allowed` builds a views slice and a role lookup each
  ask, plus the clock). That is the cost, so it is cached.
- `phoneRate` (`phonestream.go`) and `cellLimit` (`connrate.go`) were the same cell rate algorithm.

# Decision and fix

- `PhoneHub.Open` and `Opened`: a per-peer count (2) and a total (16) of streams not yet attached,
  under the hub's one mutex, taken before the hello read and released when `AttachResume` returns.
  A stream over the bound is reset at once and holds no goroutine past the handler's return. The
  count is not keyed by the paired list: Attach still says that.
- `Follow` calls `setGateway` for a kept hub. It is a field write under the hub's mutex, which the
  hello read already holds. PR 1567 also edits `reload.go`; this change touches only
  `phonelink.go`'s `Follow`.
- `phoneAdmit` caches a yes per stream: valid while the node's policy pointer is the same and for 1 s
  at most (a member's expiry is time, a revoke makes a new policy). A no is never kept. After:
  about 130 to 290 ns, 0 allocations a frame (same bench, same machine, noisy). The cost is a
  revoke by a mutated log under an unchanged policy pointer, bounded at 1 s.
- `newPhoneRate` is now `newCellLimit(interval, burst, 1)` with `allowOne`; the numbers are the same
  (10 answers a second, burst 20; 4 detail requests a second, burst 4; 20 frames a second, burst 40).
  `BenchmarkPhoneRate` went from about 2.5 ns to 6 to 8 ns (an atomic CAS instead of a plain
  write); three calls a frame add about 15 ns against the admission's 500 or more saved.

# Evidence

`TestPhoneStreamOpenCapBeforeHello` and `TestPhoneStreamOpenCapOverCircuit` (direct and relayed),
`TestPhoneHubCapsUnderRace` (256 goroutines on `Open`, then on `Attach`: exactly 16 in, at most 2 a
phone), `TestPhoneStreamWriteToNonReader` (a phone that never reads is dropped, goroutines back to
base) and `TestPhoneLinkSwapRefreshesGatewayID`. With `Open` disabled the cap tests fail.

# Not proven

- `TestPhoneStreamWriteToNonReader` shows a phone that never reads is dropped within bounds; it does
  not isolate the write deadline from the full out queue, which end the same stream.
- A node rebuilt with another key is tested by setting a stale id on the hub, not by a real Reload.
- No live phone, relay or carrier path.
