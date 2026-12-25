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

- The server: Ubuntu, 8 vCPU, 15 GiB RAM, 301 GB disk (sold as 8 vCPU, 16 GB, 320 GB).
  Measured 2026-11-24.
- ahto builds on it in 36 s with cgo and the duckdb_arrow tag (Go 1.27.4, gcc 15.2,
  DuckDB v2.0.1).
- Read-only needs no code. `protocol.rpcs.deny` removes an rpc from every surface (REST,
  JSON-RPC, MCP, gRPC, GraphQL, the function upload). Denying the seven rpcs that change
  the lake or run code leaves 27 of 34. Checked through Caddy on 2026-11-24:
  - `POST /v1/source/repositories`: 405, the route does not take POST;
  - `POST /v1/functions`: 405;
  - JSON-RPC `source.AddRepository`: "no rpc is named source.AddRepository".
- The query engine is already locked down (`LockDown` in `src/query/browse.go`): DuckDB
  reads only the lake directory, has no network, and cannot change its configuration.
  It has no memory or time limit of its own, so the service caps the process at 10 GB.
- A crawl of torvalds/linux from the office Mac filled the shared office uplink in about
  2 minutes on 2026-11-24 (router RTT 847 ms, the website 12 s). Big crawls run on the
  server.
- Caddy answers on the server itself, but from outside the web requests time out: the
  block is upstream of the server. The owner opened plain HTTP upstream on 2026-11-24.
  After that, from outside: the UI 200, `base/info` 200, `ListRepositories` 200, and every
  write refused. HTTPS is still closed, which does not matter until there is a domain.

## Decided

- One lake for every demo repository: `ahto serve` reads one lake, and reading several
  lakes (lake locations) is not built.
- ahto listens on loopback only. Caddy serves the built UI from disk and sends `/api/*`
  to ahto with the prefix stripped, the same as the vite dev proxy.
- `protocol.allow_remote: true`. The local-only guard checks the Host and Origin headers.
  Caddy passes on the visitor's, so with the guard on, every API call answered 403 (seen
  2026-11-24). The listener stays on loopback, so only Caddy reaches ahto.
- `public: true` and `AHTO_ENV=production`; `lake.git.allow_local: false` and
  `local_logins: false`, because the server crawls public repositories only.
- Plain HTTP until there is a domain. `DOMAIN=<name> scripts/demo-server.sh` then turns
  on Caddy's automatic HTTPS: a site for the name gets its own Let's Encrypt certificate,
  next to the plain HTTP site. Both sites share one `(demo)` snippet, so the routes are
  written once.
- `lake.sync_interval: 1h` and `lock_timeout: 6h`, so the server's sync waits for a crawl
  instead of failing.
- This server size is enough to start with. The numbers below decide whether it stays enough.

## Built

`scripts/demo-server.sh <user@host>` sets up a server and can run again after any change. Since
#722 (2026-12-05) it is a thin wrapper that runs the Ansible role `deploy/ansible/roles/ahto`
against the host over ssh from the operator machine (PRD 0011, entry of 2026-12-05); until then
it was a root bash script with the heredocs below. The role does:
- creates the `ahto` system user and the lake;
- writes ahto's config with the deny list;
- writes the service unit, sandboxed and capped at 10 GB of memory;
- writes the Caddyfile;
- turns on the firewall;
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

The demo crawls run as the `ahto` user in a transient service, one after another: linux,
then go, then rust. Each one writes `/usr/bin/time -v` and the lake size next to the lake.

## Kernel crawl (2026-11-24)

`crawl https://github.com/torvalds/linux` started at 18:11:07Z, run by a script in a
transient service with `/usr/bin/time -v`, JSON logs, `--lock-timeout 6h`.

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
OOM killer killed ahto: 13.8 GB resident, 14.3 GB peak for the unit. The service manager
then stopped the whole unit, so the golang/go and rust-lang/rust crawls never started. The
crawl data was safe: publish had written manifest 1 before derive started.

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

The crawl warned that the server's git may lack the fix for a CVE, and the distribution
offered no newer package on 2026-11-24. The server crawls only public repositories from
GitHub, so this is left for now.

### Where a first crawl spends its time

On the kernel, blobs took 36m47s of 57m7s, and the crawl used 1h19m52s of CPU in that
time: under 1.5 of 8 cores on average. The blobs stage reads every new blob through one
`git cat-file` stream (`readBlobs` in `src/crawl/changes.go`), so it runs on one core.
Reading the blobs over one stream per core should cut the stage several times over; not
built or measured yet. A later crawl of the same repository reads only the objects the
lake has not seen, so this cost is paid once per repository.

Verdict on the server (8 vCPU, 16 GB): enough to crawl the kernel in under an hour,
golang/go in about 5 minutes and rust-lang/rust in about 13. The derive fits with the
cap at 4GB in the server's config and the two-step sort; the largest peak of the three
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

Since 2026-12-01, client SQL on the server reads an email column as a salted hash, not as
`[email hidden]`, so `reverse()` or `hex()` cannot carry an address out (ADR 0028, Study
0039).

## Domain and HTTPS (2026-11-25)

The demo got a domain behind a CDN proxy. Over plain HTTP it answered 200, but
HTTPS answered an origin error from the CDN: the CDN dials the origin over HTTPS, and
Caddy served plain HTTP only. The script was rerun with `DOMAIN=<name>`:

- Caddy passed the HTTP-01 challenge through the CDN proxy on 80 (Let's Encrypt
  dialed in through the CDN's addresses), obtained the certificate within about 8
  seconds and serves HTTPS.
- Checked on 2026-11-25 from outside: HTTPS through the CDN 200 for the UI and for
  `/api/v1/functions`; plain HTTP on the name answers 308 to HTTPS; the origin's own
  certificate verifies (curl verify result 0).
- Because the origin certificate is a public one that verifies, the CDN can check it
  strictly. A CDN origin certificate is not needed. It would only help if the HTTP-01
  challenge stopped passing, for example if the CDN ever redirected plain HTTP to HTTPS
  before it reached the origin.
- The CDN must not reach the origin over plain HTTP: Caddy's redirect to HTTPS would
  loop.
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

Built: the script denies `security.SyncAdvisories`, and a timer (10 minutes after boot,
then every 6 hours) runs `ahto security sync` as the ahto user, capped at 3 GB of memory.
The CLI waits for the lake lock like a crawl, and the gateway picks up the new manifest by itself. The first run took 30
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
   with no domain, of the form `Name@WSL`.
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
(ahto-site PR #6, docs links to the demo) went out the same hour from a clean clone,
check 20 of 20, assets first without `--delete`, then the rest with `/speed` kept. Live checks: both
sites 200; `/docs`, `/docs/api/base/Ping`, `/llms.txt`, `/llms-full.txt` and `/api/llms.txt` 200;
`/docs/install.md` is `text/markdown`; `/api/v1/base/update` 403. The live page, its bundle, the
chunks it names and the served Markdown pass the same greps. The new Caddy handle is waiting on
the owner's script; until then `/docs/nope.md` is still `index.html` with 200.

**Live (2026-11-26 ~12:35Z).** The agent was refused twice when it tried to edit the live
Caddyfile, so the owner ran the script (backup, insert before the main handle,
`caddy validate`, reload).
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
it installs `dist/ahto` and removes the old `ahto-engine` binary, and the service starts
only `ahto`. The UI dist was grepped first: only placeholder emails, test
addresses and `/Users/you` examples. `- function.Call` was removed from the server's config
(after a backup) and ahto restarted. `/healthz`, `/v1/base/info`
and, through Caddy, `/` and `/api/v1/base/info` answered 200 with version 7594126.

**Found.** The full `ahto parse` started before the deploy did not finish: the kernel
killed it for memory at 18:33:58 UTC, after 3 h 16 min at about 8.6 GB. Its log is empty,
so there are no row counts. The restart then cancelled the parse the service had queued
("list the blobs to parse: context canceled"). Running it again as it is would be killed
the same way, and could take the serving process with it.

**ahto.dev.** `mise run check` passed 37 of 37 on ahto-site main and its build was
clean, but the upload to the server was denied to the agent. The owner runs it.

**e235453, the same evening.** ahto-ui asked for the docs inside the app (#21) on the
demo. `UI=1 scripts/deploy.sh` from a clean clone at e235453, 19:2x UTC. The UI dist was
grepped first: no `0x19`, company emails, provider names, secrets or real addresses, only
`git@github.com`, `/Users/you` and an icon path that looks like an address. The live page
loads the same `index-BsLWRH7L.js` as the build, and `/`, `/docs`, `/llms.txt`,
`/api/healthz` answer 200 with version e235453.

**fd0c6d2 and ahto.dev, 2026-11-27.** The owner asked for both sites and the APIs. ahto.dev:
the owner ran the site deploy from that same ahto-site commit (37 of 37 checks); `/compare/` is
byte-identical to the build, `/` renders its speed template with no template text left, and
the speed files answer 404. The demo: `UI=1 scripts/deploy.sh` from a clean clone at
fd0c6d2, about 06:33 UTC, with the UI built in that clone. The UI dist scan found only
`git@github.com` and the `/Users/you` placeholder. The live page loads the build's
`index-BeVh3vcC.js`; `/`, `/docs`, `/llms.txt`, `/api/healthz`, `/api/v1/base/ping`,
`/api/v1/base/services` (base, function, security, settings, source), `/api/openapi.json`,
JSON-RPC `base.ping`, `/api/v1/source/repositories` and a `select 1` through
`/api/v1/source/query` answer 200, and `/api/v1/base/info` reports fd0c6d2.

## Unknown authors and unmatched accounts on every demo repository (2026-11-27)

**Asked.** The owner reported two problems:
- The person card for Niko Matsakis (rust, 4,290 commits) says "No GitHub or GitLab
  account matched". He has a GitHub account.
- Home lists "no name in git" with 9,683 commits, and the linux code page shows "no name
  in git" too.

The bar is 0 unknown authors on every demo repository, with each bug fixed at its root.
ahto-ui diagnosed it. The engine fix went to the ahto session.

**How it was checked.** RunQuery on the demo lake grouped authors by the hash of the author
email, so no address was read. ListAuthors was read at HEAD for each repository. The
upstream author came from `gh api repos/<owner>/<repo>/git/commits/<sha>` and from the
GraphQL `author.user.login`. The repositories' own `.mailmap` files were compared through
a script that printed no addresses.

**Nameless commits per repository, in the lake:**

| repository | name, email and time NULL | name empty in git | ListAuthors blank rows |
|---|---|---|---|
| golang/go | 0 | 0 | 0 |
| nodejs/node | 0 | 0 | 0 |
| php/php-src | 0 | 3,802 | 1 (3,802 commits) |
| rust-lang/rust | 0 | 0 | 0 |
| torvalds/linux | 108 (+1 committer) | 98 | 4 (109, 11, 1, 1 commits) |

**Found. Cause 1: the parse drops a non-UTF-8 author line.** In `src/crawl/ingest.go:383-388`,
`identOf` keeps only `author_raw` when the name is not valid UTF-8. It sets the name, email,
time and zone to NULL, although the time is plain ASCII. The commit's `encoding` header is
never used. Nothing reads `author_raw` back, so these 108 linux commits have no author, and
their 1970-01-01 time comes from the NULL time. Of the 108 commits, 105 have no `encoding`
header and contain Latin-1 bytes, and 3 declare ISO-8859-2. Upstream names include:
- Ilpo Järvinen (e49aa5d45680, 8dd71c5d28cd)
- Timo Teräs (7b9eb9e2099f)
- Daniel Marjamäki (6b495f4c5acc)
- Björn Steinbrink (2e3884b5b167)
- Rafał Bilski (dadb49d8746b)
- Michel Dänzer (18088748d2a4)
- Dag-Erling Smørgrav (abe842eb98c4)

One commit also lost its committer (73f5e28b3367, a Latin-1 ç).

**Found. Cause 2: no `.mailmap`.** ahto never reads `.mailmap`. `git log --format='%an'` is
empty upstream for the 98 linux commits as well. But `%aN` and `git shortlog` apply linux's
`.mailmap`, which names 18 of their 19 author emails, for example Jeff Garzik (51 commits),
James Bottomley and Christoph Hellwig. The 19th, af25e94d4dcf, has no name and no email
upstream. Its first Signed-off-by is Keith Owens.

The 3,802 php-src commits (1999-10-08 to 2009-07-09) are the scripted "ChangeLog update" and
"NEWS update" commits. They come from one author email whose local part is "changelog".
Their committer is empty, they have no GitHub login, and php-src has no `.mailmap`. So they
come from a bot that needs a name, not from an unknown person. node and rust have a
`.mailmap`, and go does not.

**Found. Cause 3: logins come only from noreply addresses.** In `src/source/profile.go:21-48`,
`profileOf` finds a login only in a GitHub or GitLab noreply address. Its comment says it never
guesses one from a name. Any other author email therefore gets no profile. Logins found at
HEAD:

| repository | authors with a login |
|---|---|
| go | 90 of 3,000 |
| node | 560 of 4,814 |
| php | 140 of 1,724 |
| rust | 1,116 of 9,094 |
| linux | 4 of 41,924 |

Niko Matsakis has three author emails in rust, with 4,346, 3 and 2 commits. GitHub links the
first to nikomatsakis (fff9c2b6db70). We sampled 40 authors without a noreply address in each
repository. GitHub's own commit-to-user link finds a login for 34 in go, 34 in rust, 33 in
php, 33 in node and 23 in linux. About 60,600 distinct author emails need a lookup. GraphQL
takes 100 commits per query at a cost of 1 point, which is about 610 queries. The REST commit
endpoint would take about 12 hours at 5,000 calls an hour.

**Found. The 9,683-commit row.** That row was Christoph Hellwig, from the blank-name `minText`
bug above. 64ba82f fixed it and is in the deployed c609296. ListAuthors now gives his name.
What still shows "no name in git" is causes 1 and 2.

**Checked, not a bug.** The very short names were compared with upstream and match it:
- rust and node "=" (ea347b619e36, e57bf473517f)
- rust "C" (f7a6f0cae3f6)
- linux "???" (e0ae2519ca00)

**Duplicates found.**
- Authors are grouped in three places:
  - `owners()` in `src/query/graph.go`
  - `ByName` in `src/query/workbench.go`
  - `mergePeople` in `ui/app/src/lake-data.ts`
- `count(DISTINCT coalesce(author_email, author_name))` is repeated in `src/query/browse.go`
  (lines 948 and 960) and `src/query/workbench.go` (lines 51 and 57).
- `search.go:265` passes `profileOf` a different input than the other three callers.

**Decided.** These are engine fixes, so ahto-ui sent them to the ahto session. Each fix comes
with a test that fails before it and passes after it.
1. `identOf` always keeps the time. It decodes the name with the `encoding` header, and with
   ISO-8859-1 when there is no header, and it still keeps the raw bytes. The data can be
   backfilled from `author_raw`.
2. `owners()` applies the repository's `.mailmap` from HEAD. A name still empty after that
   falls back to the first Signed-off-by name. Failing that, a role or bot account such as
   "changelog" gets its email local part, marked as a bot. Failing that, the person is shown
   as "committed by" the committer.
3. Logins come from GitHub's commit-to-user link through the existing `src/forge` client. They
   are stored in a lake table, filled by the crawl and backfilled for all five repositories.
   An author whose email GitHub does not link gets a card saying exactly that.

The repositories are then re-crawled or backfilled, the authors cache is cleared and the demo
is deployed. The UI was left alone: `PersonName` shows exactly what the server sends, and
changing its wording would only hide these causes.

## Everything at 7c94238, and the site at ahto-site e6f2203 (2026-11-27)

Asked (owner, 2026-11-27): deploy the site, the UI and the APIs.

- Source: origin `main` at 7c94238. It holds the functions work through 1eeb79f
  (try, fetch by URL, scaffold, kept runs, on_blob tables) and PR #28 (pins on Home, Play from
  the first commit, every year). The engine and the UI were built from a clean `git archive` of
  that commit, never from the shared checkout, which carries other sessions' uncommitted UI
  edits. `AHTO_VERSION=7c94238 UI=1 UI_DIST=<export>/ui/app/dist scripts/deploy.sh`; the server
  reports `ahto version 7c94238` and the service is active.
- The site: a fresh clone of ahto-site `main` at e6f2203 (PR #12, the compare audit). `pnpm
  check` passed (49 pass, 1 skipped). Sent as the deploy skill says: assets first without
  `--delete`, then the rest with `--delete --exclude /assets --exclude /speed`, then `chown
  root:root` outside `speed/`, which stays `ahto:ahto`. (That exclude list is too short and
  was replaced on 2026-12-05; see "Site deploys keep bench/ and release/" below.) The server's Caddy site file matches
  the clone's `deploy/ahto.dev.caddy`, so Caddy was not reloaded; Caddy is v2.11.9.
- Checks: `https://demo.ahto.dev/`, `/api/openapi.json`, `https://ahto.dev/` and
  `/compare/` answer 200. The built bundles and the live page, the live main bundle and the
  live site page have no "0x19", no "inorbithr/ahto", no owner name and no email. The only
  `/Users/` strings are the placeholder "/Users/you/code/repository", and the IP-shaped
  strings are library constants.
- Not in it: PRs #29 and #31 (CommitSummary.commit_time) are not merged yet, so the History
  dates fix is not live.
- Later the same day the site went out again at ahto-site 1cfe1ff (PR #13: the language table
  matches what ahto parses, with a collapsible list of languages). Same steps; `pnpm check` 50
  pass; the live page has the new "Languages" list, answers 200 and has none of the private
  strings.

## Engine and UI at 0effba1: History dated by landing (2026-11-27)

Asked (the UI session, 2026-11-27, after the owner merged PR #32): put the new engine on the
demo, so History is dated by when a commit landed.

- Source: origin `main` at 0effba1. It holds PR #32 (PRs #29 and #31 landed on `main`:
  clickable checks, root links, README images, `CommitSummary.commit_time` from
  `commits.committer_ts`) and PR #33 (project memory wording). Built from a clean `git archive`
  of that commit with the same `scripts/deploy.sh` call; the server reports `ahto version
  0effba1` and the service is active.
- Checks: `https://demo.ahto.dev/` and `https://ahto.dev/` answer 200. The live main bundle
  reads `commitTime`. The built and live bundles have no "0x19", no "inorbithr/ahto", no owner
  name and no email; the IP-shaped strings are loopback defaults and SVG path numbers.
- Not in it: the owner's own gateway on port 9090 (behind 8081) was not restarted; it is the
  owner's, so the owner restarts it on the new engine.

## Engine and UI at 19cb0b7: Test gets its own response (2026-11-27)

Asked (owner, 2026-11-27, after pushing the fix for CI run 46059379109): redeploy.

- Source: origin `main` at 19cb0b7, where `FunctionService.Test` returns `TestResponse`
  instead of `CallResponse` so `buf lint` passes (RFC 0007, "Fixed after it landed"). The
  JSON a client reads is unchanged. Same clean `git archive` and `scripts/deploy.sh` call; the
  server reports `ahto version 19cb0b7` and the service is active.
- Checks: `https://demo.ahto.dev/`, `https://demo.ahto.dev/api/openapi.json` and
  `https://ahto.dev/` answer 200, and the OpenAPI document lists `/v1/functions:test`. The live
  bundles have no "0x19", no "inorbithr/ahto", no owner name and no email, and the only
  IP-shaped strings are loopback defaults and SVG path numbers.
- Not in it: the owner's gateway on port 9090 was not restarted (same reason as above).

## Everything at 14c898c, the UI on its earlier packages, and the site at ahto-site 1cfe1ff (2026-11-28)

Asked (owner, 2026-11-28): deploy everything to the demo, ahto.dev and the APIs, and check
the UI build first.

- The UI build on `main` fails. #43 (the ui-major Dependabot group, 47d9d72) moved
  `@xyflow/react` to 13.0.2, and `ui/app/src/views/canvas.tsx` still uses the 12 API:
  `pnpm run build` stops in tsc with TS2305 (no `applyNodeChanges`, no `useStore`), TS2322
  (`OnNodesChange<CardNode>`) and TS7006. Version 13 has `NodeChangeset` and
  `useReactFlowStoreApi` in their place. The CI check does not build the UI, so it stayed
  green. The canvas belongs to the UI session, which was told.
- Decided: ship `main`'s UI source with the package versions from before #43. Between
  f518afe and 14c898c only `ui/app/package.json` and `ui/app/pnpm-lock.yaml` changed under
  `ui/`, so this is the same code on the packages it was written for. With them,
  `pnpm run build` passes and `pnpm test` passes 308 of 308.
- Engine and API: a clean `git archive` of 14c898c and `UI=1 UI_DIST=ui/app/dist
  scripts/deploy.sh`. The server reports `ahto version 14c898c` and the service is active.
- Site: a fresh clone of ahto-site `main` at 1cfe1ff. `mise run build` and `mise run check`
  pass, and it was sent as the ahto-deploy skill says (assets first, then the rest with
  `/speed` left alone, then the ownership fix). The live Caddy site file matches
  `deploy/ahto.dev.caddy`, and Caddy is v2.11.9.
- Checks: `https://demo.ahto.dev/`, `/api/openapi.json`, `/api/llms.txt`, `/llms.txt`,
  `https://ahto.dev/` and `/robots.txt` answer 200, and both pages load the new bundles. The
  built bundles have no "0x19", no "inorbithr/ahto", no `pages.dev`, no email, and no home
  path apart from the `/Users/you/...` placeholder in the add-repository form.
- Not in it: the owner's gateway on port 9090 was not restarted (same reason as above).

## Engine and UI at bf21d1d: the UI on main's own package files (2026-11-28)

Asked (ahto-ui, 2026-11-28): #50, the canvas on `@xyflow/react` 13, is merged into `main`;
redeploy the demo UI.

- Built from a clean `git archive` of bf21d1d with `main`'s own `ui/app/package.json` and
  `pnpm-lock.yaml`, so the pre-#43 workaround of the section above is gone.
  `pnpm install --frozen-lockfile`, `pnpm run build` and `pnpm test` pass, 308 of 308.
- The built bundle has no "0x19", no "inorbithr/ahto", no `pages.dev`, no email, and no home
  path apart from the add-repository placeholder.
- `AHTO_VERSION=bf21d1d UI=1 UI_DIST=ui/app/dist scripts/deploy.sh`: the build passes, the
  service is active, and the server reports `ahto version bf21d1d`.
- Checks, run on the server, because this Mac's network breaks TLS to the demo with its own
  certificate: `https://demo.ahto.dev/`, `/api/openapi.json`, `/api/llms.txt` and `/llms.txt`
  answer 200, and the page loads the new bundle `assets/index-Bjl2fxOx.js`.
- Not in it: `main` moved on to 0f9a392 (#52, CLI help text only), which the demo does not
  need. The owner's gateway on port 9090 was not restarted.

## Engine, API and UI at 5a9fbfa: every language coloured (2026-11-28)

Asked (owner, 2026-11-28): "deploy latest ui and api".

- `main` at 5a9fbfa adds, since bf21d1d: the CLI help rewrite (#52), the UI check in CI
  (#54), the record of the bf21d1d deploy (#53) and colour for every language in the lake,
  large generated files too (#55).
- Built from a clean `git archive` of 5a9fbfa: `pnpm install --frozen-lockfile`,
  `pnpm run build` and `pnpm test` pass, 315 of 315. The bundle has no "0x19", no
  "inorbithr/ahto", no `pages.dev`, no email besides the `git@github.com` example, and no
  home path besides the `/Users/you` placeholder.
- `AHTO_VERSION=5a9fbfa UI=1 UI_DIST=ui/app/dist scripts/deploy.sh`: the build passes, the
  service is active, and the server reports `ahto version 5a9fbfa`.
- Checks, run on the server: `https://demo.ahto.dev/`, `/api/openapi.json`, `/api/llms.txt`
  and `/llms.txt` answer 200, the page loads the new bundle `assets/index-DrpccJlg.js`, and
  the OpenAPI document says version 5a9fbfa.
- Not in it: the owner's gateway on port 9090 was not restarted.

## Parse in less memory (2026-11-29)

Asked (ahto-ui, 2026-11-29): on demo.ahto.dev, parse_status holds only Go rows, so
torvalds/linux, nodejs/node, php-src and rust-lang/rust show no symbols and no calls. Check
the build, parse the demo lake again, and report the counts. Owner, the same day: the parse
must be as light as possible, on a Mac too; a disk cache only if nothing else works.

- The build was not the cause. `scripts/build.sh` builds with `CGO_ENABLED=1` and
  `-tags duckdb_arrow`, so the tree-sitter languages are in the binary.
- The cause was memory. The full parse of 2026-11-26 (above) was killed at about 8.6 GB
  before it published anything, so only the Go rows of earlier runs are there. Two steps
  were too big: the parse held up to one syntax tree per worker for files of up to 4 MiB,
  each tree some 50 times its file in memory, and the step that drops the old parse rows
  sorted every row of each parsing table in one DuckDB statement.
- The fix, in RFC 0004 ("Parse in less memory"): old rows are dropped one file at a time,
  the workers share one writer per table, a budget bounds the source bytes in flight, and
  the copied syntax tree is cut from slabs. No cache and no new setting.
- Measured on this repository's own lake (2,127 files, 39.6 MB), `ahto parse --rebuild`:
  maximum resident 1.44 GB before, 0.67 to 0.70 GB after; 7.1 s before, 2.9 to 4.2 s after.
  On a copy of an 11 GB development lake: `ahto parse --rebuild` got through 248,659 of 276,433 files in 4 min 23 s, and free disk stayed near 21 GiB. I stopped it there on 2026-11-29 to give the Mac its disk back, so the run has no final memory figure and no supersede timing yet.
- Next, by the owner: deploy main, run `ahto parse` on the demo lake, then report the
  parse_status counts per parser and the symbol and call counts for torvalds/linux and
  rust-lang/rust to ahto-ui.

## Everything at 895d603, and a parse that waited 3.5 hours for the lock (2026-11-29)

Asked (owner, 2026-11-29): deploy what has landed since the last deploy.

- `main` at 895d603 (`v0.1.1-22-g895d603`) adds, since 5a9fbfa (#56 to #81): the web app
  built into `ahto serve` with the API also below `/api` (#64); blame, hover cards and a
  selection toolbar in the code view (#62, #65, #73); the canvas for every parsed language
  (#67); GetInfo's parsed languages (#70); the lighter parse (#71), the ref tips parsed
  first (#77) and tree-sitter trees copied in one C call (#79); the task tree store and
  plans (#68, #72); compaction of small files after each crawl (#63); a startup without
  rs/xid (#75); and the installer and build messages (#59, #81).
- Built from a clean `git archive` of 895d603: `pnpm install --frozen-lockfile` and
  `pnpm build`, then `AHTO_VERSION=v0.1.1-22-g895d603 UI=1 scripts/deploy.sh`. The service
  is active and the server reports `ahto version v0.1.1-22-g895d603`.
- Checks: `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/` answer
  200, `/api/v1/base/info` says `v0.1.1-22-g895d603`, and the page loads this build's entry
  chunk `assets/index-BUj1VwJ7.js`. The bundle has no "0x19", no `pages.dev`, no
  "inorbithr/ahto-" and no email besides the `git@github.com` example.
- Found before the deploy: `ahto-parse.service`, a standalone
  `ahto parse --lock-timeout 6h` started at 19:23 UTC, had waited 3.5 hours for the lake's
  write lock. It had used 15 s of CPU and logged nothing after "config loaded", so nothing
  said it was waiting or for whom. The lock was held by `ahto serve`, whose hourly sync was
  itself parsing rust-lang/rust: the old service used 1 day 29 min of CPU in 3 h 33 min,
  with a 10 GB memory peak, on a 15 GB server. The waiting parse wrote nothing, so I
  stopped it. The restart stopped serve's own parse of rust-lang/rust ("crawl: stopped
  while parsing the Go files"); the next sync with new commits parses again, now with the
  lighter parse.
- Decided: on this server the parse runs inside `ahto serve`'s sync, not as a second
  process, because serve holds the write lock for most of each hour. A standalone parse
  only makes sense with serve stopped.
- Built: a writer that waits for the lock now says so. `lake.Open` logs "waiting for
  another ahto process to release the write lock" with the holder's process id when it
  starts waiting, "still waiting" every 5 minutes, and "took the write lock" with the time
  waited. The writer that holds the lock writes its process id into the `lock` file, and
  `ErrLocked` after a timeout names it ("pid N holds it"). `TestLockExclusive` checks both.
- Not in it: the ahto.dev site was not redeployed; its last deploy is ahto-site 1cfe1ff
  (2026-11-28, above).

## Everything at 9ee0b00: identity, P2P, the DHT and the faster parse (2026-11-30)

Asked (owner, 2026-11-30): once the last of the seven open PRs is merged, deploy everything
to the demo.

- `main` at 9ee0b00 (`v0.1.1-35-g9ee0b00`) adds, since 895d603 (#82 to #94): key-based
  identity on a Raft-ordered membership log (#84), the transport gater following that log
  (#89) and a private Kademlia DHT per network (#93); agent runs with an allow-listed
  environment (#94); sharded table writers and fewer allocations in the parse (#92); a
  relative `--lake` that parses (#91); one atomic file writer (#87); the lock-wait messages
  (#82); large files opened a window of lines at a time (#83) and the commit page's
  Overview and Files changed tabs (#85); racing sign-ins on one nonce (#90); studies 0028
  and 0029 (#86, #88).
- Built from a clean `git archive` of 9ee0b00: `pnpm install --frozen-lockfile` and
  `pnpm build`, then `AHTO_VERSION=v0.1.1-35-g9ee0b00 UI=1 UI_DIST=<export>/ui/app/dist
  scripts/deploy.sh`, run from the export. Deployed at 09:07 UTC. The service is active and
  the server reports `ahto version v0.1.1-35-g9ee0b00`.
- Checks: `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/` answer
  200, `/api/v1/base/info` says `v0.1.1-35-g9ee0b00`, and the page loads this build's entry
  chunk `assets/index-CScv4Gr4.js`. The page, its scripts and styles, `/api/openapi.json`
  and both `llms.txt` files have no "0x19", no "inorbithr/ahto-", no email and no server
  address. The only home path is the add-repository placeholder `/Users/you/code/repository`.
- Not in it: the ahto.dev site was not redeployed; its last deploy is ahto-site 1cfe1ff
  (2026-11-28, above).

## Docs as HTML, a sitemap and a real 404 (2026-11-30)

**Asked.** ahto-seo: demo.ahto.dev has to be indexable before its sitemap is submitted. Every address
answered `index.html` with 200, so an unknown path looked like a real page and the docs had no text without
JavaScript.

**Built.** RFC 0025. The UI build writes `docs/<slug>.html`, `docs/api.html`, `404.html`, `sitemap.xml` and
`robots.txt`. In `scripts/demo-server.sh` the last handle's `try_files {path} /index.html` is replaced by two
handles: `/docs` and below (one HTML file per page, `/docs/` redirects, `.html` addresses and unknown pages 404),
and the rest (files that exist, `/` as the app, everything else 404), with `handle_errors 404` serving `404.html`
with `no-store`. Checked with Caddy 2.11.8 over a built `dist`: 19 of 19 addresses as intended. Like the
Markdown handle, it reaches the server when `demo-server.sh` runs again with the `UI=1` deploy.

## A sixth repository: kstevica/captain-claw (2026-11-30)

Asked (owner, 2026-11-30): add github.com/kstevica/captain-claw to the demo for crawling.

- The demo config denies `source.AddRepository` on the API, so the repository was added
  with the CLI on the server, the same way as the first crawls: a transient service as the
  `ahto` user, `ahto --config /etc/ahto/ahto.yaml crawl --lock-timeout 6h
  https://github.com/kstevica/captain-claw`. The running gateway was not touched; it picked
  up the new manifest itself.
- A dry run first: the remote advertised 863 refs, and the crawl took the default branch
  only (`refs/heads/main` at f474ef64cb8e).
- The crawl ran from about 13:35 to 13:38 UTC: 3m8s wall, 6m39s CPU, 5.5 GB peak memory.
  It published 1 ref, 3,053 commits, 17,992 trees and 21,808 blobs, snapshot 376c4267810e.
  It warned again that the server's Git 2.53.0 may lack a CVE fix (the rust crawl above).
- Checks: `ahto repo list` on the server and `GET /api/v1/source/repositories` on
  demo.ahto.dev both list six repositories, captain-claw among them; the service stayed
  active and `https://demo.ahto.dev/` answers 200.
- From now on serve's hourly sync keeps it current with the other five.

## Everything at 364bee0, then at 5c7ce52 (2026-11-30)

Asked (owner, 2026-11-30): ship the merged work to the demo without waiting for the owner.
ahto-seo also asked for the docs fixes of #123.

- **364bee0, deployed at 14:08:02 UTC.** `UI=1 UI_DIST=<export> scripts/deploy.sh`, with the UI
  built from a clean `git archive` of the pushed commit. The checks below show that the handles
  of RFC 0025 (docs as HTML, a sitemap and a real 404) are live.
  - Checks: `/` 200, `/docs/lake` 200, `/docs/networking` 200, `/docs/` 308, `/docs/lake.html`
    404, `/nope` 404, `/sitemap.xml` 200 with 24 addresses, `/robots.txt` 200, the API 200,
    `https://ahto.dev/` 200.
- **5c7ce52, deployed at 14:42:08 UTC.** This covers #113 (the vsock forwarder), #120 (the
  Debugger's Overview and crash page), #123 (docs: session lifetimes and sign-in notes), #125 (a
  local-folder repository named by its folder) and the Debugger's connect page.
  - Checks: `https://demo.ahto.dev/`, `/docs` and `/api/healthz` 200, and `https://ahto.dev/`
    200. The served version is `v0.1.3-14-g5c7ce52`, and the live entry script is the one this
    build wrote.
- **Public safety** was checked after both deploys. After 5c7ce52, 36 files were fetched,
  including the 24 sitemap pages. Neither check found a private repository name. The remaining
  hits were the known ones:
  - sample paths and documentation addresses in the docs pages and the bundle;
  - the owner's name in a sample table in the how-to docs, which may be public.

## Engine and UI at 975187e: the API explorer (2026-11-30)

Asked (ahto-seo, 2026-11-30): ship #129, the API explorer, with the UI, so `/docs/api` lists
every method.

- **975187e, deployed at 15:58:57 UTC.** `UI=1 UI_DIST=<export> scripts/deploy.sh`, with the UI
  built from a clean `git archive` of the merged commit. This covers #129 (the API explorer) and
  #130 (descriptions for every rpc, and `ListRefs`).
  - Checks: `https://demo.ahto.dev/`, `/docs` and `/api/healthz` 200, and `https://ahto.dev/`
    200. The served version is `v0.1.3-20-g975187e`, and the live entry script is the one this
    build wrote.
- **Public safety:** 37 files were fetched, including the 25 sitemap pages (one more than at
  5c7ce52: the explorer's page). No private repository name and no secret. The hits were the
  known ones from the section above: sample paths and documentation addresses in the docs
  pages and the bundle, the owner's name in a sample table, and the owner's email address in
  the docs, which may be public.
- **Not shipped yet:** #126 (the SDKs in `sdk/`, one folder per language) merged at 16:21 UTC,
  after this deploy. It changes no served page, so it goes out with the next deploy.

## Engine and UI at 71d5f67: SDK layout, saved peer addresses, dependency watch (2026-11-30)

Asked (owner, 2026-11-30): ship what merged since 975187e.

- **71d5f67, deployed at 17:12:20 UTC.** `UI=1 scripts/deploy.sh`, with the UI built from a
  clean `git archive` of the merged commit. This covers #126 (the SDKs in `sdk/`, one folder
  per language), #133 (the record above), #135 (p2p keeps members' last-known addresses across
  restarts, RFC 0008) and #134 (RFC 0027 chunk 1: `ahto deps outdated` and `ahto deps sync`,
  and `DepsService`, read-only).
  - Checks: `https://demo.ahto.dev/`, `/docs` and `/api/healthz` 200, and `https://ahto.dev/`
    200. The served version is `v0.1.3-24-g71d5f67`, and the live entry script is the one this
    build wrote.
- **Public safety:** 37 files were fetched, including the 25 sitemap pages. No private
  repository name and no secret. The hits are the same files as at 975187e: the known sample
  paths and documentation addresses, the owner's name in a sample table, and the owner's email
  address in the docs, which may be public.
- **Not used on the demo yet:** the dependency watch runs by hand, and the demo has no unit
  that syncs it. Its tables stay empty there until RFC 0027 chunk 2.

## Everything at e2f70eb, then at 662a9ab, and the site at ahto-site 7f850f7 and a0386a7 (2026-11-30)

Asked (owner, 2026-11-30): a script for the GitHub webhook forward on a laptop, merge every
ready pull request, then deploy.

- **e2f70eb, deployed at 20:21:20 UTC.** `UI=1 scripts/deploy.sh`, with the UI built from a
  clean `git archive` of the merged commit. This covers #145, #146 (the study 0031 fixes G3
  and G7), #147 (the task board in `ui/app`, RFC 0020 chunk 3) and #148
  (`scripts/webhook-forward.sh`, which runs `gh webhook forward` against a local ahto with a
  secret file in one command).
- **ahto.dev at ahto-site 7f850f7, deployed at 20:28:48 UTC.** From a fresh clone of the
  site's `main` (#25 to #28): the release panel now asks the demo's `releases` function. The
  release job (`release.sh` and `release.json` in `/opt/ahto-site/deploy`) ran once and wrote
  `latest.json` with v0.1.3 at 20:28:51 UTC. `ahto-release.path` (on the lake manifest) and
  `ahto-release.timer` (hourly, with jitter) already matched `deploy/systemd`, so nothing was
  reinstalled. The Caddy site file was unchanged. `/srv/ahto-site/speed` and
  `/srv/ahto-site/release` were kept.
- **662a9ab, deployed at 20:40:54 UTC.** The same way. This covers #149 (RFC 0020 records the
  board as built), #150 (placeholder names in `docs/how-to.md`) and #137 (RFC 0024 chunk 2:
  the run table wired into serve, agent runs recorded).
  - Checks: `https://demo.ahto.dev/`, `/docs` and `/api/healthz` 200, and `https://ahto.dev/` 200. The served version is `v0.1.3-39-g662a9ab`, the live entry script is the one this build wrote, and the `releases` function answers 200.
- **Public safety.** The scan now covers both sites and prints only counts, file names and
  masked samples. On e2f70eb it found:
  - The owner's real name twice in the sample `ahto query sql` output of `docs/how-to.md`,
    shown in `llms-full.txt` and the how-to page. Fixed in #150 with placeholder names, live
    from 662a9ab.
  - One address-shaped string in the markdown bundle. It is a number in an icon's SVG path
    (its first part is 438, so it cannot be an address). The scan now skips strings with a
    part above 255.
  - Nothing else: no private repository name, no home path, no secret, no unmasked email.
  - ahto.dev: clean on every check.
  - After 662a9ab: every check is clean on both sites.
- **ahto.dev at ahto-site a0386a7, deployed at 20:41 UTC.** #29: the buttons follow the
  admin kit and the Mac app (static CSS and HTML). The live stylesheet is this build. The
  release units and the Caddy site file were unchanged, and the release job wrote v0.1.3
  again at 20:41:39 UTC. Both sites returned 200, and the scan was clean.

## Engine at ed69732: query bounds, rate limits and idempotency keys (2026-11-30)

- **ed69732, deployed at 22:44:56 UTC.** `scripts/deploy.sh`, source only, run from a clean
  `git archive` export of `main`. The UI was not rebuilt. This covers #158 (a restored
  membership log keeps less heap), #159 (RFC 0032: in public mode a client query runs at
  most 10s and four at once, token-bucket rate limits on every surface, and
  `Idempotency-Key` on unary writes) and #160 (the blame benchmark accepts a renamed file's
  author).
- **Checks.** `https://demo.ahto.dev/`, `/api/v1/base/info` and `https://ahto.dev/` answered
  200. A burst of 260 parallel requests from one address got 234 answers of 200 and 26 of
  429, and the same address got 200 again 12 seconds later. So the client is read from the
  proxy headers, not from loopback: had every request counted as the machine's own, none
  would have been refused.
- **Public safety.** Clean on both sites: no home path, owner name, address, private
  marker, secret or unmasked email.

## Engine and UI at af0199f: Debugger canvas layout, MCP answers, warm race (2026-12-01)

- **af0199f, deployed at about 00:59 UTC.** `UI=1 scripts/deploy.sh` with the UI built
  from a clean `git archive` export of `main` (`pnpm build` in `ui/app`). It went out after
  main's CI passed on af0199f. The served version is `v0.1.3-61-gaf0199f`.
- **What it covers since ed69732.** The UI was last built at 71d5f67, so this ships both
  sides:
  - UI: #162 (agent runs in the Debugger), #169 (one person for a name spelled with and
    without an accent) and #172 (the Debugger's lists and pages take the canvas layout).
  - Engine: #151 (a run dispatched to a peer's sandbox), #164 and #166 (history
    built-ins), #165 (agent runs through SQL and functions), #167 (`max_bytes` and `skip`
    given as strings), #168 (`/mcp?tools=`), #170 (the background warm holds its state
    while it reads stats, so no more "database is closed") and #171 (MCP answers leave out
    empty lists and nulls).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script, `/assets/index-BiptcNft.js`, is this build. The
  releases function answered 200.
- **Public safety.** Clean on both sites (37 files on the demo, 9 on ahto.dev): no
  internal link, home path, owner name, address, private marker, secret or unmasked email.

## Engine and UI at 3e48f9e: per-month lines end at the last whole month (2026-12-01)

- **3e48f9e, deployed at about 01:58 UTC.** Same path as af0199f: `UI=1 scripts/deploy.sh`
  with the UI built from a clean `git archive` export of `main`, after main's CI passed.
- **What it covers since af0199f.** #177 (blame by author), #178 and #181 (every per-month
  line, on the lens overview, the Repositories rows and the cards, ends at the last whole
  month; a repository younger than two whole months draws the running month dashed, "so
  far") and #180 (comments only).
- **A first try at 5712ed0 failed before it changed anything.** Its `git fetch` raced the
  merge of #180, which moved `main` during the fetch ("cannot lock ref"). The server kept
  af0199f. Deploy after a merge's release script has finished, not while one runs.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script, `/assets/index-HLIS3Qsl.js`, carries the new
  sparkline label ("the last month so far").
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## Engine and UI at fb497fd: agent connections and folded helpers (2026-12-01)

- **fb497fd, deployed at 02:20 UTC.** Same path as 3e48f9e: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-72-gfb497fd`.
- **What it covers since 3e48f9e.** #182 (a p2p dial retries the addresses the DHT lookup
  learned), #183 (agent connections: custom APIs, DeepSeek, MCP headers and the settings
  pane) and #179 (duplicate helpers folded into one; the agent tools mask emails).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-CGtUwRVr.js`, this build.
- **A false hit in the public-safety check, fixed in the check.** The secrets pattern
  matched the bare prefix `sk-ant-`. #183's settings pane shows `sk-ant-…` as the
  placeholder of the Claude API key field, so the new bundle hit. No key is in it. The
  pattern now needs a key body after a prefix (`sk-ant-` and 20 or more key characters, and
  the same for `ghp_` and `github_pat_`), as `src/secscan/secscan.go` already does. A probe
  line with a real-shaped key still hits; the placeholder does not.
- **Public safety.** Clean on both sites after that change: no address, private marker,
  secret or unmasked email.

## Engine and UI at e5caa02: number args and a steady Repositories table (2026-12-01)

- **e5caa02, deployed at 02:59 UTC.** Same path as fb497fd: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-77-ge5caa02`.
- **What it covers since fb497fd.** #187 (every ahto-only bench task runs in one folder),
  #188 (a sync no longer moves the Repositories table: the State column has a fixed width)
  and #176 (a JSON number or boolean in a map of strings, such as `function_call` args, is
  read as its text; other kinds are refused naming the key).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-BRaOhAvl.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## Engine and UI at d56e0f5: no module compile per built-in call, canvas-like inspectors (2026-12-01)

- **d56e0f5, deployed at 03:16 UTC.** Same path as e5caa02: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-81-gd56e0f5`.
- **What it covers since e5caa02.** #189 (a built-in function call compiles no module;
  compiled modules stay in the lake cache), #191 (the Debugger inspectors read like the
  canvas and hide build folders) and the deploy records #192 and #194.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-DuWSSoqC.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## Engine and UI at f460a66: Home tabs, several P2P networks, canvas-like run and probe (2026-12-01)

- **f460a66, deployed at 03:50 UTC.** Same path as d56e0f5: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-88-gf460a66`.
- **What it covers since d56e0f5.** #196 (several networks per node, a share list per
  network, RFC 0034), #195 (Home in three tabs with an agent picker), #193 (five more
  history questions timed for the Wins table), #190 (public-safety hits carry a reason),
  #199 (the agent run page reads like the canvas Run frame), #200 (adding a probe reads
  like the canvas Probe frame) and the deploy record #197.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-C6JiiznC.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## UI at f01bf08: a page for a probe's hits, like the canvas Snapshot frame (2026-12-01)

- **f01bf08, deployed at 04:07 UTC.** Same path as f460a66: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-91-gf01bf08`.
- **What it covers since f460a66.** #204 (the Debugger Snapshot page,
  `#/debugger/probe/<id>?hit=n`), and the documents #201 (study 0031) and #202 (the
  f460a66 deploy record).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-bP6t4QjL.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## Gateway at c95cced: number and boolean values in map schemas (2026-12-01)

- **c95cced, deployed at 07:42 UTC.** Same path as f01bf08: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-94-gc95cced`.
- **What it covers since f01bf08.** #208 (tool schemas publish number and boolean values of
  a `map<string,string>` field), and the documents #205 (the f01bf08 deploy record) and
  #206 (PRD 0005's live check of f01bf08).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-LosP77d6.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## UI at 8267286: the Explorer lists a repository's open probes (2026-12-01)

- **8267286, deployed at 07:52 UTC.** Same path as c95cced: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-96-g8267286`.
- **What it covers since c95cced.** #210 (the code browser's Explorer lists the repository's
  open probes, as the canvas Probe frame does) and #209 (the c95cced deploy record). The
  demo runs in public mode, where the probe list stays hidden.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-CbA4NLol.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## UI at a6c3101: the Explorer's probe list matches the repository by name (2026-12-01)

- **a6c3101, deployed at 08:10 UTC.** Same path as 8267286: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.3-98-ga6c3101`.
- **What it covers since 8267286.** #212 (the Explorer's probe list matches the repository
  by name as well as by id, so it fills on pages opened from the repository list) and #211
  (the 8267286 deploy record). The demo runs in public mode, where the list stays hidden.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-D9qjVFJx.js`, this build.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## Release v0.1.4 at 70b5fd5 (2026-12-01)

- **Asked (owner, 2026-12-01):** build the next release as 0.1.4.
- **Built.** `ahto-release.sh v0.1.4` waited for main's CI at 70b5fd5 (#260, the Go cache
  fix), tagged v0.1.4 there and waited for `release.yml`. The release was published at
  18:44:27 UTC: not a draft, not a prerelease, and the repository's latest release.
- **Assets (6).** `ahto-darwin-amd64`, `ahto-darwin-arm64`, `ahto-linux-amd64`,
  `ahto-linux-arm64`, `get.sh` and `SHA256SUMS`.
- **Not done here.** The demo server was not redeployed for the tag: it already serves
  main's builds, and the site's hourly release job picks up the new tag on its own.
- **Highlights (owner ask, 2026-12-01).** v0.1.4 holds 147 commits since v0.1.3 (tagged
  2026-11-30 13:09 UTC). `release.yml` writes only GitHub's generated list of pull requests
  (`gh release create --generate-notes`), so a reader cannot tell what is new. A "Highlights"
  section now sits above that list on the release page. It names five changes and why they
  matter: the agent sandbox (#140, #151, #246, #114, #112, #113), the run record (#137,
  #165, #162, #244, #236), more agent providers (#183, #252), the History bench on your own
  repository (#155, #217, #232) and networks with live sync (#144, #196, #203, #207).
  - Decided: every release from now on gets three to five highlights, written from its pull
    requests, before it is reported done.
  - Found on ahto.dev: five labels still say "on main" for work that is now in v0.1.4
    (DeepSeek and custom agents, agent microVMs, the Firecracker agent run twice, and the
    Claude Code card). Sent to the site's owner on 2026-12-01; this session deploys the
    fix from ahto-site `main`.
  - Not built: `release.yml` taking a highlights file from the repository, so the notes
    are written in the pull request that precedes the tag.

## UI at 0eba4c0: the Debugger's "Changed since the last good build" (2026-12-01)

- **0eba4c0, deployed at 20:56 UTC.** Same path as a6c3101: `UI=1 scripts/deploy.sh` with
  the UI built from a clean `git archive` export of `main`, after main's CI passed. The
  server reports `v0.1.4-6-g0eba4c0`.
- **What it covers since the v0.1.4 tag.** #265 (the Debugger shows what changed since the
  last good build, with read-only per-build counts in `debug.proto`), #266 (`ahto
  write-token`, MCP clients registered with it), #264 (agent confidence from its
  probabilities in decisions), #262 (`ahto node stats` and `verify`) and the release records
  #261 and #263.
- **Found.** #265 merged at 39390a8, but main's CI run there was cancelled when #266 merged
  on top (one concurrency group per ref). The deploy waited for the green run at 0eba4c0.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-P6a34pgz.js`, this build, and the
  releases function answered 200.
- **Public safety.** Clean on both sites: no address, private marker, secret or unmasked
  email.

## UI at 1b9f243: watches on a debugger snapshot hit (2026-12-01)

- **1b9f243, deployed at 21:03 UTC.** Same path as 0eba4c0. The server reports
  `v0.1.4-7-g1b9f243`.
- **What it covers since 0eba4c0.** #267 (watches on a debugger snapshot hit).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-Cp4s5CXL.js`, this build, and the
  releases function answered 200.
- **Public safety.** Clean on both sites (35 files on the demo, 9 on ahto.dev): no address,
  private marker, secret or unmasked email.

## UI at f99774c: each agent's MCP calls in the debugger (2026-12-02)

- **f99774c, deployed at 11:56 UTC.** Same path as 1b9f243, after main's CI passed at
  f99774c. The server reports `v0.1.4-10-gf99774c`.
- **What it covers since 1b9f243.** #271 (the gateway logs each agent's MCP calls per
  session and the Debugger shows them), #269 (the cross-repository bench's spend is capped
  and its harness fixed) and #268 (the record of the two deploys above).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-BqmV1Mj_.js`, this build, and the
  releases function answered 200.
- **Public safety.** Clean on both sites (35 files on the demo, 9 on ahto.dev): no address,
  private marker, secret or unmasked email.
- **Not deployed.** #272 (42a6fb8, the pull request body sections) merged right after. It
  changes only documents and the PR template, so the demo does not need it.

## UI at 4673e41: record probes (2026-12-02)

- **4673e41, deployed at 14:19 UTC.** Same path as f99774c. The server reports
  `v0.1.4-22-g4673e41`.
- **What it covers since f99774c.** #316 (record probes and stepping through a recording),
  and the gateway fixes merged before it: #307, #311, #312 and #313.
- **Checks.** `https://demo.ahto.dev/`, `/docs` and `/api/healthz` answered 200. The live
  entry script is `/assets/index-BA45k9Gf.js`, this build. The Debugger shows the public
  page, so record probes are not shown on the demo.
- **Public safety.** Clean on the page and its 12 asset files: no address, private marker,
  secret or unmasked email.

## UI at 97b0b5e: record probes in the debugger (2026-12-02)

- **Asked (ahto-ui session, 2026-12-02 14:10 UTC):** ship #316 to the demo with the UI.
- **97b0b5e, deployed at 15:50 UTC.** Same path as 1b9f243, after main's CI passed at
  97b0b5e: `UI=1 UI_DIST=<export>/ui/app/dist scripts/deploy.sh` with the UI built from a
  clean `git archive` export of `main`. The server reports `v0.1.4-25-g97b0b5e`, and the
  service came back active with no error in its log, so migration `00010_record_probes`
  ran on start.
- **What it covers since f99774c.** #316 (record probes and stepping through a
  recording in the Debugger, with migration `00010_record_probes`), #324 (one skill for
  every coding agent: ahto setup and the MCP skills), #315 (scoped roles match on the
  resolved repository), #307 (share lists enforced on dispatched P2P work), #312
  (`explain_symbol` resolves `Type.Method`), #313 (MCP errors name the unknown or oneof
  field), #311 (`task_export` and `function_list` honour `max_bytes`), #314 (the
  GuardianQuorum spec, RFC 0036), #309 (one `eventually` helper for the tests), #308 (the
  speed scripts read the load average from one place), #273 (the Firecracker root tests on
  a hosted runner), and the documents #272, #310, #317 and #254.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live entry script is `/assets/index-CSuxFIy-.js`, this build, and the
  releases function answered 200.
- **Public safety.** The build had no "0x19" and no `pages.dev` before upload; its only
  email-shaped string is one at `github.com` (printed masked; the live check allows only
  `git@github.com` there, and passed). Live, clean on both sites (35 files on the
  demo, 9 on ahto.dev): no address, private marker, secret or unmasked email. The live
  check now greps for `pages.dev` too, as the `ahto-public-safety` skill asks.

## UI at 0ab08ce: answer memory, MCP benchmark and debugger canvas (2026-12-02)

- **0ab08ce, deployed at 20:15 UTC.** Same path as 97b0b5e, after main's CI passed at
  0ab08ce, with the UI built from a clean `git archive` export of `main`. The server
  reports `v0.1.4-45-g0ab08ce` and the service came back active.
- **What it covers since 97b0b5e.** #330 (an empty `next` list, sparse MCP tasks,
  snake_case details), #318 (callers on every debugger hit, the recording as the canvas),
  #351 (a revoked member's late P2P connection closes at once), #325 (idempotency keys on
  WebSocket and MQTT frames), #348's first part (the `GetFile` cache keyed by commit and
  path), RFC 0043's first chunk (every answer cache bounded by `lake.limits.answer_memory`),
  #347 (the end-to-end MCP benchmark), #328 (`ahto query sql --gateway`), #346, the
  function timing and impact ranking fix, #323 (`ahto p2p status`), #321, the gateway no
  longer logging the write token, the new `explain_change`, `relevant_tests` and
  `shared_authors` tools, and the documents #345, #339, #337 and #331.
- **Checks.** `https://demo.ahto.dev/` and `https://ahto.dev/` answered 200.
- **Public safety.** The live page and its scripts (1.33 MB) had no secret, token, home
  path, private key, unmasked email or private address.

## UI at f7fa413: run page, task plan view and Debugger peers (2026-12-03)

- **f7fa413, deployed at 03:33:59 UTC.** `UI=1 scripts/deploy.sh`, with the UI built from a
  clean `git archive` of the merged commit, not the shared checkout. The served version
  reports `v0.1.4-123-gf7fa4134`, and the live entry script (`index-CsqB1ExP.js`) is the
  one this build made.
- **What it covers since 0ab08ce.** 78 merges. For the UI: #334 (the run page shows the
  prompt, the answer and the changes), #476 (the task plan view and order inside a column),
  #473 (tool calls and a Peer filter in the Debugger Runs tab), #475 (probeable lines marked
  in the code view) and the Agent session page that reads each call in a few words. For the
  engine: the probe build wrapper and typed capture (#438, #469, #472, #470), code search
  from an in-memory index per head and per repository (#454, #466, #484), each client SQL
  query in its own process (#376), output schemas for every MCP tool (#389, #445), and the
  P2P checkpoint, invite and membership work (#427, #444, #446, #451, #453, #456, #460,
  #486).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200.
- **Public safety.** The scan of both sites (35 files on the demo, 71 on ahto.dev) found no
  secret, token, home path, private marker, unmasked email or IPv4 address.

## UI at 1274f1b: search memory sizing, probe captures and identity fixes (2026-12-03)

- **1274f1b, deployed at 07:38:56 UTC.** `UI=1 scripts/deploy.sh`, with the UI built from a
  clean `git archive` of the merged commit, not the shared checkout. The served version
  reports `v0.1.4-144-g1274f1b2`, and the live entry script (`index-BAz1iAMG.js`) is the
  one this build made.
- **What it covers since f7fa413.** 21 merges. For the UI: the Ahto-Write header in every
  API reference write sample (#474). For the engine: `search_memory` sized for the code and
  search indexes together, with a log line when they do not fit (#492), `changes_since`
  with a commit or tag (#490, RFC 0042 chunk 3), probe captures of pointers, interfaces, funcs
  and struct fields that hold them (#480, #496), checks started with an allow-listed
  environment (#477), the authority status saying NOT_VOTER for a node outside
  `authority.voters` (#498, #500), the P2P psk wrapped to the joiner's node key (#483), and
  the identity state shared copy on write in slabs (#485, #506, #509).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200.
- **Public safety.** The scan of both sites (35 files on the demo, 46 on ahto.dev) found no
  secret, token, home path, private marker, unmasked email or IPv4 address.

## Release v0.1.5 at acb4047, and the demo on it (2026-12-03)

- **Asked (owner, 2026-12-03):** build 0.1.5, first as a draft release to read, then
  "go with 1.5".
- **Built.** `ahto-release.sh v0.1.5` waited for main's CI at acb4047 (#516 highlights,
  #515), tagged v0.1.5 there and waited for `release.yml`. Published at 08:37:01 UTC: not a
  draft, and the repository's latest release. The reading draft was deleted first.
- **Assets (6).** `ahto-darwin-amd64`, `ahto-darwin-arm64`, `ahto-linux-amd64`,
  `ahto-linux-arm64`, `get.sh` and `SHA256SUMS`.
- **Highlights.** The release notes start with `docs/releases/v0.1.5.md` (#516), as decided
  for v0.1.4: the Debugger's record probes, faster code search and MCP tools, peer networks
  that start faster and are harder to misuse, work from other peers held to what you
  allowed, and `ahto setup` for coding agents. `git rev-list v0.1.4..v0.1.5` counts 149
  commits.
- **Demo at acb4047, deployed at 08:41:01 UTC.** `UI=1 scripts/deploy.sh`, with the UI built
  from a clean `git archive` of the tagged commit. The served version reports `v0.1.5`, and
  the live entry script (`index-ChMXJ7T4.js`) is the one this build made. Since 1274f1b it
  adds the network screens with invite and join (#481), the speed load wait that survives a
  killed sleep (#511) and `go.mod` requires replaced by a local folder counted in deps (#515).
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200.
- **Public safety.** The scan of both sites (35 files on the demo, 46 on ahto.dev) found no
  secret, token, home path, private marker, unmasked email or IPv4 address.

## Demo at 198fd881: scheduled sync no longer publishes an unchanged manifest (2026-12-03)

- **Shipped.** main 198fd881, which includes #633 (67635030, an unchanged scheduled sync
  publishes no manifest) and #607 (ranged get_file lean).
- **Deployed 15:58:34 UTC** from a `git archive` export with the UI.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200.
- **Public safety.** The check was clean.

## Demo at bb91cd76: MCP lists core tools by default (2026-12-03)

- **Shipped.** main bb91cd76 (served version `v0.1.5-66-gbb91cd76`), which includes #637
  (9feda5b6, MCP lists core tools by default) and #594 (Homebrew formula and signed APT
  repository).
- **Deployed 16:53:57 UTC** from a `git archive` export with the UI, after main CI passed on
  that commit. An earlier try at 9feda5b6 was skipped because its main CI run was cancelled
  when #594 landed on top.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. The live UI entry matched this build.
- **Public safety.** Clean on both sites.
- **MCP tools.** A bare MCP `tools/list` at `https://demo.ahto.dev/api/mcp` returns 10 tools
  in 6022 bytes: describe_tools, function_call, source_find_files, source_get_blame,
  source_get_file, source_list_authors, source_list_history, source_list_repositories,
  source_run_query, source_search. A bare `/mcp` on the demo is a 404 page, because Caddy
  proxies only `/api/*` to ahto.

## Demo at 16aac069: source_get_file by path alone, and the UI (2026-12-03)

- **Shipped.** main 16aac069 (served version `v0.1.5-73-g16aac069`, per the deploy run's output), after main CI passed on
  that commit. It includes #643 (`source_get_file` with a path and no repo reads the
  repository that holds it), #609, #640 and #635 (the upgrade deletes the `ahto.exe.old`
  left by a Windows upgrade on the next start).
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export. The run started at
  17:51:37 UTC and the deploy finished at 17:52:12 UTC. Per the deploy run's own output, the
  live UI entry is this build's.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/`
  answered 200. Per the deploy run's own output, the served version matches 16aac069; not re-checked.
- **Public safety.** "All checks ok" is from the deploy run's own output. It was not re-run
  when this section was written.
- **MCP tools.** A bare MCP `tools/list` at `https://demo.ahto.dev/api/mcp` is about 6 KB.
- **source_get_file by path.** With only `path=src/cmd/go/main.go` it returns the golang/go
  file. With only `path=README.md` it returns `invalid_argument`, naming the 6 repositories
  that hold that file, and asks for `repo`.

## Demo at 01b047ed: faster first read by path alone (2026-12-03)

- **Shipped.** main 01b047ed (served version `v0.1.5-77-g01b047ed`) after main CI passed on
  that commit. It includes #651: `HoldersOfPath` resolves every repository's head in two
  batched queries (`Engine.ResolveHeads`) instead of one query per repository (ADR 0056,
  Study 0009). Before the merge, an MCP smoke run gave answers byte-identical to main's, and
  the first read by path alone took 29 to 47 ms against main's 46 to 56 ms.
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export, started 19:14:22 UTC.
- **Checks.** `https://demo.ahto.dev/` and `https://ahto.dev/` answered 200, re-checked after the
  deploy. The served version is the one above, per the deploy run's output.
- **Public safety.** The deploy run's checks passed (IPv4, private markers, secrets, unmasked
  emails).
- **MCP tools.** A bare `tools/list` at `https://demo.ahto.dev/api/mcp` lists 11 tools, about 6 KB.

## Demo at 56bc1f03: head index built once per state, MCP core tools (2026-12-03)

- **Shipped.** main 56bc1f03 (served version `v0.1.5-88-g56bc1f03`) after main CI passed on
  that commit. It includes #654 (closes #655): the head file index is built once per state, by
  whichever comes first of a read, `holdersOfPath` or the background step, so a cold read no
  longer races the warm-up. It also includes #660 (`explain_symbol`, `explain_change`, `impact`
  and `relevant_tests` as direct read-only core tools) and #659 (Windows MSI and winget
  packaging, which needs no server change). Before the merges, #654 and #660 each had a
  bench against main with no row slower and an MCP smoke run with answers identical to main's.
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export, started 22:55:52 UTC,
  done 22:56:17 UTC.
- **Checks.** `https://demo.ahto.dev/`, `/docs`, `/api/healthz` and `https://ahto.dev/` answered
  200. The server reported the version above after the restart.
- **Public safety.** The check over the demo and ahto.dev found no hit; every finding was a
  dismissed loopback, documentation address, placeholder path or masked email.
- **MCP tools.** A bare `tools/list` at `https://demo.ahto.dev/api/mcp` is about 8.5 KB and now
  names `explain_symbol`, `explain_change`, `impact` and `relevant_tests` beside the source tools.

## Demo at b447d002: serve opens its port once the heads are loaded (2026-12-04)

- **Shipped.** main b447d002 (deploy built `v0.1.5-90-gb447d002`) after main CI passed on that
  commit. It includes #662: `ahto serve` waits for the head load before it listens
  (`--warm-wait`, 2 min default; ADR 0060). Before the merge, a bench against main showed every
  row within noise, the first `source_get_file` after start was about 20 ms faster on a small
  lake, the port opened about 90 ms later there, and an MCP smoke run answered as main did with
  writes still refused.
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export, started 00:30:23 UTC,
  done 00:30:44 UTC.
- **Checks.** `https://demo.ahto.dev/`, `/docs` and `https://ahto.dev/` answered 200 at once.
  `/api/healthz` answered 502 right after the restart, then 200 at 00:31:09 UTC: with #662 the
  port opens only after the heads load, so Caddy has no upstream for those seconds. `tools/list`
  at `https://demo.ahto.dev/api/mcp` names 16 tools, the core tools among them.
- **Public safety.** The check over the demo and ahto.dev found no hit; every finding was a
  dismissed loopback, documentation address, placeholder path or masked email.
- **Found.** `/api/healthz` now answers only `{"status":"ok"}`, so the version is read from the
  deploy's own `ahto version` line, not from the live endpoint. Each deploy now has a short
  window of 502s on `/api/*`; how long it lasts on the demo's lake was not measured.

## Demo at 48b4f58a: key and certificate files only tests use are set aside (2026-12-04)

- **Shipped.** main 48b4f58a (deploy built `v0.1.8-11-g48b4f58a`) after main CI passed on that
  commit. It includes #692: a key or certificate file under a `testdata/` or `fixtures/` folder,
  or one that only a test in its folder names, is set aside instead of graded.
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export, started 15:29:21 UTC,
  done 15:29:51 UTC.
- **Checks.** `https://demo.ahto.dev/`, `/docs` and `https://ahto.dev/` answered 200 at once.
  `/api/healthz` answered 502 right after the restart (the port opens once the heads load),
  then 200.
- **Public safety.** No hit over the demo and ahto.dev; every finding was a dismissed loopback,
  documentation address or placeholder path.
- **golang/go after the deploy.** `GET /api/v1/security/posture` at 146327d7: grade A, no known
  vulnerable version among 42 packages, 112 findings listed and not graded (dangerous calls),
  79 set aside, no KEV and no fixable advisory.

## Bundle timer (2026-12-03, not deployed)

Asked in #534 (RFC 0044, chunk 6): publish go, rust and kernel bundles from the demo. Built
in the repository, not yet on the server, and it cannot run until the owner makes a bucket
and a signing key.

- `scripts/demo-server.sh` adds `ahto-bundle.service` and `ahto-bundle.timer` (nightly
  04:30 UTC, the script decides whether a bundle is due). The unit runs as a new system user,
  `ahto-publish`, not `ahto`. It reads the lake through the `ahto` group on `ReadOnlyPaths`
  and writes only `/var/lib/ahto-publish` (state files, the key if made there).
- Settings are in `/etc/ahto/publish.env`, 0640 root:ahto-publish, created by hand. The
  repository holds no value. Without the file systemd skips the unit
  (`ConditionPathExists`), so a server without a bucket stays green. Names:
  `AHTO_PUBLISH_BUNDLES`, `AHTO_PUBLISH_S3_ENDPOINT`, `_BUCKET`, the three `AHTO_PUBLISH_R2_*` names, `AHTO_PUBLISH_KEY_FILE`, and optionally
  `AHTO_PUBLISH_MIN_INTERVAL` (168h) and `AHTO_PUBLISH_KEEP` (3).
- To switch on, after a deploy: create the user and units by running `demo-server.sh`,
  make the env file, `sudo -u ahto-publish ahto bundle key` for the public key, then start
  the service once and read its log. Check that the lake files are group-readable by `ahto`.
- The demo has one lake. `AHTO_PUBLISH_BUNDLES` names one lake directory per language, so
  each must be its own lake (a `lake.locations` entry per organization, or a separate
  crawl) before the timer has anything to publish.

## Failed-timer alert (2026-12-03, #550, not deployed)

Asked in #550: a failed `ahto-bundle.service` showed only in the journal. Searched first:
`scripts/`, `deploy.sh`, `demo-server.sh` and this study hold no `OnFailure=`, no alert unit,
no mail or webhook path. The only checks are the HTTP checks a deploy runs by hand. So there
was nothing to extend, and one small channel is added, used by every timer's service instead
of one per unit (the advisories and speed services had the same gap).

- `ahto-failed@.service` (made by `demo-server.sh`) runs `scripts/unit-failed.sh <unit>`.
  `ahto-bundle.service`, `ahto-advisories.service` and `ahto-speed.service` name it with
  `OnFailure=ahto-failed@%n.service`. `ahto.service` is not included: it restarts itself.
- The script writes one line at priority crit plus the unit's last 15 log lines to the
  journal (`journalctl -t ahto-alert -p crit`). If `/etc/ahto/alert.env` (optional, root, made
  by the owner, the repository holds no value) sets `AHTO_ALERT_WEBHOOK`, it posts
  `{"text": ...}` there too (Slack, Discord-compatible and ntfy-style hooks accept it). A
  failed post is logged, never fatal.
- `jq` is in the apt list of `demo-server.sh`; the script uses it to build the JSON body, so
  the log tail survives. Without jq it sends the first line only.
  The script is mode 0755 in git (the unit runs it directly; `deploy.sh` rsyncs the tree with
  modes, and the directories on the path are 0755, so the DynamicUser can execute it).
- A skipped bundle unit (no `publish.env`) is not a failure and does not alert.
- Proven in an Ubuntu 24.04 container with systemd 255 (on the build server): `systemd-analyze
  verify` is clean on the bundle, advisories, speed and alert units and the bundle timer; a
  bundle service whose ExecStart exits 3 triggered the alert unit, which logged the crit line
  with the log tail and posted the body to a local receiver; a healthy run posted nothing.
- Not proven live: the real server's systemd, `DynamicUser` plus `systemd-journal` reading
  the unit's log there, and a real webhook. After deploy: run `demo-server.sh`, make
  `/etc/ahto/alert.env` with the webhook (or leave it, and read the journal), then
  `systemctl start ahto-failed@ahto-bundle.service` once to see the alert arrive.

## Site deploys keep bench/ and release/ (2026-12-05)

- Asked: the owner saw the benchmark results gone from ahto.dev.
- Found (2026-12-05, 08:0x UTC): `/`, `/benchmarks/` and the Speed section answer 200 with
  numbers, but the front page's Proof section and `/proof/` say "No results yet". Both read
  `/srv/ahto-site/bench/latest.json` on each request (ahto-site ADR 0001). That file was in
  place after the 2026-12-04 14:53 UTC site deploy (bench from ahto main f31e78d7) and is gone
  now.
- Why it can go: the site deploy step sends the rest of `dist/` with
  `rsync --delete --exclude /assets --exclude /speed` (the 2026-11-30 section above and the
  deploy skill). `bench/` and `release/` are written on the server, not built into `dist/`, so
  any later site deploy with that command deletes both.
- Decided: the second rsync excludes every folder that lives only on the server:
  `--delete --exclude /assets --exclude /speed --exclude /bench --exclude /release`. The
  ownership fix-up prunes the same folders. The deploy skill says the same.
- Restoring the file and finding the exact deploy that removed it is with the ahto session,
  which holds the server.
- Correction (2026-12-05, 09:30 UTC, checked on the server): the file was not gone.
  `bench/latest.json` was in place (written 2026-12-04 14:53 UTC, schema
  `ahto.bench.history/v1`, 144 runs, 16 questions, all three arms). The page hid it because
  its `measured_at` was `2026-12-04T13:20:18.01441Z`: the template accepts only
  `YYYY-MM-DDTHH:MM:SSZ` and treats any other value as no run. `bench history report -json`
  writes whole seconds (`src/bench/history/report.go`, since #198), so this file did not come
  from that command unchanged; the copy it was sent from has the same fraction.
- Fixed on the server: backup `bench/latest.json.bak-20261205`, then `measured_at` cut to
  whole seconds (`2026-12-04T13:20:18Z`), nothing else changed. `/proof/` and `/` show the
  results again (no "No results yet"), both 200.
- Follow-up: the site template could accept a fractional second, so a hand-made file cannot
  hide the results again. That is an ahto-site change and needs the owner's merge.

## Demo at 1933d2a3: docs only over 3937bd60 (2026-12-05)

- **Shipped.** main 1933d2a3 (deploy built `v0.1.8-104-g1933d2a3`).
- **Deployed.** `UI=1 scripts/deploy.sh` from a `git archive` export, started 09:27:04 UTC,
  done 09:27:32 UTC.
- **Checks.** `https://demo.ahto.dev/`, `/docs` and `https://ahto.dev/` answered 200 at once.
  `/api/healthz` answered 502 right after the restart (the port opens once the heads load),
  then 200. `/srv/ahto-site/speed` and `bench` untouched.
- **Not there.** `/srv/ahto-site/release/` does not exist on the server, so the site has no
  `release/latest.json` to show the newest release from. `deploy/release.sh` in ahto-site
  writes it; it has not run there since the folder was lost or was never run.
- **Release folder restored (09:31 UTC).** The timer was installed and active, but every run
  of `ahto-release.service` failed at step NAMESPACE (status 226): the unit names
  `/srv/ahto-site/release` in `ReadWritePaths`, and systemd cannot set up the sandbox for a
  path that does not exist, so the script never started and could not recreate it. Made the
  folder (`install -d -o ahto -g ahto -m 755`, the unit's `User` and `Group`) and started the
  service once: `release/latest.json` holds `v0.1.8` (commit 84ab5320), and the front page shows
  it, 200. So `release/` was lost the same way as the deploy rule above says, and a site deploy
  that deletes it breaks the timer for good, not for one run. The deploy skill now says to
  recreate it.
- **Public safety.** No hit over the demo and ahto.dev; every finding was a dismissed loopback,
  documentation address or placeholder path.

## Bench file, site 991a117a and demo 63673f23 (2026-12-05)

- **Bench file (11:03 UTC).** The ahto-seo session asked for its history bench run on ahto main
  2a94668d to go live. Placed as `/srv/ahto-site/bench/latest.json` (10750 bytes) by hand on the
  server; nothing else in `bench/` changed. Later site deploys left it in place.
- **Site.** ahto-site main 991a117a (ahto-site #68, merged by the owner) deployed at
  14:36:05 UTC from a fresh clone: `mise run build` and `mise run check` passed, assets sent
  first, the rest with `--delete` excluding `/assets`, `/speed`, `/bench` and `/release`, then
  the ownership fix-up with `speed/` and `release/` pruned. `/`, `/proof/`, `/benchmarks/`,
  `/tour/` and demo.ahto.dev answered 200. `bench/latest.json` kept its 11:03 time and size;
  `speed/` and `release/` kept `ahto:ahto`. `/bench/*` answers 404 from outside on purpose
  (`respond /bench/* 404` in `deploy/ahto.dev.caddy`); the pages read the file server side.
  "No results yet" does not show.
- **Demo.** main 63673f23 (#929, `v0.1.8-115-g63673f23`) deployed once main CI was green,
  around 14:50 UTC. From the Mac through Cloudflare: `/api/healthz` 200 in 0.21 s (three
  calls), `/api/v1/base/info` 0.25 s on the first call and 0.22 s on the second,
  `/api/openapi.json` 0.41 s. The gateway has no `/api/version` route: the version is in the
  OpenAPI document's `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses
  and placeholder paths, all dismissed.

## Bench file and demo d68bd941 (2026-12-05)

- **Bench file.** The ahto-seo session asked for its history bench run on ahto main d68bd941
  (`ahto.bench.history/v1`, `measured_at` 2026-12-05T15:09:06Z, whole seconds) to go live.
  Checked before placing: valid JSON, no local paths, addresses or email addresses. The old
  `/srv/ahto-site/bench/latest.json` was backed up next to it, the new one installed as root,
  mode 644. `/` and `/proof/` on ahto.dev answered 200 and show the 12-05 run; "No results yet"
  does not show.
- **Demo.** main d68bd941 (#944 on top of #936, `v0.1.8-119-gd68bd941`) deployed once main CI
  on d68bd941 was green, done at 15:27 UTC. From the Mac through Cloudflare: `/api/healthz` 200
  in 0.24, 0.20 and 0.20 s; demo.ahto.dev and ahto.dev answered 200. The version is read from
  the OpenAPI document's `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths and masked examples, all dismissed.

## Site e27dc8c4 and demo 38304be4 (2026-12-05)

- **ahto.dev.** ahto-site main e27dc8c4 (#69) deployed from a fresh clone at 15:36:47 UTC,
  assets first, then the rest with `/assets`, `/speed`, `/bench` and `/release` excluded from
  the delete pass. `/`, `/proof/`, `/benchmarks/` and `/tour/` answered 200, and
  `/benchmarks/` shows the d68bd941 run. `speed/`, `release/` and `bench/latest.json` were not
  touched.
- **Demo.** main 38304be4 (`v0.1.8-124-g38304be4`) deployed once main CI on it was green, done
  at 15:57:10 UTC. It carries #941 (a stale feed shows "unknown" on the CLI), #942 (an
  optional write token on the p2p admin listener) and #931 (the vitest and jest config
  patterns built from the filerole extension lists).
- **Checks.** Right after the restart `/api/healthz` answered 502 once while ahto started;
  the recheck gave 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200. demo.ahto.dev
  `/` and `/docs` and ahto.dev answered 200. The version is read from the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths and masked examples, all dismissed.

## Demo b7832b8e (2026-12-05)

- **Demo.** main b7832b8e (`v0.1.8-128-gb7832b8e`) deployed once main CI on it was green
  (security, scorecard, ci), started 17:14:05 and done at 17:14:32 UTC. It carries #948
  (`explain_symbol` section `member`) and #952 (the TestSenderToken tamper always changes the
  token, test only).
- **Checks.** Right after the restart `/api/healthz` answered 502 once while ahto started; the
  recheck gave 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200. demo.ahto.dev `/`
  and `/docs` and ahto.dev answered 200. The version is read from the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths and masked examples, all dismissed.

## Demo 05953fbd (2026-12-05)

- **Demo.** main 05953fbd (`v0.1.8-133-g05953fbd`) deployed once main CI on it was green, done
  at 17:57:21 UTC. It carries #951 (the remaining `.rs` checks folded into `RustExts`), #949
  (`source_get_file` match returns only the matching lines), #953 (`calls` and `symbol_refs`
  filtered by the explained name) and #956 (Rust `unsafe` and `transmute` pinned as counted in
  the posture, not listed as findings; test and docs only).
- **Checks.** Right after the restart `/api/healthz` answered 502 once while ahto started; the
  recheck gave 200 in 0.23 s and `/api/readyz` 200 in 0.22 s. demo.ahto.dev `/` and `/docs`
  and ahto.dev answered 200. The version is read from the OpenAPI document's `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths and masked examples, all dismissed.

## Ansible role converge in CI (#721, 2026-12-05)

- **Asked.** A converge test for the demo-server Ansible role, run in CI only when `deploy/`
  changes, with a second run asserting `changed=0`. The issue was parked on #724 (a CI image
  with the deploy tools baked in).
- **Found.** The test already exists. `scripts/deploy-check.sh ansible-docker` (the #697
  script) converges the role in one Ubuntu 24.04 systemd container with a stub binary, checks
  `/api/healthz` through the vendor Caddy, runs a second time asserting `changed=0 failed=0`
  and a `--check` run with no change. `.github/workflows/ansible-converge.yml` (#769) runs it
  on a push or pull request that touches `deploy/ansible/**`, `scripts/deploy-check.sh`,
  `scripts/demo-server.sh` or the workflow itself, with pinned actions and `contents: read`.
  Recent runs: 1m47s on the #722 PR and 1m52s on main (2026-12-05). The #722 role
  (closed 2026-12-05) is what it converges. What was missing was a mise entry point and the
  docs naming it.
- **Decided.** No molecule. It would add a config, a docker driver and a dependency for the one
  converge the script already does, and this role has one scenario. #724 is not needed: the
  tools download in about 1 s (terraform, tflint) and 2.4 s (uv, ansible-core, ansible-lint,
  yamllint) (finding of 2026-12-04), and the converge installs ansible-core inside the
  container, so #721 no longer waits on #724. The workflow is a file of its own because
  ci.yml runs in a container with no docker; it is not a required check, so a skipped run
  never blocks a merge.
- **Built.** The `deploy:converge` mise task (the same script, needs docker), and the role
  README names it. No `.github` change.
- **Proves.** The role converges on a fresh Ubuntu 24.04 with systemd, the service answers
  through Caddy, the second run and check mode change nothing.
- **Does not prove.** The real ahto binary (a stub answers `/healthz`), the real host, DNS and
  TLS issuance, the bundle and timer units firing on schedule, or an upgrade from an older
  converged state.

## Site 992b8138 and demo 2c2f9d76 (2026-12-05)

- **ahto.dev.** ahto-site main 992b8138 (#70, the home tiles re-pinned to the d2805260 bench
  rerun) deployed from a fresh clone at 22:22:20 UTC, assets first, then the rest with
  `/assets`, `/speed`, `/bench` and `/release` excluded from the delete pass. The first try
  stopped on a flaky site test (`test/speed.test.mjs`, a port and readiness race: 2 of 6
  local runs failed at the same commit); the rerun passed. `bench/latest.json` is the
  d2805260 history run (`measured_at` 2026-12-05T19:14:16Z), checked for local paths,
  addresses and email addresses before it was placed, root, mode 644. `speed/` and `release/`
  were not touched.
- **Demo.** main 2c2f9d76 (`v0.1.8-137-g2c2f9d76`) deployed once main CI on it was green;
  ahto restarted at 22:32:22 UTC. It carries #958 (source search at a commit; symbol hits
  carry their declaration line) and #959 (the `deploy:converge` mise task), plus docs.
- **Checks.** `/api/healthz` 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is read from the OpenAPI
  document's `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths and masked examples, all dismissed.

## Demo bbaddec5 (2026-12-06)

- **Demo.** main bbaddec5 (`v0.1.8-145-gbbaddec5`) deployed once main CI on it was green;
  the deploy started at 07:23:40 UTC and finished at 07:24:41 UTC, with the UI built from a
  clean export of that commit. Since 2c2f9d76 it carries #677 (Home's "since" line leaves out
  1970, and first change skips epoch-dated commits), #964 (the debug server is marked
  `allow_remote` on every path) and #967 (the upgrade retries the Windows rename while another
  process holds the binary), plus CI, release and docs changes (#962, #963, #965, #966).
- **Checks.** `/api/healthz` 200 in 0.19 to 0.21 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation addresses,
  placeholder paths, a bare key prefix and masked examples, all dismissed.

## Demo e45b643c (2026-12-06)

- **Demo.** main e45b643c (`v0.1.8-148-ge45b643c`) deployed once main CI on it was green;
  the deploy started at 07:58:29 UTC and finished at 07:59:21 UTC, with the UI built from a
  clean export of that commit. Since bbaddec5 it carries #795 (the agent tap's gateway, API
  and CLI, RFC 0045 chunk 2) plus a test-only change (#970) and a docs record (#972).
- **Checks.** `/api/healthz` 200 in 0.21 to 0.22 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses and placeholder paths, all dismissed.

## Demo 7bb12d0c (2026-12-06)

- **Demo.** main 7bb12d0c (`v0.1.8-150-g7bb12d0c`) deployed once main CI on it was green;
  the deploy started at 09:06:29 UTC and finished at 09:07:22 UTC, with the UI built from a
  clean export of that commit. Since e45b643c it carries #969 (explain_symbol reads a
  symbol's history from its definitions' own files) and a docs record (#973).
- **CI.** The first main run on 7bb12d0c failed in `TestAgentTools` (explain_symbol answered
  without its co-change, security and history parts). A rerun of the failed job passed. The
  cause is the process-wide probe caches in `src/source/agenttools.go`, whose key does not
  name the lake, so temp lakes built from the same fixture can share an entry depending on
  test order. The fix (the lake position in every key) is follow-up work on #971 and #974.
- **Checks.** `/api/healthz` 200 in 0.20 to 0.23 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses and a placeholder path, all dismissed.

## Demo 8eb9ca5e (2026-12-06)

- **Demo.** main 8eb9ca5e (`v0.1.8-153-g8eb9ca5e`) deployed once main CI on it was green;
  the deploy started at 09:50:38 UTC and finished at 09:51:33 UTC. Since 7bb12d0c it carries
  #977 (the agent session log's list and get reads are admin only, the same rule as agent
  traffic), a test-only change (#976) and a docs record (#975).
- **Checks.** `/api/healthz` 200 in 0.20 to 0.21 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses, placeholder paths, a bare key prefix and masked examples, all
  dismissed.

## Demo a82e3ec1 (2026-12-06)

- **Demo.** main a82e3ec1 (`v0.1.8-156-ga82e3ec1`) deployed once main CI on it was green;
  the deploy started at 11:09:05 UTC and finished at 11:09:58 UTC. Since 8eb9ca5e it carries
  #979 (`GetAgentTurn`: one agent exchange with its OpenTelemetry span) and #981
  (`GetAgentEfficiency` and `ahto agent tap --efficiency`), both admin-only debug reads, and
  a docs record (#980). One deploy covers both, since #981 merged shortly after #979.
- **Checks.** `/api/healthz` 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses, placeholder paths, a bare key prefix and masked examples, all
  dismissed.
- **CI note.** #981's pull request check failed twice in `TestAgentTools` before a third run
  passed: the order-dependent probe-cache failure recorded under "Demo 7bb12d0c", not #981's
  code. The cache-key fix is on #971.

## Demo ad4c00d3 (2026-12-06)

- **Demo.** main ad4c00d3 (`v0.1.8-158-gad4c00d3`) deployed once main CI on it was green;
  the deploy started at 11:38:52 UTC and finished at 11:39:44 UTC. Since a82e3ec1 it carries
  #982 (`ahto setup --tap` for Claude Code and Codex user config, and Grok in
  `ahto agent tap` wrap mode) and a docs record (#983). #982 changes the CLI only; the
  deploy keeps the demo on main.
- **Checks.** `/api/healthz` 200 in 0.20 to 0.21 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses, placeholder paths, a bare key prefix and masked examples, all
  dismissed.

## Demo 5047b618 (2026-12-06)

- **Demo.** main 5047b618 (`v0.1.8-160-g5047b618`) deployed once main CI on it was green;
  the deploy started at 11:55:47 UTC and finished at 11:56:37 UTC. Since ad4c00d3 it carries
  #985 (`ahto agent tap` keeps tool results and skill loads from the wire: size and error
  flag only, never the content; `GetAgentTurn` shows them as span events) and a docs
  record (#984).
- **Checks.** `/api/healthz` 200 in 0.20 to 0.21 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo and ahto.dev; only loopback, documentation and
  this-network addresses, placeholder paths, a bare key prefix and masked examples, all
  dismissed.

## Demo 2fed8ea1 (2026-12-06)

- **Demo.** main 2fed8ea1 (`v0.1.8-162-g2fed8ea1`) deployed once main CI on it was green;
  the deploy started at 12:17:15 UTC and finished at 12:18:06 UTC. Since 5047b618 it carries
  #987 (`ahto agent tap` keeps a skill name only when it is 1 to 128 bytes of
  `[A-Za-z0-9-_.:]`, clears the skill input buffer once the name is found, and
  `GetAgentTurn` sorts span events stably by time) and a docs record (#986).
- **Checks.** `/api/healthz` 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo (page, bundles, chunks, OpenAPI and llms.txt) and
  ahto.dev; only loopback, documentation and this-network addresses, a version string that
  looks like an address, placeholder paths and example repository links, all dismissed.

## Demo 3773b076 (2026-12-06)

- **Demo.** main 3773b076 (`v0.1.8-164-g3773b076`) deployed once main CI on it was green;
  the deploy started at 12:50:02 UTC and finished at 12:50:58 UTC. Since 2fed8ea1 it carries
  #971 (explain keeps probe answers in the shared LRU cache) and a docs record (#988).
- **Checks.** `/api/healthz` 200 in 0.20 to 0.22 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo (page, bundles, chunks, OpenAPI and llms.txt) and
  ahto.dev; only loopback, documentation and this-network addresses, a version string that
  looks like an address, placeholder paths and example repository links, all dismissed.

## Demo 40dfbd0f and 5a8065b7 (2026-12-06)

- **Demo.** main 40dfbd0f deployed from 13:27:19 to 13:29:39 UTC, then main 5a8065b7
  (`v0.1.8-168-g5a8065b7`) from 13:49:06 to 13:50:05 UTC, each once main CI on it was green.
  Since 3773b076 they carry #989 (Claude Code hook runs and MCP connections as agent tap
  packets), #992 (the release bundle key set once per job), #991 (Claude Code tool hooks as tool
  results) and a docs record (#990).
- **Checks.** 40dfbd0f: `/api/healthz` 200 in 0.218 to 0.228 s, three times, and `/api/readyz`
  200. 5a8065b7: `/api/healthz` 200 in 0.212 to 0.226 s, three times, and `/api/readyz` 200.
  After each deploy demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI
  document's `info.version`.
- **Public safety.** Clean after both deploys over the demo (page, bundles, chunks, OpenAPI and
  llms.txt) and ahto.dev; only loopback, documentation and this-network addresses, a masked
  key prefix and masked emails in examples, placeholder paths, all dismissed.

## Demo f8621961 (2026-12-06)

- **Demo.** main f8621961 (`v0.1.8-173-gf8621961`) deployed from 14:21:10 to 14:22:23 UTC, once
  main CI on it was green. Since 5a8065b7 it carries #995 (a `page_token` tied to the request
  that made it), #974 (explain finds a name's head callers and references from an in-memory
  index), #1001 (tool call id on agent tap tool packets), #997 (the Homebrew formula passes
  `brew style` and `brew audit`) and a docs record (#1006).
- **Checks.** `/api/healthz` 200 in 0.205 to 0.229 s, three times, and `/api/readyz` 200.
  demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI document's
  `info.version`.
- **Public safety.** Clean over the demo (page, bundles, chunks, OpenAPI and llms.txt) and
  ahto.dev; only loopback, documentation and this-network addresses, a masked key prefix and
  masked emails in examples, placeholder paths, all dismissed.

## Demo 88828466 and cf840f86 (2026-12-06)

- **Demo.** main 88828466 (`v0.1.8-180-g88828466`) deployed, finished at 15:22:36 UTC, then
  main cf840f86 (`v0.1.8-189-gcf840f86`), finished at 17:43:15 UTC, each once main CI on it was
  green. Since f8621961, 88828466 carries #999, #1003 and #1014. cf840f86 adds #1013, #1008,
  #1015, #1018, #1019, #1022, #1026, #1024 and #1028.
- **Checks.** 88828466: `/api/healthz` 200 in 0.210 to 0.227 s, three times, and `/api/readyz`
  200. cf840f86: `/api/healthz` 200 in 0.199 to 0.227 s, three times, and `/api/readyz` 200.
  After each deploy demo.ahto.dev `/` and ahto.dev answered 200. The version is the OpenAPI
  document's `info.version`.
- **Public safety.** Clean after both deploys over the demo (page, bundles, chunks, OpenAPI and
  llms.txt) and ahto.dev; only loopback, documentation and this-network addresses and
  placeholder paths, all dismissed.

## Demo a625d1e5, v0.1.9 (2026-12-06)

- **Demo.** main a625d1e5 deployed, finished at 18:37:02 UTC, once main CI on it was green.
  The same commit is tagged v0.1.9, so the OpenAPI `info.version` reads `v0.1.9`. Since
  cf840f86 it carries #1030 and #1032 (tests and docs), #1027 (one severity list and rank),
  #1033 (sign-in fold, mcp-proxy answers non-object lines) and #1035 (agent turn takes pushed
  tool results).
- **Checks.** `/api/healthz` 200 in 0.203 to 0.226 s, three times, and `/api/readyz` 200;
  demo.ahto.dev `/` and ahto.dev answered 200.
- **Public safety.** Clean over the demo and ahto.dev; only loopback addresses, dismissed.

## Demo 8c740e64 and e1b5efa7, after v0.2.0 (2026-12-06)

- **Demo.** main 8c740e64 (`v0.1.9-11-g8c740e64`) deployed, finished at 21:21:10 UTC, then
  main e1b5efa7 (`v0.2.0-2-ge1b5efa7`), finished at 22:17:06 UTC, each once main CI on it was
  green. Since a625d1e5, 8c740e64 carries #1037, #1002 (Agent tap tab in the Debugger), #1010,
  #1038, #1039, #1040, #1045, #1043, #1042, #1046 and #1047. e1b5efa7 is v0.2.0 plus #1049
  (docs), #1048 (Codex skill loads) and #1050 (one skill decoder for both agents).
- **Checks.** `/api/healthz` answered 502 once at each restart's first probe, then 200 three
  times (0.199 to 0.223 s after 8c740e64, 0.203 to 0.210 s after e1b5efa7), and `/api/readyz`
  200. demo.ahto.dev `/` and `/docs` and ahto.dev answered 200.
- **Public safety.** Clean after both deploys over the demo and ahto.dev: only loopback,
  documentation and this-network addresses, masked emails and placeholder paths, all
  dismissed.
- **Follow-up (closed 2026-12-07, see "The deploy waits for the gateway" below).** The
  deploy's own health probe runs before the restarted gateway listens and reads 502; a short
  wait for `/api/readyz` before the live checks would remove the false alarm.

## Demo 82cbca66 (2026-12-06)

- **Demo.** main 82cbca66 (`v0.2.0-7-g82cbca66`) deployed, finished at 23:50:04 UTC, once
  main CI on it was green. Since e1b5efa7 it carries #1051 (docs), #1052 (the tap backfills
  from agents' own session files), #1053 (one loopback intake for hooks, transcripts and
  OTLP), #1054 (a line per tap route in the efficiency report) and #1055 (a grey or amber
  security state when the advisory feeds never synced or are stale).
- **Checks.** `/api/healthz` answered 200 three times (0.201 to 0.230 s) and `/api/readyz`
  200, about 20 s after the restart; demo.ahto.dev `/` and `/docs` and ahto.dev answered
  200. The served version is `v0.2.0-7-g82cbca66`.
- **Public safety.** Clean over the demo and ahto.dev: only loopback, documentation and
  this-network addresses, masked emails and placeholder paths, all dismissed.
- **The early 502, explained.** `scripts/deploy.sh` restarts ahto, waits one second and
  checks only `systemctl is-active` and `ahto --version`, with no HTTP probe; the 502 came
  from the operator's live check right after it, before the gateway listened. The
  operator's check now waits up to 60 s for `/api/readyz` first. `scripts/deploy.sh` has no
  such wait yet, so anyone probing right after it still sees the 502: the follow-up of the
  section above stays open for the script.

## Demo 073b45a2 (2026-12-07)

- **Demo.** main 073b45a2 (`v0.2.0-10-g073b45a2`) deployed, finished at 00:37:20 UTC, once
  main CI on it was green. Since 82cbca66 it carries #1056 (the record above), #1057 (the
  egress proxy reuses its 32 KB copy buffers: 21.6% fewer bytes per proxied request) and
  #1058 (known header names skip the tap's secret scan, with the same masking verdict).
- **Checks.** The operator's check waited for `/api/readyz`, which answered 200 on the 11th
  try (about 20 s after the restart); after it, every probe answered 200 the first time, with
  no 502: demo.ahto.dev `/`, `/docs` and `/api/healthz` (three times, 0.204 to 0.212 s) and
  ahto.dev. The served version (`/api/openapi.json`) is `v0.2.0-10-g073b45a2`.
- **Public safety.** Clean over the demo and ahto.dev: only loopback, documentation and
  this-network addresses, masked emails and placeholder paths, all dismissed.

## The deploy waits for the gateway (2026-12-07)

- **Before.** `scripts/deploy.sh` restarted ahto, slept one second and checked only
  `systemctl is-active`, which says the process runs, not that the gateway serves. The
  gateway opens its port once the heads load, about 20 s on the demo (the 82cbca66 and
  073b45a2 sections above), so any probe right after the deploy read 502.
- **Now.** The remote step runs `scripts/wait-ready.sh /etc/ahto/ahto.yaml` after the
  restart, in place of the sleep and the `is-active` check. It reads `protocol.listen` from
  the settings in effect (`ahto config`, so the address is the one the role wrote and is
  never in the repository; a wildcard host is reached over localhost), polls `GET /readyz`
  every half second for up to 60 s (`READY_TIMEOUT`), prints `gateway ready after N s`, and
  fails the deploy with the last answer when the gateway never answers 200.
- **Proof.** `scripts/wait-ready-test.sh` (`mise run deploy:wait:test`, a `ci/checks.json`
  entry) runs it against a fake gateway on loopback that answers 503 for its first 2 s,
  then 200. It covers a delayed ready with its time, wildcard and empty hosts, a gateway
  that is never ready, a closed port, settings without `protocol.listen`, and the config
  argument reaching `ahto`. Against a throwaway real `ahto serve` on a free port it
  printed `gateway ready after 0.5 s`, on bash 5 and on bash 3.2 (whole seconds there).
- **Proven live (2026-12-07).** The deploy of main ca7f03eb (`v0.2.0-15-gca7f03eb`,
  finished 01:42:59 UTC) printed `gateway ready after 23.2 s` on the server, then
  `ahto version v0.2.0-15-gca7f03eb`. The operator's `/api/readyz` check after it answered
  200 on its first try; demo.ahto.dev `/`, `/docs` and `/api/healthz` and ahto.dev `/`
  answered 200, and `/api/openapi.json` served `v0.2.0-15-gca7f03eb`. Since 073b45a2 it carries #1059 to #1062 (tests and docs for the tap's JSON scanner,
  and the 073b45a2 record) and #1063 (this wait). Public safety was clean over both sites.

## Demo eabd540e (2026-12-07)

- **Demo.** main eabd540e (`v0.2.0-17-geabd540e`) deployed, finished at 02:13:16 UTC, once
  main CI on it was green. Since ca7f03eb it carries #1064 (the record above) and #1065
  (the tap's traffic list filters each packet in place and copies only matches: a list
  filtered to one session of a full ring takes 39 us instead of 281 us in its benchmark).
- **Checks.** The deploy printed `gateway ready after 22.7 s`; the operator's `/api/readyz`
  check answered 200 on its first try; demo.ahto.dev `/`, `/docs` and `/api/healthz` and
  ahto.dev `/` answered 200, and `/api/openapi.json` served `v0.2.0-17-geabd540e`.
- **Public safety.** Clean over both sites.

## Site deploy of a8f06699 deleted bench/ again (2026-12-07)

- **What happened.** The ahto.dev site deploy of ahto-site main a8f06699 at 03:46 UTC
  deleted `/srv/ahto-site/bench/`: `latest.json` and its 2026-12-05 backup. The front
  page's Proof section and `/proof/` said "No results yet". `/benchmarks/`, `speed/` and
  `release/` were not touched.
- **Cause.** The operator's site deploy script had been rebuilt from an older copy after
  its working folder was cleared, and that copy predates the 2026-12-05 rule above: its
  `rsync --delete` excluded `/assets` and `/speed` but not `/bench`. The rule was written
  down but nothing checked the script against it before the run.
- **What was lost.** The live file was the history bench run measured on 2026-12-05 at
  15:09:06 UTC on ahto main d68bd941. No copy was found on the server, on the operator's
  Mac, in the site's CDN cache or in a web archive.
- **Restored (03:52 UTC).** The newest copy that exists: the run measured on 2026-12-03 at
  12:33:38 UTC (schema `ahto.bench.history/v1`, 144 runs, 16 questions, model
  claude-sonnet-5-5), checked for valid JSON, the schema and no paths, addresses or emails
  before it went in. Installed as root, mode 644. `/` and `/proof/` answer 200 and show the
  results again; public safety is clean. The page now shows numbers two days older than
  before the deploy.
- **Fixed in the deploy script.** The second rsync now excludes `/bench` as well as
  `/assets`, `/speed` and `/release`; the script refuses to run when `dist/` contains any
  of those folders, copies `bench/`, `speed/` and `release/` to a dated backup outside
  `/srv/ahto-site` before the rsync, and reports each as present or missing afterwards.
- **Not done.** The 2026-12-05 numbers come back only from a new history bench run, which
  costs model calls and waits for the owner's go.

## Bench run of 2026-12-07 and site deploy of ab74b38 (2026-12-07)

- **Bench file.** A new History bench run (main d63e700b, which reports P50, P95 and P99
  seconds per arm; 144 runs, all right, 2.75 USD, `measured_at` 2026-12-07T04:38:21Z)
  replaced the 2026-12-03 file restored above, at 04:40 UTC. The 2026-12-03 file is in a
  dated backup on the server. The raw runs and the report are kept in a dated folder outside
  `/srv/ahto-site`, so no site deploy can reach them. Checked before install: the sha256 of
  both files as sent, schema `ahto.bench.history/v1`, whole-second `measured_at`, and no
  paths, addresses or emails in the published file. The run itself, with its figures per arm, goes into study 0009.
- **Site.** ahto-site main ab74b38 deployed at 04:41 UTC. Before the rsync `speed/`, `bench/`
  and `release/` were present and copied to a dated backup; the rsync excluded all three, and
  afterwards all three were present with `bench/latest.json` unchanged. The Caddy site file was
  unchanged, so Caddy was not reloaded.
- **Checks.** `https://ahto.dev/`, `/proof/`, `/benchmarks/`, `/compare/` and
  `https://demo.ahto.dev/` answered 200; `/`, `/proof/` and `/benchmarks/` show results and no
  "No results yet". Public safety ran clean.

## Site deploy of 5beb3ac (2026-12-07)

- **Shipped.** ahto-site main 5beb3ac at 04:56 UTC: the "Several repositories" limits on
  `/proof/` are read from the bench file. Earlier the same morning `bench/latest.json` was
  replaced by the report over all 162 runs of 2026-12-07 (the 144 lookup runs above plus 18
  cross-repository runs); the raw runs of both parts are kept in the dated folder outside
  `/srv/ahto-site`.
- **Checks.** `speed/`, `bench/` and `release/` present before the rsync, copied to a dated
  backup, excluded from it, present after; `bench/latest.json` unchanged by the deploy. Caddy
  site file unchanged, no reload. `https://ahto.dev/`, `/proof/`, `/benchmarks/`, `/compare/`
  and `https://demo.ahto.dev/` answered 200; no "No results yet". Public safety ran clean.

## Site deploy of 8ffcfbc (2026-12-07)

- **Shipped.** ahto-site main 8ffcfbc at 05:25 UTC: every benchmark page shows P50, P95 and
  P99 seconds, and `/benchmarks/` reads `bench/latest.json` on each request like `/proof/`.
- **Caddy.** The site file changed (`/benchmarks/` joined the template paths), so it was
  backed up, validated and reloaded.
- **Checks.** `speed/`, `bench/` and `release/` present before the rsync, copied to a dated
  backup, excluded from it, present after. `https://ahto.dev/`, `/proof/`, `/benchmarks/`,
  `/compare/` and `https://demo.ahto.dev/` answered 200; `/`, `/proof/` and `/benchmarks/`
  show P95 figures, no "No results yet" and no unrendered template text. Public safety ran
  clean.

## Demo at 82628e3e and fresh speed files with explain_symbol (2026-12-07)

- **Demo.** main 82628e3e (`v0.2.0-26-g82628e3e`, with #1074: explain_symbol builds the
  tree and definitions once) deployed. demo.ahto.dev `/`, `/docs` and `/api/healthz` and
  ahto.dev `/` answered 200, and the API served that version. Public safety ran.
- **speed/mac.json.** A manual speed pass on the Mac from main 82628e3e (`speed-publish.sh`
  into a local file, checked, then placed with a backup of the old file). It adds the
  `explain_symbol` row: median 0.614 s, 100 rows. The Mac's load average was about 7 during
  the run, so these figures are slower than the nightly pass, which waits for an idle Mac.
  A first attempt from a build without `-tags=duckdb_arrow` failed on three rows; the
  publish step refused it, so no partial file reached the site.
- **speed/server.json.** `ahto-speed.service` started once on the server after the deploy;
  it finished with success at 05:43 UTC and wrote the `explain_symbol` row: median 1.314 s.

## Demo at fa09e973 with the web app (2026-12-07)

Main went red at 714db9f7 on a p2p test race (TestMembers, about 1 run in 40 under load). The test fix merged as fa09e973 and main CI passed on it. The demo deploy that waited for a green main then shipped fa09e973 with the web app built from a clean export of that commit, which brings the change of #1041 to the demo.

- Gateway ready after 22 s; the API serves `v0.2.0-32-gfa09e973`.
- `/`, `/docs` and `/api/healthz` on demo.ahto.dev and `/` on ahto.dev answer 200.
- Public safety check on both sites: clean (only loopback, documentation and placeholder values, all dismissed).
- Cached scan results are in memory and reset by the restart, so the next scan of a repository uses this build.

## Demo restart loop and the deploy of 261580a9 (2026-12-07)

What happened: on the morning of 2026-12-07 the demo answered 502 in waves. The service restarted in a loop: after the heads were ready and the security warm ran, the startup index builds ran in turn, and the unit hit its 10 GiB cap after the search index of nodejs/node. Causes, from the log and the code (#1087): `search_memory` bounded what the index cache kept but not what one build held, so node's 612 MB code index and 405 MB search index both passed; nothing kept a warm, a search that starts a build and the security warm from running together; ahto set no Go memory limit, so the heap grew to twice its live size on top of DuckDB's 4 GB; and memory shares were taken from the host's total, not the unit's cap.

Fix: #1087 (merged as 261580a9) reads the cgroup limit, sets a Go memory limit below it, takes shares of the unit's cap, evicts older indexes as a build grows, and runs heavy builds one at a time. Follow-ups #1088, #1089 and #1090 are open.

Deploy: main 261580a9 with the UI, started 10:06 UTC. `/` and the API answered 200, public safety clean. The start log shows `go_memory_limit` 5.66 GB beside `query_memory: 4GB`; every repository, node and rust included, built its code and search index with `too_big=false` by 10:09.

Memory over the first ten minutes, sampled every 30 s (anonymous memory of the unit): 9.0 GB at 10:09, 7.8 GB from 10:14 to 10:17, 8.8 GB at 10:18. No OOM kill, no restart. The unit's `memory.events` counted the 10 GiB `max` reached about 40,000 times during the start, so the kernel reclaimed page cache under pressure: the margin is small.

Not proven: a full day without a restart, and a heavy search arriving during the start.

## Demo OOM kills under History pages (2026-12-07)

What happened: the demo unit (systemd `MemoryMax` 10G, `lake.limits.query_memory` 4GB, no `GOMEMLIMIT`) was killed by the kernel OOM killer four times on 2026-12-07, at 10:47, 11:42, 11:48 and 12:09 UTC; anonymous memory was 9.8 GB at the last. Triggers: people opening the History and Upkeep pages on large repositories (the `source_stream_history` and `source_get_upkeep` calls, about 15 s each), and the code and search index builds that run after a restart.

Cause: `Limits.GoMemoryLimit` gave 90% of 10 GiB less 4GB, 5.66 GB. Go 5.66 GB plus DuckDB 4 GB is 9.66 GB of 10, so about 0.34 GB was left for DuckDB past its `memory_limit`, cgo (tree-sitter, search index builds) and stacks.

Mitigation on the host: `query_memory` 3GB and `GOMEMLIMIT=4GiB`. Nine parallel history, upkeep and activity REST calls on linux, node and rust then peaked at 6.9 GB anonymous memory with no kill.

Fix: `GoMemoryLimit` is now 75% of the memory the process may use less `query_memory`, still never below a quarter (RFC 0043, Startup memory under a host limit, Decided 1). Go plus `query_memory` leaves at least 20% free; on this unit the limit is 4.05 GB. `search_memory` is Go heap, so it is not taken off. Once deployed, the host override can go.

Not proven: the change under the same load on the live unit.

## Demo deploys of main on the afternoon of 2026-12-07

Four deploys of main, in order. For each: the version the API served matched the commit, the demo, its docs, `/api/healthz` and ahto.dev answered 200, and the public-safety check was clean.

| Commit | Time (UTC) | What it brought |
|---|---|---|
| 01d97837 | before 12:50 | #1091, the head-version rule; torvalds/linux then shows 0 vulnerable commits |
| d5a404a7 | 12:50 | #1097 (parse lists blobs in ranges), #1108 (Go limit headroom) |
| 64c1d399 | about 15:40 | #1112 (a sync parses only its own repositories, in slices) |
| d7b2e88a | about 15:50 | #1113 (a long sync yields the write lock between slices) |

ahto.dev site deploy bba6815 at 11:12 removed the `/tour` pages; `/tour` now answers 404.

Host settings changed on the demo unit, each after a backup of the config:

- `query_memory` 4GB to 3GB and a `GOMEMLIMIT=4GiB` drop-in at 12:11, after the OOM kills. The cause and the fix are in [Demo OOM kills under History pages](#demo-oom-kills-under-history-pages-2026-12-07) above; not repeated here.
- `lake.parse.syntax_nodes: false` at 15:14, for the incident below.

## Backlog parse filled the disk (2026-12-07)

What happened: after #1097 let the parse list its blobs again, the scheduled sync of one small repository started a lake-wide backlog parse of 4,400,411 files at 12:50:58 and held the write lock. Other syncs queued behind it (up to 8). At 15:01:35 it failed with "no space left on device" while writing its run files. The job was still listed as done and published, and nothing of the run was kept. The next sync started the same backlog.

Sizes at the time: `syntax_nodes` was 109 GB of the 190 GB lake (calls 13 GB, comments 15 GB, symbols 17 GB, tree_entries 32 GB); 70 GB were free.

Fixes:

- `lake.parse.syntax_nodes: false` on the demo. Newly parsed files have no raw syntax tree there; older ones keep it.
- #1112: a sync parses only its own repositories, in slices.
- #1113: a long sync yields the write lock between slices.

After #1112 and #1113 were deployed, the queued syncs drained in about 10 minutes. One repository's sync parsed 515 new files in 82 s. Free disk dipped to 57 GB during the 15:40 to 15:50 syncs and recovered to 63 GB.

Open:

- #1115: a failed parse is reported as done, and there is no free-space check. PR #1116 is in progress.
- #1114: a queued continuation is forgotten on restart.

The lake-wide backlog is no longer parsed by syncs. A sliced `ahto parse` can drain it later.

Not proven: a full day of scheduled syncs on the live unit with the new slicing, and the free-space margin once the backlog is drained.

## A parse inside serve and the memory outside Go's limit (2026-12-07, #1118)

What happened: at 16:09 UTC a scheduled sync parsing 904,206 source files of one repository took the demo process to 9.96 GB anonymous memory, and the kernel killed it (cap 10 GB, `GOMEMLIMIT=4GiB`, `query_memory: 3GB`, 8 CPUs, `syntax_nodes` off). With `GOMAXPROCS=4` the same kind of parse levelled at about 7 GB. The issue read the 3 GB difference as memory that grows with the parse workers and sits outside both limits.

Measured on a build host (not the demo unit): torvalds/linux crawled with `--depth 250` (539,922 commits, 1,479,607 blobs, 1,089,849 source files parsed), `ahto parse` with `syntax_nodes` off in a systemd scope with `MemoryMax=10G`, `GOMEMLIMIT=4GiB`, `query_memory: 3GB`. RSS from `/proc` (RssAnon) once a second, Go heap from `GODEBUG=gctrace=1`:

| Workers | Peak anonymous | Largest Go heap | Other (C, runtime) | Wall |
|---|---|---|---|---|
| 8 | 1.53 GiB | 1.10 GiB | about 0.4 GiB | 1660 s |
| 5 | 1.38 GiB | 1.09 GiB | about 0.3 GiB | 2552 s |
| 4 | 1.17 GiB | 0.87 GiB | about 0.3 GiB | 3344 s |

The 5 and 4 worker runs shared the host with another parse, so their wall times are only a rough guide (an unshared bench is in the PR). Main consumer: the Go heap (table buffers, parquet row groups, trees converted to rows), 70 to 75% of the process. Tree-sitter's C memory and the allocator's arenas are about 0.3 to 0.4 GiB at 8 workers, 30 to 50 MiB per worker. Tree-sitter trees are bounded by `lake.parse.max_bytes` (the budget holds 4 MiB of source, about 200 MB of trees, for all workers together). Anonymous memory stayed flat over the 27 minute run: no leak. The cgroup's `memory.current` sat at the 10 GB cap in every run, but that is the page cache of the git objects read (RssFile is 0.1 GiB), which the kernel reclaims; it is not what the OOM killer counts.

So the 3 GB did not reproduce here, and what grows with the workers is 30 to 90 MiB each. What the incident process had that these runs did not: a 190 GB lake whose DuckDB engine works over the large parsing tables (`query.Supersede` and the seen indexes at the end of each slice), the gateway's own indexes and queries, and DuckDB's threads, which `GOMAXPROCS` does not change. Whether DuckDB goes past `memory_limit` there with many threads is not measured and is a follow-up.

Decision: the worker count is now the smallest of `lake.parse.workers` (0 derives), the CPUs and what the memory left by Go's limit and `query_memory` holds at 256 MiB per worker (`Settings.ParseWorkers`; at least 1). 256 MiB is five times the measured cost and covers one worker on a 4 MB file; the in-flight source budget stays `max_bytes`. On the demo unit it derives 8, so it does not cut the demo's parse, and it protects smaller hosts (a 4 GiB host gets 4). Fewer workers cost time, about 1.9x at half the workers on this parse, for 0.36 GiB less, so the default is not tightened without a measured gap. An operator who needs the 7 GB level sets `lake.parse.workers: 4`.

Not proven: the demo unit's 9.96 GB, which these runs did not reproduce.

## DuckDB threads and the engines of a stage (2026-12-07, #1124)

Asked: #1118's follow-up measured Supersede at 3.11 GiB with 48 CPUs and 1.66 GiB with DuckDB's threads capped at 8 (23 GB of parse tables), and found that nothing sets DuckDB's thread count and that every `query.Open` is its own engine with the whole `query_memory`, while the Go limit subtracts `query_memory` once.

Found in the code (2026-12-07): the parse stage's engines never run at the same time. `candidates` and `measure` close their engine before the run goes on, and `Supersede` opens and closes its own at the end of each slice. So a parse run adds at most one engine to the gateway's. Sharing one engine for the whole run does not fit: an engine reads the manifest as it was when it opened, Supersede needs the raw views and the run's own spill folder, and the manifest changes after every slice. The simpler sound rule is a share: an engine a stage opens (candidates, measure, Supersede, derive, compaction, gc, login resolution, the seen check) gets `lake.limits.stage_memory`, by default half of `query_memory` (`Limits.StageLimit`, chosen in one place, `stageMemory` in the query package). `Limits.DuckDBBytes` is the gateway's engine plus that share, held to half of the host (both cut by one factor when over), and `Limits.GoMemoryLimit` subtracts it, so the Go limit is never under a quarter of the host and a quarter is free for what no budget counts. The default `query_memory: 50%` plus its half share is 75%, so it now runs as 33% and 17%. On a 10 GiB unit with `query_memory: 3GB` the derived Go limit goes from 5.0 to 3.3 GiB; the demo sets `GOMEMLIMIT=4GiB` itself and is not changed. `ParseWorkers` counts the gateway's engine and not the stage share, because a stage engine never runs while the workers parse; its worker count on a derived Go limit rises (64 CPUs, 10 GiB, `query_memory: 3GB`: 10 to 15).

Decision: every engine is opened in `openViews`, which sets the thread count from `Limits.EngineThreads`: `lake.limits.query_threads` when set, else the CPUs, or fewer when the engine's memory holds fewer at 256 MiB per thread. A 3GB engine gets 11 threads on 48 CPUs and the half share 5; a query worker (a quarter of `query_memory`) gets 2 or 3. One `query: engine threads` line, with `chosen_by`, is logged per distinct choice and process.

Measured 1, a Linux test host (48 CPUs): torvalds/linux at depth 1 through a rate-limited proxy, `ahto serve` in a 10G memory scope with `GOMEMLIMIT=4GiB`, `query_memory: 3GB`, `syntax_nodes` off, 12 parse workers, a query every two seconds; 65,880 source files. Peak is RssAnon of every process in the scope, sampled every 50 ms. "A" is a parse of a crawled lake, "B" a second sync after the tree-sitter parse version was raised, so Supersede runs. Two runs each:

| Case | Binary | Peak anon (GiB) | Sync wall (s) |
|---|---|---|---|
| A parse | main | 4.28, 4.05 | 28, 34 |
| A parse | head | 4.50, 3.53 | 30, 42 |
| B reparse | main | 4.22, 3.41 | 30, 36 |
| B reparse | head | 3.52, 3.66 | 44, 32 |

The peak there is the Go heap at its limit, and the runs differ by more than main and head do. That lake is too small for Supersede to matter.

Measured 2, the same host and limits, the lake of #1124's measurement rebuilt: golang/go at depth 1 crawled and parsed once (12,238 Go blobs, 36 MB of parse tables), then every parse table file copied 640 times under new blob ids with a scratch tool, 27.3 GB of parse tables. A second sync after the Go parse version was raised parses every Go blob again and runs Supersede over all of it, inside `ahto serve`, with a query every two seconds. (This forces the reparse by a version bump, not by `--rebuild`; the code path is the same, the blobs are listed as reparsed.) Peak anonymous memory of the scope, and the time of the parse stage (`crawl: parsed ... took`, which includes Supersede):

| Case | Peak anon (GiB) | Parse stage (s) | Outcome |
|---|---|---|---|
| main | 3.93, 3.87 | 6.4, 5.8 | done; 6 queries refused in one run |
| head, default share (1.4 GB, 5 threads) | 2.56, 3.27 | 9.3, 8.6 | done; every query answered |
| head, `stage_memory: 700MB` (2 threads) | 2.58 | 16.8 | done |
| head, `stage_memory: 350MB` (1 thread) | 2.52 | 25.9 | done |

Supersede succeeded on head at the default share and at a quarter of it, so the default has a margin of more than 4. The thread cap costs time (about 45% on the parse stage at 5 threads, 3x at 1 thread). In every run, main and head alike, the compaction that follows the parse stage reports "could not compact the small files" with an out-of-memory error (main: parse_status at 2.7 GiB used; head: parse_status or imports at the share), a warning that leaves the files as they are: the 640 copies are 640 small files per table, which the lake would not have.

Measured 3, the shape of the public demo's incident (2026-12-07): `taskset -c 0-7` (8 CPUs), `systemd-run --user --scope -p MemoryMax=10G`, `GOMEMLIMIT=4GiB`, no `GOMAXPROCS`, `query_memory: 3GB`, `lake.parse.workers: 4`, `syntax_nodes` off. The lake: golang/go crawled and parsed once, the parse tables copied 640 times under new blob ids (27.4 GB), and path_changes grown to 1.1 GB in 5,501 files averaging 200 KB (the compaction rule takes a table of more than 64 files under 1 MiB each). `ahto serve`, then a sync after a Go parse version bump (it crawls, compacts, parses with Supersede), a query every two seconds. On main DuckDB reports 48 threads under that 8-CPU affinity (head: 8 for the gateway's engine, 5 for a stage engine, 2 for a query worker). Peak anonymous memory of the scope in GiB per phase, two runs each:

| Phase | main | head |
|---|---|---|
| before the sync | 0.54, 1.38 | 1.22, 1.22 |
| crawl, derive and compaction | 4.13, 3.79 | 2.26, 2.28 |
| parse with Supersede (22 to 24 s) | 2.65, 2.27 | 2.39, 2.45 |
| rest of the job | 2.43, 2.13 | 1.96, 2.27 |
| whole run | 4.13, 3.79 | 2.39, 2.45 |

Sync wall time 30 s on main, 27 s on head. Neither was OOM-killed. Both hit the same DuckDB error as the demo, "Out of Memory Error" while rewriting path_changes in the compaction that follows the crawl (main at 2.8 GiB of 2.7 GiB, head at the 1.3 GiB share), and both left the files as they were. Every query was answered on head; on main one run refused 14 queries (resource exhausted). The demo's 8.3 to 10 GB was not reproduced (main peaked at 4.1 GiB here, on a smaller path_changes), but the phase that the demo's OOM error came from is the one the thread cap cuts most (4.1 to 2.3 GiB), and parse with Supersede is unchanged. The compaction of a table this size fails with half of `query_memory` as it does with all of it: a follow-up.

Not proven: the 9.96 GB of the demo, and compaction or derive on a real large lake under half of `query_memory` (compaction fails at 3GB too on this one).

## The small stores keep DuckDB's defaults (2026-12-08, #1170)

Asked: after #1145 every lake engine takes its threads from `Limits.EngineThreads` and a memory limit from the budgets, but the task store, the run table and the debug store open through `adapters/duckdb.OpenStore` with `Threads: 0` and no memory limit. They keep DuckDB's defaults: a thread per host core and 80% of host memory.

Found in the code (2026-12-08): `OpenStore` has three callers, `task.Open`, `runs.Open` and `debug.Open` (opened in cli/settings.go and cli/task.go, plus the remote-ingest open). None of the three packages knows `lake`, and `lake` does not import the DuckDB adapter, so the rule is passed in rather than imported.

Decision: `Limits.StoreEngine` (src/lake/settings.go) is the one rule for a store. Memory is the query budget (`budgets`, so cut with the stage share) divided by `StoreDivisor` (8), at least 128 MiB. Threads are `EngineThreads` for that memory, at most `StoreMaxThreads` (4), so even `query_threads: 32` does not give a metadata store 32. A 10 GiB host with the default `query_memory` gives a store 436906KiB and 1 thread; a large host gives 4. The cli computes it once (`storeLimits`) and hands it to each store as `Settings.Limits` (`duckdb.StoreLimits`, not a YAML key); `OpenStore` applies it at open. A zero `StoreLimits` still leaves DuckDB's defaults, which is what tests and `query_memory` that is not a size get.

Built: `TestStoreEngine` (the rule), `TestOpenStoreLimits` (a store opened under 2 threads and 256MiB reports `current_setting('threads')` 2 and its memory limit). Follow-up #1173 (2026-12-08): `OpenStore` also logs one debug line per store, `store opened`, with `store`, `path`, and the `threads` and `memory_limit` DuckDB reports back from `current_setting`, through the package-wide zerolog logger. A log line, not a status field, because the stores have no status surface of their own and the query engine line is a log too. `TestOpenStoreLimits` reads the line back.

### Their I/O threads too (2026-12-25)

Diagram: none (one option of an opened file, no part changed)

Found: DuckDB 2.0 has `async_threads` beside `threads`: threads for I/O, four for each CPU, for every open database. `StoreLimits` capped `threads` only. On a Mac with 14 cores one open file had 56 of them. On a server with 48 cores a store with `threads` 2 had 192, and one test of the task store held 11,607 threads at once.

Decision: a store gets as many I/O threads as `threads` (`OpenStore`), so at most 4. A store without limits keeps DuckDB's defaults, and so do the lake's engines: they read many Parquet files, and nothing was measured there.

Measured on that Mac, a gateway with an empty data folder, three starts each: 307 to 308 threads before, 87 to 88 after. The memory does not change (326 to 359 MB before and after, more between two starts than between the versions). The task store with 4 threads, medians of 5 rounds with 150 writes: a write 5.6 ms with 56 I/O threads and 5.4 ms with 4, a list 3.4 and 3.6 ms, an export 0.83 and 0.85 ms.

Built: the option in `OpenStore`, the value in its `store opened` line, and `TestOpenStoreLimits` reads it back from DuckDB.

## Not done

- The full parse of the demo's repositories with the lighter parse, and its counts. Since
  2026-11-29 it runs inside serve's hourly sync (the 895d603 section above); until it is
  done the code views of the newest commits stay empty.
- The UI side of the demo bug report above: Query lens scoping, Overview people from
  ListAuthors with `since`, and the "merges left out" label.
- The UI's read-only mode, which hides settings and edit controls. That is ahto-ui's
  work.
- A memory limit per SQL query. DuckDB bounds memory for the whole engine
  (`lake.limits.query_memory`); since 2026-11-30 a public gateway also runs at most four
  client queries at once, each for at most 10s, with per-client rate limits on every
  surface ([RFC 0032](../rfc/0032-query-time-rate-limits-and-idempotency-keys.md)).
- The engine fixes for unknown authors (the 2026-11-27 section above): decoding non-UTF-8
  idents, `.mailmap`, and GitHub logins, then a re-crawl or backfill of all five
  repositories. Sent to the ahto session.

## Dev gateway memory on a laptop (2026-12-07)

Asked: `scripts/dev-all.sh` started the dev gateway with no limits on the default lake, which
holds very large repositories, and it reached 20 GB more than once on a Mac.

Found: the defaults are `query_memory` 50% of RAM for DuckDB, a Go soft limit of 75% of RAM
less that, and `search_memory` 1GiB (docs/configuration.md). They suit a server; on a big
Mac nothing stops the process. There is no development config file in the repository, and a
`--config` layer is only read when passed, so a file would not reach `ahto serve --env
development` by itself. Every setting has its own `AHTO_*` variable (`src/config/source.go`
`Env`), so no new mechanism is needed. `mise run dev` (`go run ... --env development serve`)
had the same gap; `mise run serve` is documented as "the settings as they are" and is left.

Decided: `scripts/lib/dev-limits.sh` exports `GOMEMLIMIT=2GiB`,
`AHTO_LAKE_LIMITS_QUERY_MEMORY=2GB` and `AHTO_LAKE_LIMITS_SEARCH_MEMORY=512MiB` unless the
caller set them, and prints one line saying so. `dev-all.sh` and `mise run dev` source it.
GOMEMLIMIT is needed as well: with it set, the gateway skips its own 75%-less-query_memory
calculation (cli/settings.go).

Built and proved: `scripts/dev-limits-test.sh` (`mise run dev:limits:test`) checks the
defaults reach a child process, the caller's values win, the message is one line, both
scripts source the helper, and `ahto config` reads both variables. Peak RSS (VmHWM) of the
gateway started by the real script on a 15 GB lake with the Linux kernel, on a 247 GB Linux
build host, under four code searches and two History-style listings: 1.94 GB with the limits
against 2.40 GB with the old script. The host's memory is large, so the old defaults did not
reach the Mac's 20 GB in this short workload; the limits are a ceiling, not a measured cure.
The Mac's growth was not reproduced.

## Local Docker gateway in an OOM restart loop, and MCP with sign-in on (2026-12-07)

Asked: get the MCP server of the local ahto (the `ahto` container on the Mac, Colima VM with
6 GiB and 4 CPUs, host network, `serve --listen 127.0.0.1:8088`, image `ahto:89a3d358`, 37
commits behind main) answering again, for a test of the `dogfood` p2p network.

Found, 2026-12-07 about 19:10 to 19:20 UTC:

- The restart loop itself (1,896 restarts, every 11 to 14 s, `OOMKilled=false`, exit 0) is
  recorded in "A restart loop of serve was invisible (#1148)". New here: the VM's kernel log
  named the cause, `global_oom`, `Killed process (ahto) anon-rss:5734676kB`. The container had no
  memory limit, so the gateway sized its shares from the VM's 6 GiB and reached 5.7 GiB of
  resident memory within about 12 seconds, 1 to 4 seconds after `gateway is listening`.
- Mitigation: the old container was renamed `ahto-oom-89a3d358` (kept) and the same image,
  volume, mounts and command were started with `--memory 4500m --memory-swap 4500m` and the
  limits of "Dev gateway memory on a laptop", except `GOMEMLIMIT=1536MiB` and
  `AHTO_LAKE_LIMITS_QUERY_MEMORY=1500MB` (that section has 2GB; `search_memory` is the same
  512MiB). Result: healthy after 20 seconds, 0 restarts in 5 minutes, resident memory 3.05 GiB at
  rest and 3.68 GiB at the peak, above the 3.5 GiB the three limits add up to, so some memory
  sits outside them. With 512 MiB the log repeats `the code and search indexes do not fit in
  search_memory` for four repositories.
- With `authority.member: true` every call needs a session, on loopback too: REST and MCP
  tool calls from inside the container at `127.0.0.1:8088` answered 401 `sign in first`
  (`tools/list` and `initialize` answer without one). docs/identity.md ("When it applies")
  says a loopback gateway without `allow_remote` never asks; docs/mcp.md ("When the gateway
  has sign-in on") says every call needs a session. The gateway does what mcp.md says.
- Observed on the older binary (v0.2.0-30-gd2ae2e34), fixed by #1150: `ahto setup --agent
  claude --mcp-url http://127.0.0.1:8088/mcp --helper-prefix "docker exec ahto" --agent-role
  owner` wrote the helper `docker exec
  ahto ahto mcp-headers`. Inside the container that command dials `protocol.listen`, which is
  the default 127.0.0.1:8080 because the port is given to `serve` as a flag, and fails with
  `the gateway at 127.0.0.1:8080 did not answer`. Claude Code still shows the server as
  connected, since `initialize` needs no session; every tool call would answer `sign in
  first`. With `--listen 127.0.0.1:8088` added to the helper it signs in and
  `source_list_repositories`, `GET /v1/p2p/networks/dogfood/members` and `.../self` answer.
- The same run wrote the entry to Claude Code's user scope; docs/mcp.md says a local-scope
  entry for the folder it ran in. The folder was not a git repository.
- p2p at the time: `dogfood` has 2 live members, `mac-docker` (this node) and a cluster node,
  which was connected inbound through the VM's port forward, so its address reads
  `/ip4/127.0.0.1/tcp/43670`. This node's own dial to a cluster node fails: the log holds only
  its pod address <pod address>:4100, which the Mac cannot reach. This node's `reachability`
  stays `unknown` and its routing table has 1 entry.

Decided: keep the limits on the local container as the mitigation, and register the server by
hand with the corrected helper (`claude mcp add-json -s user ahto` with `headersHelper`
`docker exec ahto ahto mcp-headers --listen 127.0.0.1:8088`).

Not done: no code change. The helper's `--listen` gap is fixed on main by #1150 (the helper now
finds the gateway's port). Open: the setup scope against the docs; docs/identity.md
against docs/mcp.md on loopback; a cluster node announcing an address peers outside its cluster
can dial; the local image is still 37 commits behind main; what holds the memory outside the
three limits.

## A restart loop of serve was invisible (2026-12-07, #1148)

Asked: the local Docker gateway was killed by memory every 11 to 14 s, 1,896 times over 15 hours, and nothing said so. `docker inspect` showed `OOMKilled=false`, exit 0 and health `starting`; `docker ps` showed "Up 6 seconds". An agent found it only because MCP did not answer (numbers on #1118). Wanted: the gateway says it loops (log, GetInfo, `/healthz?verbose`, `ahto serve --status`), a cgroup OOM is named, and the Docker docs show `--memory` and the limit settings.

Found: `serve` kept no record of its starts. The one cgroup reader is `src/internal/sysmem` (the memory.max walk behind `lake.HostMemory`, the Go heap limit, the parse worker count and `nodestats`); `src/internal/cgroup2` is a different job (ending sandbox groups) and reads no memory file. `/healthz` answered a fixed `{"status":"ok"}`. The VM had no container limit, so the kill was the machine's and left no counter in any cgroup. A container made anew at each restart also starts with `oom_kill 0`, so a counter read at start can miss a kill that happened in the last run's cgroup.

Decided: `src/restartlog` keeps one JSON file beside the lake (`serve-starts.json`): at most 16 start times since the last clean stop, a heartbeat (3 s) with the last cgroup `memory.current`, `memory.max` and `oom_kill`, written through a temporary file and a rename (`atomicfile`). A clean stop (the signal that ends `serve`, not a failure) empties it. A start that finds 3 or more starts within 10 minutes logs one ERR line; the cause is the cgroup `oom_kill` rise if there is one, else the last run seen at 90% or more of its limit (the case of a cgroup made anew), else on Linux that there is no container limit, with `--memory` and the three limit settings named. `sysmem` gained `OwnCgroup` (limit, `memory.current`, `oom_kill`) and the old limit reader is a view of it, so there is still one reader. `GetInfoResponse` gained `restarts_recent` (17) and `last_unclean_stop` (18).

Built: the package, the proto fields, `/healthz?verbose`, the `serve --status` lines, the docs (getting started, configuration, the compose file with `mem_limit`). Not done: the owner's local update script (item 4 of the issue), which writes only a log line when it rolls back.

### A client finds the gateway's port (2026-12-07, #1150)

Asked: a command run beside a gateway started with `serve --listen <other port>` (a `docker exec`, no `protocol.listen` in settings) dialed 127.0.0.1:8080 and failed, and `task` reported its store as locked first. Found: `gatewayListen` read only `--listen` and `protocol.listen`, and settings loading fills `protocol.listen` with the default, so a recorded address can only win over the default value. Decided: the restart record also keeps the listen address of the running gateway (cleared by a clean stop); the order is flag, a `protocol.listen` that is not the default, the recorded address, the default. A dial failure says in one line that `--listen` or `AHTO_PROTOCOL_LISTEN` names another address (one helper, `dialFailed`, for the three places that said "did not answer"). A killed gateway leaves its address; a client then gets that one-line failure.

### Every way the gateway ends leaves one log line (2026-12-09, #1334)

Asked: the owner's local Docker gateway ended at 01:35:52 UTC with, as reported, exit 0 and no
clean stop; its log ended at 01:35:46 with no shutdown line. Found (read-only, `docker inspect`
and `docker logs`, 2026-12-09): the image runs `ahto serve` as PID 1 (`ENTRYPOINT ["ahto"]`, no
init), restart policy `unless-stopped`, memory limit 4.5 GiB, a healthcheck that only reports
(it never kills). The restart count is 1; the exit code of that run was overwritten by the
restart, so the "exit 0" cannot be checked now. The next start logged only "the last run ended
with no clean stop" with no cause: the cause text existed only for a loop of 3 restarts. The code
has no exit-0 path in the gateway besides a return from `serve` after a signal (which records
a clean stop); `os.Exit(0)` is the idle query worker, a child started with the single argument
`WorkerArg`, with `Pdeathsig` so the kernel kills it with the parent, never
the other way. The cause of this one end is not proven: the log gives no OOM counter, no
signal, no panic. Decided: log the end instead of guessing. `cli.SignalContext` logs the signal
that stops the process and keeps it as the context cause; `cli.Ended` logs one line with the exit
code and signal for `serve` (and a locked lake or an error); a panic of the main goroutine logs
with its stack and exits 2; `serve` that returns with no error and no signal is logged at WRN
and left unclean in the restart record; a failure to write the clean stop is logged;
`restartlog.Report.Cause` is now logged at every unclean start, not only in a loop, and says
when the cgroup did not do it. Built: `cli/ended.go`, `entrypoint/main.go`, `cli/settings.go`,
`src/restartlog`; tests for the signal path (`TestSignalEndsWithCause`), the end lines, the
cause without OOM and `TestGatewayIsNeverTheWorker`. A SIGKILL or a Go fatal runtime error
cannot be logged by the process; the cause line at the next start names that case.

## A member in Kubernetes known only by its pod address (2026-12-07, #1131)

Asked: issue #1131. Found on a two-member network (a Docker node on a laptop and a pod): the
laptop's log said `member not reached` on every start with a raw list of dials, among them its
own `127.0.0.1:4100` (`dial to self attempted`) and the pod's private address (timeout). The link
existed only because the pod dialed in. `self` reported `reachability: unknown`. The pod
advertised its pod address and loopback; the laptop stored both.

Found in code (src/p2p): `announce` already replaced the advertised list through libp2p's
`AddrsFactory`, and the chart already took `config.p2p.announce`; nothing filtered what a peer told
us. libp2p's `manet` helpers had loopback, IPv6 link-local and unspecified checks; IPv4 link-local
was the only gap (one `netip` check next to them). No second address-filtering implementation was
found in the repo.

Decided: one filter (`localOnly` in addrs.go over `manet`) used three ways.
1. The connection gater refuses to dial a loopback or link-local address, or one of the node's own
   addresses, unless the node has no other address of its own (a loopback-only node, a client), so
   existing single-host setups and tests keep working. The peerstore is pruned of such addresses
   before a member dial, and loading or saving `<id>.addrs` drops them.
2. A node without `announce` advertises its addresses minus loopback and link-local when it has
   others; with `announce` it advertises those only (already so; now tested). The chart gained
   `p2p.announceHost`, `p2p.announcePort` and `p2p.announce`, which it writes into the config.
3. `GetSelf.private_only` and `ListMembers.no_dialable_address` (new proto fields), a note in
   `ahto p2p status`, and one `no dialable address known` reason in the `member not reached` log.

Not decided here: relay (`/p2p-circuit`) as a fallback, and reading the Service address from the
cluster; neither is built. Built and proven: unit tests for the filter, the self-dial refusal and the
announce test in src/p2p/addrs_test.go, a two-node run on a Linux host, `helm lint` and
`helm template` for the new values (`ci/p2p-announce-values.yaml`).

## The public demo killed for memory about 3 minutes after every start (2026-12-08, #1174)

Asked: stop the public demo from being OOM-killed about 3 minutes after each start.

Found (issue #1174 measurement, 2026-12-08): the unit (10 G limit) was killed about every
3 minutes. Anonymous memory was 4.2 to 5.4 GiB during the startup warm and 7.5 GiB just
before the kill. The gateway reached 6.5 to 7.6 GB resident (about 3.2 GB file-backed
mappings, 3.4 to 4.3 GB anonymous), and in one cycle a `git` child reached 5.4 GB.
`indexHeads` (author warm-up over the git history, head file index, `IndexHeadUses`) runs
from "heads ready" and was not behind the heavy slot, so it overlapped the security warm and
the "search indexes last" loop, which are.

Reproduction on a Linux host, a copy of a lake of 7 repositories (golang/go,
kubernetes/kubernetes, nodejs/node, tokio, and small ones; no kernel or rust repository was
on the host, and nothing was cloned), the gateway in a 10 G scope with GOMEMLIMIT 4GiB,
query_memory 3GB, `--pprof-listen`, sampled every second:

- The scope peaked at 5.1 GiB anonymous and 5.3 GiB resident. It did not reach the demo's
  7.5 GiB, so the kill itself was not reproduced; the larger repositories are what the demo
  adds.
- At the peak the Go heap in use was 1.3 GB (`buildCodeIndex`, `buildSymbols`, string
  clones). About 3.5 GB of the resident size was outside the Go heap: DuckDB memory under
  query_memory, which GOMEMLIMIT does not count. It stayed at about 4.4 GiB after the warm,
  so most of the footprint is the engine and the held indexes, not a transient.
- The overlap is real: the head uses join, the head file index and the author walk ran while
  the security warm and the index builds held the slot.

Decided: the smallest change that reuses what exists. The author warm-up (per repository,
`Server.heavily`) and `IndexHeadUses` now take the heavy slot (`acquireHeavy`), so only one
memory-heavy startup step runs at a time. The head file index stays outside the slot, since
a read waits on it, and `state.indexed` now closes when the head files are built, not after
the author warm-up, so a read never waits for the slot. Test:
`TestIndexHeadsWaitsForHeavySlot` (fails before, passes after).

Measured on the same lake, before and after: see the PR. The change lowers the peak but does
not remove the baseline of DuckDB and the held indexes; on a host with the kernel and rust
repositories lower `lake.limits.query_memory` and GOMEMLIMIT (below the 10 G unit limit
by the sum of DuckDB, the Go heap, the mapped files and one git child).

Not proven: the kill on the demo's own repositories after this change.

### Follow-up: a build that ends at its limit waited for git (2026-12-08, #1174)

Asked: lower the startup memory peak of the gateway in code (the demo's memory settings are
tracked in #1176). Leads: the `too_big` guard in `buildCodeIndex`, the git
children of the warm loop, and anything that holds a repository at once.

Found, on a Linux host with a copy of the 7-repository lake (golang/go, kubernetes,
nodejs/node, tokio, small ones; sync and the advisory feed off, nothing cloned),
`GOMEMLIMIT=4GiB`, query 2GB, search 512MiB, `--pprof-listen`:

- The code index of nodejs/node ends `too_big` (text over search_memory). The callback of
  `Stream.Each` returns `errIndexTooBig`; `Stream.round` then called `Close`, which closes
  git's stdin and waits for git to exit. `git cat-file --batch-command --buffer` was blocked
  writing to a stdout nobody read, so `Close` waited until the runner's timeout (1 h by
  default), or until the process was stopped. Main took 88 s to 267 s per too-big repository
  (goroutine dump: `Stream.Close` in `cmd.Wait`; the child sat at 1 GB), all of it inside the
  heavy slot, with the child's mapped pack and the build's text held. On the demo the kernel
  and rust repositories end the same way, and a stuck child of the kernel repository is the 5.4 GB
  `git` process of the issue.
- With the stream stopped on error the same index ends in 2 s and the whole warm (security,
  code and search indexes of 7 repositories) is done about 40 s after start. Main was still
  in the node index after 5 minutes.
- Peak resident size on this lake did not change much, because its repositories are small
  next to the kernel: gateway plus git children 4.08 GB (main) and 3.94 GB (branch), of which
  the gateway was 3.09 and 3.03 GB (2.97 and 2.91 GB anonymous). At the peak the Go heap in use
  was 0.3 to 0.5 GB (`IndexHeadUses`, string clones, `slices.Clone` of the text after a build,
  protobuf descriptors); the rest is DuckDB under query_memory and the ~8 idle cat-file
  processes (one per repository, 5 to 340 MB each, about 1 GB together). What the change
  removes is the time at the peak: a stuck child and a held slot for minutes per big
  repository, which is what the demo's kill (every ~3 minutes) matches.
- Lead 1 (`buildCodeIndex` allocates `min(sum, limit)` first): the sum counts binary blobs
  too, so it cannot say a head is too big before the bodies are read, and the limit check
  already runs before each append, so the text never passes the limit. The up-front array is
  not resident until written. Left as it is; the real waste was the wait after the guard.
- Lead 3: nothing else of the warm path holds a repository whole; the entry list and blooms
  are small next to the text.

Decided and built: `Stream.round` stops git (cancels its context) before it closes the
stream on a read error. `OpenStream` bounds the packs a stream keeps mapped
(`core.packedGitLimit=256m`, `core.packedGitWindowSize=32m`; on kubernetes and node
`cat-file --batch` over the head's blobs went from 228 to 144 MB and 317 to 199 MB resident,
same time). Tests: `TestStreamEachErrorStopsGit` (git) and `TestCodeIndexTooBigStopsAtLimit`
(source), both fail on main (20 s) and pass. `BenchmarkCodeIndex/Build`, main against branch,
3 runs each twice: 6.3 to 8.6 ms against 6.5 to 8.3 ms, no difference.

Duplicates seen: none new (one git runner; one slot helper, `withHeavy`, after #1178). The
idle cat-file processes (one per repository, kept after the warm) are a candidate: closing
a stream idle for a minute would free about 1 GB here and more with the kernel.

Not proven: the demo's kill with the kernel and rust repositories.

### Follow-up: idle cat-file streams are closed after a minute (2026-12-08, #1182)

Asked: a gateway keeps one `git cat-file --batch-command` per repository after use; on a
7-repository lake 8 idle ones held about 1 GB (measured 2026-12-08 during #1174). Close a
stream idle for about a minute, reopen it on the next use.

Found: only `blobs` in `src/source/raw.go` keeps streams (one `heldStream` per repository,
used by /raw and by search for snippets); every other `OpenStream` caller closes its stream
when its call ends. The stream's own timer (`Stream.idle`) stops git after the runner's
timeout but leaves the held entry, so the next read fails and then reopens; it did not free
memory early.

Decided and built: `heldStream` gets a timer (`heldIdle`, one minute, a package variable
so a test can shorten it, not a setting). A read ends with `touch`, which stamps the time
and re-arms the timer. `expire` takes the same lock a read holds for its whole round, so a
stream in use is never closed; it closes the stream only if the last read is older than
`heldIdle`, else waits out the rest. The next `read` sees no stream and opens one.
`blobs.reset` stops the timers. No second pool: `blobs` and `git.Stream` are the existing
ones. Test: `TestHeldStreamClosesIdleAndReopens` (8 goroutines x 20 reads, then idle
close, then reopen with a new stream), run with `-race`.

Measured on a scratch gateway (own data dir, GOMEMLIMIT 4GiB, query 2GB, search 512MiB)
over a lake of five repositories already on the host (ahto, captain-claw, go-ethereum, go,
php-src; 8.6 GB lake), cat-file children of the gateway sampled every 15 s:

| | t=16 s | t=32 s | 2 min | 6 min |
|---|---|---|---|---|
| #1180 (base): processes, RSS | 4, 247 MB | 5, 473 MB | 5, 473 MB | 5, 473 MB |
| with idle close: processes, RSS | 3, 189 MB | 5, 473 MB | 0, 0 MB | 0, 0 MB |

The streams opened during the warm are all gone about 90 s after the warm's last read; the
base holds its 473 MB for as long as the gateway runs. Gateway RSS beside them was not
changed by this (the warm's own working set, 1.3 to 2.4 GB in both runs, moves with GC).
Speed, 2026-12-08, back to back against main (74eb78f7), three interleaved runs, medians, on a
shared host: `BenchmarkGetFile*` between -3.5% and +2.3%, `BenchmarkSearch*` between -0.6% and
+2.7%, `BenchmarkMCPCall` between -1.6% and +3.1%. No variant is slower beyond noise.

Not proven: the demo's own lake (kernel, rust) with the kernel's 340 MB stream; a read
that lands exactly as the timer fires only waits for the lock and reopens (covered by the
race test, not by a live gateway).

## Spill on a tmpfs (2026-12-08, #1209)

Asked: stop the public demo from being OOM-killed at its 10 GiB cgroup limit, whose kill was
measured to hold 3.8 to 4.6 GiB of shmem.

Found (measurement of 2026-12-08): at each kill the cgroup held 3.8 to 4.6 GiB of shmem, and
it was DuckDB's spill files, `duckdb_temp_*_storage_*.tmp`, which grew to 1.7 GiB within 30
seconds of the start. The service runs with systemd `PrivateTmp=yes`, so `/tmp` is a tmpfs,
and `openViews` made its spill folder with `os.MkdirTemp("", "ahto-spill-")` when no folder was
given. On a tmpfs with no swap, spill is memory charged to the cgroup: it does the opposite
of spilling.

Decided: the smallest change that reuses what exists. An engine with no spill folder given
spills into `spill-<pid>-XXXX` under the lake's `tmp/` (`lake.TmpDir`, the folder recovery
already empties on a write open), else under the system temporary folder as before. A
spill folder given (the storage stage's) still wins. The pid is in the name because a crawl
and the gateway can share a lake: a start removes the folders of a pid that is gone, or of
its own pid from before it started, and never another running process's. On Linux one
warning is logged when the spill folder is on a tmpfs (statfs type `TMPFS_MAGIC`).

Built: `query.spillFolder`, `cleanStaleSpill`, `warnTmpfs`; tests `TestSpillDefaultsToLakeTmp`,
`TestSpillExplicitFolderWins`, `TestCleanStaleSpillRemovesOnlyItsOwn`. `max_temp_directory_size`
was not set then: `lake.Limits` had no field that fit. Set on 2026-12-09 (#1335): `lake.limits.spill_max`,
default the lesser of 4GB and a quarter of the free disk, for every engine with a spill folder
(`query.spillCap`, called in `openViews`); a cap hit is Out of Memory and the compaction range cut
(ADR 0067) retries it smaller.

Found on the first demo try (2026-12-08): lake recovery empties `tmp/` on every write open, so
the gateway's own write open deleted its live spill and every search index build failed with
"Cannot open file ... duckdb_temp_*.tmp: No such file or directory". Recovery now keeps the
`spill-<pid>-*` folders of a pid that runs (`lake.SpillOwner`, `lake.PidAlive`, the one liveness
check for both callers); a dead pid's folder still goes. Tests: `TestWriteOpenKeepsLiveSpillFolders`,
`TestSpillSurvivesWriteOpen`.

Not proven: the demo's memory after this change (its spill now uses the disk of the lake).

## Startup memory under 4 GiB: git fetches (2026-12-08, #1209)

Asked: the eight demo repositories start and run under 4 GiB, proven by a test. The big
repositories stay (owner constraint, 2026-12-08).

Found: the profile of 2026-12-08 saw 8 to 9 `git fetch` children together at every start,
1.3 to 1.7 GB resident, and about 4.5 GB of the gateway's anonymous memory outside the Go
heap. In the code, the syncer runs its jobs one at a time (one consumer of `Syncer.queue`),
`ahto crawl` crawls its inputs one after the other, and the only callers of `git.Runner.Fetch`
are the crawl and an agent dispatch. So the code does not explain eight fetches at once; the
sampler may have counted fetches of several processes (a crawl next to the gateway) or of a
different start. Not found, so not claimed. The spill item of the issue was already done by
#1211 (lake `tmp/`, above).

Decided: bound the children where they are made, so no caller can exceed it: one process-wide
gate in `src/git` (`fetchgate.go`) that every `Runner.Fetch` takes a slot of, size
`lake.git.max_fetches`, default 2 (`git.DefaultMaxFetches`). No second limiter was added in the
syncer: it is already serial. The 4.5 GB outside the Go heap (DuckDB and its stage engines) is
bounded by `query_memory` and `search_memory`, which the demo already sets; nothing new there.

Built: `git.gate`, `fetchGate`, `Settings.MaxFetches`; tests `TestFetchRunsAtMostMaxFetchesAtOnce`
(eight fetches with a counting fake git: peak 2 by default, 1 and 3 when set) and
`TestFetchWaitEndsWithContext`.

Not proven: the 4 GiB total for all eight repositories. It needs the demo's lake (tens of GB,
kernel, rust, node) and a Linux cgroup, so it cannot run in CI; the test above proves only the
fetch bound. A measured run on a copy of the demo lake with the gate is the next step.

## Index rebuild loop and "Too many open files" (2026-12-08, #1225, #1226)

Asked: in one demo hour (11:29 to 12:33 UTC, build 5e2112e5, `search_memory` 1 GiB) the
gateway logged 133 times that an index "was evicted and is built again", and one webhook
`git fetch` failed with "Too many open files" while the service limit is 524288.

Found, #1225: a build that needed room evicted the oldest indexes of other repositories
(`indexReserver`). The evicted index was built again on its next request, and its build
evicted the one that had just been built. With two or more indexes that do not fit together
(nodejs/node's search index is about 1.0 GiB) each request rebuilt one: a loop. A test with
two 600-byte indexes in 1000 bytes built 20 times in ten rounds before the change.

Decided, #1225: an index the cache let go once is built again at most once and never evicts
another index. It fits in the room that is free, else it is stored as too_big (the existing
marker, so search falls back to git grep) and the log line says once which one. The newest
built index stays. `search_memory` is not raised here: a lake that needs more still needs the
setting, and the log line says so. Built: the `rebuild` argument of `Server.index` and
`indexReserver`; test `TestIndexesThatDoNotFitAreNotBuiltInALoop` (3 builds, was 20).

Found, #1226: the process that ran out of files was the git child, not the gateway. Go raises
the soft open-files limit of its own process to the hard limit at start, and gives each child
the soft limit it found. systemd's default is soft 1024, hard 524288: 524288 is what the
service shows and the gateway really has, git gets 1024. A fetch into a mirror with many
packs (`--no-auto-gc`, one pack per webhook fetch) opens more than that. The gateway held 16
files a minute later because the failed child was gone. Source: Go's `syscall/rlimit.go`
(`origRlimitNofile`, cleared by `syscall.Setrlimit`). A fetch in a test does not leak
descriptors in the gateway (counted before and after five fetches).

Decided, #1226: `git.NewRunner` calls `raiseOpenFiles` once, which sets the soft limit to
min(hard, 65536) itself, so Go stops lowering it for children. No EMFILE retry: a retry
under the same limit would fail the same way. Built: `src/git/nofile_unix.go`; tests
`TestChildOpenFilesLimit` (a child started under a soft limit of 256 sees at least 4096; 256
before), `TestFetchLeavesNoDescriptors`.

Not proven: that the demo's failed fetch was this limit (the demo's soft limit and pack count
at 12:19 were not recorded), and one demo hour with at most one build per index.

## The deploy's ready wait covers the gateway's start wait (2026-12-08, #1274)

Asked: the demo deploys of 2026-12-08 reported "not ready" after 60 s while the gateway came up a
minute later; the wait should cover the gateway's own start wait with a margin.

Found: the gateway keeps its port closed until the heads of every repository are loaded, for at
most `ahto serve --warm-wait`, default 2 min (`cli/settings.go`, ADR 0060). It is a flag and
`AHTO_WARM_WAIT`, not a setting: `ahto config` does not print it, so the script cannot read it.
`ahto serve -b` already waits that plus 30 s (`cli/serve_background.go`).

Decided: `scripts/wait-ready.sh` names the start wait once (`WARM_WAIT=120`, comment pointing at
the Go flag) and the margin (`MARGIN=30`, the same 30 s as `serve -b`); the default
`READY_TIMEOUT` is their sum, 150 s, and `READY_TIMEOUT` still overrides. The message still says
how long the start took. If the flag later becomes a setting in `ahto config`, read it there.

Built: `wait-ready.sh`, the `deploy.sh` header (60 s became 150 s), and `wait-ready-test.sh`,
which now fails when `WARM_WAIT`, the sum or the Go default drift apart. Not deployed; not proven
live.

### Demo deploys of main on 2026-12-08 (#1274)

Four deploys, in the format of the 2026-12-07 afternoon table. For each: the UI was built from a clean `git archive` of the commit, `/readyz` answered 200 after the gateway's start wait, the demo and ahto.dev answered 200, and the public-safety check was clean. `scripts/deploy.sh` waited 60 s for `/readyz` and reported not ready every time, while the gateway came up later; this is the issue the section above fixes.

| Commit | Time (UTC) | Note |
|---|---|---|
| bb784e30 | 2026-12-08 | deploy, as above |
| 3c1c4919 | 2026-12-08 | deploy, as above |
| 080e9374 | 2026-12-08 | deploy, as above |
| 2cbfdcae | 20:00 | v0.2.1, deploy as above |

The times of the first three were not given for this record.

## Symbols compaction out of memory on a local gateway (2026-12-09, #1330)

Asked: on the owner's local Docker gateway (container 4500m, `query_memory` 1500 MB, image at
main 71e15796) every crawl logged `could not compact the small files: query: rewriting symbols:
Out of Memory Error ... (715.2 MiB/715.2 MiB used)` from about 01:34Z on 2026-12-09, once a
minute, so the small files were never compacted and piled up.

Found (the container's logs and `docker inspect`, read only):

- 715.2 MiB is the stage share: the maintenance engine opens with `stage_memory`, which is half
  of `query_memory` (1500 MB / 2 = 732421 KiB), with threads cut to 2 by that memory. Its spill
  folder was on, in the run's directory; the COPY to parquet and the sort still pin blocks that
  cannot spill, so a range that is too big fails despite spill.
- #1165 (RFC 0004, "Compaction sorts a big table in ranges") sizes the ranges from the table's
  compressed bytes per row times `SortBytesPerRow` (10). Symbols compress much better than
  path_changes (dictionary strings, delta integers), so the estimate said "fits in one sort"
  and the one sort did not.
- A failing compaction was tried again on every crawl, one rewrite and one log line each.

Decided and built (PR #1333): a range whose COPY runs out of memory is cut in two at the
middle of a sample of its own values and each half is sorted alone, up to 10 cuts deep, in the
one `exportSorted` that compaction, gc, repair and the rebuilds share; no limit raised. A failed
`CompactSmall` backs off per lake (1 minute, doubling to 1 hour); a panic in it is logged with
its stack and `Compact` closes its engine and aborts its run first.

Proven: a unit test with a forced small cap (300,000 symbols under 80 MB query memory, the
range estimate off) fails with the issue's error without the cut and passes with it; the
compacted rows equal the old files' (count, sum and xor of the row hashes) and are in key
order. A second test shows one failure line in five crawls.
Proof (2026-12-09, the owner's local gateway on ahto:737592c4): 16 minutes after the update
the log held 0 "could not compact the small files" warnings and the container had 0 restarts.
At 02:51:50Z it logged "compacted the small files" for parse_status 250 to 1 files, symbols 708
to 15, imports 249 to 1 and calls 712 to 19. No line recorded a range cut then, so whether the
split ran or the ranges fit is unknown; #1345 adds one info line per cut ("a range ran out of
memory and is cut in two", with table, depth and a short hash of the cut value). No peak memory
was measured. The gateway's exit 0 at 01:35:52Z is not explained (#1334).

## The 4 GiB proof redesign (2026-12-09, issue #1209)

Plan only. Nothing was run on the build server for this section. The script discussed is
`scripts/demo-memory-proof.sh` on the branch `test/demo-4gib-proof` (commit 1301bd09, not on main);
this section describes the change it needs and does not make it. Read-only on the Mac:
`gh api repos/<o>/<r> --jq .size` for the eight repositories.

### Asked

The 2026-12-09 comment on #1209: the first full run stopped on the disk guard with no memory
numbers. Before any rerun: a size estimate per repository measured first, a disk budget the
script enforces itself with a free-space floor, a smaller set if that is what can be proven,
and a disk watch with a passed estimate treated as a stop signal. The constraint of
2026-12-08 stays: the big repositories stay on the demo; only the kstevica repositories may
leave its list. The proof is on a copy, never on the demo.

### Found: the run that happened (2026-12-08 22:26 to 2026-12-09 00:30 UTC)

Objects are commits + trees + blobs from the comment on #1209. GitHub size is
`gh api .size` today (the packed repository, in MB).

| Repository | Commits | Trees | Blobs | Objects | Share | Objects per commit | GitHub size (MB) | Objects per MB |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| torvalds/linux | 1,509,919 | 7,286,173 | 3,246,890 | 12,042,982 | 65.1% | 8.0 | 6,337 | 1,900 |
| rust-lang/rust | 351,292 | 2,038,742 | 1,218,942 | 3,608,976 | 19.5% | 10.3 | 1,055 | 3,422 |
| php/php-src | 151,749 | 498,497 | 428,375 | 1,078,621 | 5.8% | 7.1 | 682 | 1,583 |
| nodejs/node | 50,009 | 261,798 | 545,672 | 857,479 | 4.6% | 17.1 | 1,670 | 514 |
| golang/go | 69,471 | 380,531 | 253,968 | 703,970 | 3.8% | 10.1 | 473 | 1,487 |
| ethereum/go-ethereum | 17,579 | 60,772 | 60,158 | 138,509 | 0.7% | 7.9 | 237 | 584 |
| kstevica/captain-claw | 3,297 | 19,456 | 23,913 | 46,666 | 0.3% | 14.2 | 344 | 136 |
| inorbithr/ahto | 1,168 | 10,348 | 10,381 | 21,897 | 0.1% | 18.7 | 21 | 1,065 |
| eight | 2,154,484 | 10,558,117 | 5,786,499 | 18,499,100 | 100% | 8.6 | | |

Crawl and publish of the eight took about 50 min. The parse then needed a slice of 43,470
files and 2.9 GB, ahto's own free-disk guard refused it, and the run folder was about 204 GB
(host at 99%) against the script's estimate of 25 GB.

**Bytes per million objects, from what is already measured.**

| Measure | Date | Lake or folder | Objects | GB per million objects |
|---|---|---|---:|---:|
| Linux, crawl only, no parse | 2026-11-24 | 33 GB | 12.04 M | 2.7 |
| php-src and node, crawl only (lake 50.2 to 57.2 GB) | 2026-11 | 7.0 GB | 1.94 M | 3.6 |
| five repositories (ahto, captain-claw, go-ethereum, go, php-src), lake on the host | 2026-12-08 | 8.6 GB | 1.99 M | 4.3 |
| the failed run, all eight, parse in flight | 2026-12-09 | about 204 GB | 18.50 M | 11.0 |

The spread is 4 x, and it is the parse: the demo lake of 2026-12-07 was 190 GB of which
`syntax_nodes` 109 GB. The earlier estimate counted pack sizes. Pack size is also a poor guide to
objects: objects per GitHub MB run from 136 (captain-claw, binaries) to 3,422 (rust), 25 x.
Objects per commit run from 7.1 to 18.7, 2.6 x, which is the best predictor that needs no
download. The rate that fits one repository is not a rate for all.

### Decided: the estimate method (measured first, then a bound)

1. **Per repository, before any download.** Commit count from the GitHub API (one call,
   `per_page=1` and the last page in the `Link` header). Objects between 7 x and 19 x the commits
   (the band of the table above). Lake bytes between objects x 2.7 GB per million (crawl only) and
   objects x 11 GB per million (parse in flight); the budget is checked against the high end.
2. **A small crawl that measures the rate on this host with the shipped code** (described, not run):
   crawl `inorbithr/ahto`, `kstevica/captain-claw` and `ethereum/go-ethereum` (207,072 objects,
   expected 0.6 to 2.3 GB, a few minutes, under 3 GB of disk, one at a time into one scratch lake).
   After each repository record the objects (from the crawl's `list` line) and `du -sb` of the
   lake, then the same after the parse. Output: bytes per million objects for crawl, and for crawl
   plus parse, as measured today. The script's default rate becomes the larger of the two.
3. **A check after the first repository of the real run.** The measured rate times the objects
   of the remaining repositories must still fit the budget; if not, stop (see the budget).

Projection with the four rates, for the whole eight and for the set below:

| | 2.7 | 3.6 | 4.3 | 11.0 GB per million |
|---|---:|---:|---:|---:|
| all eight (18.50 M) | 51 GB | 67 GB | 80 GB | 204 GB |
| linux alone (12.04 M) | 33 GB | 43 GB | 52 GB | 133 GB |
| the five-repository set S1 (1.99 M) | 5.5 GB | 7.2 GB | 8.6 GB | 21.9 GB |
| the probe set S0 (0.21 M) | 0.6 GB | 0.8 GB | 0.9 GB | 2.3 GB |

### Decided: the script's disk budget and floor (the exact change to `scripts/demo-memory-proof.sh`)

The script already has `SPILL_MAX_GB` (the spill folder under 4 GB), `WORK` (its scratch folder,
removed at the end) and a `cleanup` trap. It has nothing on the size of the lake or the free space
of the host. The change, all in that one script:

- **New settings**: `BUDGET_GB` (default 25), `FLOOR_GB` (default 100), `WATCH` (seconds between
  checks, default 10), `DEADLINE_MIN` (default 120), `SET` (`s1` default, `eight` the old list),
  `PROBE` (default 0).
- **A function `disk_check`**: `used=$(du -sb "$WORK" | cut -f1)` over `BUDGET_GB << 30`, or
  `free=$(df -B1 --output=avail "$WORK" | tail -1)` under `FLOOR_GB << 30`, prints both figures and
  fails. It is called by a background watcher started before step 1 (every `WATCH` seconds, kills
  the script with TERM so the `cleanup` trap runs; its pid is killed in `cleanup`), by `sample`
  in the serve phase, and before each repository of the crawl. A deadline check against
  `DEADLINE_MIN` sits in the same loops.
- **A pre-flight**: refuse to start unless the volume's free space is at least `FLOOR_GB +
  BUDGET_GB`; `WORK` defaults to the volume with the most free space the operator names
  (on a Linux test host, a scratch disk with 395 GB free on 2026-12-08), not the home folder on `/`.
- **The crawl in a loop**, one `crawl` call per repository, smallest first, instead of one call
  with all of them. Before each: the estimate of the method above (high end) must fit in
  `BUDGET_GB` minus what is used; after each: print objects and lake bytes. `used` over 1.5 x the
  high-end estimate of the repository just built is the stop signal "estimate passed".
- **`SET=eight` is refused unless `BUDGET_GB` is set on the command line**, so the default cannot
  be the 204 GB run again.
- **`PROBE=1`**: crawl and parse only S0, print the table of objects, lake bytes and bytes per
  million objects, exit 0 without a gateway. That is the small crawl of the method.
- Unchanged: the 4 GiB scope with `MemorySwapMax=0`, `/readyz`, the warm wait, the 20 minutes of
  reads, the pass by anon, `SPILL_MAX_GB`. The spill is inside `WORK`, so it is already in
  `BUDGET_GB`. ahto's own free-disk guard stays the second line.

### Decided: a smaller set that can prove 4 GiB inside the budget

**S1 = golang/go, php/php-src, ethereum/go-ethereum, kstevica/captain-claw, inorbithr/ahto**
(1,989,663 objects, 10.8% of the eight). Reasoning:

- It is the lake that already exists as a measurement (8.6 GB, 4.3 GB per million objects), so the
  expected disk is known from a lake, not from a guess; the ceiling at the worst rate seen (11 GB
  per million) is 21.9 GB, under a 25 GB budget. The eight at the same worst rate is 204 GB, which
  is what happened.
- It keeps golang/go and php-src, big repositories of the demo's list (the constraint is that
  big repositories stay on the demo; the proof copy may still be smaller, and says so), and the two
  small ones the demo has. kstevica/captain-claw is 0.3% of the objects, so the owner's option of
  taking it off the list does not change the proof.
- It leaves out linux (65%), rust (19.5%) and node (4.6% of objects, 1.7 GB pack): 89% of the
  objects and almost all of the parse disk.
- Time: the crawl of the eight took 50 min, dominated by linux; S1 is about a tenth of that plus
  the parse, so the plan's wall budget is 2 h (crawl and parse about 45 min, an assumption, warm about 7 min as
  at #1180, 20 min of reads, margin). Memory: the crawl outside the limit peaked at 3.0 GB
  (php-src) and 3.2 GB (node) in the first crawls; the serve phase is in the 4 GiB scope.

**What S1 proves and what it does not.** A pass says: for 2.0 M objects, the largest being a 0.70 M
object Go repository and a 1.08 M object C repository, the gateway at shipped defaults stays under
4 GiB anon with no kill. It does not prove the eight: the demo's own peak (anon 7.4 GiB on 2026-12-08)
was with the full list, and a 2-repository dry run (peak anon 830 MiB) is the only
measured point below S1 today. So the report of an S1 run must say "S1", never "the eight".

**The ladder to the eight.** Three measured points of peak anon against objects (the dry run, S0 if
the probe parses it, S1) give a slope; a projection to 18.5 M objects is then written as a
projection. The eight is run only after that, under its own approved ask, with a budget from the
measured rate: at 4.3 GB per million, 80 GB, ask for 100 GB with the floor above; the
high end of 204 GB is the figure to refuse, not to request. If the owner wants the kernel
alone, 33 to 52 GB.

### Not proven

The rates of this host with the shipped code (step 2 of the method is the first thing to run).
The five-repository lake of 2026-12-08 may no longer be on that host and may or may not include
the parse of every file; if it is gone, S1 is crawled, about 5 to 9 GB by the table. The size of the
host's other tenants on the scratch disk.

### Follow-ups

- The script change above, on `test/demo-4gib-proof`, is a code PR after this plan is approved.
- A new approved ask for the probe (S0, under 3 GB, minutes) and then S1 (25 GB budget, 2 h).
- Owner's decision, 2026-12-09: do not run; the dry run is enough for now. This redesign stays a plan until a new ask.

## The image ran `ahto serve` as PID 1 with no init (#1338, 2026-12-09)

Found: while investigating the local gateway's exit 0 at 01:35:52Z (#1334), `docker inspect`
of the owner's local gateway container (2026-12-09, read only) showed `ahto serve` running as
PID 1 with no init. Source: the `ENTRYPOINT ["ahto"]` line of deploy/docker/Dockerfile before
#1340.

What PID 1 without an init means:

- Signals: the kernel does not apply default signal actions to PID 1. A signal that has no
  handler in the process is ignored, so only the signals Go installs a handler for take effect.
- Zombies: PID 1 adopts every orphaned process. Without an init that waits on them, the
  zombie children of the query workers, the sandbox helpers and git are never reaped. They
  stay in the process table until the container restarts.

Decided and built (PR #1340, closes #1338): tini is PID 1 (`ENTRYPOINT ["/sbin/tini", "--",
"ahto"]`, pinned Alpine package), in the ahto image and the query-service image. It forwards
SIGTERM and SIGINT to ahto, reaps orphans, and passes ahto's exit code through. This covers
docker run, compose and helm, not only `docker run --init`.

Relation to the exit 0 at 01:35:52Z (#1334): no link was found. The #1334 investigation ruled
out the worker child and found no exit-0 path in ahto. Tini makes PID 1 behaviour standard,
but it is not shown to be the cause of that exit, and this change is not claimed to fix it.
That exit stays unexplained and is tracked in #1334.

Proof after the merge (2026-12-09): the local gateway on a Mac (Docker through colima: an Ubuntu 24.04 aarch64 VM) rebuilt
from main at 65f1c11c with a full multi-stage build of the real Dockerfile. It runs that image
since 10:27:43Z: healthy after 17 s of downtime, 0 restarts, PID 1 is `/sbin/tini -- ahto
serve` with the git children under it, and its log has no panic or error line. The demo
deploy of the same commit is not a container, so tini does not apply there; its checks after
the deploy were clean (readyz 200, both sites 200, 0 absolute paths in settings).

## The 4 GB spill cap fails index builds and warm-ups (2026-12-09, #1410)

Asked: since #1345 reached the demo, the log of 2026-12-09 holds 705 warnings `failed to offload
data block ... (3.7 GiB/3.7 GiB used) ... max_temp_directory_size` (0 the day before): 155
`search index build failed`, 39 `rust warm-up`, 15 `search indexes not warmed`, 3
`head_reach warm-up`, and once a Security Overview that said "ahto could not check this commit".
The demo has `query_memory: 3GB`, no `spill_max`, and about 165 GB of free disk.

Found (code and DuckDB's documentation, 2026-12-09):

- The cap is not per statement. `max_temp_directory_size` is a setting of the database
  instance, and `openViews` (`src/query/query.go`) opens one instance per engine. Every
  statement that runs on the gateway's engine at once draws on the same budget: the index
  builds, the head_reach and Rust warm-ups, and the queries of visitors. The heavy slot
  (`Server.heavy`, `withHeavy`) serialises the builds and warm-ups among themselves, but it
  does not hold back a visitor's query, and the spill of one statement counts against the next
  until DuckDB frees its blocks.
- What spills most: the statements that join and sort the whole history of a large repository
  under a 3 GB memory limit: the symbols join of `buildSymbols` and `buildHistory`
  (`src/query/searchindex.go`) and the derive and head_reach warm-ups. The demo's repositories
  are large, so one build at 3 GB of memory needs more than the 3.7 GiB the cap allowed.
- Why 4 GB was wrong: #1345 chose a ceiling to stop a runaway spill and took 4 GB because
  that was easy to defend, not because anyone had measured a build. The protection that
  matters is the share of free disk, which scales with the machine; the fixed ceiling only has
  to be above what ordinary work needs.

Decided: keep both parts, move the number. The default is the lesser of 32 GB and a quarter
of the free disk (a fixed ceiling and a share of the disk together). On the demo's 165 GB that
is 32 GB, eight times before; on a small disk the quarter still wins (8 GB free gives 2 GB), so
a runaway spill cannot fill the disk, and a gateway engine and a stage engine together never
take more than half of it. Free space unknown keeps 4 GB. A separate engine for index builds
was not added: it would be a second budget and a second engine to open for the same statements,
and the heavy slot and the per-engine cap already exist. `lake.limits.spill_max` still wins
when set, and `0` still means DuckDB's own cap.

Built: `lake.DefaultSpillMax` 32 GB, `DefaultSpillUnknown` 4 GB (`src/lake/settings.go`), docs and
RFC 0004 table updated. Tests: `TestSpillLimit` (the demo's 165 GB gives 32 GB, 100 GB gives a
quarter, 8 GB gives 2 GB), `TestSpillPastCapFailsCleanly` (`src/query`: a sort past a 20 MB cap
fails with an error naming `max_temp_directory_size`, the same statement fits under a roomy cap),
`TestSearchIndexUnderTinySpillCapSurfacesTheError` (`src/source`: a search index build under a
1 KB cap returns the error to the caller, never a nil index that reads as "none yet"; the same
build under the default cap succeeds).

Before and after, on a Mac (a scratch gateway, `query_memory` 24MB to 128MB, the ahto repository:
1220 commits, 7294 source files): at `query_memory: 24MB` with `spill_max: 1MB` the warm-up logs
`search index build failed` and `search indexes not warmed`; the build's peak spill folder was
about 0.4 MB, so this size spills almost nothing and the failure there is the memory limit, not
the cap (the default cap fails the same way). At 48MB and 64MB with a 1MB cap nothing spilled and
the build passed. So the Mac repository cannot reproduce a 3.7 GiB spill; the unit tests above
reproduce the failure at a 1 KB cap and show the clean error.

Not proven: the demo's numbers after this change (the largest repositories were not crawled on
the Mac), and how much a single index build needs there; that is for the demo log after the
deploy. If 32 GB is still hit, the log line names the cap and `spill_max` raises it per host.

## The restart no longer closes the API (2026-12-09, #1422)

Found: on 2026-12-09 the demo's heads took 129 s to load, longer than the 120 s `--warm-wait`; the proxy answered 502 from the stop of the old process until the port opened two minutes later.

Decided: the port opens at once (`--warm-wait` default 0, ADR 0060 update); `/readyz` is 503 with a reason until the heads are loaded and a repository still loading answers Unavailable with Retry-After. `scripts/wait-ready.sh` and `deploy.sh` still wait for `/readyz` 200 and keep the 150 s default, now spent on the load itself; `WARM_WAIT=120` in the script means the time the heads may take, not the gateway's flag. A lake whose heads need more than 150 s sets `READY_TIMEOUT`. Not deployed; not proven live.

On the demo (2026-12-09, owner decision on the stopgap): before any fix the log held 705 warnings
that day, about 150 failed index builds an hour in the evening. At 21:57Z `lake.limits.spill_max:
40GB` went into the demo's config as a stopgap, marked to be removed once a build with #1413 ran.
30 minutes later: 0 spill-cap warnings (2 warm-up lines at 22:15:25Z were the deploy stopping the
old process). The deploy of 0b389525 (with #1413) listened at 22:17:26Z; with the stopgap still
set, 0 warnings and 0 failures in 30 minutes and in the hour. At 23:18Z the stopgap line was
deleted (config backed up first) and the deploy of 709e3265 restarted the gateway once, so the
#1413 default (the lesser of 32 GB and a quarter of the free disk; 32 GB on this host) applies:
0 spill-cap warnings and 0 failed index builds or warm-ups in the 30 minutes and in the hour after
readyz (23:21Z to 00:21Z on 2026-12-10). The demo's config has no `spill_max` line again.

## Failed index builds visible over HTTP, and a probe (2026-12-09, #1418)

- **Asked.** #1410 (a spill cap too small, from #1345) failed 155 search-index builds in two
  hours on 2026-12-09 and only a person who saw an error in the UI found it. Make a failed
  build, a failed warm-up and a spill cap hit visible through `GetInfo` and `/healthz?verbose`
  with nothing private in them, and add alert rules and a probe (#1418).
- **Found.** The failure was only a Warn log (`src/source/searchindex.go`, `codeindex.go`,
  `posture.go`, `source.go`); no counter or last-result state existed, and search falls back to
  SQL so answers stayed correct. The failing step in the test of #1410 is the index stamp (a
  query on the engine), not only the build, so both count. `/healthz?verbose` already carried the
  restart record (`restarts_recent`, `last_unclean_stop`), `GetInfo` the same two fields; the
  repository keeps its monitors as systemd timers with `ahto-failed@` (`apt-probe`,
  `bench-fresh`), not as a monitoring service or a workflow.
- **Decided.** One small package, `src/buildhealth`, records per kind and repository: failures
  since start, in a row, last ok, last failure and the outcome (`ok`, `spill_cap`, `memory`,
  `other`), plus the spill cap hit times for the last hour. It is bounded (512 entries, 256
  hit times) and keeps no error text, so public mode shows exactly the same. The outcome is
  classified from the error's own text (`max_temp_directory_size`, `Out of Memory`), the way
  `query.isOutOfMemory` does. The probe is `scripts/health-probe.sh`, a stateless curl and jq
  script (the start-time history is the one optional file), run by a new
  `ahto-health-probe.timer` through the role's existing `ahto-failed@` alert, in step with
  `apt-probe`; an outside monitor can run the same script. Not added: a scheduled GitHub
  workflow (a `.github/` change needs a workflow audit, so it stays a proposal in the issue) and
  the issue comment's `/healthz?index` 503 mode, which the script makes unnecessary.
- **Built.** `src/buildhealth`; `GetInfo` fields `builds`, `spill_cap_hits`,
  `spill_cap_hits_last_hour` (proto, SDKs regenerated); `/healthz?verbose` fields
  `index_builds`, `spill_cap_hits_since_start`, `spill_cap_hits_last_hour`; record sites at the
  search and code index builds, the search-index stamp, the search-index warm-up and the heads,
  chain, head_reach, rust, head files, head uses and authors warm-ups. Tests:
  `TestSearchIndexUnderTinySpillCapSurfacesTheError` (the count and `spill_cap` read back, then
  `ok` after a success), `TestHealthzVerboseBuildRecord` (public and not: no error text, no
  path), `src/buildhealth` unit tests, `scripts/health-probe-test.sh` (every rule).
- **Not proven.** The probe on the live demo, and the warm-up kinds against a real failure (only
  the search index is proven by a test); the per-kind warm-ups keep one entry for all repositories (changed by the review below).
  Add the probe to the per-deploy list: after a deploy `scripts/health-probe.sh` against the
  public URL must say `ok`.

### Review of the probe and the record (2026-12-09, #1421)

A review gate held the PR. What it found, what was decided, what was built:

- **A shared warm-up entry hid a failing repository.** The chain and authors warm-ups run once
  per repository but recorded under one entry, so an `ok` from repository B reset the
  consecutive failures of repository A and the probe never saw A. `recordWarm` now takes the
  repository's display name for those two kinds; the global steps (heads, head_reach, rust,
  head files, head uses) keep `""`. Test: `TestRecordWarmKeepsRepositoriesApart`.
- **One failed build counted two spill hits.** The search index build (or its stamp) recorded
  the failure, and the search-index warm-up recorded the same error again, so rule 3 (3 hits an
  hour) fired after about 1.5 real events. `Log.RecordRepeat` records the outcome on the
  warm-up's entry without a hit. Test: `TestRecordRepeatDoesNotCountASecondHit`.
- **One classifier.** `src/query` matched "Out of Memory Error" in its own `isOutOfMemory`,
  `src/buildhealth` matched "Out of Memory". `buildhealth.IsOutOfMemory` and `IsSpillCap` are
  now the only matches and the compaction in `src/query` calls them (buildhealth imports only
  the SDK, so there is no cycle). The match is now the shorter text, which holds every DuckDB
  out of memory error.
- **Probe.** `curl` is in the role's package list (it only had `jq`). A listen address (`:8080`,
  `0.0.0.0:8080`, `[::]:8080`, with or without `http://`) is probed on `127.0.0.1` or `[::1]`.
  Boot: the finding that `/readyz` answers 503 while the heads load is not what the code does.
  `ahto serve` keeps the port closed until the heads are loaded (`--warm-wait`, 2 minutes by
  default), so the probe sees a refused connection, not a 503; `/readyz` 503 means a backend is
  not ready, with its own error in the body. The probe therefore waits for a refused connection
  for `AHTO_PROBE_STARTUP` seconds (default 150: the warm-wait plus 30 s), polling every 5 s,
  and then fails; a 503 still alerts after the recheck. The unit's start timeout is 5 minutes.
  Tests: `scripts/health-probe-test.sh` (listen forms, a gateway that starts late, one that
  never listens, a real 503).
- **Not changed.** The options structs (out of scope). The restart-loop case where a crash loop
  keeps the port closed is still caught by `restarts_recent` once it answers, and by the
  startup window ending.

### Second review: names, bounds, cache, probe (2026-12-10, #1421)

An independent read held the PR again. Found, decided, built:

- **Repository names reached anonymous callers.** `/healthz?verbose` is mounted without
  `Authorize`, so on a gateway with sign-in `index_builds[].name` gave repository names to
  anyone. `GetInfo` is not open there (it needs read: an anonymous call is 401, a credential
  without a network-wide read grant is 403), so the leak was the HTTP path; `GetInfo` is
  filtered the same way as a second guard. Decision: names follow `ListRepositories`. A public
  gateway lists repositories to everyone, so it shows them (unchanged); identity off shows them
  (unchanged); with sign-in only a live session whose credential holds admin or member
  network-wide sees them (`identity.Service.MayListRepositories`, wired as
  `protocol.Options.NamesVisible`; `base.WithoutNames` drops the name and keeps kind, counts,
  times and outcome). Test: `TestBuildRecordNamesFollowListRepositories` (anonymous, no grant,
  scoped only: no names in either; member: names; public: names), `TestGetInfoBuildNames`.
- **The 512-entry bound dropped hits.** `Log.record` returned before counting a spill cap hit
  when a new pair did not fit. The hit is now counted first; only the new entry is dropped.
  Test: `TestRecordPastTheBoundStillCountsHits`.
- **A failed entry never cleared from the cache.** An index served from the cache runs no build,
  so nothing recorded `ok`. `searchIndex` and `codeIndex` record `ok` when a non-nil index is
  served without a build of their own. Test: `TestSearchIndexServedFromCacheClearsAFailure`.
- **Probe time was counted in polls.** A blackholed host made each curl hang, so the loop ran
  past the unit's 5 minutes. The startup grace is now elapsed wall time since the probe began
  (`SECONDS`), every request has `--max-time` (`AHTO_PROBE_MAXTIME`, default 10). A unix socket
  listen value (`unix:/p`, `unix:///p`, `/p`) is probed on the socket with `curl --unix-socket`
  (not skipped: a dead socket still alerts); the Ansible unit passes such a value unchanged.
- **Interplay with #1424** (not merged: `/readyz` 503 with a body starting `loading:` while the
  heads load, port open at once). The probe treats that answer as starting within the same grace,
  so it is right whichever of #1421 and #1424 merges first; any other 503 still alerts at once.
  Tests in `scripts/health-probe-test.sh`: loading then ready, loading that never ends (fails
  after the grace), a plain 503 (no wait), a hung host (ends near the grace), unix socket forms
  and a dead socket.
- **Not run.** The full `-race` suites; no live run.

Third pass (2026-12-10, #1421): a cache hit now clears a failure only when the served index is
the head's of the current state (`recordServed`), so a hit for an older commit or an older state
leaves a failed head build failed (`TestCacheHitForAnOlderCommitKeepsTheHeadFailure`). With names
hidden, `base.WithoutNames` merges entries per kind (counts added, latest times, worst outcome),
so the number of entries does not count repositories (`TestWithoutNamesMergesPerKind`); the
probe, which has no session on a sign-in gateway, therefore sees per-kind sums. The Ansible
unit leaves a listen value with a scheme (`http://`, `https://`) or a unix socket as it is and
prefixes `http://` only to a bare host and port (checked in `scripts/health-probe-test.sh`).

Correction (2026-12-10, #1421): the per-kind merge for callers without names took the longest
streak (`consecutive_failures` is per repository), not the sum, because two repositories failing
once each read as two in a row and tripped the probe's rule on every sign-in gateway. The failure
count is still summed. Tests: `TestWithoutNamesStreakIsTheMaximum` and two merged-entry cases in
`scripts/health-probe-test.sh`; a cache hit from an older state keeps the head failure
(`TestCacheHitForAnOlderCommitKeepsTheHeadFailure`).

## Scratch runs get limits the script enforces (2026-12-10)

Asked (coordinator, 2026-12-10): four disk-limit breaches on 2026-12-09 on a shared Linux test
host, each by a scratch run whose worker forgot or never started a watcher. Found: nothing in
`scripts/` limits a run. `scripts/speed.sh` has a `du_bytes` helper for its own report,
`scripts/lib/dev-limits.sh` caps a development gateway's memory through its settings, and
`scripts/deploy-check.sh` uses a privileged container; none kills a run, none covers disk, and
none is for a job that is not a gateway. Decided: one script, `scripts/scratch-run.sh`, that every
scratch run uses, so a limit cannot be forgotten: caches inside the folder, a watcher for disk,
free-space floor, memory and time that kills the process group, kernel memory limits on Linux
when a user scope or a writable cgroup v2 exists, and a delete of the folder (after `chmod -R
u+w`) on every way out. Built: the script, `scripts/scratch-run-test.sh` (disk, memory, time,
floor, signal, cleanup, format; run on the Mac, 2026-12-10), the `scratch:run:test` task and
check, and the section in docs/development.md. Not proven: the Linux paths (systemd user scope,
cgroup v2, `ulimit -v`); the CI run shows which one the runner takes. The disk cap is a watcher
bound: a writer can pass it by what it writes in half a second, hence the 1.8 GB default under
the 2 GB rule.

### Review of the scratch-run script, and what changed (2026-12-10)

An independent review held the first version. Found, each fixed with a test in
`scripts/scratch-run-test.sh`:

1. Disk was not bounded: the watcher read `du` every 2 s below half the cap. Now it polls every
   0.5 s from the start. The test runs a writer of about 100 MB/s against a 50 MB cap and prints
   the overshoot (3 and 10 MB in two Mac runs, 2026-12-10); it fails past 150 MB. On Linux the
   command also gets `RLIMIT_FSIZE` (`ulimit -f`) at the cap, a per-file bound only. A size-limited
   tmpfs, a loop mount or a quota would bound the folder for real but need root, so they are not
   used. `du` misses a file that is deleted but still open, a chmod 000 subfolder and writes
   outside the folder; HOME and every cache now live inside the folder, the rest is stated in the
   docs. The word is "best effort".
2. A child that left the process group survived and lost its folder. Now each tick records every
   descendant (pid and start time); the end stops the systemd scope, empties the cgroup, kills the
   group, the recorded pids and, on Linux, every process whose environment carries the run id
   (read from /proc), and waits until none is alive before the delete. The Mac cannot read other
   processes' environments (checked 2026-12-10: `ps -E` shows none for a system `sleep`), so a
   double fork that leaves the tree between two ticks may escape there; the tests cover a
   setsid child and an orphan, and the double fork on Linux only (CI).
3. Delete safety: it refuses a symlink, `.`/`..` endings, `/`, HOME and ancestors of HOME or the
   current folder; `--reuse` needs the marker file the script wrote; chmod runs only on folders
   (`find -xdev -type d`) and the delete is `rm -rf --one-file-system` or `find -xdev -delete`.
4. Memory can be absent: on Linux each kernel limit is read back (MemoryMax, memory.max,
   `ulimit -v`) and the run fails with 75 if none holds, unless `--mem-watch-only`. The summary
   says which path ran (`mem=`).
5. An EXIT trap runs the cleanup and the summary; traps are set before the probe; a failed `--keep`
   copy fails the run (76); `--keep` refuses `..` and absolute paths.
6. Every kill test asserts that every process it started is gone.

Not proven: the Linux kernel paths (systemd scope, cgroup v2, `ulimit -v`, RLIMIT_FSIZE, the
/proc scan); only what CI shows.

### Second read (2026-12-10)

A second independent read found six points, fixed here: the Linux fsize test ended in `sleep 5`,
which hid dd's SIGXFSZ death (now `exec dd`, asserts status 153); the memory test raced on the
`ulimit -v` path (now one tight allocation past the cap, then a marker and a sleep, so the result
is cap=memory with no timing race, and under a kernel limit the marker must be absent); `die`
after the traps exited 1 (now status 2, tested with a read-only parent); the test header named a
size-capped folder that does not exist; the CI job printed `ulimit-v` and no kernel path had run.
The cgroup v2 path could not work from a cgroup that holds processes (a cgroup with processes
cannot hand out the memory controller), so it now also tries the parent cgroup, the layout of a
delegated unit. New workflow `.github/workflows/scratch-run.yml` (a .github change, for the
workflow audit): one job on the hosted runner with a lingering user manager for `systemd-scope`,
one with a root-made delegated scope for `cgroup-v2`; the test fails unless that path ran and the
kernel killed the memory test. Not proven until those jobs run: both Linux paths.

## Head-load timing lines (2026-12-10)

The head load after a restart now logs `source: head load step` for each repository and step (`resolve_heads`,
`chain`, `head_reach`, `rust`) and a `source: head load steps` summary with the total and per-step sums. They are for
measuring the demo restart before any cache is built (#1427, #1422); nothing else changed (ADR 0060 status log).

## Why the Rust head-load step cost 38 to 48 s on three repositories (2026-12-10, #1427, #1429)

What was asked: the demo restart of 2026-12-10 12:55 UTC (seven repositories, per-step lines from #1453) loaded the heads in
145 s, 127 s of it in the `rust` step, and almost all of that in three repositories: torvalds/linux 48.6 s, ahto 39.2 s,
nodejs/node 38.1 s, against 0.3 to 0.5 s for golang/go, php-src, rust-lang/rust and go-ethereum. The step's cost did not
follow how much Rust a repository has.

What the step does (`src/query/rustmod.go`, `WarmRust`, `rustAll`, `rustHiddenFor`): at that point `IndexHeads` has not run
yet (it starts after `warmHeads`), so each repository gets its head, its root tree and then `rustHiddenFor`:
1. one query over `tree_files` of the tree that counted all files, the `.rs` files, and the `.rs` files whose blob is `NOT IN
   (SELECT blob_oid FROM parse_status)`. The mark join was computed for every file of the tree and read all of
   `parse_status`, the table of every parsed blob of the whole lake, also for a tree with no `.rs` file;
2. only for a tree with `.rs` files that are all parsed: `rustHiddenSQL`, which joins `tree_files` to `symbols` three times
   and to `imports` once.
There is no per-repository walk and no lock: the loop is serial (`WarmEach`), `rustMu` is per repository, and nothing waits
on the heavy slot. A step has a lake-wide part (steps 1 and 2 read the lake's tables, whose size is the sum of all
repositories) and a tree-wide part (the tree's files).

What was found, on the Mac (a lake of the ahto repository; then the same lake plus a second repository of 35,279 Go files
from the local module cache, about 4x the symbols): the whole step is 157 ms for ahto alone and 281 ms with the second
repository; the derive is about 150 ms of it, the count query 5 to 90 ms, the lock wait 0.004 ms. The 38 to 48 s did not
reproduce: a lake on the Mac is 1/100 of the demo's, and the page cache was warm. Repositories with `.rs` files that are all
parsed pay step 2 (linux, node and ahto have Rust files; go, php-src and go-ethereum have none and pay only step 1), and
rust-lang/rust most likely returned early because its Rust was not parsed yet (`unparsed > 0`), which fits 0.3 s. So the
three slow repositories are the three that run the derive, and its two reads of `symbols`/`imports` (three joins of
`symbols`, one of `imports`, by random blob oid) are what follows the lake's size, not the Rust in the tree. This is a reading
of the code with the Mac numbers, not a measurement of the demo; the demo has not been touched.

What was built:
- Step 1 split in two reads: the tree's counts from `tree_files` alone (a tree with no `.rs` file stops there and never reads
  `parse_status`), then, only for a tree with `.rs` files, the unparsed count by joining the tree's `.rs` blobs to
  `parse_status` from the small side, so only their rows are read.
- The `rust` step now logs three more lines per repository that goes through `rustAll`: `rust_lock_wait` (waiting for the
  repository's Rust lock), `rust_count` (the two reads above) and `rust_derive`, and the summary line carries their sums, so
  the next restart says whether a slow `rust` is waiting or working, and in which read.
- Test: `TestRustHiddenForNoRustTreeDoesNotReadParseStatus` replaces the `parse_status` view with one that fails when read: a
  tree with no `.rs` file must answer ready with no rows and no derive, and a tree with a `.rs` file must hit the failing view
  (the control, so the first half proves something). It asserts the work done, not wall time.

Mac numbers, same lake, same machine, warm cache, one start each: `rust` step ahto 281 ms before, 184 ms after (count 28 ms,
derive 156 ms, lock wait 0.004 ms); the Go-only repository 20 ms before, 6.7 ms after (derive 0). Within noise for ahto; the
gain is in what is no longer read, and shows on a lake whose `parse_status` is large.

Not proven: that the 38 to 48 s on the demo are the derive's reads (or the old mark join). The `rust_count` and `rust_derive`
lines of the next demo restart decide it; if `rust_derive` is the cost, the next step is to scope the derive's joins by the
tree's `.rs` blob ids (a literal list) instead of joining the lake's tables, or to move `WarmRust` off the head-load path.

### The Rust derive reads only the tree's own Rust files (2026-12-10, #1427)

What was asked: the demo restart on main eba14560 (2026-12-10) logged a head load of 128.8 s, of which the Rust step was
112.6 s: `rust_lock_wait` 0.005 ms, `rust_count` 1.1 s, `rust_derive` 111.4 s. Per repository: linux 42.4 s, ahto 38.1 s,
node 31.6 s; trees with no `.rs` file 50 to 280 ms. ahto and node hold little Rust yet cost 38 and 32 s, so the derive's cost
follows the whole lake, not the tree. That settles the open question above: the cost is `rust_derive`, not the count.

What was found: `rustHiddenSQL` (`src/query/rustmod.go`) joined `tree_files` (cut to the tree) to the lake-wide `imports`
and `symbols` tables, and read `symbols` again in three more places (`mitok`, `rty`, `cand`). The tree cut only came after
the scan, so the planner was free to scan and hash the lake's tables first.

What was built: three CTEs at the top of the SQL. `rsb` is the blob ids of the tree's `.rs` files (the same set
`rustHiddenFor` already uses for the count); `rimp` and `rsym` are the rows of `imports` and `symbols` with
`blob_oid IN (SELECT oid FROM rsb)`, materialized before any join. Every later read uses `rimp` and `rsym`. The derived
rows are unchanged.

Tests (Mac, `-run`): `TestRustDeriveReadsOnlyTheTreesOwnBlobs` runs the SQL for two trees of one lake (a small Rust
repository and a larger one) both scoped and with the cut removed (the old lake-wide read): (1) the rows are identical, and
not empty; (2) the plan (`EXPLAIN ANALYZE`, JSON) shows a `blob_oid` filter on the `imports` and `symbols` scans only in the
scoped SQL, and no more rows leave those scans than before; (3) `TestRustHiddenForNoRustTreeDoesNotReadParseStatus` still
holds: a tree with no `.rs` file stops before the derive.

Mac bench (same lake copied for every start, memory limits as in the serve rules, three starts each, summary lines;
milliseconds summed over six repositories; lake of 474 MB: one 4,400-file Rust repository made from crates in the local
cargo cache, ahto with full history, a core clone at depth 400, and three small repositories; no clone of rust-lang/rust
exists on this Mac and none was fetched):

| start | rust | rust_count | rust_derive | took |
| --- | --- | --- | --- | --- |
| main, 1 | 1266 | 352 | 914 | 2314 |
| main, 2 | 686 | 111 | 575 | 1055 |
| main, 3 | 785 | 194 | 590 | 1103 |
| this change, 1 | 674 | 159 | 512 | 1182 |
| this change, 2 | 526 | 131 | 393 | 936 |
| this change, 3 | 551 | 136 | 410 | 925 |

Per repository, start 2 (rust_derive, main then this change): ahto 128.4 then 55.9 ms; the three small repositories 90.9 then
52.1, 84.7 then 71.4, 91.5 then 51.6 ms; the Rust-heavy crate repository 179.0 then 162.2 ms. The derive fell about 30
percent in total and by about half on the small-Rust trees; the Rust-heavy tree is dominated by its own work, as expected.

Not proven: the demo's 111 s. The Mac lake is 474 MB, not the demo's, so a 30 percent gain here says the scoping reads less,
not how much of 111 s it removes; the next demo restart's `rust_derive` lines decide it. Nothing else in `rustmod.go` reads a
lake-wide table (`tree_files` is cut by tree). If the demo's derive is still slow, the next step is to move `WarmRust` off
the head-load path (#1427).

### The first demo restart with #1424 and #1460 (2026-12-10, 16:26 UTC, main d8271963)

Measured from outside every second (public `/api/readyz` and `/api/openapi.json`) and on the host every 2 s (the unit's
memory), with the head-load lines from the journal.

| | before (eba14560, 14:11) | after (d8271963, 16:26) |
| --- | --- | --- |
| public API errors during the restart | about 126 s of 502 | 1 s of 502 (the stop itself) |
| head load (`heads ready`) | 128.8 s | 36.5 s |
| Rust step | 112.6 s | 18.2 s |
| `rust_derive` | 111.4 s | 16.8 s |
| `rust_count` | 1.1 s | 1.4 s |
| linux / ahto / node Rust step | 42.4 / 38.1 / 31.6 s | 5.0 / 2.0 / 10.8 s |

- `/api/readyz` answered 503 from 16:26:24 to 16:26:59 while the heads loaded and 200 after; `/api/openapi.json` answered
  200 throughout once the new process was up (#1424).
- "Still reading" went only to the gateway's own security warm-up at 16:26:25 (all seven repositories, a warning; it retries).
  No visitor-facing "still reading" line and no error-level line in the journal from the start to 16:28.
- Memory: the unit's `memory.peak` reached its `MemoryMax` of 10240 MiB, but after the load the cgroup held 4452 MiB of
  process memory (anon) and 5725 MiB of page cache (file); `oom` and `oom_kill` stayed 0. The cap was filled by page cache,
  which the kernel reclaims, not by the process.
- So the derive's cost did follow the lake (#1460), and the restart outage is gone (#1424). The remaining Rust cost is
  node at 10.8 s; whether a kept-rows cache (#1441) is still worth it waits for a second restart's lines.

### The second demo restart (2026-12-10, 17:23:55 UTC, main ca692edb)

Measured the same way as the first one above (16:26, d8271963).

- Public `/api/openapi.json` answered 502 for 1 s (the stop). `/api/readyz` answered 503 from 17:23:56 to 17:24:30.
- Head load 35.7 s (first restart 36.5 s, the morning before #1424 and #1460 128.8 s): `resolve_heads` 647 ms, chain 6805 ms,
  `head_reach` 10120 ms, Rust 17750 ms = `lock_wait` 0.001 + `count` 938 + `derive` 16809 ms.
- Rust step per repository (first restart in brackets): node 12819 ms (10842), linux 4647 (5047), rust-lang/rust 243 (267),
  php-src 40, ahto 0.1 (2001), go and go-ethereum about 0.1 ms.
- Memory two minutes after: anon 3929 MiB, file 5759 MiB, `oom_kill` 0.
- Conclusion: two restarts in a row agree, so the morning's two minutes were the lake-wide derive, not only a cold page cache.
  What is left (low priority, #1427): node's derive at about 11 to 13 s and `head_reach` at about 10 s. #1441 is closed as
  superseded.

### A flaky spill cap test and a case-sensitive classifier (2026-12-11, #1514's check-full)

- What broke: `TestSearchIndexUnderTinySpillCapSurfacesTheError` (src/source/searchindex_test.go) failed once in CI (run
  48878363265) with `out of memory error: could not allocate block of size 256.0 KiB (3.6 MiB/3.8 MiB used)`, an error
  that does not name `max_temp_directory_size`. #1446 had removed the warm-ups from the test's server; the flake stayed.
- Cause 1 (test): with a 1KB spill cap DuckDB cannot make room for a block and reports it in one of two ways that depend
  on timing: `failed to offload data block ... max_temp_directory_size` (the normal outcome), or, when nothing was
  evictable yet, `could not allocate block` (an Out of Memory error that does not name the setting). Reproduced with 16
  parallel copies of the test binary: 1 in 160 runs at 4MB; 4 in 128 at 4MB, 4 in 128 at 8MB and 6 in 128 at 16MB on a
  busier run, so the memory limit is not the lever (32MB and up never spill on this data); 0 in 50 runs alone. The test
  now asserts what is deterministic: an error and no index, and the record outcome is `spill_cap` or `memory`, never
  `other`.
- Cause 2 (real bug): `src/adapters/duckdb` SQLError prints its kind in lower case (`out of memory error: ...`), while
  `buildhealth.IsOutOfMemory` matched `Out of Memory`. Any memory error that passed through `dbError` was recorded as
  outcome `other` instead of `memory`, and the compaction's split-in-two on out of memory (ADR 0067, src/query/storage.go)
  did not see it. `IsOutOfMemory` now ignores case; `IsSpillCap` was already right (it matches the setting's name, which
  DuckDB's cap message carries).
- Unproven: whether the compaction split triggered wrongly in production before; no live data was read.

### The demo role drifted from the live demo (2026-12-14, check-mode run on main 512b5bd9)

- Asked: make `deploy/ansible/roles/ahto` describe the live demo again, so a dry run shows only intended changes (the
  `monitors:` section of #1695).
- Found (a `scripts/demo-server.sh <host> --check --diff` run, 2026-12-14): the live host was last set up before the role
  grew most of its units, and its `ahto.yaml` carries hand changes the role lacked.
- (A) moved into `defaults/main.yml`, with the live comments: `lake.parse.syntax_nodes: false` and `lake.parse.workers: 4`
  (2026-12-07, #1118), `lake.webhook.secret_file: /etc/ahto/webhook.secret` (the file is the owner's), `query_memory: 3GB`
  (2026-12-08, #1176, #1174), and the comments on the loopback listener and the denied rpcs.
- (B) the role is newer than the host (applying it updates the host to main): `UMask=0027` on ahto.service and
  ahto-advisories.service and the `ahto-failed@` alert (e92eceb5, 2026-12-04, from #587 and #725); `OnFailure=` on the
  advisories and speed units (d1a1e2bb, e92eceb5); ahto-bench units (f723aa63, 2026-12-07); ahto-bundle units and the
  `ahto-publish` user with its 0700 home (07582c4b, e92eceb5); ahto-health-probe units (df037403, 2026-12-10); ahto-apt-probe
  (e16d1f03, 2026-12-03); ahto-self-review (ee400c12, c83f46b1); bench directories owned by `ahto` (f723aa63); `chmod -R g+rX`
  on the lake (e92eceb5); the `monitors:` section (512b5bd9, #1695).
- (C) harmless: the rendered YAML has no comments, writes lists without the extra indent and starts with a
  "Managed by Ansible" line; the data is identical (both parsed and compared).
- Missing timers: `ahto-bundle.timer` and `ahto-health-probe.timer` failed with "Could not find the requested service" in
  check mode only. Their unit files are new on the host (the diff shows `before` empty); check mode writes nothing, so
  systemd has no such unit when the enable task asks. A real run writes the file, reloads systemd (handler), then enables
  it. No role change is needed.
- Caddy: the diff removed the domain block because the run had no `DOMAIN=` (`ahto_domain` defaults to empty). Run the demo
  with `DOMAIN=<the demo domain>`; applying without it would drop the host's certificate site.
- Unproven: a fresh dry run on the host after this change.

## 2026-12-17: the demo and the p2p relay

- The demo never had a p2p section: the role's `ahto.yaml.j2` template and `ahto_config_base` carry none, and the
  bootstrap plan of 2026-12-12 (docs/p2p.md, "A demo organization") was never carried out. Port 4100 was to be opened by
  hand because the role opened only SSH, 80 and 443.
- Now the role has `ahto_ufw_extra` (default empty, items `{port, proto}`, plain allow) and the template merges
  `ahto_p2p_relay` (the shared p2p settings) and `ahto_p2p_network` (the host's id, CA, announce) into `ahto.yaml`. The
  shared part is in the repo (`deploy/ansible/vars/demo-relay.yml`) so a rebuilt host gets it back; the host's part is
  an extra-vars file outside the repo, so the announce address stays out of it. Two separate variables, because two
  `-e` files that both set `ahto_config_overrides` would replace each other. A demo without the files changes nothing.
- Unproven: no run against the demo host yet (yamllint, ansible-lint, syntax check and tests/render-p2p.yml only).

## 2026-12-22: the role installs the health probe's scripts itself (#1983)

Diagram: art-bdb184fbbe84e4911acc (artifacts/diagrams/ansible-role-installs-the-health-probe-scripts.json)

**What was asked.** A server set up with the role from a released binary had a health probe that never worked: every run of
`ahto-health-probe.service` failed because its script was not there. The probe has to work on such a host.

**What was found** (main 14f18927).

- `ahto-health-probe.service` runs `/opt/ahto/src/scripts/health-probe.sh` and `ahto-failed@.service` runs
  `/opt/ahto/src/scripts/unit-failed.sh`. Only `scripts/deploy.sh` puts a checkout in `/opt/ahto/src`; the role installs the
  units and enables the timer, but never the two scripts. The demo has them, a host installed from a release does not.
- The alert unit was missing its script too, so the failed probe raised no alert either.
- `ahto-speed.service` needs `speed-publish.sh` from the same checkout, plus the tools to build there. It cannot work on a
  host without the checkout.
- The container check (`scripts/deploy-check.sh ansible`) enabled the timers but started none of the units, so it stayed green.

**What was decided.** The role copies the two scripts from the checkout it runs from (root:root, 0755) to the path the units
already name. A later `scripts/deploy.sh` writes the same files over them, and a copy placed by hand is replaced. The speed
unit is skipped, not failed, when its script is missing (`ConditionPathExists`). Copying the whole checkout to every host was
not chosen: a host that runs a released binary needs two scripts, not the source.

**What was built.** Two tasks in `roles/ahto/tasks/main.yml`, the condition in `ahto-speed.service.j2`, and a container check
that starts the probe and the alert unit and expects both to succeed, and expects the speed unit to be skipped. The stub
gateway answers `/healthz` and `/readyz` for it. `ansible-converge.yml` now also runs when either script changes.

**Evidence** (2026-12-22). The container check passes on ubuntu 24.04 with Caddy 2.11.9: the probe and the alert run, the
speed unit is skipped, a second run changes nothing, and check mode reports no change. yamllint and ansible-lint are clean.

**What stays unproven.** No run of the changed role on a real server yet. The alert goes to the server's own journal, and to
`AHTO_ALERT_WEBHOOK` when `/etc/ahto/alert.env` sets one; nothing on the host can report that the host itself is down.

## The converge check's setup container stops with no log (#1727, 2026-12-22)

Diagram: art-6077ffa56c071e6c6019 (artifacts/diagrams/ansible-converge-container-setup-retry.json)

- **Asked.** The `ansible-converge` check failed with "container did not come up" on a change
  that had not reached any of the role yet, and passed on the head before it (issue 1727, run
  49818798899). Retry the downloads and print the container's log on failure.
- **Found** (main fe88026f0, `ansible_docker()` in `scripts/deploy-check.sh`). The container's
  start command ran `apt-get update`, `apt-get install` and `pip install` once each. Its lines
  were not chained and had no `set -e`, so `/ready` could be written after a failed step. The
  wait loop only looked for `/ready`: for a container that had exited it still waited 90 times
  5 s, then said "container did not come up" and removed the container with its log. Which
  download failed in that run is not known, because no log was kept.
- **Decided.** Each download gets 3 tries, 5 s and then 10 s apart: the image pull, apt, pip and
  the Galaxy collections. `apt-get update` runs with `APT::Update::Error-Mode=any`, so a list
  that could not be fetched is a failure. The playbook runs are not retried, because they are
  what the check tests. A prebuilt image with the packages (optional in the issue) was not
  chosen: it would need its own build, publish and pin for one workflow.
- **Built.** A `retry` function in `scripts/deploy-check.sh`, handed to the container with
  `declare -f` so there is one copy. The start command has `set -e`. The wait loop stops when
  the container is not running and prints the last 60 lines of `docker logs`.
- **Evidence** (2026-12-22, on a Mac). `scripts/deploy-check-test.sh` runs the real start
  command through a fake docker, apt-get and pip. A step that fails once passes (pull, update,
  install, pip, Galaxy); a step that always fails ends red after 3 tries, with the log for the
  steps inside the container; a container that stops ends the wait at once. Each of these cases
  fails against the script of fe88026f0.
- **Also in this change** (#1995). The first CI run of this change was red on a test it does not
  touch: `TestMCPToolsChange` reserved a port, released it and listened on it again later, and
  something else had taken it. The late backend now listens on a socket file of the test's own.
- **Does not prove.** A real registry or package mirror failing: the CI run of the changed script
  passed with a real container and no failed download. No workflow runs
  `deploy-check-test.sh`; it is run by hand with `mise run deploy:check:test`.
