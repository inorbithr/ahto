---
kind: rfc
number: 10
title: Speed numbers as JSON for the site
status: draft
date: 2026-11-25
public: false
summary: "The speed pass writes one ahto.speed/v1 JSON file per machine (Mac and demo server); the site's Caddy templates read them per request, so the Speed section is always the last clean run."
---

## Asked

The owner wants the Speed section of ahto.dev to show current numbers for both machines,
the Mac and the demo server, not numbers copied by hand (relayed by the site session on
2026-11-25). The site stays script-free: Caddy renders the section per request from JSON
files next to the page, with `templates` and `readFile | fromJson`; a missing file falls
back through `fileExists`, bad JSON renders empty, never a 500 (tested by the site session
on Caddy 2.11.8).

## Contract: `ahto.speed/v1`

One file per machine: `mac.json`, `server.json` and `linux.json` in the site's `speed/` folder
on the demo server.

```json
{
  "schema": "ahto.speed/v1",
  "machine": {"kind": "mac", "label": "Apple M4 Pro, 48 GB", "os": "macOS 27.0", "cpus": 14, "memory_gb": 48},
  "measured_at": "2026-11-25T21:00:00Z",
  "ahto": {"commit": "0123456789ab"},
  "git_version": "2.52.0",
  "repo": {"name": "golang/go", "commit": "4f55df07", "commits": 66000, "files": 15000},
  "runs": 5,
  "load_avg": 1.2,
  "rows": {
    "history_file": {
      "median_s": 0.05, "min_s": 0.04, "max_s": 0.07,
      "rows": 1234,
      "command": "ahto history src/runtime/proc.go",
      "git": {"median_s": 1.9, "min_s": 1.8, "max_s": 2.1, "command": "git log --follow --format=%H -- src/runtime/proc.go"}
    }
  }
}
```

The values above are an example of the shape, not measurements.

- `machine.kind` is `mac`, `server` or `linux` (a Linux box that is not the cloud server,
  added 2026-12-01). `label` is a generic hardware name ("Apple M4 Pro, 48 GB", "Cloud
  server, 8 vCPU, 16 GB", "Linux box, 16 CPUs, 64 GB"): never a hostname, an IP, a user name, a home path
  or a provider plan.
- `load_avg` is one number: the 1-minute load average at the start of the run.
- `rows` is an object keyed by row id, so a Go template reads `rows.history_file.median_s`
  without a loop. Each row has `median_s`, `min_s`, `max_s`, `rows` (an integer; the site
  template formats the thousands itself), `command`, and `git` (the same numbers for the
  plain git equivalent) or `null`.
- `command` strings are shown on the page, so they are written as a person types them inside
  the mirror (`git log --first-parent -- src/runtime/proc.go`): no absolute path, no
  hostname, no IP.
- `repos_cost` (optional) is keyed by repository name, with `bytes_on_disk` (that repo's
  lake parquet bytes) and `peak_rss_bytes` (its first crawl). Left out when not measured.
- The site ignores fields it does not know, shows "not measured yet" when a file is missing,
  and does not serve `/speed/*.json` itself (it answers 404); the files are read by the
  templates only.
- `commits_authors_merges` also has `authors` (distinct author emails, a count only) and
  `merges` (commits with more than one parent), added 2026-11-25 for the site's numbers.
- Fixed row ids: `calls_by_package`, `commits_authors_merges`, `crawl_again`,
  `crawl_first` (it also has `parquet_bytes`, `peak_rss_bytes`, and since 2026-12-01
  `cpu_user_s`, `cpu_sys_s`, `lake_bytes`, `mirror_bytes` and `samples`; see below), `history_file`,
  `author_commits`, `files_at_cached`, `files_at_cold`, `floor` (`query sql SELECT 1`).
- Added 2026-12-01 for the site's Wins table, each with a git row that answers the same
  question: `owners_12m` (who changed one file in the last year), `co_change` (files changed
  with it), `hot_spots` (most changed files), `dir_reviewers` (Reviewed-by lines under one
  folder) and `security_fixes` (commits that name a CVE).
- Added 2026-12-02 for the tool calls an agent makes (study 0031, "G26 follow-up: source_search"):
  `get_file_cold` (the first `source_get_file` of a fresh gateway, one run), `get_file_warm`,
  `get_file_past_end` (a `start_line` past the end, the refusal; it has `http_status`, 400),
  `search_symbol`, `search_phrase` and `search_author` (`source_search`, every kind, 3 hits of each).
  `rows` is the lines returned or the hits found; `git` is `git show` for the two reads and `null`
  for the refusal and the searches. The query texts are never in the document: the commands
  say `<symbol>`, `<phrase>` and `<author>`.
- A new field may be added in v1; a removed or renamed one is `ahto.speed/v2`.

## Decided

- The measuring script lives in the ahto repo and prints the JSON to stdout. Method and
  first numbers: study 0008, section "Speed pass for the site, Mac and demo server".
- The demo server runs it nightly at a quiet hour from a systemd timer, not after each
  roll: the first-crawl row loads the machine for minutes. It writes `server.json.tmp`
  and renames it over `server.json` only after a clean run, so the site never reads half a
  file or a failed run.
- The Mac runs the same script from launchd and copies `mac.json` to the server the way a
  deploy reaches it (`scp` to a temporary name, then `mv`).
- The site PR adds the `templates` matcher for `/index.html` to the site's Caddy file; the
  backend session reloads Caddy when it deploys.

## Built (2026-11-25)

- `scripts/speed.sh` prints the document (method and numbers: study 0008, "Speed pass for
  the site, Mac and demo server"). `LAKE` is required; the crawl source is remembered in
  `<lake>/.speed-source` so a later run never downloads a second copy by mistake.
- The first two files, measured on 2026-11-25, were copied to the site's `speed/` folder
  (`scp` to `.tmp`, then `mv`). Both were checked for hosts, addresses, paths and emails.

- Nightly runs (added 2026-11-25):
  - `scripts/speed-publish.sh` wraps `speed.sh`. It writes the document to a temporary file
    in its cache folder and checks it with python3. It refuses a document when:
    - the schema or `machine.kind` is wrong;
    - a row other than `crawl_first` is null;
    - a row or its git row has no median;
    - it holds an IPv4 address, a `/Users/`, `/home/`, `/root/`, `/private/` or `/var/` path, or an `@`.
  - After the check, a refused document leaves the old file in place. An accepted one is:
    - with `OUT`: copied and renamed into place;
    - with `DEST=user@host:path`: copied with `scp` to `path.tmp`, then moved with `mv` on the host.
  - With `MAXLOAD`, it waits up to `WAIT` minutes for the 1-minute load to drop below it. If
    the load stays high, it skips the run and keeps the last file.
  - Tested with a stub `speed.sh`: a good document, a null median, an address in the
    label, and a high load.
- The demo server gets `ahto-speed.service` and `ahto-speed.timer` from
  `scripts/demo-server.sh`:
  - the job runs as the `ahto` user in a scratch lake of its own;
  - the timer fires at 03:30 UTC, with up to 15 minutes of random delay;
  - limits: `MemoryMax=5G`, a 2-hour timeout, and the system read-only except its two folders;
  - `python3` and `time` are in the apt line;
  - installed and started by hand on 2026-11-25.
- On the Mac, `scripts/speed-mac-install.sh user@host` writes the launchd job
  `dev.ahto.speed`:
  - the job file is in `~/Library/LaunchAgents`, outside the repository, so the host never
    reaches git;
  - it runs at 03:00 local time, with `MAXLOAD=4` and `WAIT=150`;
  - it crawls a local bare mirror of golang/go in `~/.cache/ahto-speed` (seeded once).

## Built (2026-12-01)

- Five more rows, listed in the contract above. The file is `src/runtime/proc.go` and the
  folder is `src/net/http`; "the last year" is the year before the pinned commit, so a
  later run gives the same answer.
- `security_fixes` counts the distinct commits `security_fix_commits` returns. On
  golang/go both sides find the same 203 commits.
- `co_change`'s git command drops the file itself before `head -10`, so both sides list
  the same 10 files and the site can check that the row counts match. Before, git
  listed 11 lines, the file included.
- The script stops when the lake holds more than one repository. Before, a missing
  `.speed-source` made the re-crawl row add a second copy of golang/go, and every later
  row failed with "name one with --repo".
- Mac run on 2026-12-01, one run each, under a heavy load (load average about 70), ahto
  against git in seconds:

  | Row | ahto | git |
  |---|---|---|
  | history_file | 0.21 | 1.46 |
  | author_commits | 0.17 | 0.64 |
  | owners_12m | 0.14 | 0.14 |
  | co_change | 0.32 | 1.31 |
  | hot_spots | 0.72 | 4.67 |
  | dir_reviewers | 0.16 | 1.74 |
  | security_fixes | 1.65 | 2.25 |
  | files_at_cached | 0.91 | 0.09 |

## Built (2026-12-01): CPU, memory and disk during the first crawl

Asked: the /proof page should draw one line per machine (Mac, cloud server, Linux box) for
CPU, memory and disk during the first crawl, so `crawl_first` must carry those numbers over
time, not just the totals.

Added to `crawl_first` (all new fields; nothing existing changed meaning):

- `cpu_user_s`, `cpu_sys_s`: CPU seconds the crawl used in user and kernel mode, from
  `/usr/bin/time` (the same run that gives `median_s` and `peak_rss_bytes`). Their sum
  divided by `median_s` is how many cores the crawl kept busy on average.
- `lake_bytes`: the whole scratch lake on disk after the crawl (`du -sk`), Parquet, mirror
  and everything else. `parquet_bytes` stays the Parquet files alone.
- `mirror_bytes`: the git mirror inside the lake (`<lake>/git`) on disk.
- `samples`: a list of `[t_s, cpu_pct, rss_bytes, disk_bytes]`, one about every 2 seconds:
  - `t_s` seconds since the crawl started;
  - `cpu_pct` the CPU the crawl used in the interval before this sample, as a share of the
    whole machine (100 means every core busy; one busy core on a 14-core Mac is about 7);
  - `rss_bytes` the memory in use at that moment, summed over the crawl's processes;
  - `disk_bytes` the lake on disk at that moment.
  A crawl shorter than 2 seconds has no samples (`[]`); the totals are still there.

How the sampling works (`sample_tree` in `scripts/speed.sh`):

- The crawl runs in the background under `/usr/bin/time`; a second background loop wakes
  every 2 seconds while the crawl is alive. When the crawl ends the script stops the loop and
  waits for it, so the crawl's wall time is not stretched.
- Each tick lists every process once (`ps` on macOS, `/proc/*/stat` on Linux), walks down
  from the `time` process to all its descendants, and adds their memory. CPU is counted per
  process as the change since the previous tick, kept in a small state file, so a child that
  ends does not make the total drop.
- Linux counts the CPU of finished children in their parent (`cutime`, `cstime`), so nothing
  is lost. macOS `ps` does not, so on the Mac the last slice (up to 2 seconds) of a child
  that ends between ticks is missed: the samples' CPU area can be lower than
  `cpu_user_s + cpu_sys_s`. Use those two for totals, the samples for the shape.
- Disk is `du -sk` of the lake at each tick.
- Only stock tools: `ps`, `du`, `awk`, `getconf`, `perl` for the sub-second clock (launchd
  runs bash 3.2, which has no `EPOCHREALTIME`). The awk works in BSD awk and mawk.
- At most 600 samples are kept. A longer crawl (over 20 minutes) is thinned to 600 evenly
  spaced rows; each kept row's `cpu_pct` is recomputed from the CPU used since the previous
  kept row, so the area under the line (the CPU seconds) stays right.
- The output holds no host name, IP, user name or path: numbers only.

Tested on 2026-12-01:

- `bash -n` and `shellcheck -S warning` clean on `speed.sh` and `speed-publish.sh`.
- The tree and CPU code on the Linux server (bash 5.2, mawk) and on this Mac, with a child
  that spins for 4 seconds and exits: Linux shows 100% on 1 CPU for both ticks; the Mac shows
  the first tick and misses the exited child's last slice, as described above.
- Thinning 1,500 rows gives 600 with the first and last kept and the average CPU unchanged;
  an empty file gives `[]`.
- A real run on the Mac (`CRAWL=1 RUNS=1`) against a local mirror of the ahto repository
  (512 commits): crawl 4.94 s, `cpu_user_s` 9.24, `cpu_sys_s` 1.19, peak RSS 0.80 GB,
  `lake_bytes` 70 MB, `mirror_bytes` 9 MB, two samples. A run against spf13/cobra
  (1,106 commits, 1.65 s) gave `samples: []` and valid totals.

`speed-publish.sh` now accepts `machine.kind` `linux`; run it there with `KIND=linux`.

## Built (2026-12-02)

- `scripts/speed.sh` starts a gateway of its own on a free loopback port (`serve --no-ui`), times
  the REST routes behind `source_get_file` and `source_search` with a fresh `curl` per run (the
  same `measure` and `row` helpers; client start-up counted), and stops it. The rows are in the
  contract above. No schema field was needed beyond `http_status` on `get_file_past_end`.
- `ROWS=tools` runs only these rows and leaves the others null: a quick check on an existing
  lake, not a document for `speed-publish.sh` (which refuses a null row).
- `SEARCH_SYMBOL`, `SEARCH_PHRASE` and `SEARCH_AUTHOR` choose the queries (the author defaults to
  the lake's most frequent author's name, never printed).
- Checked: `shellcheck -S warning` and `bash -n` clean; a real `ROWS=tools` run on a 69,000-commit
  golang/go lake; no `@`, address or path in the output. No test covers `speed.sh`'s output.

## Found (2026-12-02): the live Mac file was a week old

- What the site showed: the Mac half of every speed table on ahto.dev came from the
  2026-11-25 run, 9 rows, built from commit `7622239-dirty`. The server half was the
  2026-12-01 run with 15 rows.
- What existed: a full Mac run made on 2026-12-01 at 14:49 UTC, 15 rows, 5 runs per row,
  commit `v0.1.3-130-g342f6f2`, on golang/go at 68,999 commits. It passed the
  `speed-publish.sh` validator. It had been copied into local site checkouts but never to
  the server's `speed/mac.json`.
- Why: nothing on the Mac publishes. The launchd job `dev.ahto.speed` is written
  (`scripts/speed-mac-install.sh`) but has never been loaded; see "Not built yet". Every
  Mac file on the server so far was copied by hand.
- Why nobody saw it: the heading shows one "Measured" date, the newer of the two files. A
  fresh server file hid a stale Mac file.
- Fixed by hand on 2026-12-02: the 2026-12-01 Mac file was published through the normal
  `path.tmp` then `mv` step. Checked live: the front page shows the Mac first crawl at
  2 min 54 s, a second crawl at 301 ms, and authors across two repositories at 112 ms
  against 484 ms for git. `/tour/` shows both machines for that row.
- A later partial run (`ROWS=tools`, 2026-12-02) was not published: it fills only the new
  rows and leaves the others null, so the validator rejects it, as designed.

## Found (2026-12-03): the first scheduled Mac run died in its load wait

- What the site showed on 2026-12-03 at 07:35 UTC: the server half measured 2026-12-03, the
  Mac half still 2026-12-01. `/speed/*.json` answers 404 on ahto.dev, as the site's Caddy
  matcher intends; the page reads the files on the server, not over HTTP.
- What happened: the launchd job `dev.ahto.speed` is now loaded. Its first run, at 03:00
  local time with `MAXLOAD=4` and `WAIT=150`, found the load above 4 and waited. After about
  an hour the job's log has one line, `Terminated: 15 sleep 60`, and launchd records
  `last exit code = 143`. No file was written, so the Mac file stayed at 2026-12-01.
- Why: a SIGTERM reached only the `sleep 60` child of the wait loop. Under `set -e` the
  failed `sleep` ends the whole script with 143, though the deadline was 90 minutes away.
  Where the signal came from is not known.
- Reproduced: run the script with `MAXLOAD=0 WAIT=1` and kill its `sleep` child. Before the
  fix it exits 143 at once with the same log line. After it, the loop checks the load and the
  deadline again, then skips with exit 0 at the deadline ("load … is above 0; skipped, the
  last file stays").
- Fixed: `sleep 60 || true`. A signal to the script itself, as launchd sends when it stops
  the job, still ends it.

## Built (2026-12-08): the lone_maintainer row

- `lone_maintainer` joins the rows: `ahto function call lone_maintainer limit=10000` (files with at least 3 first-parent commits, all by one author; generated and vendor files left out) against one `git log --first-parent --no-renames --format=@%ae --name-only` piped through awk and the tree's file list. `rows` is the count of files on both sides. The count can differ by the files git cannot see as generated and by `.mailmap`; the git command drops only `vendor/` paths. `null` under `ROWS=tools`.
- Why: the site's hero chip for "files only one person knows" still showed numbers typed on 2026-12-01 (see ahto-site Study 0010). Checked by hand on golang/example (identical lists) and golang/website (58 against 59, the extra one `package-lock.json`); see Study 0059.

## Not built yet

- The Mac launchd job is loaded (first run 2026-12-03, see "Found (2026-12-03)"). It skips a
  night when the 1-minute load stays above `MAXLOAD` (default 4) for its 150-minute wait; a
  Mac that runs agents at night sits above 4 most of the time, so it may need a higher value.
- The site shows one "Measured" date for both machines. It should show each machine's
  date, or mark a file older than a few days, so a stale file is visible.
- The Caddy reload for the site's matcher stays with the site deploy. Until the matcher is
  live, `/speed/*.json` is served publicly (checked 2026-11-25: 200). The content is
  public-safe, so this is a tidiness gap, not a leak.
- A site rsync with `--delete` must exclude `speed/`, or it removes the two files.

## Fixed (2026-12-08): the lone_maintainer git command no longer carries an "@"

- **Found.** The first server speed pass after the row was added (2026-12-08, about 12:45 UTC) stopped in `scripts/lib/clean-json.py` with "an email", so nothing was published. The guard read the git command shown beside the row: `git log ... --format=@%ae`. The `@` there was a line marker for awk, not an address, but the guard cannot tell the two apart, and it should not have to.
- **Decided.** Keep the guard as it is and change the marker: `--format=%x1f%ae`, and awk matches the unit separator (`/^\037/`). A file name cannot start with that byte in practice, and the shown command no longer has an `@`.
- **Proof.** A three-file test repository: the old and the new pipeline both print only the file changed three times by one author; `grep -c @` over the three changed lines is 0; `bash -n scripts/speed.sh` passes.
