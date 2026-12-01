---
kind: study
number: 41
title: Measuring the first crawl on each machine
status: accepted
date: 2026-12-01
public: false
summary: "How to get CPU, memory and disk over time for the first crawl on a Mac, the cloud server and a Linux box with stock tools; what each platform reports and misses; and why the Mac run failed (a partial-clone mirror) with its error hidden."
---

# Measuring the first crawl on each machine

## Question

The /proof page should show, per machine, how hard the first crawl of golang/go works it:
CPU, memory and disk over time. What can a shell script measure on macOS and Linux without
installing anything, how exact is it, and what does it cost?

## What was checked (2026-12-01)

- `/usr/bin/time -lp` (macOS) and `/usr/bin/time -f` (GNU, Linux): wall, user and system
  CPU seconds, peak RSS of the process tree's largest member.
- `ps -A -o pid=,ppid=,rss=,time=` on macOS 27 and `/proc/<pid>/stat` on Linux (bash 5.2,
  mawk): per-process memory and CPU, and the parent of each process.
- `du -sk` on a lake during a crawl.
- A spinning child that exits after 4 seconds, sampled every 2 seconds, on both platforms.
- Thinning 1,500 synthetic rows to 600; an empty sample file.
- Real runs on the Mac: the ahto repository (512 commits, 4.94 s, two samples) and
  spf13/cobra (1,106 commits, 1.65 s, no samples).
- The Mac's scheduled run of golang/go, which failed at `crawl_first`.

## Findings

- `time` gives exact totals but no shape. A sampler is needed for the lines.
- Linux adds a finished child's CPU to its parent (`cutime`, `cstime`), so the samples'
  CPU area matches the total. macOS `ps` does not: the last slice (up to 2 s) of a child
  that ends between ticks is missed. The ahto crawl starts short-lived git children, so the
  Mac's sampled CPU can read a little low; the totals from `time` are the ones to quote.
- Memory must be summed over the tree: the git children of a crawl can hold as much memory
  as ahto itself, and `time`'s peak RSS is the largest single process, not the sum.
- `du -sk` every 2 seconds is cheap next to the crawl and shows the lake growing in steps
  as Parquet files are written.
- launchd runs bash 3.2, which has no `EPOCHREALTIME`; `perl -MTime::HiRes` gives the
  sub-second clock on both platforms.
- 600 rows cover 20 minutes at 2 seconds, longer than a first crawl of golang/go on any
  of the three machines; thinning keeps the first and last row and the CPU area.
- The Mac run failed because the local mirror it crawls (`~/.cache/ahto-speed/go.git`)
  was a partial clone (`--filter=blob:none`, 112 MB) rather than the full mirror the
  install script makes. ahto's fetch from it asks for every object, and a partial clone
  cannot serve blobs it never had: `could not fetch ... from promisor remote`. The install
  script skipped seeding because the folder already existed.
- The failure was invisible: the old script sent the crawl's errors to a temp file and
  `set -e` exited before printing it. The log showed only `exit 1` after `crawl_first`.

## Decision

- Sample every 2 seconds with `ps` or `/proc`, `du` and `awk`; keep the totals from `time`
  (ADR 0032).
- Print the crawl's own error when the first crawl fails.
- `speed-mac-install.sh` sets a partial-clone mirror aside and seeds a full one.
- The Mac's mirror was re-seeded as a full mirror on 2026-12-01.

## Open

- A Mac run of golang/go with the new script, published as `mac.json`, then the site
  charts for the three machines.
