---
kind: study
number: 24
title: The audit index at 100,000 entries, and the SIEM mirror
status: done
date: 2026-11-28
public: false
summary: "Measured for RFC 0014 chunk g. Listing or exporting audit events at 100,000 log entries went from parsing and verifying the whole log on every call (50–56 ms, 66–72 MiB) to an index that reads only what was appended (438–652 µs, under 1 MiB). What a page costs now is the journal file it opens and the events it builds. The mirror copies every event at least once, and a shipper deduplicates by entry_hash."
---

## What was asked

RFC 0014 chunk g is audit export. Its tasks were:

- put a node's own events (sign-ins, reauths, failed proofs, denied calls, revokes,
  sign-outs) next to the network's, which chunk d left out;
- serve `ListAuditEvents` (paged per ADR 0004) and `ExportAuditEvents` (a time range,
  oldest first) without walking the whole log on every admin call, which chunk d noted
  as O(n);
- copy every event to files a SIEM shipper can read, and remove old files under a
  retention, without ever trimming the membership log;
- keep request content out of every event.

## What was found (2026-11-28)

### Before: every call parsed and verified the log

Before g2, `ListAuditEvents` and `ExportAuditEvents` parsed every entry of the log on
every call, built an event for each, and filtered after. At 100,000 entries a call cost
about 50 ms and 66–72 MiB, in about 716,000 allocations, whatever the page size or time
range. An export of one hour cost the same as an export of the whole log.

### The change

Two indexes, each kept in memory, oldest first:

- **The network index** holds one row per log entry: its time, action, person and the
  entry's own bytes. It keeps how many entries it read and the log's head after them.
  Each call reads only the entries after that count. When the log's head at that count
  is no longer the one it kept, which is what a restore looks like, it starts over.
- **The journal index** holds one row per journal line: its time, action, person, and
  the file and offset of the line. Each call reads only the bytes after the offset it
  stopped at. When a file before the one it reads is gone, which is what retention
  does, it starts over.

A row's time never goes below the row before it, so a time range is two binary searches.
A page walks the rows, counts the ones the filters take, and builds events only for the
page's own rows. A node row is read back with one `ReadAt` on a file the reader keeps
open across the page.

`TestAuditIndex` is the oracle: over random logs, journals, filters, ranges and pages, it
compares every list and export with an index built from scratch, after appends, a
restored log, a removed journal file and a restart.

### After: benchstat

Six interleaved runs of each against 8f4f155 (the benchmarks without the index), Apple
M4 Pro, Go 1.27.4:

```
                           │    before    │                after                │
                           │    sec/op    │   sec/op     vs base                │
ListAuditEvents_100k          56028.0µ ± 12%   438.2µ ±  6%  -99.22% (p=0.002 n=6)
ListAuditEventsPerson_100k    49727.5µ ± 24%   513.3µ ± 22%  -98.97% (p=0.002 n=6)
ExportAuditEventsHour_100k    52323.0µ ± 14%   652.0µ ±  7%  -98.75% (p=0.002 n=6)
geomean                         52.63m         527.3µ        -99.00%

                           │     B/op     │     B/op      vs base               │
ListAuditEvents_100k         73410.37Ki ± 0%  95.69Ki ± 1%  -99.87% (p=0.002 n=6)
ListAuditEventsPerson_100k   67335.06Ki ± 0%  89.15Ki ± 7%  -99.87% (p=0.002 n=6)
ExportAuditEventsHour_100k    67836.0Ki ± 0%  789.8Ki ± 1%  -98.84% (p=0.002 n=6)
geomean                         67.85Mi       188.9Ki       -99.73%

                           │  allocs/op   │  allocs/op   vs base                │
ListAuditEvents_100k           715648.5 ± 0%   907.0 ± 0%  -99.87% (p=0.002 n=6)
ListAuditEventsPerson_100k     715640.0 ± 0%   887.0 ± 2%  -99.88% (p=0.002 n=6)
ExportAuditEventsHour_100k      723.29k ± 0%   11.01k ± 0%  -98.48% (p=0.002 n=6)
geomean                          718.2k        2.069k       -99.71%
```

The export is the dearest of the three because it builds every event in its hour, about
1,000 of them, where a page builds 50.

### Where a list call spends its time now

A CPU and an allocation profile of `ListAuditEvents_100k` at 2,000 iterations (471 µs a
call):

- Of the whole profile, the fixture dominates: building and signing 100,000 entries, and
  the runtime returning that memory. Focused on `ListAuditEvents`, the call is 11% of the
  samples.
- Most of that 11% is one system call: opening a journal file on each call, about 9% of
  all samples. Once to read what was appended, once to read back the page's node rows.
- Of the allocations in the call, the largest are the events of the page (the reader's
  `event` and its hex and timestamp conversions) and the journal's `scan`, which reads
  the rest of the file with `io.ReadAll` even when nothing was appended.

So the per-call cost is now file opens and the page's own events, not the log. Keeping
the journal's file open between calls, and reading its size before reading its bytes,
would take most of what is left. At 438 µs this is not worth the extra state yet.

### The mirror

The mirror copies the events after its watermark (a network position and a journal
sequence, in `mirror.pos`) to one `<day>.jsonl` a UTC day, writes in blocks of up to
1 MiB, syncs, and then moves the watermark by writing a temporary file and renaming it.
A crash between the sync and the rename copies the events of that block again. Exactly
once would need the data and the watermark in one atomic write, which plain appended
files cannot give, so delivery is at least once and each event carries `entry_hash`, the
SHA-256 of its log entry or journal line, for the shipper to deduplicate by.
`TestAuditMirror` stops and starts the mirror across days and checks every event is in
the copy once, each scope in order.

## What was decided and why

- **An index in memory, not a database.** The rows are small and the log already holds
  the bytes, so the index adds one row a log entry plus the journal's rows, and no new
  dependency. It is rebuilt from the log and the journal at start.
- **Start over, never patch.** A restored log or a removed journal file makes the index
  start over. This keeps one rule, and the oracle test checks it.
- **Offset paging stays** as ADR 0004 says, though new events shift it. A cursor on time,
  scope and sequence would fix it, and the index makes one cheap. It is left open.
- **At least once, deduplicated by hash**, for the reason above.
- **Retention never touches the log.** The log is the network's history and its proof;
  only the journal's and the copy's day files are removed, never the newest of either.

## What was built

Four commits on `raft-g`, listed in RFC 0014 under "Built: chunk g": the node journal
(60e6c74), the benchmarks (8f4f155), the index (a2afa00), and the mirror and retention
(d2a1301).
