---
kind: study
number: 156
title: Agents that asked at once took each other's memory
status: built
date: 2026-12-29
public: false
summary: "explain_symbol answered resource_exhausted when several agents asked at the same time: DuckDB bounds the memory of the engine, not of a query. The built-ins now take turns, as many as the engine's memory holds, and one that still runs short is asked once more alone. Sixteen questions at once: nine failures before, none after, in the same time."
---

# What was asked

Diagram: art-3a5c3d0e8a66d2b381fd (artifacts/diagrams/built-ins-take-turns.json)

On 2026-12-28 two `explain_symbol` calls failed with "the gateway had no memory left for this query" on a large Swift
and Rust repository. A person runs many agents side by side, so this has to hold when all of them ask.

# What was found

A copy of that lake, `query_memory` 2GB (the engine gets 1 GB of it), Apple M4 Pro, a fresh gateway for each row,
`explain_symbol` for sixteen names, main at `f022c036`:

| At once | Failed | All answered in | Median | Slowest |
|---|---|---|---|---|
| 1 | 0 | 4.9 s | 0.30 s | 0.34 s |
| 2 | 0 | 2.9 s | 0.35 s | 0.45 s |
| 4 | 0 | 2.4 s | 0.56 s | 0.74 s |
| 8 | 8 | 4.9 s | 1.68 s | 3.50 s |
| 16 | 9 | 4.1 s | 2.65 s | 4.00 s |

- One question is small. DuckDB bounds the engine only (`memory_limit`), so questions that run together share the limit
  and each fails for the others.
- More at once is not faster either: past four they wait for the same few threads.
- Places for client SQL exist in public mode only (`admitQuery`, RFC 0032). Built-ins had no bound in any mode.

# What was decided

- **Turns** (`src/source/turns.go`). A built-in computes in a turn; the rest wait, first come, first served, as long as
  their call lasts. There are as many turns as the engine's memory holds at 300 MiB each, at least one and at most one
  per processor. An engine without a limit has one per processor.
- **Once more, alone.** A question that still runs out of memory is asked a second time with every turn, so no other
  built-in runs beside it. One that is too large alone says so, as before.
- **Nobody stops the others.** A question keeps its turn for 2 s at most and then computes on without one, so a turn comes
  free every 2 s at the latest. A question that is slow, or too large even alone, costs the others seconds and not its
  whole time. Behind a long line nobody waits longer than 10 s; after that the question runs without a turn, as all did
  before. With 3 s instead, four of sixteen failed on a busy machine.
- **A turn ends when the engine has computed the answer**, before the rows go out, so a slow reader holds none. An answer
  that is kept needs no turn.
- 300 MiB is measured. With 224 MiB (four turns) three to six of sixteen had to be asked again and eight at once took
  6.5 to 10.7 s; with 300 (three turns) none, in 3.3 s.

Not chosen: a memory limit for each query, which DuckDB does not have; more memory by default, which moves the number of
agents and not the fault; an engine for each question, which reads the lake's metadata again each time.

# What it gives

The same measurement with the change:

| At once | Failed | All answered in | Median | Slowest |
|---|---|---|---|---|
| 8 | 0 | 3.3 s | 1.30 s | 2.32 s |
| 16 | 0 | 4.0 s | 3.08 s | 3.93 s |

With `query_memory` 1GB the engine gets 488 MiB, which is one turn. Small hosts get that:

| At once | Failed before | Failed after | Time before | Time after |
|---|---|---|---|---|
| 4 | 0 | 0 | 6.4 s | 5.6 s |
| 8 | 13 | 0 | 2.2 s | 5.6 s |
| 16 | 14 | 0 | 2.8 s | 7.6 s |

On the same machine while other builds kept it busy (load 30 to 35 on 14 cores), 976 MiB, two runs of each:

| At once | Failed before | Failed after | Time before | Time after |
|---|---|---|---|---|
| 8 | 8, 8 | 0, 0 | 4.1, 5.5 s | 8.8, 8.3 s |
| 16 | 12, 13 | 0, 0 | 2.7, 4.4 s | 10.3, 10.4 s |

Quick questions beside slow ones: callers that ask for `duplicate_functions` all the time, each time a new question, and
three that ask sixteen `explain_symbol` and sixteen `top_imports`. Median and slowest, before and after; nothing failed:

| Engine | Slow callers | `explain_symbol` before | after | `top_imports` before | after |
|---|---|---|---|---|---|
| 976 MiB | 2 | 0.67, 0.97 s | 0.59, 0.83 s | 0.09, 0.13 s | 0.09, 0.12 s |
| 976 MiB | 6 | 1.32, 1.66 s | 1.26, 1.68 s | 0.11, 0.14 s | 0.62, 0.86 s |
| 488 MiB | 2 | 1.29, 10.44 s | 0.95, 1.65 s | 0.13, 0.36 s | 0.51, 0.91 s |
| 488 MiB | 6 | 2.29, 3.34 s | 2.34, 2.92 s | 0.23, 0.33 s | 1.75, 2.42 s |

On kubernetes the same sixteen names, eight at once: 0.8 s before and 0.9 s after, no failure either way. One question alone
costs one uncontended lock more.

## A question that comes before the uses index (2026-12-29)

A turn alone does not help a question that reads whole tables because the index of who uses which name (ADR 0061) is not
built yet: on a gateway with a 1500 MB engine all 16 questions that ended without memory in one morning fell between a new
manifest and the end of that build, 7 to 15 s each time, and none of the others did. A new state carries the index over
(ADR 0061), so this is left for the first state after a start and for a carry that is not done in time.

Such a question, when it has lacked memory also alone, waits up to 10 s for the build and is asked once more
(`Server.waitUses`). When the build goes on longer, the answer is `ahto is still reading who uses which name in ...` with a
time to ask again. It waits only after it has failed: a question that fits without the index is answered as fast as before.
When the build is over and the memory still does not do, the error is the one from before.

# Limits

- Client SQL and the engine's own upkeep take no turn, so a very large query can still take the memory. The second try
  covers part of that.
- A quick question waits behind slow ones: up to half a second more with two slow callers, about two with six on a small
  engine. That is the price for no failures.
- When many wait longer than 10 s they run at once again, and may run out of memory as before.

# Tests

`TestTurnsOfMemory`, `TestTurnsAskAgainAlone` (never more at once than turns; a second try alone),
`TestTurnsQuickBesideTooLarge`, `TestTurnsWaitEndsWithTheCall` and `TestLackOfMemoryWaitsForTheUsesIndex`.
