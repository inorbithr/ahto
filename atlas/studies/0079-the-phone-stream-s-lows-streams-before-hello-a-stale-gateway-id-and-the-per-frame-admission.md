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
  Security read, must-fix (2026-12-12): the first version counted any admitted member, so 8 non-phone
  members with 2 silent streams each filled all 16 and, reopening at each 10 s hello timeout, kept
  the real phone reset on every dial. `Open` now refuses a peer not in `h.paired` (one map lookup
  under the lock it takes), so only a paired phone holds a place. A paired phone at its cap of 2
  ends its oldest unattached stream and takes the place, so a burst redial is not reset while the old
  handler unwinds, nor held off for up to 10 s by a half-open stream. The count is also released at
  the first failure (a dead read, a bad hello), before the reset, not at the handler's return.
- `Follow` calls `setGateway` for a kept hub. It is a field write under the hub's mutex, which the
  hello read already holds. PR 1567 also edits `reload.go`; this change touches only
  `phonelink.go`'s `Follow`.
- `phoneAdmit` caches a yes per stream: valid while the node's policy pointer is the same and for 1 s
  at most (a member's expiry is time, a revoke makes a new policy). A no is never kept. After:
  about 130 to 290 ns, 0 allocations a frame for the admit and read check (the first bench reused
  its body buffer and skipped the deadline, so it was not the real path). `BenchmarkPhoneFrameRead`
  now reads as `servePhone` does (deadline, length, a body slice of its own): 169 ns, 516 B, 2 allocs
  before the header moved out of the loop, 164 ns, 512 B, 1 alloc after (count 5, M4 Pro). The one
  allocation left is the body slice: the hub keeps an answer frame until the app has it (the event
  holds the bytes without a copy), so a reused buffer would need a copy of every answer; that copy
  and the slice are the same cost, and a ping or empty frame is rate-limited to 20 a second. What the
  cache costs: for at most 1 s, a revoked member (log changed, policy value unchanged) still receives
  item frames and its answers still reach `HandleFrame` (it checks `h.conns`, not membership). The
  app verifies the signature and its own device list, so this is accepted (RFC 0052 status log).
- `newPhoneRate` is now `newCellLimit(interval, burst, 1)` with `allowOne`; the numbers are the same
  (10 answers a second, burst 20; 4 detail requests a second, burst 4; 20 frames a second, burst 40).
  `BenchmarkPhoneRate` went from about 2.5 ns to 6 to 8 ns (an atomic CAS instead of a plain
  write); three calls a frame add about 15 ns against the admission's 500 or more saved.

# Evidence

`TestPhoneStreamOpenCapBeforeHello` and `TestPhoneStreamOpenCapOverCircuit` (direct and relayed),
`TestPhoneHubCapsUnderRace` (256 goroutines on `Open`, then on `Attach`: exactly 16 in, at most 2 a
phone), `TestPhoneStreamWriteToNonReader` (a phone that never reads is dropped, goroutines back to
base) and `TestPhoneLinkSwapRefreshesGatewayID`. With `Open` disabled the cap tests fail. Added for the security read: `TestPhoneHubOpenRefusesUnpaired`
(8 unpaired identities hammer `Open`, none gets a place, the paired phone gets its two, a redial at
the cap evicts the oldest, a repeated `Opened` is a no-op), `TestPhoneStreamNonPairedMemberTakesNoSlot`
(a real unpaired member's silent streams are reset at once, the paired phone still attaches),
`TestPhoneStreamOpenCapBeforeHello` and `...OverCircuit` (a redial at the cap ends the oldest silent
stream at once, direct and relayed) and `TestPhoneAdmitRevokeWithinTTL`.

# Not proven

- `TestPhoneStreamWriteToNonReader` shows a phone that never reads is dropped within bounds; it does
  not isolate the write deadline from the full out queue, which end the same stream.
- A node rebuilt with another key is tested by setting a stale id on the hub, not by a real Reload.
- No live phone, relay or carrier path.

# 2026-12-13: TestPhoneStreamOpenCapBeforeHello failed under a loaded race run

Asked: the test failed once in CI (`the stream stayed open`, full `./src/p2p` race run), and passed
alone with `-race -count=30`.

Found: the product code is right. `PhoneHub.Open` (`src/p2p/phonelink.go`) ends the first entry of
`opening[peer]` when a peer is at the cap. The test opened its two silent streams back to back and
treated `held[0]` as the oldest. A stream's handler runs on its own goroutine once the first byte
arrives, so the two handlers can reach `Open` in either order; then the oldest is `held[1]`, the
redial resets that one, and `streamEnded(held[0])` waits out its 5 s bound. The sibling
`TestPhoneStreamOpenCapOverCircuit` already waits for whichever stream ends. Reproduced with the
whole package running in parallel: the pre-fix binary failed 1 in 100 runs at `-cpu 2` (and 1 in 150
in an earlier pass); `-cpu 1` and unloaded runs never failed.

Decided: a test fix. The test opens each stream and waits for the hub to count it before the next, so
the order is the test's, not the scheduler's. The wait for the reset is an event with a 30 s bound
(was 5 s) in `streamEnded` and in the circuit test, so a slow run is not a failure.

Built: `src/p2p/phonestream_test.go` only. Numbers are in the pull request.
