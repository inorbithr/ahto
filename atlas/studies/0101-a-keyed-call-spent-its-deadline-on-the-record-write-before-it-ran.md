---
kind: study
number: 101
title: A keyed call spent its deadline on the record write before it ran
status: built
date: 2026-12-13
public: true
summary: "TestRecordKeepsKeyOfCallWithUnknownOutcome failed about one run in thirty under the race detector on the DuckDB table, because the call's limit started before the key's record was written, so a slow write ended the call as a deadline with the service never run; the limit now starts after the claim."
---

# What was asked

The test `TestRecordKeepsKeyOfCallWithUnknownOutcome` (`src/protocol/records_test.go`) was
reported as failing once on main's CI on 2026-12-12 while main was otherwise green. Find
out whether the test races or the code is wrong, fix it without sleeps, and prove it with a
repeated run. PRD 0013, RFC 0049 (the rule under test is its A2, "When a failed call frees
its key"), ADR 0008.

# What was found

- The failing CI run could not be matched. The red runs on main on 2026-12-12 (the runs of
  the commits "test(p2p): wait for refused QUIC handshakes ..." and "perf(ui): cap the kept
  source answers ...") failed in `TestPhoneStreamNoLeak` and `TestPairingSoak`; this test is
  in none of their failed logs. It is named only in the debug store lines of an earlier,
  unrelated red run. The cause below was found by reproducing it locally instead.
- Reproduced on 2026-12-13 on an Apple-silicon Mac under load:
  `go test -race -cpu 1 -count=60 -run TestRecordKeepsKeyOfCallWithUnknownOutcome` failed 2
  runs of 60, both on the `duck` table and never on `memory`:
  - `first call: 504 {"code":"deadline_exceeded",...} runs=0` (subtest `duck/slow`)
  - `first call: 500 {"code":"internal","message":"idempotency: request record: INTERRUPT Error: Interrupted!"} runs=0` (subtest `duck/internal`)
- Cause: `Gateway.Invoke` (`src/protocol/invoke.go`) wrapped the context of a unary call in
  `context.WithTimeout(ctx, b.timeout)` first and called `g.claim` (the DuckDB write of the
  key's row) with that context afterwards. The test sets the limit to 100 ms. When the write
  took longer than that under load, the deadline fired inside the store: the claim failed,
  no row was kept, the service never ran (`runs=0`), and the first call ended 5xx for a
  reason that was not the service's. The assertion `runs.Load() != 1` then failed. The key
  rule itself held: a call that never ran leaves no key behind, which is the safe side.
- It is a product fault, not only a test race: a slow record store spent the backend's
  limit, so a keyed write could end as a deadline, with the service never reached, whenever
  the store was slow relative to the limit. The limit is documented as the call's.

# Decision

Start the unary call's limit after the key is claimed, so it covers the backend call and
not the record write. The write is still bounded by the request's own context. No sleep, no
test change: the test already asserted the right thing. Considered and rejected: a longer
limit in the test (hides the order, still flaky on a slower host) and giving the claim a
separate context (same effect with more code).

# What was built

- `src/protocol/invoke.go`: the call context is a plain cancel context until the claim has
  finished; for a unary call the timeout is added right before the backend is called, and
  `Stream.cancel` also stops that timer. Streaming calls are unchanged.
- Numbers, same command (`-race -count=N -cpu ...`, the DuckDB and memory tables, six
  subtests per run): before, 58 of 60 runs passed at `-cpu 1` (2 failed, as above; `-cpu 2` and `-cpu 8` were not run before); after, 600 of 600 passed (`-count=200` at each of `-cpu 1,2,8`, 578 s), 0 failures.

# What stays unproven

The CI failure the report named was not found in the logs, so it is not proven to be this
failure; the symptom and the code path match the test's only timing-dependent input. Slower
hosts than the one used here were not tried.
