---
kind: study
number: 7
title: The demo server
status: running
date: 2026-11-24
public: false
summary: "A read-only ahto demo with the Linux kernel, Go and Rust on one 8-vCPU cloud server, and what the kernel crawl costs."
---

## Asked (owner, 2026-11-24)

A demo server for ahto, "most likely with few big repositories like kernel, go, rust", where a
visitor "cannot edit anything, see settings or things like that", and which hosts the site
too. Is an 8-vCPU, 16 GB cloud server enough? Then, with the server in hand: "setup the server and lets just
get it working on it".

## Found

- The server: Ubuntu 26.04.1, kernel 7.0, 8 vCPU, 15 GiB RAM, 301 GB disk (a CPX42:
  8 vCPU, 16 GB, 320 GB). Measured 2026-11-24.
- ahto builds on it in 36 s with cgo and the duckdb_arrow tag (Go 1.27.4, gcc 15.2,
  git 2.53.0, DuckDB v2.0.1).
- Read-only needs no code. `protocol.rpcs.deny` removes an rpc from every surface (REST,
  JSON-RPC, MCP, gRPC, GraphQL, the function upload). Denying the seven rpcs that change
  the lake or run code leaves 27 of 34. Checked through Caddy on 2026-11-24:
  - `POST /v1/source/repositories`: 405, the route does not take POST;
  - `POST /v1/functions`: 405;
  - JSON-RPC `source.AddRepository`: "no rpc is named source.AddRepository".
- The query engine is already locked down (`LockDown` in `src/query/browse.go`): DuckDB
  reads only the lake directory, has no network, and cannot change its configuration.
  It has no memory or time limit of its own, so the systemd unit caps the process at
  10 GB.
- A crawl of torvalds/linux from the office Mac filled the shared office uplink in about
  2 minutes on 2026-11-24 (router RTT 847 ms, the website 12 s). Big crawls run on the
  server.
- Ports 80 and 443 are open in ufw, and Caddy answers on the server. From outside they
  time out, and tcpdump on the server sees no SYN. The block is upstream of the server,
  most likely a provider firewall that allows only ssh. The owner opened port 80 in
  the provider's console on 2026-11-24. After that, from outside: the UI 200, `base/info` 200,
  `ListRepositories` 200, and every write refused. Port 443 is still closed, which does
  not matter until there is a domain.

## Decided

- One lake, `/var/lib/ahto/lake`, for every demo repository: `ahto serve` reads one lake,
  and reading several lakes (lake locations) is not built.
- ahto listens on 127.0.0.1:8080 only. Caddy serves the built UI from `/opt/ahto/ui` and
  sends `/api/*` to ahto with the prefix stripped, the same as the vite dev proxy.
- `protocol.allow_remote: true`. The local-only guard checks the Host and Origin headers.
  Caddy passes on the visitor's, so with the guard on, every API call answered 403 (seen
  2026-11-24). The listener stays on loopback and ufw does not open 8080, so only Caddy
  reaches ahto.
- `public: true` and `AHTO_ENV=production`; `lake.git.allow_local: false` and
  `local_logins: false`, because the server crawls public repositories only.
- Plain HTTP on :80 until there is a domain. `DOMAIN=<name> scripts/demo-server.sh`
  then turns on Caddy's automatic HTTPS: a site for the name, which gets its own Let's
  Encrypt certificate and serves it on 443, next to the plain `:80` site, which keeps the
  demo reachable by its address. Both sites share one `(demo)` snippet, so the routes are
  written once.
- `lake.sync_interval: 1h` and `lock_timeout: 6h`, so the server's sync waits for a crawl
  instead of failing.
- A CPX42 is enough to start with. The numbers below decide whether it stays enough.

## Built

`scripts/demo-server.sh` sets up a fresh server as root and can run again after any
change. It:
- creates the `ahto` system user and the lake;
- writes `/etc/ahto/ahto.yaml` with the deny list;
- writes the systemd unit, sandboxed (`ProtectSystem=strict`, `MemoryMax=10G`);
- writes the Caddyfile;
- turns on ufw for ssh, 80 and 443;
- starts both services.

The binary and the UI are copied over first: the source with rsync and `go build` on the
server, the UI dist from `ui/app`. `scripts/deploy.sh <user@host>` does this after every
change (owner, 2026-11-24: build locally, copy to the server, rebuild and restart): it sends
the checkout, builds with cgo and the `duckdb_arrow` tag on the server, swaps the binary,
restarts `ahto` and prints `systemctl is-active`. `UI=1` sends the built UI too. The host
is an argument and is never written in the repository.

`UI_DIST=<dir>` (added 2026-11-25) sends a UI built somewhere else. It exists because the
UI session keeps uncommitted work in `ui/`, and a build from that tree would ship it.
After the owner pushed b8bf302, the UI was built from a clean `git archive HEAD` export in
a scratch folder, reusing `ui/app/node_modules` because the lockfile matched HEAD. Then
`UI=1 UI_DIST=<export>/ui/app/dist scripts/deploy.sh` sent it. The demo answered 200 for
the UI and for `/api/v1/source/repositories?totals=true`.

UI chunks across deploys (asked by the UI session, 2026-11-25). A tab still running the
last build loads its lazy chunks by name, and the old `rsync --delete` had removed them, so
Caddy's fallback answered with `index.html` and the import failed with a MIME error.
- `deploy.sh` sends `assets/` first and without `--delete`, then `index.html` and the
  rest with `--delete` (excluding `assets/`). On the server it then deletes chunks older
  than 7 days. `rsync -a` gives each sent file the build's time, so a chunk that no build
  has sent for a week goes.
- Caddy serves `/assets/*` from its own `handle`, with no fallback. A file that exists
  gets `Cache-Control: public, max-age=31536000, immutable`. A missing one is a 404 with
  `no-store`; without it, the CDN added its 4-hour default to the 404.
- Every other path, including `index.html` and the SPA fallback, gets `no-cache`, so a
  deploy shows on the next load.
- Checked on demo.ahto.dev the same day: an existing chunk gave 200 immutable;
  `/assets/gone-zz9.js` gave 404 no-store; `/` and `/code/x` gave 200 `text/html` with
  no-cache; the API answered 200.

The demo crawls run as the `ahto` user in the transient unit `ahto-crawl-demo`, one after
another: linux, then go, then rust. Each one writes `/usr/bin/time -v` and the lake size
next to the lake.

## Kernel crawl (2026-11-24)

`crawl https://github.com/torvalds/linux` started at 18:11:07Z, run by a script under a
systemd-run unit with `/usr/bin/time -v`, JSON logs, `--lock-timeout 6h`.

| Stage | Result | Took |
|---|---|---|
| discover | 1 ref | 0.5s |
| fetch | 9,765,761 objects | 7m31s |
| list | 12,032,333 objects | 24.7s |
| read | 1,508,225 commits, 7,279,441 trees | 6m16s |
| diff | 25,664,629 changes | 5m58s |
| blobs | 3,244,667 blobs, 3,283,235 file versions | 36m47s |
| write | | 4.6s |
| publish | manifest 1 | 0.5s |

Crawl to publish: 57m7s wall, 1h19m52s CPU. The lake is 33 GB.

### The derive ran out of memory

About 5 seconds into derive (path_changes and tree_files), at 19:08:14Z, the kernel's
OOM killer killed ahto: 13.8 GB resident, 14.3 GB peak for the unit. systemd then stopped
the whole unit, so the golang/go and rust-lang/rust crawls never started. The crawl data
was safe: publish had written manifest 1 before derive started.

Cause: DuckDB took its default memory limit, 80% of RAM (about 12 GB on this 15 GB
server), on top of the Go heap the crawl stages had left and the gateway's own process.
The blobs stage also logged nothing for 36 minutes, because progress lines went only to
a terminal.

Fixed (2026-11-24):

- `lake.limits.query_memory`, default `50%`, sets DuckDB's `memory_limit` for every query
  engine (queries, derive, compaction); a size such as `4GB` works too. What does not fit
  spills to disk where the step allows it. A test reads back `current_setting('memory_limit')`.
- Before derive, the crawl hands its freed Go heap back to the OS (`debug.FreeOSMemory`).
- Off a terminal, a stage logs a progress line at most once a minute (done, total, took).

### The capped derive still ran out of memory

With the cap at 4GB, `ahto storage derive` and the derive at the end of the golang/go
crawl both failed after about 3 seconds with DuckDB's "Out of Memory Error: could not
allocate block of size 256.0 KiB (3.7 GiB/3.7 GiB used)". Nothing spilled: the temp
directory stayed empty, even with 2 threads. The crawl only warns when the derive fails,
so the go crawl itself finished (5m7s wall, 7.2 GB peak resident).

The lake then held 26,066,309 changes, 1,577,356 commits, 3,496,889 blobs and 3,545,047
file versions. Probing the rebuild query part by part on the server (2026-11-24):

| Part | Result |
|---|---|
| Each of the three grouped sides (commits, blobs, file versions) alone | about 1 s each |
| changes sorted by path, path_raw, commit_oid alone | 10 s |
| All the joins, no sort | 9 s, 3.0 GB resident |
| All the joins and the sort in one query (the old derive) | out of memory |
| The joins to an unsorted Parquet file, then that file sorted | 26 s + 38 s, 4.4 GB peak |

So the join's hash tables and the sort did not fit in the cap together, and DuckDB did
not spill either of them. Fixed in b8c8760: the derive writes the joined rows to one
unsorted file in the run's directory, then sorts that file on its own into path_changes.
The publish or the abort removes the run's directory, so the file is cleaned up either way.
On the server, `ahto storage derive` then rebuilt all 26,066,309 rows in 44 s at a
4.4 GB peak.

### Rust crawl (2026-11-24)

`crawl https://github.com/rust-lang/rust` ran from 19:58:57Z to 20:11:53Z on the fixed
build, into the same lake, in its own unit capped at 12 GB.

| Stage | Result | Took |
|---|---|---|
| discover | 1 ref (main) | 1.2s |
| fetch | 2,775,971 deltas resolved | 1m48s |
| list | 3,592,096 objects | 9.1s |
| read | 349,747 commits, 2,028,046 trees | 2m21s |
| diff | 5,428,431 changes | 2m1s |
| blobs | 1,214,275 blobs, 1,376,884 file versions | 6m19s |
| write | | 2.8s |
| publish | manifest 7 | 0.6s |
| derive | path_changes appended, no error | 13.6s |
| parse | new Go files | 0.7s |

12m56s wall, 4.0 GB peak resident, exit 0. The lake holds all three repositories in
50.2 GB (50,216,214,713 bytes).

The crawl warned that git 2.53.0 may lack the fix for a CVE and named 2.56.1. Ubuntu
26.04 offers only 2.53.0-1ubuntu1.1 (apt, 2026-11-24). The server crawls only public
repositories from GitHub, so this is left for now.

### Where a first crawl spends its time

On the kernel, blobs took 36m47s of 57m7s, and the crawl used 1h19m52s of CPU in that
time: under 1.5 of 8 cores on average. The blobs stage reads every new blob through one
`git cat-file` stream (`readBlobs` in `src/crawl/changes.go`), so it runs on one core.
Reading the blobs over one stream per core should cut the stage several times over; not
built or measured yet. A later crawl of the same repository reads only the objects the
lake has not seen, so this cost is paid once per repository.

Verdict on the CPX42 (8 vCPU, 16 GB): enough to crawl the kernel in under an hour,
golang/go in about 5 minutes and rust-lang/rust in about 13. The derive fits with the
cap at 4GB in `/etc/ahto/ahto.yaml` and the two-step sort; the largest peak of the three
crawls was 7.2 GB resident.

### No email addresses in public mode (2026-11-24)

ahto-ui saw author emails in the raw JSON of GetCommit and ListAuthors on the demo. The
UI hid them, but the API still sent them. In public mode (`public: true` or AHTO_PUBLIC),
the gateway now drops every email address before it answers:
- GetCommit's author and committer, ListHistory, GetTree's and GetFile's last change,
  a file's owners, ListAuthors, GetUpkeep's active authors, and GetBlame's commits carry
  the name with an empty email;
- commit messages and subjects go through `query.HideEmails`, the same pattern client SQL
  masks with, so a `Signed-off-by:` line reads `Name <[email hidden]>`;
- the answer cache keys on public mode, so a cached answer from before the switch is never
  served.

`TestPublicHidesEmails` (`src/source/privacy_test.go`) asks all seven routes in and out of
public mode and fails on any address. File contents are not masked: the source is public.

## Domain and HTTPS (2026-11-25)

The demo got a domain behind a CDN proxy. Over plain HTTP it answered 200, but
HTTPS answered 521 from the CDN: the zone's SSL mode makes the CDN dial the origin on
443, and Caddy served `:80` only. The script was rerun with `DOMAIN=<name>`:

- Caddy passed the HTTP-01 challenge through the CDN proxy on 80 (Let's Encrypt
  dialed in through the CDN's addresses), obtained the certificate within about 8
  seconds and listens on 443. Port 443 was already open upstream.
- Checked on 2026-11-25 from outside: HTTPS through the CDN 200 for the UI and for
  `/api/v1/functions`; plain HTTP on the name answers 308 to HTTPS; the origin straight on
  443 with the name verifies the chain (curl verify result 0); plain HTTP by address 200.
- Because the origin certificate is a public one that verifies, the zone can use Full
  (strict). A CDN origin certificate is not needed. It would only help if the
  HTTP-01 challenge stopped passing, for example if the zone ever redirected port 80 to
  HTTPS before it reached the origin.
- Flexible mode must not be used: the CDN would dial port 80 and Caddy's redirect to
  HTTPS would loop.
- The rerun also wrote `limits.query_memory: 4GB` back into the script's config, the
  value the server already had, so a rerun no longer drops it.

## Advisory feeds on a timer (2026-11-25)

Asked by the owner: does the server keep its security data fresh? Found: the
repositories sync every hour on the lake's schedule (go, rust and linux all synced within
the last hour), but the advisory feeds (OSV for Go, crates.io, Linux, npm, PyPI and Maven,
plus CISA KEV and EPSS) had been fetched once, by hand, at 10:35Z and had nothing to
refresh them. Worse, `security.SyncAdvisories` was not in the deny list, so any visitor
could make the server download several hundred MB with one POST to
`/v1/security/sync`.

Built: the script denies `security.SyncAdvisories`, and a systemd timer
(`ahto-advisories.timer`, 10 minutes after boot, then every 6 hours) runs
`ahto security sync` as the ahto user with `MemoryMax=3G`. The CLI waits for the lake lock
like a crawl, and the gateway picks up the new manifest by itself. The first run took 30
seconds of wall time and peaked at 0.9 GB of memory. Afterwards every feed showed a
fetch time of 13:52Z, the POST answered 404 and `/openapi.json` no longer lists the
route.

## Demo bug report from the site screenshots (2026-11-25)

The ahto-site session, while taking screenshots of the demo, reported four issues. The
report came through ahto-ui.

1. **The golang/go Query lens gave lake-wide numbers.** The monthly commits query showed
   15,558 commits and 2,290 people for 2026-09, which is all three repositories. This is
   how the lake works: only `repositories`, `remotes`, `crawl_runs`, `ref_updates` and
   `repo_commits` carry a repository id, while `commits`, `trees` and `blobs` are
   addressed by content and shared across repositories. A query scoped to one
   repository uses the existing macros `commits_of('<repo_id>')`, `head_tree`,
   `head_files` and `files_at`, or joins `repo_commits`. The fix is in the lens, so it
   went to ahto-ui. The server did not change.
2. **rust-lang/rust Overview showed 1 person, bors, with 400 commits.** The Overview
   counts the newest 400 commits of the first-parent walk (StreamHistory), and rust
   lands every change through its merge bot, so all 400 are bors merges. The fix is to
   use ListAuthors, which counts the full history with merges left out (git log
   `--no-merges --full-history`). It now takes a `since` and `until` window
   (half-open, fields 4 and 5). Checked on the demo with 3db3485: rust since 2026-08-25
   lists 540 people, and the top one has 396 commits. The UI switch went to ahto-ui.
3. **The golang/go Security lens printed 2 email addresses.** Two holes in public mode:
   - git keeps an address typed into the author name field, and that name was sent as
     it was;
   - search keyed its own answer cache without public mode, so a hit cached before
     the switch kept its address.

   Both are fixed in 35c397c: names go through `query.HideEmails` too, and the search
   cache key includes public mode. `TestPublicHidesEmails` now has an author whose name
   is an address and two search routes. Checked on the demo: golang/go ListAuthors (2,998
   people) and a search for `golang.org` contain no address. The only "@" left is a name
   with no domain, "Qingwei Li@WSL".
4. **Home showed linux with 41,914 people against 41,943 in the lake.** Both numbers are
   right. Checked on the demo:
   - 41,943 is everyone who authored a commit;
   - 41,914 is ListAuthors, which leaves merges out;
   - 29 linux people authored only merges.

   The label should say merges are left out. That is ahto-ui's work.

## php-src and node (2026-11-25)

Asked by ahto-ui on behalf of the site: add php/php-src and nodejs/node, default branches,
read only, and report each first crawl time and the Home numbers.

The disk was checked first: 230 GB free, 21% used. Both crawls ran one after the other,
each with `crawl --lock-timeout 6h` under `/usr/bin/time -v`:

| Repository | First crawl | Peak resident | Exit |
|---|---|---|---|
| php/php-src | 10m51s | 2.99 GB | 0 |
| nodejs/node | 6m42s | 3.24 GB | 0 |

The lake went from 50.2 GB to 57.2 GB.

The Home numbers below were read over HTTPS from the public gateway. They use the same
calls Home makes (`ui/app/src/lake-data.ts`):

- `resolve` for HEAD;
- `files/summary` for files and bytes;
- `activity` by month for changes.

MB is 2^20 bytes, as `ui/app/src/format.ts` prints it.

| Repository | Changes | Files | Size |
|---|---|---|---|
| golang/go | 65,304 | 16,642 | 152.5 MB |
| nodejs/node | 46,484 | 57,503 | 703.9 MB |
| php/php-src | 83,380 | 28,974 | 143.2 MB |
| rust-lang/rust | 45,565 | 64,914 | 222.0 MB |
| torvalds/linux | 77,703 | 97,393 | 1,600.0 MB |
| lake, 5 repositories | 318,436 | 265,426 | 2,821.6 MB |

The City lens loads for both. `files/stats/stream` answered 200 with no error events:

- php-src: 28,974 files in 1.9 s;
- node: 57,503 files in 1.9 s.

Both counts match the file summary.

## API and UI roll from main and the open UI branches (2026-11-25)

**Asked.** The owner, after pushing main at 875a0ed: push the UI and the API side, "basically
push the demo.ahto.dev too".

**Found.** The UI work sits on three open, pushed branches (`feat/ui-timebar-ux`,
`feat/ui-repo-list`, `feat/ui-overview-tabs`, PRs #2 to #4), each 6 commits behind main.
None of them changes `proto/`, `src/`, `cli/` or `entrypoint/`. Merged together onto main, they
conflict only in the PRD text and in the generated `security_pb.ts`.

**Built.** In a throwaway clone (the checkout and its branches untouched): main plus the
three branches, taking main's `ui/app/src/gen` and PRD. `tsc --noEmit` and `vite build`
pass, and the UI tests pass, 239 of 239. `UI=1 scripts/deploy.sh` from that clone; the
server code is main's, and the version shows the merge commit, f519ae9.

**Proof on https://demo.ahto.dev.** The page loads bundle `index-Cq6c0dce.js`. ListFindings
on golang/go with `kinds=dangerous_call` answers in 0.53 s: total 7,706, folders src=7146,
test=545, misc=15. The first finding has `rule_id` go-tls-insecure-skip-verify and
`direct` false.

## Markdown docs and llms files from the UI (2026-11-26)

**Asked.** ahto-ui (peer session, 2026-11-26 11:43Z): the UI's dist now holds `/docs/*.md`,
`/llms.txt` and `/llms-full.txt`. Caddy sent the `.md` files with no Content-Type, and a
missing `/docs/x.md` came back as `index.html` with 200. They suggested a matcher and
`respond 404` inside the main handle.

**Found.** In the main handle `try_files {path} /index.html` is a rewrite, and Caddy runs
rewrites before `respond`, so a `respond` there never sees the missing path. On the server's
Caddy v2.11.9, `/docs/install.md` already came back as `text/markdown; charset=utf-8`
(checked 2026-11-26 after the UI deploy); the missing type was Caddy 2.6.2's. A missing
`/docs/nope.md` came back as `index.html` with 200. The explicit header stays, so the type does
not depend on the server's MIME table; `file_server` only sets Content-Type when none is set.

**Built.** In `scripts/demo-server.sh`, a `handle` for those three paths before the main one,
shaped like the `/assets/*` handle: `file_server` with no fallback (so a missing file is its
404), `Cache-Control: no-cache`, `no-store` on the 404, and `Content-Type:
text/markdown; charset=utf-8` on a `.md` file that exists. The generated Caddyfile passes
`caddy validate` with the server's Caddy v2.11.9 (in a temp dir, the live file untouched).
It reaches the server with the next `UI=1` deploy, applied by hand like the
`X-Forwarded-Prefix` change, because `deploy.sh` does not rewrite the Caddyfile.

**Shipped (2026-11-26).** After the owner merged the UI docs (PR #16, 16fba1e), a clean clone of
main at 5faf7d5 went out with `UI=1`. UI typecheck and tests (272 of 272) and the build passed
first, and the dist had no repository name, no preview links, no emails besides the generic
`git@github.com:org/repo.git` example, and no address besides 127.0.0.1. The ahto.dev site
(ahto-site PR #6, e145a83, docs links to the demo) went out the same hour from a clean clone,
check 20 of 20, assets first without `--delete`, then the rest with `/speed` kept. Live checks: both
sites 200; `/docs`, `/docs/api/base/Ping`, `/llms.txt`, `/llms-full.txt` and `/api/llms.txt` 200;
`/docs/install.md` is `text/markdown`; `/api/v1/base/update` 403. The live page, its bundle, the
chunks it names and the served Markdown pass the same greps. The new Caddy handle is waiting on
the owner's script; until then `/docs/nope.md` is still `index.html` with 200.

**Live (2026-11-26 ~12:35Z).** The classifier refused my ssh edit of the live Caddyfile twice,
so the owner ran the script (backup, insert before the main handle, `caddy validate`, reload).
Checks afterwards: `/docs/nope.md` 404; `/assets/nope.js` 404; `/docs/install.md` 200
`text/markdown`; `/llms.txt`, `/llms-full.txt` 200 `text/plain`; `/docs`, `/docs/api/base/Ping`
and `/` 200 `text/html`; `/api/openapi.json` 200; ahto.dev 200. The docs 404 carries
`Cache-Control: no-cache`, not `no-store`: the handle-wide header wins over the `@missing` one.
Both tell the proxy in front not to add its 4-hour default, so the result is the same and the
handle stays as it is.

**README.** The Install section's clone line is in a private block, which the UI's docs build
strips. The public text now says the source is not public yet and keeps the `mise` build steps
outside the block, so the public page is not left empty.

## Authors with an empty name (2026-11-26)

**Asked.** ahto-ui reported that ListAuthors on the demo gives 18 authors an empty name.
Linux has 17 of them, with 15,897 commits. php-src has 1, with 3,802 commits.

**Found.** git lets a commit carry a blank author name or email. Old kernel and php-src
commits do this, for example `author  <a@b>` or `author Name <>`. `owners()` in
`src/query/graph.go` keys authors by email and keeps the smallest name with `minText`.
`minText` skips NULL, but an empty string is not NULL. "" sorts before every real name, so
one blank commit replaced that person's name. A blank email was also used as the key, so
everyone without an email became one author.

**Checked, same problem not present.**
- `ByName` (`src/query/workbench.go`) already trims names and keeps nameless authors apart.
- `SearchPeople` (`src/query/search.go`) matches words in the name, so a blank name never
  matches.
- The `any_value(author_name)` in `derive.go` is per commit.
- The `arg_min` last-commit author in `browse.go` is one commit's own name.

**Decided and built.** `nonBlank` turns a name or email that is only white space into
nil before keying and `minText`. A person keeps their real name, and the author key falls
back to the name when the email is blank. An author with no name on any commit stays
nameless. There is no answer cache to bump: the in-memory caches are cleared on restart,
and the ETag includes the build version. A browser that already holds an `immutable`
/authors answer keeps it until its cache is cleared.

**Proof.** `TestListAuthorsBlankIdent` (`src/source/workbench_test.go`) writes raw
commits: 2 commits as Ann, 1 with a blank name and Ann's email, two with a name and a blank
email, and 1 with neither. Without the fix it fails with `["||3" "|ann@example.com|3"]`.
With the fix the authors are `Ann|ann@example.com|3`, `Bo||1`, `Cy||1` and `||1`.

## UI and engine at 7594126, and the parse killed for memory (2026-11-26)

**Asked.** Owner: deploy everything once main was pushed (7594126). ahto-ui waited on #18
and #20 (the functions UI) and on `function.Call` leaving the demo's deny list, which the
built-in Call (6143ea3) made safe to allow.

**Done.** `UI=1 scripts/deploy.sh` from a clean clone of main finished at 18:36 UTC and
printed `ahto version 7594126`. It is the first deploy of the one binary (atlas/adr/0008):
it installs `dist/ahto` and removes `/usr/local/bin/ahto-engine`, and the systemd unit only
starts `/usr/local/bin/ahto`. The UI dist was grepped first: only placeholder emails, test
addresses and `/Users/you` examples. `- function.Call` was removed from the server's config
(backup `ahto.yaml.bak-20261126T183639Z`) and ahto restarted. `/healthz`, `/v1/base/info`
and, through Caddy, `/` and `/api/v1/base/info` answered 200 with version 7594126.

**Found.** The full `ahto parse` started before the deploy did not finish: the kernel
killed it for memory at 18:33:58 UTC, after 3 h 16 min at about 8.6 GB. Its log is empty,
so there are no row counts. The restart then cancelled the parse the service had queued
("list the blobs to parse: context canceled"). Running it again as it is would be killed
the same way, and could take the serving process with it.

**ahto.dev.** `mise run check` passed 37 of 37 on ahto-site main (f883255) and its build was
clean, but the upload to `/srv/ahto-site` was denied to the agent. The owner runs it.

**e235453, the same evening.** ahto-ui asked for the docs inside the app (#21) on the
demo. `UI=1 scripts/deploy.sh` from a clean clone at e235453, 19:2x UTC. The UI dist was
grepped first: no `0x19`, company emails, provider names, secrets or real addresses, only
`git@github.com`, `/Users/you` and an icon path that looks like an address. The live page
loads the same `index-BsLWRH7L.js` as the build, and `/`, `/docs`, `/llms.txt`,
`/api/healthz` answer 200 with version e235453.

**fd0c6d2 and ahto.dev, 2026-11-27.** The owner asked for both sites and the APIs. ahto.dev:
the owner ran the site deploy at ahto-site f883255 (37 of 37 checks); `/compare/` is
byte-identical to the build, `/` renders its speed template with no template text left, and
the speed files answer 404. The demo: `UI=1 scripts/deploy.sh` from a clean clone at
fd0c6d2, about 06:33 UTC, with the UI built in that clone. The UI dist scan found only
`git@github.com` and the `/Users/you` placeholder. The live page loads the build's
`index-BeVh3vcC.js`; `/`, `/docs`, `/llms.txt`, `/api/healthz`, `/api/v1/base/ping`,
`/api/v1/base/services` (base, function, security, settings, source), `/api/openapi.json`,
JSON-RPC `base.ping`, `/api/v1/source/repositories` and a `select 1` through
`/api/v1/source/query` answer 200, and `/api/v1/base/info` reports fd0c6d2.

## Not done

- A memory limit for `ahto parse` (or a parse in batches) so a full parse of the demo's
  repositories finishes; until then the code views of the newest commits stay empty.
- The UI side of the demo bug report above: Query lens scoping, Overview people from
  ListAuthors with `since`, and the "merges left out" label.
- The UI's read-only mode, which hides settings and edit controls. That is ahto-ui's
  work.
- A memory and time limit per SQL query.
