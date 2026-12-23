---
kind: adr
number: 67
title: A compaction range that runs out of memory is cut in two and retried; a failing compaction backs off per lake
status: accepted
date: 2026-12-09
public: false
summary: "A range of a compaction sort whose COPY fails with Out of Memory is cut in two at the middle of a sample of its values and each half is sorted alone, up to 10 cuts deep. A failing small-file compaction waits 1 minute, doubling to 1 hour per lake, and a panic in it is logged with its stack."
---

## Context

On 2026-12-09 a local gateway (container 4500m, `query_memory` 1500 MB) logged `could not compact the small files: query: rewriting symbols: Out of Memory Error ... (715.2 MiB/715.2 MiB used)` after every crawl, once a minute (#1330). 715.2 MiB is the stage share, half of `query_memory`.

#1165 (atlas/rfc/0004) already sorts a big table in ranges of its first sort column. It picks the number of ranges from the table's compressed bytes per row times `SortBytesPerRow` (10). Symbols compress much better than path_changes, so the estimate chose one sort, and the one sort did not fit. Each crawl then tried again, one rewrite and one log line each.

## Decision

- The estimate stays as the first guess. A range whose COPY fails with an Out of Memory error, and only that error, is cut in two at the middle of a sample of its own values: halves [lo, mid) and [mid, hi). Each half is sorted alone and may be cut again, up to 10 cuts deep. The files of the failed range are removed before the retry. A failure of the check step is not retried, since its files are already in the run.
- The cut lives in `exportSorted`, which compaction, gc, repair and the rebuilds share.
- `syncer.CompactSmall` backs off per lake after a failure: 1 minute, doubling to 1 hour, reset by a success. A table that cannot be compacted costs one log line per try.
- A panic in `CompactSmall` is logged with its stack, not raised; `Compact` closes its engine and aborts its run before the panic goes on.

## Alternatives rejected

- Raise the memory cap: it hides the cause and fails again on a bigger lake.
- Rely on spill to disk alone: spill is already on, but the COPY to parquet and the sort need blocks that cannot spill, so a range that is too big still fails. The spill size is capped by `lake.limits.spill_max` (#1335).
- A smaller fixed `SortBytesPerRow`: a multiplier that fits symbols is wrong for the next table, and costs extra passes for every table that fits.

## Consequences

- A table whose rows compress better than assumed compacts in more, smaller ranges, each a pass over its files, instead of failing.
- A range that cannot be cut (one value holds all its rows) or is 10 cuts deep still fails, and the failure is logged and backed off.
- Proven by a unit test with a forced small cap, not by the failing lake; the proof is the local gateway after it updates, whose crawl log should stop showing the error.
- 2026-12-09 (#1335): every engine with a `temp_directory` also gets `max_temp_directory_size` from `lake.limits.spill_max`, default the lesser of 4GB and a quarter of the free disk. A spill past the cap is an Out of Memory error, so this cut retries the range smaller; `TestCompactSpillCapCutsRange` (30MB cap) shows it: the cap is hit ("failed to offload data block"), ranges are cut, all rows stay. A table whose range cannot be cut still fails.
- 2026-12-23: the default is now the lesser of 32GB and a quarter of the free disk (#1410), and one client query has a lower limit of its own, `lake.limits.query_spill` (atlas/rfc/0004, "Client SQL"; atlas/studies/0154).

## Sources

- #1330, #1165, #1333; atlas/rfc/0004 (the ranges and this change); atlas/studies/0007-demo-server.md (the finding of 2026-12-09).
