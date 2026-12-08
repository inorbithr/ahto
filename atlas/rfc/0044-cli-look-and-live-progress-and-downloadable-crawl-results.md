---
kind: rfc
number: 44
title: "CLI look and live progress, and downloadable crawl results"
status: draft
date: 2026-12-03
public: false
summary: "Two asks in one RFC. First, ahto's terminal output (crawl, parse, setup, downloads) gets the look of the iohr CLI or better: one event contract for progress, one renderer with live bars, spinners that end ok, warn or fail, and the InOrbit colours, with plain fallbacks for pipes, CI, NO_COLOR and TERM=dumb. Second, prebuilt crawl results on Cloudflare R2, `ahto/` and `languages/`, each with a signed manifest (sha256, size, source commit, storage schema version), verified before the lake is opened, so a user downloads instead of crawling. `ahto setup` asks to download ahto's own crawl (default yes); the big ones are opt-in with their size shown. The renderer is hand-rolled on golang.org/x/term, which is already a dependency. Docs only until this RFC is reviewed."
---

# CLI look and live progress, and downloadable crawl results

## Asked (owner, 2026-12-03)

A. ahto's terminal output should look as good as the iohr CLI or better: live progress,
spinners that end ok, warn or fail, themed colours. It covers crawl, parse, setup and
downloads. Model it on iohr's printed look and theme.

B. Prebuilt crawl results on Cloudflare R2, so users download instead of crawling:
`ahto/` (ahto's own repository) and `languages/` (go, rust, kernel, more later).
`ahto setup` asks whether to download ahto's own crawl (default yes). The big ones are
opt-in, with their size shown.

Scope of this PR: one design RFC, docs only, no code. The bucket and its credentials are the
owner's to create.

## What exists (read 2026-12-03, ahto main at fd65a3a)

### Progress and output in ahto

- **`src/crawl/progress.go`**: `crawl.Progress{Input, Stage, Done, Total, Detail}` and eleven
  stages: discover, fetch, keep, list, read, diff, blobs, write, publish, derive, parse.
  A `reporter` throttles to one report per 100 ms. Crawl, `syncer.Refresh` (derive, parse)
  and `bench` all feed it.
- **`cli/progress.go`** (215 lines): `statusWriter` keeps one status line at the bottom of
  stderr, and a log line clears it and redraws it. `crawlView` draws one live line per stage,
  redraws every second, leaves a line with the stage time when it ends, and off a terminal
  logs each stage start and end (progress at most once a minute). It cuts to the width with
  `x/term`. It has no colour, no bar, no spinner, no ok/warn/fail end mark.
- **Colour today**: `src/logger/logger.go` honours NO_COLOR for log lines only.
- **`cli/setup.go`** (366 lines): `agentSetup` prints plain lines with `say`. It asks nothing.
  `ahto setup` has `--dry-run` and `--agent`.
- **Other places that print progress their own way** (duplicates, see below):
  `cli/security.go` (advisory feeds: its own `status.println` and `status.status` lines over
  `advisory.Progress{Feed, Phase, Status, Records}`), `cli/agent.go` `printEvent` (run events
  as `> tool` and `! error` lines), `cli/bench.go` (a `Run? [y/N]` read from stdin).

### Downloads, hashes, atomic writes

- **`src/internal/httpcache`**: `Fetch(ctx, client, dir, Source, now)` keeps local copies of
  HTTP documents and refreshes them by ETag. `src/advisory` is its client. It handles whole
  documents of feed size, not 30 GB lakes: no range resume, no per-file verify, no progress.
- **`src/internal/digest`**: `Hex`, `Tagged`, `Reader` (sha256 and size of a stream).
- **`src/internal/atomicfile`**: temp name then rename, `SyncDir`.
- **`src/internal/tick`**: a job on a ticker until the context ends. The redraw loop in
  `crawlView.tick` re-implements this.
- **Release job** (`.github/workflows/release.yml`): builds per target, then writes
  `SHA256SUMS` and a build-provenance attestation, then creates the release with `gh`. It is
  where ahto's own crawl would be built and published (read only; .github is not touched by
  this PR).

### The lake on disk

- `lake.Manifest` (`src/lake/manifest.go`) names every published file: `format`,
  `schema_version`, `lake_id`, `seq`, `tables` (each file with path, rows, bytes), `seen`
  (index files), `repos` (per repository `last_snapshot`, `complete_tips`, `diffed`),
  `functions`, and a `checksum` of the document. `lake.SchemaVersion` is 1
  (`src/lake/settings.go`). `Open` refuses a lake whose schema is newer than the binary
  (`src/lake/layout.go`).
- `Lake.Verify` (`src/lake/verify.go`) checks each file exists with the footer rows and the
  byte size the manifest says, and each seen index opens. It does not hash file contents.
- A **location** (`src/lake/locations.go`, `docs/lake.md`) is a whole lake of its own with its
  own marker, lock, manifest, mirrors and tables, so a downloaded lake can sit beside the
  user's own lake without a merge. Nothing in the code merges two lakes.
- Bare git mirrors live in `git/<repo_id>.git` inside the lake (`Lake.MirrorDir`).

### Identity and signing

- Each network has an ed25519 node key (`p2p.LoadKey`, `p2p.Ed25519`). Signatures are made
  over a domain prefix of their own, for example `ahto/p2p-invite/v1` (RFC 0034), and RFC
  0037 signs a node stats snapshot the same way. RFC 0014 is the key-based identity.
  Nothing yet signs a file for download.
- RFC 0013 (`src/cas`) moves content-addressed blobs between peers over libp2p. A lake
  published to R2 is a different channel (a public bucket, no peer needed), but the verify
  step should reuse the same digest helper.

### Cost numbers already measured

From `atlas/studies/0007-demo-server.md` (8 vCPU, 16 GB server, 2026-11-24): kernel crawl
57m7s wall, 1h19m52s CPU, lake 33 GB (blobs 36m47s of it); golang/go 5m7s wall; rust-lang/rust
about 13 minutes (19:58:57Z to 20:11:53Z). The study also lists the Go lake's row counts
(26,066,309 changes, 1,577,356 commits, 3,496,889 blobs). The Go and Rust lake sizes on disk
are not in the study; chunk 4 measures them.

### The iohr look (read 2026-12-03)

Sources: `cli/crates/iohr/src/ui.rs` (a copy of the SDK's file, 2777 lines),
`cli/docs/terminal-theme.md`, `cli/crates/iohr/src/commands/theme/themes.json`,
`cli/crates/iohr/src/commands/init_crawl/progress.rs`, all on inorbithr/sdk main.

- `ui.rs` wraps cliclack (intro and outro, spinners ending ok, warn or fail, a menu, a
  question, a confirm and a note box) and indicatif bars with themed marks. Everything for a
  person goes to stderr, data goes to stdout.
- `fancy_for` is a pure function of: a terminal on stderr, not `--json`, `NO_COLOR` unset or
  empty, `TERM` neither unset nor `dumb`. When it is false, every call prints a plain line, a
  decoration prints nothing, and a question is never asked: the caller reads the flag and
  takes its own path, so scripts and CI keep exact, stable output.
- The `inorbit` theme (`themes.json`, generated from the Mac app's `term-config.ts`):
  background `#0a0a0a`, foreground `#ededed`, accent `#ff9e1b` (cursor and bright yellow),
  green `#4ade80`, red `#f87171`, yellow `#fbbf24`, blue `#60a5fa`, cyan `#22d3ee`, muted
  `#737373`. Colours are 24-bit where `COLORTERM` says so, else the nearest of 256.
- The crawler's progress is one JSON line per event on stderr: `{"event":"progress","v":1,
  "scope":...,"phase":...,"read":...,"failed":...,"queued":...,"total":...,"cap":...}`. Fields
  are only ever added, `total` is absent until known, a reader defaults every field and
  ignores unknown ones, and a line that is not a progress line is skipped.

No code from the paid Admin Kit is used or copied. The colours are the open brand tokens and
the values in `themes.json`.

## Duplicates found (and what unifies them)

| Duplicate | Where | Fold into |
|---|---|---|
| Three progress printers: crawl view, advisory feed lines, agent `printEvent` | `cli/progress.go`, `cli/security.go`, `cli/agent.go` | One renderer (`src/ui`) fed by one event type |
| `Run? [y/N]` read from stdin | `cli/bench.go` | The renderer's `Confirm` |
| NO_COLOR rule in the logger only | `src/logger/logger.go` | One `Mode` that the logger and the renderer both ask |
| Redraw ticker | `cli/progress.go` `tick` | `src/internal/tick` |
| Elapsed time and size formatting | `duration` in `cli/progress.go`; sizes in other printers | One formatter beside the renderer |
| Two "download a document" paths if R2 got its own | `src/internal/httpcache` | Extend httpcache with range resume, verify and progress; do not add a second client |
| Two sha256 helpers | `src/internal/digest`, `lake.Manifest.Checksum` | `digest` only |

## Part A: the look

### The progress event contract

One event type, versioned, as JSON lines. It is what `crawl.Progress` already is, with the
iohr shape where it fits. A crawl run with `--progress=json` writes one line per event on
stderr, so another tool (the UI, the site, a CI log) can read it.

```json
{"event":"progress","v":1,"scope":"github.com/inorbithr/ahto","phase":"blobs",
 "done":120000,"total":3496889,"failed":0,"queued":0,"bytes":0,"detail":"files"}
```

Rules, copied from iohr's contract:

- `event` is `progress`. `v` is 1. Fields are only added, never renamed or removed. A reader
  defaults a missing field and ignores an unknown one.
- `total` is absent until known. A bar needs it; without it the renderer shows a spinner
  and a count.
- `scope` is the input without credentials (`git.Redact`, as `crawl.Progress.Input` today).
  A line holds counts and the input, never a file path from the repository or a secret.
- Other events: `{"event":"phase_end","phase":...,"status":"ok|warn|fail","took_ms":...}`
  closes a phase, so the renderer can print its end mark and a log can keep it. A `warn` is
  for a phase that finished with a problem the run survives (the crawl warns today when the
  derive fails; it should say so in this mark).

Phases map to the stages ahto has, grouped into the five the owner named, so the display is
short and the detail stays in `detail`:

| Phase | Stages it covers | Done and total count |
|---|---|---|
| `clone` | discover, fetch, keep, list | git's own `(n/m)`; objects listed |
| `blobs` | read, diff, blobs | commits, trees, blobs read |
| `parse` | parse | files |
| `derive` | derive | rows or functions |
| `publish` | write, publish | tables written |

A new phase is also used by downloads, see Part B: `download` and `verify`, with `bytes` and
`total` in bytes. The `Stage` constants stay as they are (they are the finer grain that
`detail` and the logs keep); a `Phase` field is added to `crawl.Progress`, and the old fields
are unchanged, so nothing that reads them breaks.

### The renderer and the fallbacks

One package, `src/ui` (name open), with a small surface, all on stderr:

- `Mode`: `Fancy` or `Plain`, from the same pure rule as iohr: stderr is a terminal, not
  `--json`, `NO_COLOR` unset or empty, `TERM` neither unset nor `dumb`. One place; the logger
  asks it too. `--progress=auto|plain|json` overrides it, default `auto`.
- Fancy: an intro line, a spinner per phase that ends with an ok, warn or fail mark and the
  time, a bar when `total` is known (cells, percent, rate, ETA), a note box for the summary at
  the end, and `Confirm` and `Select` for questions. Log lines go above the live area, as
  `statusWriter` does today.
- Plain: one line per phase start and end, progress at most once a minute (what `crawlView`
  does off a terminal today). No escape codes, no questions.
- JSON: the event lines above, nothing else on stderr from the renderer.
- stdout stays data only. A pipe, `--json` or CI never sees a question; a command that needs
  one takes a flag (`--yes`, `--no-download`) and fails with a clear message if it would have
  had to ask.
- Colours: the `inorbit` theme from iohr's `themes.json` (table above), as ANSI-256
  values (no truecolor detection: the theme scope keeps the palette only), else none. Accent amber
  `#ff9e1b` for the active phase and the bar, green ok, yellow warn, red fail, muted grey for
  detail and time. Marks: a check, a warning triangle, a cross, and a Braille spinner. No
  ASCII-mark or locale fallback in chunk 1: the plain mode is the fallback.
- Width: cut to the terminal width as `crawlView.fit` does, and redraw on a resize signal.
- Windows: a modern console needs virtual terminal processing turned on once
  (`SetConsoleMode` through `golang.org/x/sys/windows`, which `x/term` already imports on
  Windows); where it cannot be turned on the mode is Plain.

### Setup prompts

`ahto setup` today only wires agents. It gets, in order, and only in Fancy mode with a
terminal on stdin:

1. The agent registration it has now, with a spinner per agent and an ok, warn or fail mark.
2. "Download ahto's own crawl (about N MB)? [Y/n]", default yes. It is the small one.
3. A multi-select of the large ones: `golang/go (about N GB)`, `rust-lang/rust`,
   `torvalds/linux`, each off by default, each with its size from the manifest.
4. A note box at the end: what was done, where, and the next command to try.

Non-interactive: `ahto setup --download ahto` and `--download languages/go,languages/rust`
(or `--no-download`); with neither and no terminal, nothing is downloaded and nothing asks.
`--dry-run` lists what would be downloaded and the sizes.

### Which library

Checked on proxy.golang.org on 2026-12-03:

| Option | Latest | Notes |
|---|---|---|
| Hand-rolled on `golang.org/x/term` | v0.48.0 (2026-11-09), already in go.mod | no new dependency; `cli/progress.go` already does the status line, width and redraw |
| `charmbracelet/huh` | v1.0.1 (2026-11-30) | forms; pulls bubbletea, bubbles, lipgloss and the rest of the Charm stack |
| `charmbracelet/lipgloss` | v1.1.1 (2026-11-30) | styles and layout only; brings its colour-profile and width libraries |
| `charmbracelet/bubbletea` | v1.3.11 (2026-11-30) | a full-screen event loop; fights with log lines written to stderr by other goroutines |
| `charmbracelet/bubbles` | v1.0.1 (2026-11-30) | spinner, progress, on top of bubbletea |
| `mattn/go-isatty` | v0.0.24 (2026-07-23), already indirect | x/term does the same |

Recommendation: **hand-roll the renderer on `x/term`**, with no Charm dependency.

- ahto builds a static binary and ships it per target (SDK ADR 0010 style packaging is later
  work). Fewer dependencies keep the binary, the SBOM and the supply-chain review small. The
  binary-size cost of the Charm stack is not measured here; chunk 0 measures it on the real
  build before this recommendation is final, and it is the first thing that would change it.
- Output is not a screen. ahto's commands write logs, progress and data while they run, from
  several goroutines. A bubbletea program owns the terminal and wants every write to go
  through its model; `statusWriter` already solves the one thing we need (a live area under
  the log lines) in 40 lines.
- The surface we need is small: styled text, one status area, a bar, a spinner, one Confirm
  and one multi-select. The multi-select and Confirm need raw key input; `x/term` has
  `MakeRaw` and `ReadPassword` on every platform ahto targets, and ahto reads nothing else.
- NO_COLOR and `TERM=dumb` are a few lines in `Mode`, in one place, and the logger can share
  it. A library's own colour detection is a second opinion that can disagree.
- Windows: `x/term` and `x/sys/windows` are enough for raw mode and VT enable. A library does
  not remove the need to test on a real console.
- Cost of this choice: we write and test the key handling for the two prompts ourselves. If
  prompts grow beyond setup (a wizard like iohr's `init`), re-open this and take `huh` for the
  forms only, behind the `Mode` check, so a pipe never loads it.

## Part B: downloadable crawl results

### What is published

Two prefixes in one R2 bucket, public read through a custom domain on Cloudflare (no
egress fee, see Cost):

```
ahto/<version>/manifest.json
ahto/<version>/manifest.sig
ahto/<version>/files/<lake-relative path>      (the parquet files and seen indexes)
ahto/latest.json                               (signed pointer: the newest version)

languages/<name>/<commit>/manifest.json
languages/<name>/<commit>/manifest.sig
languages/<name>/<commit>/files/<lake-relative path>
languages/<name>/latest.json
languages/index.json                           (names, sizes, commits; for the setup menu)
```

`<version>` is ahto's release tag. `<name>` is `go`, `rust`, `kernel`, more later.
`<commit>` is the source repository's commit that the crawl's default branch pointed at.
Files are the lake's own published files, not a tarball: they are immutable and named by run,
so a later version re-uses unchanged objects (the uploader skips a key that exists with the
same sha256), a download can run in parallel and resume per file, and each file is verified as
it lands.

### The manifest

`manifest.json` is a new, small document (not `lake.Manifest`, which is the lake's own):

```json
{
  "kind": "ahto.crawl.bundle", "v": 1,
  "name": "go", "source": "github.com/golang/go", "source_commit": "<40 hex>",
  "crawled_at": "2026-12-03T00:00:00Z",
  "ahto_version": "v0.1.6", "storage_schema_version": 1, "lake_format": 1,
  "bytes_total": 7500000000, "rows_total": 0,
  "files": [{"path": "tables/commits/run-x.parquet", "bytes": 123, "sha256": "<64 hex>"}],
  "lake_manifest": "manifest/00000012.json"
}
```

- `storage_schema_version` is `lake.SchemaVersion` of the ahto that built it. The client
  refuses a bundle whose number is newer than its own (the same rule as `lake.Open`), and
  for an older one says how to upgrade it or fetch a newer bundle. This is the field that
  keeps a bundle from being opened by a binary that would misread it.
- Fields are only added. A client ignores what it does not know, and refuses a bundle whose
  `v` is higher than it reads.
- The listing `languages/index.json` carries each bundle's `bytes_total` so setup can show
  the size before anything is downloaded.

### Signing

The publisher signs the exact bytes of `manifest.json` with an ed25519 key over its own
domain prefix, `ahto/crawl-bundle/v1` (the pattern of `ahto/p2p-invite/v1`), and writes the
signature to `manifest.sig` with the key id. `latest.json` and `index.json` are signed the
same way, with their own prefixes, so a signature for one cannot pass for another.

Which key: the release job and the demo server publish as ahto, not as a user, so the key is
a **publisher key** held by InOrbit, not a network member's node key. It uses the same
primitives as RFC 0014's key-based identity (`p2p.Ed25519`, the fingerprint format with its
type byte) so there is one key format in ahto. The public key is compiled into the ahto
binary and listed in the release notes, so a client does not trust the bucket for it. Rotation
is a new binary with the old and new key both accepted for one release. Whether the publisher
key becomes a member of a guardian-quorum network (RFC 0014) or stays a plain key is an open
question for the owner.

Why sign at all, with sha256 in the manifest: a bucket (or a custom domain, or a token) that
is taken over could serve a manifest with matching hashes of bad files. The signature ties the
list of hashes to a key the bucket does not hold.

### Verify before open

The client, in order, writing to a staging directory next to the lake, never into it:

1. Fetch `latest.json` (or the named version) and `manifest.json` and `manifest.sig`; verify the
   signature against the compiled-in key. Fail: stop, nothing written.
2. Check `storage_schema_version`, `v`, `ahto_version` floor and free disk space against
   `bytes_total` (and say so before the download starts).
3. Download each file (parallel, range-resumable, ETag as `httpcache` does), hashing as it
   streams (`digest.Reader`), and compare size and sha256 with the manifest. A mismatch
   deletes that file and retries once, then fails.
4. Run `Lake.Verify` on the staged lake (rows and sizes against the lake manifest), on top of
   the sha256 check.
5. Only then `atomicfile`-style rename the staged directory to its place (a new location, see
   below), and sync the directory. A killed download leaves only the staging directory, which
   the next run resumes or removes.

A bundle that fails any step is never opened.

### Where a download goes

As a **location** (`src/lake/locations.go`): a whole lake of its own beside the user's own
lake, for example `<data>/bundles/ahto` and `<data>/bundles/languages/go`. No merge of two
lakes is needed, and nothing the user crawled is touched. `OpenAll` already reads many lakes.
Whether queries across the user's lake and a downloaded one work without extra work is not
checked here and is chunk 5's first test.

### Incremental crawl after a download

**Does it work today? Partly, by reading the code; not run.** What is true from the code
(`src/crawl/crawl.go`, `src/crawl/ingest.go`, `src/lake/manifest.go`, read 2026-12-03):

- A lake that ships `repos[id].complete_tips`, `diffed` and the `seen` indexes carries what a
  later crawl uses to skip work: it lists only objects not reachable from the complete tips
  (`RevListObjects` with those tips excluded, `ingest.go` line 210 and after), and a commit
  already in the seen index is not diffed or written again.
- A crawl always fetches into the bare mirror `git/<repo_id>.git` first
  (`crawl.go`, fetch stage, `InitMirror` then `Fetch`). A bundle without that mirror starts
  with an empty one, so the first crawl after a download **fetches the whole history again**
  (a full clone, 7 GB class of transfer for the kernel; minutes for go) before it excludes
  the tips. It then reads and writes only the new commits. So the result is right, the
  network cost is a full fetch, and the parse cost is the increment.
- The short-cut at `crawl.go` line 137 (nothing new: publish the same state) needs the mirror
  not to be shallow and the snapshot to match; with a fresh mirror it will not fire.
- If a complete tip is gone from the remote (force-push), the exclude has an object that no
  mirror can have. What `RevListObjects` does with an unknown exclude is not tested here.

So: **correct, but it pays a full fetch, and one edge (a vanished tip) is unverified.** Options,
for the owner to pick in the open questions:

1. Ship the bare mirror as a second, optional file set (`mirror/`), always for `ahto/` (it is
   small), opt-in for the big ones. A download then continues like a normal lake.
2. Ship no mirror; fetch with a depth or a `--shallow-since` bounded by the bundle's
   `source_commit` date. That needs the crawl to treat a shallow mirror with complete tips
   correctly, which `crawl.go` line 137 and `ingest.go` lines 234 to 243 handle only for
   shallow commits, not for this case.
3. Say plainly that a downloaded bundle is a snapshot at its commit, and a crawl of the same
   repository goes into the user's own lake.

Recommendation: 1 for `ahto/`, 3 for the big ones in the first release, and chunk 5 proves
the claim above with a real test (download, crawl, count the rows read) before anything is
promised in the docs.

### Who publishes

- **`ahto/<version>/`**: the release job (`.github/workflows/release.yml`), after the binaries
  are built. It crawls ahto's own repository at the release tag with the built binary, so
  the bundle's `storage_schema_version` is exactly the binary's, signs the manifest, and
  uploads. The signing key and the R2 token are repository secrets the owner creates. The job
  change needs a workflow audit before it is merged (the `.github` rule), so it is its own PR.
- **`languages/<name>/<commit>/`**: the demo server (`atlas/studies/0007-demo-server.md`),
  which already crawls go, rust and the kernel on an hourly lake schedule. A timer job
  publishes a bundle when a language's tip moved and a minimum interval has passed (default
  weekly), and keeps the last N. The kernel crawl is 57 minutes and a 33 GB lake, so it runs
  rarely and never during a deploy. The job reads the lake read-only and never exposes the
  signing key to the web process.
- A manifest from either publisher is the same document; only the key and the job differ.

### Cost (R2 prices read 2026-12-03 on developers.cloudflare.com/r2/pricing)

- Storage: $0.015 per GB-month, standard. Free tier: 10 GB-month. Egress to the internet: no
  charge. Class A (writes): $4.50 per million. Class B (reads): $0.36 per million; free tier
  1 million and 10 million a month.
- Storage, steady: the kernel lake at 33 GB, one kept version, is about $0.50 a month
  ($0.015 x 33). Three languages with two kept versions each is on the order of 100 GB, about
  $1.50 a month. `ahto/` per release is small (the Go and Rust sizes still to measure). These
  are estimates from the 2026-11-24 lake size; chunk 4 replaces them with measured numbers.
- Requests: one download is one request per file (thousands for a big lake). A hundred
  downloads of the kernel a month is well under the free Class B allowance. Uploads are
  Class A, once per version, and skipped for unchanged files.
- No egress charge is the reason R2 fits: a 33 GB download costs the project nothing in
  bandwidth. A bucket behind a public custom domain should have a rate limit and a cache rule
  on Cloudflare so a scraper cannot run the request count up.

## Not in scope

- Building any of it. This is the design; chunks below are the build, each its own PR.
- Hosting other users' lakes, or any upload from a user. Only InOrbit's publisher key signs.
- Merging a downloaded lake into the user's lake (no code merges two lakes today).
- Private repositories. Only public repositories are published.
- A new UI page. The web UI may later read the same progress lines; it is not designed here.
- Creating the bucket, the domain, the token or the key. They are the owner's.
- Packaging (Homebrew, APT, winget). That stays with the release-packaging plan.
- Replacing the logger. The logger shares the `Mode` rule and keeps its own format.

## Owner's read and the publisher design (2026-12-03)

The owner read this RFC on 2026-12-03 and approved the direction. The bucket, the domain,
the tokens and the publisher key are the owner's to create; this repository holds none of
them. The public base URL is **`lake.ahto.dev`**: `https://lake.ahto.dev/<key>` for every key
in this document. Two more asks came with the approval: look at how the other InOrbit
projects push to R2 and do it better if we can, and keep the theme work small.

### How the InOrbit side pushes to R2 (finding, 2026-12-03)

- The company infrastructure repository keeps Terraform state in an R2 bucket in the EU
  jurisdiction, through the S3 backend. Credentials are an access key id and a secret in the
  environment (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`), kept in a cluster Secret and
  never on disk or on a command line. The endpoint is the account's `r2.cloudflarestorage.com`
  S3 URL (the EU jurisdiction has its own `eu.` form of it).
- The packages host is already on R2 (RFC 0021 there). The websites are not: they go to
  Cloudflare Workers static assets with `wrangler deploy`, not into a bucket.
- A search of the build server found nothing that pushes to R2 from a system path.
- So the existing practice is: the S3 API, one scoped key pair, credentials from the
  environment, never in a flag. There is no content-addressed uploader, no skip of objects
  already present, and no signed manifest anywhere. Those three are what ahto adds.

### What ahto does better, and the publisher that follows

| Existing practice | Publisher in chunk 6 | Why |
| --- | --- | --- |
| Overwrite by path | Objects named by content: `objects/<sha[:2]>/<sha256>` | An object never changes, so it is cached for a year, and two bundles that share a file share the object. |
| Upload everything | HEAD first, skip an object that is there at the same size; PUT with `If-None-Match: *` for the rest | A re-run, or a resumed one, sends only what is missing. |
| Trust the transfer | The sha256 of each body is signed into the request (`x-amz-content-sha256`) and R2 refuses a body that differs | A file that changes while uploading is never stored. |
| State changes in place | Objects first, then `manifest.json` and `manifest.sig`, then `latest.json` last | `latest.json` is the only thing that moves. A failed run leaves unreferenced objects and no broken bundle. |
| Tooling per case (Terraform, wrangler) | One small S3 V4 client in the standard library, tested against the AWS published vector | No cloud SDK added to a binary that has none. |

This **replaces the `files/<lake-relative path>` layout** of "What is published" above. Files
are stored once under `objects/`, and each bundle's manifest maps lake-relative paths to
object hashes. Dedupe across versions and across languages is then free, and the "skip"
check needs only a key and a size. The bundle layout becomes:

```
objects/<sha[:2]>/<sha256>                    (shared by every bundle; immutable)
<prefix>/<id>/manifest.json                   (path -> sha256 and bytes; signed)
<prefix>/<id>/manifest.sig
<prefix>/latest.json                          (signed pointer; the only mutable key)
```

Signing keeps the key format ahto already has: the publisher key is a libp2p ed25519 key
file (`p2p.LoadKey`), and signatures are over a domain prefix then the document
(`ahto/crawl-bundle/v1`, `ahto/crawl-latest/v1`), so a manifest signature never verifies as
a pointer. `latest.json` carries its signature inside the same object, so a reader cannot
pair a new pointer with an old signature. Credentials come only from environment
variables, never from flags, and no output or error prints them. For R2 (issue 533) the
publisher takes a Cloudflare API token, the account id and the parent access key id
(`AHTO_PUBLISH_R2_API_TOKEN`, `_ACCOUNT_ID`, `_PARENT_KEY_ID`) and calls `POST
/accounts/{account}/r2/temp-access-credentials` for credentials with an `actions` list (HeadObject, GetObject, PutObject and the six multipart actions; no delete, so not `object-read-write`), one hour,
limited to the bucket and the prefixes `objects/` and `<prefix>/`. It signs every request with
the returned key and `x-amz-security-token`. The Client asks a credentials source on every
request, and the R2 source fetches new credentials five minutes before expiry, so an upload
longer than one TTL keeps valid credentials. Source: Cloudflare API reference, R2 temporary
credentials, https://developers.cloudflare.com/api/resources/r2/subresources/temporary_credentials/methods/create/
(fetched 2026-12-03; the body field is `bucket`, one name). The old pair
`AHTO_PUBLISH_S3_ACCESS_KEY_ID` and `_SECRET_ACCESS_KEY` is gone (issue 562, owner's call
2026-12-03): the three R2 settings are required, and there is no MinIO or S3 path.

Multipart upload (issue #532, 2026-12-03). One PUT holds at most 5 GiB, so `objstore.Put`
sends any object above 64 MiB as an S3 multipart upload: CreateMultipartUpload,
one UploadPart per part, CompleteMultipartUpload, and
AbortMultipartUpload when the data is wrong or the server refuses a request. Sizes to plan for:
a lake built from a large repository is about 33 GB (2026-11-24), and the lake rolls
a table to a new file only after `lake.parquet.max_file_rows` (10,000,000, `src/lake/settings.go`)
rows. Such a repository has about 3.2 million blobs, under that cap, so its blobs table is one
file per run and the largest object is bounded by the 33 GB lake, well above 5 GiB. Part size: 64 MiB by default.
S3 and R2 allow 5 MiB to 5 GiB per part and at most 10,000 parts; 64 MiB gives about 500 parts
for 33 GB, reaches 625 GiB before the cap, resends at most 64 MiB after a lost part, and costs
64 MiB of memory per object in flight. A file that would need over 10,000 parts gets bigger
parts (whole MiB), up to the 5 TiB object limit. Every part is signed with its own sha256
(`X-Amz-Content-Sha256`) and sent with `Content-MD5` (see the 2026-12-08 entry: R2 refuses
`x-amz-checksum-sha256`); the file is also hashed as it
is read and must equal the manifest sha256 and size before Complete, so a file that changed
after it was hashed is never stored. Resume: the client lists open uploads of the key
(ListMultipartUploads), takes the newest, lists its parts, and skips each part whose size and
md5 ETag match; an interrupted run is simply run again. An upload that failed in transit is kept
for that resume (a bucket lifecycle rule should expire old ones); one that failed on bad data or
a 4xx is aborted; a 200 answer to Complete that carries an error of InternalError,
ServiceUnavailable or SlowDown counts as a 5xx and keeps the upload. The listings of uploads
and of parts are read page by page, and the read of the file stops at one byte over the signed
size. The publisher has not been run against the live bucket. Not proven live:
that R2 returns ChecksumSHA256 in ListParts (without it every part is sent again, which is
safe) and that R2 honours If-None-Match on CompleteMultipartUpload (without it an IfAbsent
publish of a large object could overwrite); both are in #551, and the lifecycle rule for old
incomplete uploads is #552.

### Theme scope (owner: "careful with introducing it")

From the iohr CLI look, ahto takes only:

- the colours (the `inorbit` theme's palette, as plain ANSI-256 or truecolor values);
- the ok, warn and fail marks;
- one spinner and one bar;
- the plain fallback for a non-TTY output, `NO_COLOR` and `TERM=dumb`;
- the JSON progress events.

Nothing else comes across: no layout engine, no pane or table system, no theme file format,
no animation set. If a piece is not in that list it is not in chunk 1.

## Open questions for the owner

Answered on 2026-12-03 are marked **answered**. The rest stay open and block only the chunk
named.

1. **Bucket and credentials.** **Answered:** the owner creates the bucket, the domain
   (`lake.ahto.dev`), the tokens and the publisher key. Still to settle with them: the
   bucket's jurisdiction (EU, as the company state bucket, or default), one write token for
   the release job and one for the demo server, and where the offline copy of the key lives.
   I will not create or hold any of them.
2. **Publisher key and RFC 0014.** Decided on 2026-12-06: one plain publisher key, compiled
   in at release through `AHTO_BUNDLE_KEY`. A rekey ships a release with the new public half;
   readers can still add keys with `--key` or `AHTO_BUNDLE_TRUSTED_KEYS`. A guardian quorum
   can come later.
3. **Incremental after a download.** Open. Option 1, 2 or 3 above? Do you want the mirror
   shipped for `ahto/` (small), and is a snapshot-only bundle acceptable for the big ones?
4. **Which languages first, and how many versions kept.** Open. go, rust and kernel from the
   demo server; the rest later. How many commits per language stay in the bucket?
5. **How often languages republish.** Open. Weekly by default in this RFC; the kernel monthly?
6. **Setup default.** Open. Yes for ahto's own crawl, as asked. Should it be skipped when the
   user already has `ahto` in their lake?
7. **Library.** Open. Accept the hand-rolled renderer on `x/term`, pending the size
   measurement in chunk 0? The theme scope above is the limit on what it draws.
8. **Brand.** **Answered in part:** the owner wants only colours, marks, one spinner and one
   bar, the plain fallback and JSON events from the iohr look. Confirm that the `inorbit`
   theme colours are the ones to use.
9. **Public base URL.** **Answered:** `lake.ahto.dev`.
10. **Direction.** **Answered:** approved on 2026-12-03, with the shared `objects/` layout
    above in place of `files/<path>`.

## Chunk plan

Each chunk is its own PR with a few grouped tests, in this order (each one ships value alone).

0. **Measure.** Binary size and build time with and without the Charm stack on the real
   build (one throwaway branch, deleted after); Go and Rust lake sizes on the demo server.
   Output: numbers in this RFC. Settles the library question.
1. **`src/ui` core.** `Mode`, theme, marks with ASCII fallbacks, status area (move
   `statusWriter`), `Spinner` and `Bar`, a duration and size formatter. Logger asks `Mode`.
   Tests: mode matrix (tty, `--json`, `NO_COLOR`, `TERM=dumb`, no `COLORTERM`), golden output
   for plain and for fancy at fixed width.
2. **Event contract.** Add `Phase`, the `phase_end` event, `--progress=json`; keep every old
   field. Move `crawlView` onto `src/ui` (delete its own draw code); advisory and `agent`
   `printEvent` use the same type. Tests: a JSON line parses with an unknown field added;
   the five phases appear in order on a small crawl; the plain log lines are unchanged.
3. **Prompts and setup.** `Confirm` and `Select` on `x/term` raw mode; replace `bench`'s
   `Run? [y/N]`; `ahto setup` spinners, note box, `--yes`, `--no-download`. Tests: never asks
   without a terminal, `--dry-run` output, a keystroke script through a pty.
4. **Manifest and signing.** The bundle manifest type, `ahto/crawl-bundle/v1` signing and
   verify with the compiled-in key, a `bundle` command to build a manifest from a lake (the
   publisher side, no upload yet). Tests: tampered file, tampered manifest, wrong key, newer
   schema, newer `v`, unknown field.
5. **Download and verify.** Extend `httpcache` with range resume, per-file sha256 and
   progress events; stage, verify (`Lake.Verify`), rename into a location; `ahto setup` and
   `ahto bundle pull`. Tests against a local HTTP server: resume after a cut, bad hash, low
   disk. First tests also answer: queries across two lakes, and a crawl after a download
   (rows read, bytes fetched), which settle the incremental question for real.
6. **Publishers.** The upload step for the release job (own PR, workflow audit) and the demo
   server timer. Uses the owner's bucket and keys; not started before question 1 is answered.
7. **Docs.** `docs/getting-started.md`, `docs/commands.md` and `docs/lake.md` get the new
   flags and the download flow; the site's install page mentions it.

## What was built

2026-12-03, this RFC: the owner's read, the R2 finding, the publisher design and the theme
scope (section above). Docs only.

2026-12-03, publisher (PR #536, closes #527): `ahto bundle publish` and `ahto bundle key`;
`src/objstore` (S3 V4 client, checked against the AWS published example); `src/bundle`
(manifest from the lake, ed25519 signing with domain prefixes, `Publisher` with a worker pool,
HEAD skip, fail-fast, dry run). Proven with a fake S3 that verifies every signature and body
hash: objects before the manifest, `latest.json` last; a failed object means no manifest; a
re-run skips present objects; no secret in output; sign/verify tamper, wrong key and domain
separation. Not proven live. Follow-ups: #531 release job, #533 scoped
credentials, #534 demo timer, #535 download side.

2026-12-03, download side (closes #535 and #526): `ahto bundle fetch` and `bundle.Fetcher`.
It reads `latest.json`, checks `ManifestSHA256` against the fetched manifest, verifies both
signatures with `VerifyLatest` and `Verify` against trusted keys, checks the manifest (kind,
schema, path safety, sizes, lake manifest present), downloads files in parallel into a staging
directory next to the destination with a size and sha256 check and a retry, runs `Lake.Verify`
on the staging directory, then swaps it in (see the review round below).
Plain http is accepted only for loopback. the fetch
reader lives in `src/bundle` (its client timeout is being changed on another branch);
`src/objstore` later shares its retry loop with it through `src/retry` (see the fetch
follow-ups entry below). Keys come from `--key`,
`AHTO_BUNDLE_TRUSTED_KEYS` or a compiled-in list that is empty until the publisher key exists
(open question 2). Proven with a real crawled lake served by an HTTP test server: a good fetch
opens and verifies; refused with the old directory unchanged and nothing left beside it: bad
signature, wrong manifest hash, manifest edited after signing, corrupted object of the right
size, truncated object, interrupted download, missing object, no `latest.json`, no trusted key,
plain http to a remote host. Incremental crawl after a download: the test adds two commits to
the source and crawls into the downloaded lake; the crawl re-fetches the full history (the
bundle has no mirror) but reads and writes only the two new commits. Not built: the setup
prompt (needs chunk 3's prompt code, so there is no `ahto setup --download` yet) and a
free-disk check before downloading.

2026-12-03, review round on the download side (PR #549). Redirects: the HTTP client now
applies the base URL's scheme rule to every redirect target (https, or http to loopback), so
an https base cannot be sent to plain http on a remote host. Race: a fetch takes an flock on
`<parent>/.fetch-<name>.lock` (the lake's own lock helper, now exported as `lake.LockFile`)
from before the first request until after the install, so two fetches into one destination
run one after the other; a waiting fetch gives up when its context ends. The install swaps an
existing destination with the staged directory in one step (`renameat2` RENAME_EXCHANGE on
Linux, `renamex_np` RENAME_SWAP on macOS), so destination is never absent there; where the swap
is not available it moves the old one aside and puts it back on failure, which leaves a short
window without the directory (the lock still stops other fetches, not other programs). The
lock file is left in place on purpose (removing it would reopen a race). Not guaranteed: a
program that reads or writes the destination while a fetch replaces it is not locked out.
Data dir: one derivation in `lakedir` (`Bundles`, `DefaultWriteToken`) on `datadir.Join`.

2026-12-03, second review round (PR #549). Windows: the lake lock was a stub there that always
failed, so a fetch on Windows died with a misleading "another fetch is running". The lock is now
one wait loop in `src/lake/lock.go` with a per-system `tryLock`: `flock` on unix, `LockFileEx`
(exclusive, fail immediately, one byte far past any data so the holder note stays readable) on
Windows, and on any other system an error that says file locking is not supported there. The
lake writer takes the same lock (`layout.go`), so it had the same Windows gap and is fixed by
the same change; other Windows gaps in the writer were not checked. Tests: the install fallback
(the one-step swap forced to fail) is tested both ways: the old lake is moved aside and
removed, and when the second rename fails the old lake is back whole. The lock proof is
`TestFetchWaitsForTheDestinationLock`, which now fails if the lock is skipped or its error
ignored (it checks the error names the running fetch and that no request was made while the
lock was held); the concurrent-fetch test passes without the lock and proves only that two
fetches end in a whole lake.
No key: the error names `--key` and `AHTO_BUNDLE_TRUSTED_KEYS`. Follow-ups filed: #557 setup
prompt, #558 free-disk check, #559 compile in the publisher key, #560 one retry helper.

2026-12-03, demo timer (chunk 6, #534, closes it): `ahto bundle publish` was missing the
three things a timer needs, so they are in the command, in Go, tested, not in shell.
`--state-file` remembers the last publish (a digest of every live repository's complete tips,
the time, the ids). A run publishes only when that digest moved (`TipsOf`) and
`--min-interval` has passed (`State.Due`), checked from the lake manifest before any file is
hashed, so a skip on the kernel lake costs nothing. `--keep N` deletes the manifest and
signature of the oldest ids (`objstore.Client.Delete`, `Publisher.Prune`); the shared objects
stay, because a reference count across `ahto/` and `languages/` is needed to remove them (a
follow-up). The lake opens in `lake.Read`: no lock, no write. `scripts/bundle-publish.sh`
loops over `AHTO_PUBLISH_BUNDLES` (`go=<lake dir> ...`, prefix `languages/<name>`), and
`scripts/demo-server.sh` adds `ahto-bundle.service` and `.timer` (nightly, one run at a
time, 168h minimum). The unit runs as the `ahto-publish` user, which reads the lake through
the `ahto` group on read-only paths; the key and the bucket credentials live in
`/etc/ahto/publish.env` (0640 root:ahto-publish, made by the owner), so the web process's
user cannot read them. With no env file the unit is skipped (`ConditionPathExists`); with
one and no `AHTO_PUBLISH_BUNDLES` the script exits 0. Proven: tip digest ignores order and
removed repositories, schedule table (first, unchanged, too soon, due), state round trip,
prune against a fake bucket, and a CLI run through crawl, publish, skip, skip too soon,
publish and prune. Not proven live: the owner's bucket and key do not exist, and the demo
holds one lake, so the per-language lake directories in `AHTO_PUBLISH_BUNDLES` must exist
first.

2026-12-03, demo timer review fixes (#546): the review found the group read of the lake was
not real. The lake's folders were 0750 but every file went through `atomicfile.Create`, which
is 0600, so the `ahto-publish` user could not read a parquet file, a manifest or a seen
index. Decision: `atomicfile.CreateShared` and `WriteInShared` (0640 less the umask) for the
lake's own files (parquet writer, manifests, `current`, marker, seen indexes); the lock file
and every other durable file (keys, sessions, caches) stay 0600. `UMask=0027` on `ahto.service`
and `ahto-advisories.service` covers files DuckDB's COPY writes, and `demo-server.sh` runs
`chmod -R g+rX` on `/var/lib/ahto/lake` only (not the identity files beside it) once before the
timer is enabled. Proven by `TestLakeIsGroupReadable` (a crawl under umask 027: every folder
group-enterable, every file but the lock group-readable) and `TestSharedModeIsGroupReadable`.
Also: an empty lake is never due (`TipsOf` returns "" and `Due` refuses it), `State.Add`
moves a reused id to the end so `Prune` cannot delete the newest bundle, and `State.Save`
syncs the temporary file and the folder before and after the rename. A failed-unit alert for
`ahto-bundle.service` is a follow-up issue, not built.

2026-12-03, fetch follow-ups (closes #558, #559, #560; stacks on the fetch PR #549).
Asked: check free disk before downloading, compile in the publisher key, fold the two retry
loops into one. Found: two retry loops (`objstore.Client.do`, linear 250 ms steps, and
`Fetcher.get` and `Fetcher.file`, doubling steps, each with its own attempts and sleep
fields); and a free-space call already in `src/nodestats` (`filesystem`, unix only, nil
elsewhere), plus `src/sandbox/firecracker/jail_linux.go`, which asks Statfs for its own need
and was left alone (Linux only, different question).
Built:
- #560: `src/retry` (`Policy.Do`: attempts, doubling pause from 250 ms, stops when the context
  ends, the callback says whether an error is retryable). The wait is `tick.Sleep` (the one
  cancellable timer, also used by `src/lake`), so a cancel cuts a pause short; each pause is capped at 5 s and the shift
  is guarded against overflow (review round 1). `objstore.Client.do` and the
  fetcher use it; both loops and the fetcher's `attempts` and `wait` are deleted. One change
  in behaviour: objstore pauses double (250, 500 ms) where they were linear (250, 500, 750).
- #558: `src/internal/diskfree` (`Usage`: unix Statfs, Windows GetDiskFreeSpaceEx, nothing
  elsewhere). `nodestats` now calls it, so its private copy is gone. `Fetcher` checks the
  volume of the staging directory against `BytesTotal + BytesTotal/10` before the first
  object and refuses with the numbers and a hint; a system that does not report space goes
  on. The old lake already sits on the volume, so only the staged copy is counted.
- #559: `cli.publisherKey`, a string that is empty in the repository and is set at release
  with `-ldflags -X github.com/inorbithr/ahto/cli.publisherKey=ed25519:<base64>`;
  `scripts/build.sh` passes it from `AHTO_BUNDLE_KEY` when that is set. It replaces the empty
  `trustedBundleKeys` list. Unset: today's behaviour (a key must come from `--key` or
  `AHTO_BUNDLE_TRUSTED_KEYS`, else the error names both). Set: a plain `bundle fetch` trusts
  it, and an unsigned or wrongly signed latest.json or manifest is refused (tested).
  No key is invented or committed; the owner creates it (open question 2).
  Rotation: build with the new public key, keep publishing under the old key until clients
  have updated (a fetch trusts the compiled key plus any `--key`), then switch the signing
  key; a client on the old key can bridge with `--key` of the new one.
Not proven live. The race run was on a scratch clone on the build server.
2026-12-03, publisher review leftovers (fix/bundle-review-leftovers, refs #535): `latest.sig`
removed from the package doc (the signature is embedded in `latest.json`); `objstore` now uses
a client with a 2 hour timeout instead of `http.DefaultClient`, and its retry wait ends when
the context does (tested); `bundle.Build` tests for a size mismatch and for names that escape
the bundle root; the missing-settings check moved to `checkPublishEnv` and is tested to name
variables and never values; `Publisher.Now` kept, it is the same clock injection the repo uses
elsewhere (`source`, `depwatch`, `task`), and is now commented as such. The download side
(#535) must check `latest.json`'s `ManifestSHA256` against the manifest it fetches.

2026-12-03, multipart (PR for #532): `src/objstore/multipart.go` (create, part, list, complete,
abort, resume by part, part size rules), `src/objstore/objstoretest` (one in-memory S3 that
checks signatures with the query string, signed body hashes and part checksums; the bundle
tests now use it instead of their own copy). Proven against that fake: parts and order,
resume skipping a matching part and resending a wrong one, abort on a changed file and on a
refused part, `If-None-Match` on Complete, a publish of a multi-part object and its re-run
skip. Review round: the fake now refuses parts under 5 MiB except the last, requires the
SHA256 checksum declaration and a checksum on every part, and can omit ChecksumSHA256 in
ListParts, page its listings and fail Complete inside a 200; resume resends parts the listing
cannot vouch for; the upload listing is paged; the file read is bounded by the signed size;
transport errors no longer show the internal query marker; and two AWS documentation vectors
check the signer. Not proven live (#551, #552).

2026-12-03, release job (#531, refs #527): `release.yml` has a job `bundle` after `publish`. Superseded by the #562 entry below (now environment secrets, see #597).
It crawls ahto at the tag into a temp data dir with the linux/amd64 release binary and runs
`ahto bundle publish` (the only publish path), id = the tag. A failure never blocks the
release. Repository secrets it expects (the owner creates them, none exist yet):
`AHTO_PUBLISH_S3_ENDPOINT`, `AHTO_PUBLISH_S3_BUCKET`, `AHTO_PUBLISH_S3_ACCESS_KEY_ID`,
`AHTO_PUBLISH_S3_SECRET_ACCESS_KEY`, and `AHTO_PUBLISH_KEY` (the publisher key file's
contents; the job writes it to a 0600 temp file as `AHTO_PUBLISH_KEY_FILE` and deletes it).
`AHTO_PUBLISH_S3_REGION` stays at its default. With any secret absent the step logs the
missing names and skips. Checked with actionlint and zizmor (no findings). Not proven live.

2026-12-03, release job review fixes (#544): the release bundle publishes under `--prefix
ahto` (the per-repository layout, `ahto/latest.json`), so it never shares a pointer with the
demo timer (#546, `languages/<name>`). The binary is picked by name (`ahto-linux-amd64`) from
a pattern download, not by matrix index. A gate step checks the secrets and, when any is
missing, writes `::warning::` and a step-summary line naming them (never values); the crawl
step gets no secrets, and only the publish step has them. Skip path run in an empty env:
output in the PR. Not proven live.

2026-12-03, renderer (PR #530, closes #525): `src/ui` is the one renderer: the colour rule
(`Colors`: terminal, NO_COLOR unset, TERM not dumb), `Renderer` with one live line (spinner,
step, bar), ok/warn/fail marks, ANSI-256 theme colours, Plain and JSON modes, and the v1
progress event with a `Tracker`. `--progress=auto|plain|json` (env `AHTO_PROGRESS`).
`cli/progress.go`, `cli/security.go` and `cli/agent.go` print through it; the logger takes
its colour from the renderer's mode, so plain and json never colour log lines. Theme kept to
the scope above: no truecolor detection, no UTF-8 fallback. Proven with `src/ui` and
`src/logger` tests and the cli crawl view tests; not run in other terminal emulators or on Windows. Not folded (follow-ups): `cli/bench.go` `confirmRun`, `cli/setup.go` (#526).

2026-12-03, flaky `TestFailedObjectPublishesNoManifest` (#573): cause was in the test's fake bucket, not the publisher. When fail-fast cancels the other uploads, the client closes a request mid-body. the bucket fake's `ServeHTTP` ignored the `io.ReadAll` error, took the torn body, and `verify` reported "body does not match its signed sha256" with `t.Errorf`. Evidence: `go test -tags=duckdb_arrow -race -count=200 -run TestFailedObjectPublishesNoManifest ./src/bundle/` failed 5 of 200 runs before, 0 of 400 after. The publisher is not at fault: a torn request never reaches `objects`, so no partial object is stored or trusted, and the manifest is still withheld. Fix: on a body read error the fake drops the request, as a real bucket does, and still checks the hash of every complete body. One fake, no second one added. After #553 moved the fake into `src/objstore/objstoretest`, main already carried this same fix there (the read-error return), so this PR keeps only this record.

2026-12-03, bench prompt (#537, on PR #530's branch): `cli/bench.go` `confirmRun` and `stdinTerminal` are gone; `ui.Confirm` (`src/ui/confirm.go`) asks `Run? [y/N]` and takes the terminal check from `ui.Terminal`, the same stat rule the renderer uses, so there is no second isatty helper. Non-terminal stdin returns `ui.ErrNoTerminal` (bench still says pass `--yes`). Decided: the prompt does not apply `Colors` (NO_COLOR, TERM=dumb), because those say how to paint, not whether a person can answer; the prompt is plain text. No other stdin y/N prompt exists in `cli/` or `src/` (`cli/setup.go` is not on this branch, #526). Proven with `src/ui` unit tests (y, yes, n, empty, EOF; a pipe is refused without output) and the bench CLI test; not run on a real pty. `ui.Terminal` now asks `term.IsTerminal` instead of only the character-device bit: /dev/null is a character device and was taken for a terminal (found by the bench test, whose stdin is /dev/null).

2026-12-03, R2 settings only (#562): the release job's `bundle` steps pass `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_ACCOUNT_ID` and `AHTO_PUBLISH_R2_PARENT_KEY_ID` (to the publish step and the presence gate only; the crawl step has none) instead of the key pair, and the gate names them when unset. The key pair is removed from the code too: `publishSettings` in `cli/bundle.go` is the one reader (six names, one error that names the missing ones and no value), and `bundlePublish` always takes temporary credentials through the existing `objstore.TempSource` and `objstore.TempRequest` (r2temp.go, #545), so nothing was added to `src/objstore` and there is no second reader. Decided: a no-API storage path (MinIO, S3) is not a use case for the release or the demo timer, and two credential paths doubled the settings to test; a later need can come back as its own issue. The schedule test now runs through the `objstoretest` fake plus a small Cloudflare API fake and proves the session token signs every request. `docs/development.md`, `docs/commands.md`, `scripts/bundle-publish.sh` and the demo study name the new settings. The three R2 secrets already exist in the repository (checked by name, 2026-12-03). The same check found the endpoint and bucket are repository variables, not secrets, so the job now reads them as `vars.` (it read `secrets.` and would have skipped); `AHTO_PUBLISH_KEY` is not set yet. Not proven live: a tagged release.

2026-12-03, live check of the multipart upload (#551, Refs, not Closes). The three open
questions of #551 now have a check the owner or the release job runs once the bucket and the
tokens exist: `ahto bundle probe` (`mise run r2:probe`). It needs the same settings as publish
except the signing key file (`AHTO_PUBLISH_S3_ENDPOINT`, `_S3_BUCKET`, `AHTO_PUBLISH_R2_API_TOKEN`,
`_R2_ACCOUNT_ID`, `_R2_PARENT_KEY_ID`; names only, no value is read into this repository), and it
takes its short-lived credentials from `objstore.TempSource` limited to `objects/`. The
code is `objstore.Probe` (`src/objstore/probe.go`); the command reuses `publishClient` and
`needSettings`, which publish now shares. Under `objects/probe-<random>/` it
sends about 20 MiB in 5 MiB parts (5 for the list test, 5 for the failed Complete, two objects of 5 MiB + 1 KiB; about 10 MiB stay behind per run) and prints one line per question:

| Question | How it is asked | A "no" means |
| --- | --- | --- |
| ListParts returns each part's md5 as its ETag | open an upload, send one part with Content-MD5, ListParts | resume resends every part (safe, slower); the probe still passes |
| Complete honours If-None-Match: * | store an object by multipart with IfAbsent, then store another to the same key with IfAbsent; expect 412 (ErrExists) and the first object kept | an IfAbsent publish of a large object can overwrite |
| a failed Complete answers with a refusal the client maps | Complete with a wrong ETag; report status and code | the client would not abort, or would store a bad object |

An error inside a 200 answer to Complete cannot be provoked on demand, so that third question
forces the nearest failure and reports the status and code R2 returns (expected: 400
InvalidPart). The mapping of an in-200 `<Error>` to InternalError, ServiceUnavailable and
SlowDown (kept for resume) and any other code (aborted) is proven against the fake
(`Fake.FailComplete`, existing tests); it stays unobserved live until R2 sends one, and the
probe will not claim it. Temporary credentials have no delete right, so the probe aborts its
open uploads, tries to delete the completed objects, and when refused names the keys it
left (cleanup line, not a failure); the owner removes
`objects/probe-*`. The #552 lifecycle rule (`scripts/r2-lifecycle.json`) does not clean them: it aborts only incomplete multipart uploads, and the probe aborts its own open uploads, while the objects it leaves are completed; a rule that expires `objects/probe-` by age would (#613). Exit status is non-zero when an answer is not yes. Proven in a normal test run
against the fake: `src/objstore/probe_test.go` (all yes; no checksums gives "no"; ignored
If-None-Match gives "no"; undeletable keys are named) and `cli/bundle_probe_test.go` (the command
with the Cloudflare API faked and a session token required). **Pending: the live answers.**
Nothing has run against R2; the three answers go in this section, with the date, after the
owner's first run, and the decision on resume and IfAbsent follows from them.

2026-12-03, release environment (#597, refs #590, #562): the bundle job in `release.yml` runs in the `release` environment (`environment: release`; nothing else in the workflow changed). The four secrets are the ones #590 introduced: `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_ACCOUNT_ID`, `AHTO_PUBLISH_R2_PARENT_KEY_ID` and `AHTO_PUBLISH_KEY`. The owner creates the environment with a tag rule `v*` and moves those four into it. The R2 endpoint and bucket stay repository variables (`vars.AHTO_PUBLISH_S3_ENDPOINT`, `vars.AHTO_PUBLISH_S3_BUCKET`), which still reach an environment job. Not proven live: the owner sets up the environment.

2026-12-03, multipart lifecycle (#552, refs #527, #532): finding, R2 already has a default rule that expires incomplete multipart uploads 7 days after they start (Cloudflare "Object lifecycles", read 2026-12-03), so nothing leaks without ours; the explicit rule shortens it to 3 days. Decision: config is `scripts/r2-lifecycle.json` in the format of the R2 lifecycle API (`abortMultipartUploadsTransition`, `maxAge` in seconds, empty prefix = every key), applied by the owner with `wrangler r2 bucket lifecycle set <bucket> --file scripts/r2-lifecycle.json` (wrangler is how the company already manages Cloudflare; `set` replaces all rules, documented in `docs/development.md`). Rework after #590 removed the S3 key pair: the owner can also apply the same file with `curl -X PUT` on `/accounts/{account}/r2/buckets/{bucket}/lifecycle` (token from env, nothing printed). Check: `ahto doctor` gets a "bucket lifecycle" line, only when the publish API token, account id and bucket are set. It reads the rules with `GET` on that path through `objstore.AbortRule`, which shares one Cloudflare round trip (`cloudflareCall`) with `TempCredentials`, and `publishAPIBase` is the test seam; no second API client and no S3 read (the scoped temporary credentials cannot read bucket settings). It warns on none, on a rule over 7 days, or on a refused read. The API reference lists no token permission for the read (read 2026-12-03); setting needs Workers R2 Storage Write. No new command. Proven: httptest fake of the Cloudflare API (answer shape from the API reference), cases 3 days, rounding up, disabled, narrow prefix, no rules, other rule only, a refusal that does not leak the token, and the doctor levels. The earlier local RustFS run covered the S3 form of the rule and the removed S3 read, so it is not a proof of this check. Not proven live: the owner's bucket does not exist, neither the wrangler nor the curl apply has been run, and whether the publish token may read lifecycle is not known.

2026-12-03, setup offer (closes #557, stacked on PR #549): `ahto setup` now ends with an offer
to download the crawl bundle. The manifest read is split out of `Fetch` (`resolve`) and
exposed as `Fetcher.Preview`, which takes no lock, writes nothing and requests only
`latest.json`, `manifest.json` and `manifest.sig`, so the size shown (name, files, bytes) is
the signed manifest's and the install is the same verified, atomic `Fetch`. Behaviour: with
no terminal and no `--bundle`, nothing is read or downloaded and one line says how to fetch;
on a terminal it shows the size and asks `[y/N]` (`ui.Ask`, default no; it warns when the lake
directory exists); `--bundle` skips the question; `--dry-run` only says what it would do; no
trusted key skips the offer and names `--bundle-key` and `AHTO_BUNDLE_TRUSTED_KEYS` (an
explicit `--bundle` with no key is an error). A refused or failed download leaves no lake,
is reported, and is joined into setup's error after the agent setup has run. Flags
`--bundle`, `--bundle-url`, `--bundle-key`. Proven with the objstore fake served over an HTTP
test server (`src/bundle/bundletest`): the unattended run makes no request; an interactive
no makes only the three manifest requests and installs nothing; yes installs; the size matches
the manifest; a wrong key leaves no lake and the rest of setup still happens; dry run changes
nothing. Each of those tests was checked to fail with the matching behaviour broken. Not
built: the free-disk check (#558). Duplicate left: `bundletest` and the internal `lakeRig`
publish the same fixture (an internal test cannot import `bundletest` without a cycle).

2026-12-03, review round on the setup offer (#598): only "no trusted key" skips the offer; a
key that does not parse (flag or `AHTO_BUNDLE_TRUSTED_KEYS`) is reported and setup exits
non-zero after the agent setup (`errNoBundleKey`). `Fetcher.Pin` carries the previewed
manifest hash into `Fetch`, which reads through the same `resolve` and refuses, with nothing
downloaded, if latest.json moved since the preview, so the manifest the user agreed to is the
one installed. The manifest name is stripped of control characters before it is printed (no
shared sanitizer existed). The url and key flags of `setup` and `bundle fetch` come from one
helper each. `lakeRig` was not folded onto `bundletest`: its 20 tests reach into the rig's
fake bucket and request hooks, so moving them to an external test package is not small; it
stays a follow-up.

2026-12-03, probe key expiry (#613, refs #551, #552): asked, clean up the `objects/probe-<id>/` keys `ahto bundle probe` leaves. Found, `objstore.Probe` writes `prefix + "probe-" + random + "/"` and `cli/bundle_probe.go` passes `objects/`, so the prefix is `objects/probe-` (source read 2026-12-03); the temporary credentials have no delete right, and the #552 rule only aborts multipart uploads. Decision: a second rule in `scripts/r2-lifecycle.json`, `expire-bundle-probe-objects`, `deleteObjectsTransition` with `maxAge` 86400 (one day) on prefix `objects/probe-`; a one-day age because probe objects are throwaway and no real bundle key starts with `probe-`. The prefix is the constant `objstore.ProbeKeyPrefix`, and `TestLifecycleFileExpiresProbeKeys` keeps the file equal to it (and keeps the bucket-wide abort rule `AbortRule` reads). `ahto doctor` still reads the first bucket-wide abort rule, so the new prefixed rule does not disturb it. Built: the rule, the constant, the test, a paragraph in `docs/development.md`. Not proven live: applying the file on the bucket is the owner's step, the same `wrangler r2 bucket lifecycle set` as #552; nothing was applied, and R2's acceptance of a prefixed delete rule next to the abort rule is unobserved.

2026-12-06, publisher key secret (Refs #597): found, the bundle job wrote `AHTO_PUBLISH_KEY` into the key file with `printf '%s\n'`, but the file is binary (`p2p.LoadKey` writes `crypto.MarshalPrivateKey` bytes), which a secret cannot hold and the added newline would corrupt, so the secret could never work as documented. Also, no workflow set `AHTO_BUNDLE_KEY`, so release binaries had no trusted publisher key without `--key`. Decided: the secret holds the key file as base64 and the step decodes it with `base64 -d` into the same 0600 temp file (a decode failure names the secret, never the value); the public half is the repository variable `AHTO_BUNDLE_KEY`, passed to every step that runs `scripts/build.sh` (release build, light build, windows build), and `build.sh` refuses a value without the `ed25519:` prefix. No Go change and no command that prints a private key; `ahto bundle key` already prints the public half. The repository variable `AHTO_BUNDLE_KEY` exists since 2026-12-06 (value starts with `ed25519:`); the secret `AHTO_PUBLISH_KEY` in the `release` environment is added after this merges, as base64 of the key file. Not proven live: a real tag run with the real secret.

2026-12-06, open question 2 decided: one plain publisher key compiled in at release through `AHTO_BUNDLE_KEY`; a quorum can come later (see the question above).

2026-12-08, EU bucket and the 403 on the v0.2.0 apt and bundle jobs (Refs #897). Asked: why `objstore: temporary credentials: refused: status 403 Authentication error` on the v0.2.0 tag run (2026-12-06), with R2 secrets unchanged and the bucket `ahto-lake` in Cloudflare's EU jurisdiction. Found (Cloudflare R2 API reference for temporary credentials, read 2026-12-08, developers.cloudflare.com/api/resources/r2/subresources/temporary_credentials/methods/create/): the call takes an optional header `cf-r2-jurisdiction` (`default`, `eu`, `us`, `fedramp`, `fedramp-high`); without it the default jurisdiction is used, and credentials for another jurisdiction only work on that jurisdiction's S3 endpoint (`https://<account>.eu.r2.cloudflarestorage.com`, developers.cloudflare.com/r2/api/tokens/, read 2026-12-08). `TempCredentials` never sent the header, so for an EU bucket the call looked in the wrong jurisdiction. The failed log (run 47705650770) shows only the message: `cloudflareCall` dropped Cloudflare's numeric error code. The docs name `Object Read & Write` on the parent R2 token when an action writes; they do not name the permission of the bearer API token. Not proven: that the missing header is what produced the 403 (a wrong bearer token, account id or parent key id also answers with an authentication error, and the code was not logged). Decided: `AHTO_PUBLISH_R2_JURISDICTION` (empty or `default` sends nothing, so nothing changes unless set), sent as `cf-r2-jurisdiction` by the temporary-credentials call and the lifecycle read of `ahto doctor`; the S3 endpoint stays the `AHTO_PUBLISH_S3_ENDPOINT` variable, which must be the `.eu.` host for an EU bucket; errors now read `refused: status 403 (cloudflare error 10000) Authentication error`; the release workflow sets the literal `eu` in the apt and bundle publish steps (not a secret). Built: the field `TempRequest.Jurisdiction` and `LifecycleRequest.Jurisdiction`, the code in the error, tests in `src/objstore/r2temp_test.go` and `cli/bundle_probe_test.go`, a paragraph in `docs/development.md`. Not proven live: the next tag run; if it still answers 403 the error now carries Cloudflare's code (10000 is the token or account, a bucket error code points at the bucket or jurisdiction).

2026-12-08, one credentials inventory and a rule (#1216 items 1 and 2, refs #597, #552, #551, #613, #897, #624, #720): asked by the owner, after being asked once more to re-create values he had already set. Found: what exists was spread over issue comments and over the release workflow's own comments; `docs/development.md` still said the publish secrets were repository secrets, although #597 (2026-12-03 to 2026-12-06) moved them to the `release` environment, so an agent could not tell that they exist or where; `gh secret list` (names and dates only, 2026-12-08) shows the environment holds `AHTO_APT_KEY` (2026-12-04), `AHTO_PUBLISH_KEY` (2026-12-06), the three `AHTO_PUBLISH_R2_*` (2026-12-06) and `AHTO_TAP_TOKEN` (2026-12-07), the repository held older copies of the three R2 secrets (2026-12-03), deleted on 2026-12-08 (#597), and the variables are `AHTO_BUNDLE_KEY`, `AHTO_PUBLISH_S3_BUCKET` and `AHTO_PUBLISH_S3_ENDPOINT`; the workflows read exactly those plus `GITHUB_TOKEN` and `vars.AHTO_WINDOWS_SIGNING` (unset); the bucket `ahto-lake` is in the EU jurisdiction (lifecycle rules applied with `--jurisdiction eu` on 2026-12-08, #552, #613), which the docs did not say. Decided: one file, `CREDENTIALS.md` in the repository root, because a new `docs/` page would be served as a user docs page by the UI's docs build (`LAYOUT` in `ui/app/src/docs-data.ts`) and the UI is not touched here; the Releases section of `docs/development.md` points to it instead of repeating the list (one source); a Go test in `src/upgrade` (beside the release-layout tests, no new dependency, light to run) fails when a workflow reads a `secrets.X` or `vars.X` the file does not list, and when the file lists one no workflow reads unless the row says `outside workflows`; the rule in `AGENTS.md`: read the inventory before a credential step, run the work where the secret lives, never ask for a value that exists, one ask for a credential that exists nowhere. Built: the file (secrets, variables, outside resources with exact addresses and demo host unit and file paths, what does not exist yet and who must make it: code-signing certificate and winget token #624, scratch server token #720), the test (checked to fail with a fake `secrets.NOT_LISTED` added to a workflow), the rule, the `--jurisdiction eu` note. Not built: the manual "ops check" workflow (item 3 of #1216; needs a workflow audit). Not proven live: the R2 secrets of the `release` environment were refused with 403 for v0.2.0 (#897, 2026-12-06; under diagnosis in #1218), and the tap token is proven only by the next tag push. Duplicates found: the secret list in the Releases section of `docs/development.md` (folded into the inventory), the secret comments in `release.yml` and `scripts/tap.sh`, and ADR 0008's list of the apt and tap secrets (left as history).
2026-12-08, release probe step and EU jurisdiction (Refs #551): asked, run the live write-gate check in the release and keep the bucket docs right. Found, `ahto bundle probe` already prints the three answers (plus a cleanup line) and exits non-zero on any non-yes (source read 2026-12-08); `wrangler r2 bucket lifecycle set` and `list` take `-J, --jurisdiction` (wrangler help read 2026-12-08), and the bucket is in the EU jurisdiction, so the docs lines need it. Decided: one step in the release `bundle` job, right before `bundle publish`, with the same R2 settings and no key file; it writes the output to the step summary, warns on a non-zero exit and uses `continue-on-error`, so publish still runs and the step mark stays honest. Built: the step and `--jurisdiction eu` on the two wrangler lines of `docs/development.md`. Not proven live: the answers appear only on a tag run (v0.2.1); #551 closes after that.

2026-12-08, the manual ops-check workflow (#1227, item 3 of #1216; refs #551, #552, #897): asked, one-off checks of the release credentials that run where the secrets live and need no person's terminal: the lifecycle rules of the R2 bucket `ahto-lake` (EU jurisdiction), the bundle probe and `ahto doctor` against the real bucket, and whether the Homebrew tap token can push. Found: `ahto doctor` already reads the lifecycle (`objstore.AbortRule`, the same Cloudflare call) but prints only the multipart-abort answer, and `ahto bundle probe` exists since v0.1.6, so a released binary installed with `scripts/get.sh` is enough (no build); `scripts/gate.sh` already gives the presence check; `scripts/tap.sh` makes the same API calls (read main, create a branch) the tap check needs; the `release` environment's deployment rules list only the tag `v*` (`gh api .../environments/release/deployment-branch-policies`, 2026-12-08), so a dispatch from `main` is refused until the owner adds the branch `main`. Decided: one new workflow `.github/workflows/ops-check.yml`, `workflow_dispatch` only, `permissions: contents: read`, actions pinned to the same SHAs as release.yml, one job in the `release` environment with one step per check so a failed one hides none of the others; the lifecycle read is a single `curl` that lists the rules rule by rule (the doctor line is not enough to see the whole set; the call and the `cf-r2-jurisdiction` header are the ones in `src/objstore/lifecycle.go`, the token goes in a header file, not on the command line); the probe and doctor run as the bundle job runs them (same R2 names, `AHTO_PUBLISH_R2_JURISDICTION=eu` from #1218, no key file); the tap check is read only (audit hold, same day: it must not write to the tap): it reads the repository's `permissions.push`, the main ref and the pull request list; the bundle probe does write, about 20 MiB under `probe-<random>/` that the temporary credentials cannot always delete, and the lifecycle rule `expire-bundle-probe-objects` removes it; probe and doctor output goes through the new `scripts/step-report.sh`, shared with the bundle probe step of release.yml (it also masks the account id and endpoint host before the summary, since summary masking is not reliable), which folds the duplicate step. Answers (rule names, prefixes, ages, HTTP statuses, command output) go to the step summary; no value is printed. `CREDENTIALS.md` now names the workflow in the Used-by cells and in the environment paragraph, and the "does not exist yet" row for it became the missing deployment rule for `main`. Built: the workflow, the inventory edits (the existing test `TestCredentialsInventoryMatchesWorkflows` covers the new reads), this entry. Not built: a pull request on the tap (the PR-write half of the token is proven only by a tag push). Not proven live: the workflow was not run, by instruction; it needs the owner's `main` deployment rule first, and a workflow audit before merge (#1227). Duplicates found: none new; the lifecycle read is a second caller of the endpoint `objstore.AbortRule` calls (curl in the workflow, Go in doctor), kept apart because the workflow wants every rule listed and the Go code returns one number.

2026-12-08, ops-check runs a built binary and a dry apt sign (refs #897, #1218, #1227): asked, prove the #1218 jurisdiction fix before the tag. Found: the release rehearsal skips the bundle, apt and tap jobs (they run on a tag push only), and ops-check installed a released binary (v0.2.0), which lacks the fix, so its probe step failed for that reason. The apt job's upload leg, `ahto bundle upload-apt`, takes `--dir` only and writes under `apt/` of the bucket, the prefix users read (`cli/bundle_apt.go`, `bundle.APTPrefix`); there is no probe prefix, so a dry upload would publish to the real repository. The `release` environment still lists only the tag `v*` as a deployment rule (`gh api .../deployment-branch-policies`, 2026-12-08), so a dispatch from a branch or `main` is refused until the owner adds that rule. Decided: two `workflow_dispatch` inputs, both off by default so scheduled and existing use is unchanged: `build` builds linux/amd64 from the checked-out ref with `scripts/build.sh` (Go from the same pinned mise action as the release build job, `AHTO_BUNDLE_KEY` variable as release) and runs the probe and doctor with it, the summary titles say "built from <sha>"; `apt_dry` implies a build, then runs the apt job's build and sign legs (`scripts/deb.sh` under a probe tag, `scripts/apt.sh` with `AHTO_APT_KEY`) and checks InRelease and Release.gpg with gpg against the exported `ahto.gpg`, and uploads nothing. The upload leg stays unproven until a tag; it needs the same credential exchange the probe already exercises. Inputs are passed through `env`, never into `run:`; the apt key is only in the env of its gate and signing steps. Built: the inputs and steps in `.github/workflows/ops-check.yml`, the inventory cells in `CREDENTIALS.md`, a sentence in `docs/development.md`; zizmor and actionlint report nothing, `TestCredentialsInventoryMatchesWorkflows` passes. Duplicates found: none new; the build reuses `scripts/build.sh`, `scripts/deb.sh`, `scripts/apt.sh` and `scripts/step-report.sh` as they are.

2026-12-08, one job env for the R2 settings, no lifecycle read with the publish token (#1261, refs #1218, #1227): asked, fold the repeated R2 references in `release.yml` (`bundle`, `apt`) and `ops-check.yml` into one job-level `env:` and stop `ops-check` asking the publish token for bucket settings. Found (analysis comment on #1261, main at `ea78101b`): the R2 trio and the literal `eu` were repeated per step (7 places, 3 literals); the lifecycle step answered HTTP 403 (run 48099090977) because the publisher token is not meant to hold Workers R2 Storage Write (CREDENTIALS.md). A job-level block with the three R2 secrets would widen exposure: in `bundle` it would reach the crawl of the repository and the actions, in `apt` it would reach `apt-get install`, `deb.sh` and `apt.sh`, and in `ops-check` with `-f build=true` it would reach `build.sh`, mise and `go` of whatever ref was dispatched; the release comments say the crawl sees none. Decided: the job-level `env:` holds only the non-secret settings (`AHTO_PUBLISH_S3_ENDPOINT`, `AHTO_PUBLISH_S3_BUCKET` and the literal `eu`), once per job in `bundle`, `apt` and `ops-check`; the three R2 secrets stay in the env of the gate, probe, publish and upload steps (and gate-r2 and probe in ops-check), so no step that runs other code gained a secret; the `lifecycle` step of `ops-check` now reads no secret and writes "not checked with the publisher token" to the step summary and exits 0 (the owner's wrangler lists the rules). Built: the two workflow edits and the `CREDENTIALS.md` used-by cells; `TestCredentialsInventoryMatchesWorkflows` passes. Not proven live: a run of ops-check. Duplicates found: none new; the per-step repeats are the ones folded.

2026-12-08, direct S3 signing with the R2 token's own key pair (Refs #897). Asked: fix the 403 that stopped the v0.2.0 bundle and apt jobs and the ops-check probe (run on main 3a37cd0a: `objstore: temporary credentials: refused: status 403 (cloudflare error 10000) Authentication error`). Found (Cloudflare R2 docs, "Authenticate against R2 API using auth tokens", developers.cloudflare.com/r2/api/tokens/, read 2026-12-08): an Object Read and Write token works only with the S3 API, not the REST API, and an R2 API token is itself an S3 credential pair: the access key id is the token's id and the secret access key is the SHA-256 hex of the token value. The R2 temporary-credentials page (developers.cloudflare.com/r2/api/tokens/, same date) adds that the `actions` field is supported only for local signing, not by the API. `r2temp.go` called the REST endpoint `POST /accounts/{account}/r2/temp-access-credentials` with that token as bearer, so error 10000 was the expected answer, and the earlier jurisdiction header (entry above) was not the cause. Decided: publish, `upload-apt` and `bundle probe` sign directly with the derived pair (`objstore.TokenCredentials(AHTO_PUBLISH_R2_PARENT_KEY_ID, AHTO_PUBLISH_R2_API_TOKEN)`) against `AHTO_PUBLISH_S3_ENDPOINT` and `AHTO_PUBLISH_S3_BUCKET`; no Cloudflare API call on these paths. What is lost: the one-hour credential limited to nine actions and the `objects/` and `<prefix>/` keys, with a session token and no delete. The pair now reaches what the token's bucket permission allows (Object Read and Write includes delete). That also makes the probe cleanup and `bundle publish --keep` pruning work, which the old credentials refused. The secret is computed at run time, never printed, written to disk or put in an error; the test uses fake values only. `AHTO_PUBLISH_R2_ACCOUNT_ID` and `AHTO_PUBLISH_R2_JURISDICTION` stay for `ahto doctor`'s lifecycle read (publish no longer requires the account id); all secret and variable names are unchanged. Built: `src/objstore/r2token.go` and its test; removed as dead code `TempRequest`, `TempCredentials`, `TempSource`, `publishActions` and `Client.Source` (nothing else used them; `cloudflareCall` and `CloudflareAPI` moved to `lifecycle.go`, which still uses them); `publishClient` in `cli/bundle.go` is the one builder for all three commands; the fake bucket gained `SetCreds`; tests prove the probe signs with the derived pair, makes no API call, deletes its keys and never prints the token or the derived secret. Docs: `CREDENTIALS.md`, `docs/development.md`, `docs/commands.md`. Workflows: release.yml and ops-check.yml already pass the token, key id and account id at step level to the bundle, apt and probe steps; no change. Duplicates found: none new (one S3 signer, `objstore.Authorization`; one reader, `publishSettings`/`needSettings`). Not proven live: the next ops-check run with `build=true`, then a tag run.

2026-12-08, multipart without a per-part SHA256 header (Refs #897): asked, make `ahto bundle probe` and real large publishes work on R2. Found: ops-check run 48115237892 on main `ff8581fc` (auth now works, cleanup passes) failed three checks with `501 NotImplemented: Header 'x-amz-checksum-sha256' with value ... not implemented` on the UploadPart the client sent, so a real publish of a file over 64 MiB would fail the same way. The R2 S3 compatibility page (developers.cloudflare.com/r2/api/s3/api/, read 2026-12-08) lists for UploadPart, CreateMultipartUpload and PutObject only `Content-MD5` under checksums (no `x-amz-checksum-*`), `x-amz-checksum-algorithm` unsupported on the bucket calls and CopyObject, and nothing for ListParts but `max-parts` and `part-number-marker`; CompleteMultipartUpload lists the conditional headers (`If-None-Match` supported). Its checksum table marks SHA-256 as COMPOSITE only, which the live 501 shows is not accepted per part. Decided: one code path for every store, no R2 fork: CreateMultipartUpload declares no algorithm, each part is sent with `Content-MD5` (the server rejects a part that differs) and its signed `X-Amz-Content-Sha256` (checked against the body), and Complete lists part numbers and ETags only. Integrity that remains: per-part md5 and sha256 on the wire, the whole file hashed as it is read and equal to the manifest sha256 and size before Complete, the signed manifest's hashes checked by `bundle fetch`. What is gone: the stored per-part SHA256 returned by ListParts. Resume now skips a part when the listed ETag equals the md5 of the local part and the size matches (an S3 part ETag is that md5); an ETag that is not an md5 only makes resume resend, never skip wrongly. The probe's first question became "ListParts returns each part's md5 as its ETag"; a "no" no longer fails the run because publish still works (slower resume), while "unknown" and the other two questions still fail it. Built: `src/objstore/multipart.go`, `probe.go`, `cli/bundle_probe.go`; the fake (`objstoretest`) now answers 501 NotImplemented to any `x-amz-checksum-*` header, checks `Content-MD5`, requires it on parts, and has `OpaqueETags` in place of `OmitListChecksums`; the old client fails against it. Docs: `docs/commands.md`. Not proven live: the next ops-check run. Duplicates found: none (one multipart path in `src/objstore/multipart.go`, one checksum helper pair `partMD5`/`sameETag`; the probe reuses `uploadPart` and `complete`).

2026-12-08, the account id leaves the workflows (#1261 items a, b, e; refs #1263, #1266): asked again by the coordinator: one job-level env for the R2 trio and no lifecycle read with the publish token. Found on main `5cff5e56`: items a (non-secret part) and b already landed in #1263 and the S3 signing in #1266; the account id was still passed to 6 steps and 3 gates but only `ahto doctor`'s lifecycle read uses it, and that read needs an admin credential (the publisher token got HTTP 403). Decided: keep the two R2 secrets per step, not job level (the 2026-12-08 decision above stands: a job-level secret would reach `apt-get`, the crawl, `build.sh` and the actions); remove the account id from the gates and steps of `release.yml` and `ops-check.yml`, so `ahto doctor` in ops-check skips the lifecycle read as the `lifecycle` step already reports. Built: the workflow edits, `CREDENTIALS.md` (final set, item f with grep evidence) and `docs/development.md`. Left for the owner: remove the secret `AHTO_PUBLISH_R2_ACCOUNT_ID` (item f). Not proven live: a run of ops-check or a tag.
