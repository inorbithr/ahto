---
kind: adr
number: 32
title: The first crawl records CPU, memory and disk over time, with stock tools only
status: accepted
date: 2026-12-01
public: false
summary: "speed.sh samples the first crawl every 2 seconds (CPU share of the machine, memory of the whole process tree, lake size on disk) and writes the samples next to the totals in crawl_first. It uses only ps, /proc, du, awk and perl, keeps at most 600 rows, and writes numbers only."
---

## Context

The /proof page shows one line per machine (Mac, cloud server, a Linux box) for how hard the
first crawl of golang/go works the machine. `crawl_first` in the speed JSON (RFC 0010) held
only totals: wall time and peak memory. A total cannot draw a line over time, and it does
not say how many cores the crawl kept busy or how big the lake grew.

The script runs unattended: from launchd on the Mac (bash 3.2, BSD awk) and from systemd on
Linux (bash 5, mawk). Anything it needs must already be on a stock machine.

## Decision

- `crawl_first` gains `cpu_user_s`, `cpu_sys_s` (from the same `/usr/bin/time` run),
  `lake_bytes`, `mirror_bytes` and `samples`. No existing field changes meaning.
- A background loop samples while the crawl is alive, every 2 seconds: `[t_s, cpu_pct,
  rss_bytes, disk_bytes]`. CPU is the share of the whole machine; memory is summed over the
  crawl's whole process tree (ahto and the git it starts); disk is `du -sk` of the lake.
- The process tree is walked from the `time` process with one `ps` listing (macOS) or
  `/proc/*/stat` (Linux) per tick. CPU per process is the change since the last tick, so a
  child that ends does not pull the line down.
- At most 600 rows are kept; a longer crawl is thinned evenly, and each kept row's CPU is
  recomputed over its new interval so the area (CPU seconds) stays right.
- Only `ps`, `/proc`, `du`, `awk`, `getconf` and `perl`. No new dependency, no daemon.
- Numbers only: no host name, IP, user name or path in the output.
- When the first crawl fails, the script prints the crawl's own error before it exits,
  instead of leaving it in a temp file.

## Consequences

- The site can draw CPU, memory and disk lines for each machine from the JSON it already
  reads.
- On macOS, `ps` does not add a finished child's CPU to its parent, so up to 2 seconds of an
  exited child's CPU can be missing from the samples. The totals (`cpu_user_s + cpu_sys_s`)
  stay exact; the samples are for the shape.
- Sampling costs one `ps` and one `du` every 2 seconds; the crawl's wall time is not
  stretched because the loop is stopped and waited for after the crawl ends.
- A crawl shorter than 2 seconds has `samples: []`; readers must accept an empty list.

See RFC 0010 ("Built (2026-12-01): CPU, memory and disk during the first crawl") and
Study 0041.
