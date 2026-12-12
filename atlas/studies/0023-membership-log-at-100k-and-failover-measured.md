---
kind: study
number: 23
title: The membership log at 100,000 entries, and failover with Raft's defaults
status: done
date: 2026-11-27
public: false
summary: "Measured for RFC 0014 chunk e. An append at 100,000 entries went from a full snapshot rebuild to a layered copy-on-write update (6.7 ms to 31 µs). Load was still 646 ms against the 100 ms target, mostly ed25519; a pipelined load (2026-11-30) cut it by a third on a busy 14-core host, and the target still needs a checkpoint. A smaller restored log (2026-11-30) cut the kept heap at 100k from 54 to 42 MiB and what a restore allocates by half. With Raft's default timeouts a failover elected in 1.9–2.7 s, and no node lost its lease."
---

## What was asked

RFC 0014 chunk e is the proof chunk. Its tasks were:

- measure the membership log at 100,000 entries against the RFC's targets: parse under
  1 µs with 0 allocs, one verify about 50 µs, the per-call check under 100 ns with
  0 allocs, and 100,000 entries from a checkpoint under 100 ms and 10 MB;
- measure failover with Raft's default timeouts. The RFC claimed that a failover "costs
  no node its lease", but this had not been measured;
- check the lease rule with a model rather than with examples.

The owner's code rule applies: hot paths allocate nothing, and a change is proven by
pprof and benchstat.

## What was found (2026-11-27)

### Before: every append rebuilt the snapshot

The fixture is `logv2_bench_test.go`, with one key per person so each entry carries a real
signature. At b9fd3c2:

- `AppendV2_100k` cost a full rebuild of every snapshot map per entry, so its cost grew
  with the log.
- `EncodeV2_100k` grew its buffer as it went.

### The change

- **Layered maps** (`src/p2p/layered.go`). Each snapshot map is two maps, `{base, top}`:
  - The keys changed since the last fold sit in `top`, over a `base` that every later
    snapshot shares and nothing writes.
  - When `len(top)+len(changed) > max(64, isqrt(len(base)))`, the two fold into a new
    base. An append is so O(√n) amortized, and a read is at most two lookups.
- **Dirty marks** (`src/p2p/snapshot.go`). The state records which keys each entry
  changed, and the next snapshot is the last one with those keys set again. A change to a
  principal marks the nodes and credential keys bound to it.

### Three allocation costs, found with pprof and removed

The first version made `LoadV2_100k` allocate 418k times against the base's 269k. A
replay takes no snapshot until it ends, yet:

1. Every entry appended to the back-reference lists on its principal: one growing slice
   per principal. These lists now start at the first snapshot, filled from the bound maps
   in one slab per map (`backrefs`). 418k became 320k.
2. Passing a `[]byte` key to a generic `put` converted it to a string, which allocates
   even when the mark map is nil. `putBytes[K ~string]` converts inside the map index, and
   only once the map exists. 320k became 269.3k, the base's count.
3. The mark maps themselves are nil until the first snapshot, so a replay marks nothing.

`pprof -diff_base` was misleading here, because the base binary loaded the fixture
twice. The per-line `-list` output of the two profiles showed the sites.

### After: benchstat

Six interleaved runs each of the binary at b9fd3c2 and the new binary, on one otherwise
idle machine (Apple M4 Pro, 14 cores, `GOMAXPROCS` = 14), Go 1.27.4:

```
goos: darwin
goarch: arm64
cpu: Apple M4 Pro
                    │  e4-base.txt   │             e4-new.txt              │
                    │     sec/op     │    sec/op     vs base               │
AuthorizeV2-14          16.67n ±  7%   21.39n ± 21%  +28.31% (p=0.002 n=6)
AuthorizeV2_100k-14     17.75n ± 28%   21.39n ± 29%  +20.51% (p=0.026 n=6)
AppendV2_100k-14      6716.82µ ± 30%   30.92µ ± 17%  -99.54% (p=0.002 n=6)
EncodeV2_100k-14        7.038m ± 25%   1.477m ± 24%  -79.02% (p=0.002 n=6)
LoadV2_10k-14           76.08m ± 29%   72.96m ± 45%        ~ (p=0.699 n=6)
LoadV2_100k-14          750.2m ± 55%   646.0m ± 24%        ~ (p=0.093 n=6)
geomean                 304.6µ         99.74µ        -67.25%

                    │   e4-base.txt    │              e4-new.txt               │
                    │       B/op       │     B/op      vs base                 │
AuthorizeV2-14            0.000 ± 0%       0.000 ± 0%        ~ (p=1.000 n=6) ¹
AuthorizeV2_100k-14       0.000 ± 0%       0.000 ± 0%        ~ (p=1.000 n=6) ¹
AppendV2_100k-14      8914669.0 ± 0%       547.0 ± 0%  -99.99% (p=0.002 n=6)
EncodeV2_100k-14        97.88Mi ± 0%     19.06Mi ± 0%  -80.53% (p=0.002 n=6)
LoadV2_10k-14           7.890Mi ± 0%     8.216Mi ± 0%   +4.14% (p=0.002 n=6)
LoadV2_100k-14          81.49Mi ± 0%     84.48Mi ± 0%   +3.67% (p=0.002 n=6)
geomean                              ²                 -84.69%               ²
¹ all samples are equal
² summaries must be >0 to compute geomean

                    │  e4-base.txt   │              e4-new.txt              │
                    │   allocs/op    │  allocs/op   vs base                 │
AuthorizeV2-14          0.000 ± 0%      0.000 ± 0%        ~ (p=1.000 n=6) ¹
AuthorizeV2_100k-14     0.000 ± 0%      0.000 ± 0%        ~ (p=1.000 n=6) ¹
AppendV2_100k-14      283.000 ± 0%      5.000 ± 0%  -98.23% (p=0.002 n=6)
EncodeV2_100k-14       42.000 ± 0%      1.000 ± 0%  -97.62% (p=0.002 n=6)
LoadV2_10k-14          27.11k ± 0%     27.13k ± 0%   +0.06% (p=0.002 n=6)
LoadV2_100k-14         269.2k ± 0%     269.3k ± 0%   +0.05% (p=0.002 n=6)
geomean                            ²                -72.62%               ²
¹ all samples are equal
² summaries must be >0 to compute geomean
```

- `AppendV2_100k`: −99.5% time, 8.9 MB to 547 B, 283 allocs to 5.
- `EncodeV2_100k`: −79% time, one allocation.
- `AuthorizeV2`: 17 to 21 ns, 0 allocs. A read can now take two lookups, and this is their
  cost; it stays under the 100 ns target.
- `LoadV2`: no significant change in time (p = 0.70 and 0.09, the spread is wide). Memory
  is 3.7–4.1% higher, from the layered maps of the final snapshot; allocs +0.05%.

### Where Load spends its time

CPU, `LoadV2_100k` (`pprof -top`, module prefix removed):

```
      flat  flat%   sum%        cum   cum%
    2150ms 25.06% 25.06%     2150ms 25.06%  runtime.madvise
     980ms 11.42% 36.48%      990ms 11.54%  edwards25519/field.addMul (inline)
     880ms 10.26% 46.74%      910ms 10.61%  edwards25519/field.addMul19 (inline)
     790ms  9.21% 55.94%     5860ms 68.30%  p2p.(*LogV2).load.func1
     330ms  3.85% 63.87%     1980ms 23.08%  edwards25519/field.feMulGeneric
     310ms  3.61% 67.48%      950ms 11.07%  edwards25519/field.feSquare
     240ms  2.80% 73.54%     4270ms 49.77%  ed25519.verifyWithDom
     200ms  2.33% 80.89%      380ms  4.43%  p2p.ParseV2
```

- The parse-and-verify workers (`load.func1`) are 68% of all samples, and ed25519
  verification is 4,270 ms of their 5,860 ms (73%).
- Parsing is 4%.
- `madvise`, the runtime returning memory to the OS, is a quarter.

Allocations by site (alloc_space): `state.apply` 59 MB cumulative, `LogV2.take` 84 MB
cumulative, reading the file 19 MB, `layer` 8.5 MB. The fixture's own signing (`seal`,
781 MB) is setup and is not part of a load.

### Failover with Raft's defaults

`TestLeaseFailoverDefaults` runs three voters over libp2p on loopback, with Raft's
defaults (1 s heartbeat and election timeouts) and `LeaseTerm` L = 10 s, renewed every
L/2. It kills the leader three times and polls every millisecond.

| Run | New leader elected | Every survivor leased from it | Any survivor unleased |
|---|---|---|---|
| 1 | 1.86 s | 4.99 s | never |
| 2 | 2.16 s | 4.99 s | never |
| 3 | 2.68 s | 5.01 s | never |

The election stays well inside L/2 = 5 s. The new lease arrives on each survivor's own
L/2 schedule, so 5 s is by design and not a delay. The old leader's leases cover the gap.

### A starved run is measured again (2026-12-06, issue #968)

**What failed.** On run 47616432626 (2026-12-06, a pull request with no Go change; main
was green on 1667c318) `TestLeaseFailoverDefaults/0` failed after 15.47 s with
`a survivor lost its lease 9.969798399s after the leader died`. Its setup took about 5.5 s
where it takes about 1.4 s, and the other two kills of the same run passed (elected
1.37 s and 2.38 s, leased from the new leader after 4.74 s and 4.99 s). A rerun passed.

**Cause.** The test bounds real time: an election within L/2 and no survivor unleased
until the last old lease has run out. The leases run on the monotonic clock, so a runner
that holds the whole process for seconds (CPU steal, a paused VM) makes a lease run out
with no renewal sent, and the poll sees it. That is the machine, not the protocol. It was
not reproduced by load alone on the build host: 36 runs on 4 cores with 6 processes, 32 runs
on 2 cores with 8 processes and 6 busy loops, and 300 runs of the short-L twin
(`TestLeaseFailover`) on 2 cores all passed, with elections in 1.1 to 3.3 s. Pausing the
test process with SIGSTOP for 8 s, 4 s after it starts (in the middle of the first kill),
gives the same line as CI: `a survivor lost its lease 9.98s after the leader died`.
It was also checked that the two survivors are already connected before the kill, so a
dial collision between them is not the cause. This is an inference from the matching
symptom; the CI log of the failed attempt holds no timing beyond what is quoted above.

**Fix.** Test only, no production change. `failover` became `measureFailover`, which
returns an error and the longest gap between two looks of its own 1 ms poll (`failover`
keeps the fatal wrapper for `TestLeaseFailover`). In `TestLeaseFailoverDefaults` a failed
run whose poll went unscheduled for more than `stallGap` (L/16, 625 ms, the lease's own
retry period) is measured again on a fresh cluster, up to three times, then skipped. A
failed run with no such gap still fails, so a slow election or a real lost lease with a
healthy scheduler is still caught. The wait stays event-shaped (a leader, a lease); the
kill-to-lease bounds are the thing under test and keep real time, so they cannot be made
event-driven.

**Proof (the build host, `-race`, taskset).** The stall injection above: before, FAIL
in `/0` with the CI line; after, `try 1: the poll went unscheduled for 8.0s, so the run is
the machine's: a survivor lost its lease 9.99s after the leader died`, a fresh cluster
measured, PASS (elected 1.4, 1.8, 2.5 s; leased from the new leader 5.0 s). Load runs of
the new test are listed in the pull request.

### The same retry for the fast cluster (2026-12-08, issue #1264)

`TestLeaseFailover` (fast Raft timeouts, 2 s lease) failed on main CI, run 48103298295,
with `a new leader after 1.011s, every survivor leased from it after 1.012s`, and once
earlier the same day on a pull request. The two times 1 ms apart are a poll that was not
scheduled for about a second and then found both conditions true. That test used the fatal
wrapper, so it had none of the starved-run handling of the Defaults test.

Reproduced on the build host (`-race`, GOMAXPROCS=2, two pinned cores with six busy loops,
200 runs): 0 of 200 fail without load, 8 of 200 and 5 of 200 with it, all with this line.
`failover` is now one helper for both tests: it builds a fresh cluster per try, measures
again when the poll's longest gap exceeds `stallGap(l)` (L/16), skips after three tries,
and still fails a run with a healthy scheduler. Test only; the 1 s election bound is
unchanged.

### The fast failover test on a fake lease clock (2026-12-09, issue #1344)

`TestLeaseFailover` failed under load three times (runs 47616432626, 48103298295,
48214800682; the third log was cancelled, so no assertion text survives). On an idle Mac it
passed 100 of 100 before and after #1249 (reader 7, checkpoint version 3), so it is a load
flake, not a regression. The #1264 retry covered only part of it: the bounds were still
real time.

The seam was already there: `StartLease` takes the lease clock, and the test members add
`off` to it. Raft's own timers are real time, so Raft cannot be faked; the lease can. The
member now has a `fake` clock (`fakeStart` plus `off`, nothing else), and `TestLeaseFailover`
runs on it with no sleeps for timing and no retries:

1. kill the leader, advance the survivors half a term: every survivor still holds its lease;
2. wait for events only (a survivor leads, every survivor holds a grant from it that runs
   past the old ones), checking no survivor is unleased meanwhile;
3. advance past the end of the old grants: every survivor is still leased, from the new
   leader.

What it no longer asserts is "a new leader within L/2 of real time": that is Raft's
election timeout, measured by `TestLeaseFailoverDefaults` (real timeouts, with the starved
run handling above). `failover` now serves that test only. Production code is unchanged.

Scope: the test checks that survivors stay leased and all hold a grant from the new leader.
It does not prove that no two leaders hold a lease at once, or that old grants lapse before
the new leader acts; `TestModelLeases` (`model_test.go`) checks those. `applied()` sleeps
1 ms per turn, so a survivor that never applies does not spin on the fake clock; the wait
is bounded by `testwait`. Still wall-clock: `TestLeaseFailoverDefaults` (follow-up filed).

### The model

`TestModelLeases` runs the real `leaseHolds` on real certificates. It checks every state
to depth 5, then 600 random walks of 400 steps:

- states: 1,232,158 in 0.38 s;
- pending renewals: 487;
- rogue answers from an old group key: 125,900;
- term expiries: 25,682;
- not_after expiries: 16,731.

No state broke a rule. `TestModelCatchesBrokenRules` breaks five rules one at a time, and
the model catches each.

## What was decided and why

- **Layered maps rather than a persistent tree** (a HAMT or a B-tree). A read stays two
  plain map lookups, so `Authorize` remains about 21 ns and 0 allocs. The code is one
  small file, and the fold bound is one line. A tree would have made appends O(log n) but
  every read slower, and reads are the hot path.
- **Back-references built at the first snapshot**, not kept up during a replay. A replay
  is the common case on start and never needs them.
- **Load stays as it is for now.** Its cost is signature verification, and the only real
  fix is to trust a group-signed checkpoint head and verify each signature only for the
  entries after it. That changes what a node checks at start, so it needs its own design.
  It is a chunk of its own (RFC 0014, chunk e, Left open).

## What was built

`raft-e`, on top of `raft-d6`:

- ca8e380 `refactor(authority): one lease rule, leaseHolds, that allocates nothing`;
- f9dc486 `test(authority): a model test of leases, the sequencer and rekey`;
- b9fd3c2 `test(p2p): 100k-entry benchmarks, and a fixture with a key per person`;
- 6a70de7 `perf(p2p): incremental snapshots on layered copy-on-write maps`;
- 1625094 `test(authority): failover with Raft's default timeouts`;
- b1663f2 `test(cli): the guardian waiter runs without the parent's Before`, a race the
  full gate found in a d6 test;
- this study and the RFC section.

The raw benchmark files were kept unchanged: one file per binary, six runs each.

## Pipelined load (2026-11-30)

**What changed.** The old load verified every entry on every core up front, kept all
the hashes, then applied the entries one by one, parsing each entry twice. The new load
runs the two at once: workers parse, verify and hash blocks of 256 entries on every core,
and the loading goroutine applies each finished block in log order while the workers
check the next ones. Each entry is parsed once. At most two blocks a worker are in
flight, so memory stays bounded however long the log is.

**One semantic change.** The first bad entry in log order is now the error, whatever its
kind. Before, a forged signature anywhere failed the load before any entry was applied,
so a forged entry late in the log won over a gap early in it. Restore loads into a fresh
log and keeps the old one on any error, so no caller can see a half-applied log either
way.

**Measured** with benchstat, `BenchmarkLoadV2`, darwin/arm64, Go 1.27.4. The host was
busy (load average about 35 from other sessions' builds), so the spreads are wide; the
4-core run is pinned with `-test.cpu 4` to cut the noise.

| Run | Case | Time | Memory | Allocs |
|---|---|---|---|---|
| 14 cores, n=12 | 100k | 1316 → 861 ms, −34.6% (p=0.000) | −0.44% | +0.3% |
| 14 cores, n=12 | 10k | ~ (p=0.219) | 8.4 → 10.8 MiB, +27.5% | +0.6% |
| 4 cores, n=9 | 10k | 114.1 → 94.0 ms, −17.7% (p=0.000) | +5.25% | +0.4% |
| 4 cores, n=9 | 100k | 1078.7 → 974.0 ms, ~ (p=0.161, spread 24–40%) | 86.71 → 84.45 MiB, −2.6% | +0.3% |

The 10k memory rise on 14 cores is the prefilled block list (28 blocks of 256 entries),
a fixed cost that does not grow with the log. Allocations are flat.

**Test.** `TestLoadBlocks` loads a log of four blocks and a part, checks its length and
head, forges a signature in the fourth block (the error names entry 775, and a failed
Restore leaves the log as it was), then swaps two entries before the forged one in the
same block (a gap wins, the log is unchanged). Four mutations were each caught: no
verify, a worker error dropped, the wrong hash kept, the error returned before the
block's good entries apply. `go test -race` passes for `p2p` and `authority`.

**Decision.** This keeps the full check of every entry and buys a third at 100k on a
busy host. It does not reach the 100 ms or 10 MB target: at 100k, ed25519 on every entry
still costs more than that on any core count we have. The target needs a node to skip
verifying entries a group-signed checkpoint already covers (RFC 0014, the `checkpoint`
entry), which is its own change.

To reproduce: build the test binary at the parent commit and at this one, run each with
`-test.bench 'LoadV2' -test.benchmem -test.count 12` (and once more with `-test.cpu 4
-test.count 9`), and compare the two outputs with benchstat.

## Verified marker (2026-11-30)

**What changed.** A node now remembers which part of its log it already checked. After it
stores a snapshot, it writes a marker with the verifier version, the entry count, the head
at that count and an HMAC under a random secret only this node holds, over those and the
network and node id. On restart, the restore skips the ed25519 check of that prefix when
the head still matches. Everything else (parsing, chaining, role checks, key checks) still
runs on every entry, and a trusted load that fails is run again in full. Entries after the
marker and every snapshot installed from the leader are always checked in full. The
conditions it meets are in RFC 0014, "Built: the verified marker".

**Measured** with benchstat, `BenchmarkRestoreV2_10k` and `_100k`, `trust=full` against
`trust=marked`, n=10, darwin/arm64 (M4 Pro, 14 cores), Go 1.27.4. Other builds ran on the host during the run, so the spread is wide (±33 to 65%); the ratio is what holds. An earlier run of the same skip path on a quieter host measured 648.7 → 70.1 ms at 100k and 83.8 → 5.77 ms at 10k.

| Case | Full | Marked | Change | Memory | Allocs |
|---|---|---|---|---|---|
| 10k | 108.7 ms ± 48% | 8.14 ms ± 65% | −92.5% (p=0.000) | 8.86 MiB, unchanged | 27.3k, unchanged |
| 100k | 1,216.6 ms ± 36% | 99.7 ms ± 33% | −91.8% (p=0.000) | 67.27 MiB, unchanged | 270.2k, unchanged |

**Test.** `TestMarker`, `TestMarkerSecret` and `TestRestoreTrust`. Twelve mutations were
each caught (RFC 0014 lists them).

**Decision.** Kept. The marker cuts a restart by about 92% at both sizes. At 100k it restores in about 70 ms on a quiet host and about 100 ms on a loaded one, against the 100 ms target. Memory stays at 67 MiB, so the 10 MB target is still open. A
state checkpoint (step 2) is built only if a busy host still misses 100 ms.

To reproduce: `go test ./src/p2p/ -run '^$' -bench 'RestoreV2_' -benchmem -count 10`, then
`benchstat -col /trust` on the output.

## A smaller restored log (2026-11-30)

**What changed.** Three changes to what the restored log keeps, built in RFC 0014, "Built:
a smaller restored log": a principal's grants as a slice instead of a map, the load's array
of raw entries kept by the log instead of copied, and a binding's passkey held by pointer.
`BenchmarkRestoreV2` gained `retained-B`: the heap still held after a GC once one restore
is done, which is what a node keeps for its membership. The restored log keeps its entries
as slices of the snapshot it was read from, so the measured restore reads a copy made
inside the measurement and the snapshot counts.

**Measured** with benchstat, `BenchmarkLoadV2` and `BenchmarkRestoreV2` at 10k and 100k,
n=10, darwin/arm64 (M4 Pro, 14 cores), Go 1.27.4, the base being main at the marker (a25bb10)
with the same metric added. Times spread ±12 to 56% from other work on the host; the memory
figures do not move between runs.

| Case | Kept heap | Allocated | Allocs | Time |
|---|---|---|---|---|
| Restore 10k | 5.64 → 4.44 MiB (−21.4%) | 8.86 → 6.04 MiB (−31.9%) | 27.3k → 24.8k (−9.1%) | full ~ (p=0.052), marked −24.4% |
| Restore 100k | 54.28 → 42.05 MiB (−22.5%) | 67.27 → 32.91 MiB (−51.1%) | 270.2k → 245.7k (−9.1%) | full 1,355 → 924 ms (−31.8%), marked 116 → 75 ms (−35.2%) |
| Load 100k | not measured | 86.33 → 51.97 MiB (−39.8%) | 270.2k → 245.7k (−9.1%) | 1,343 → 1,049 ms (−21.9%) |

Every memory change is p=0.000.

**Test.** `TestScopedGrant` (two grants on one glob, a double ungrant, both removed),
`TestLoadBlocks`, `TestRestoreTrust` and `TestAuthenticatorsReachBound`, race on. Three
mutations were each caught (RFC 0014 lists them).

**Decision.** Kept. It halves what a restore allocates and cuts the kept heap by a fifth,
with no change to what is checked. It does not reach 10 MB. A heap profile of the 42 MiB at
100k puts about 18.6 MiB in the snapshot the entries are read from, which the log keeps to
serve them, and about 23 MiB in the state: principals and bindings, the snapshot layer's
maps (about 6 MB, copies of the credential and peer maps) and the entry headers. The target
needs both the state checkpoint (step 2), which keeps old entries on disk, and a smaller
state.

To reproduce: `go test ./src/p2p/ -run '^$' -bench '^Benchmark(LoadV2|RestoreV2)_(10k|100k)$'
-benchmem -count 10` at a25bb10 (with the `retained-B` lines added) and on this change, then
`benchstat` the two outputs.
