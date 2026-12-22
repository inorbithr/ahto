---
kind: adr
number: 8
title: ahto ships as one binary, and mise install builds and installs it
status: accepted
date: 2026-11-26
public: false
summary: "ahto is one cgo binary again: the ahto-engine split of study 0008 is folded back into entrypoint/main.go, which still answers a cached `files` listing before DuckDB opens. CI keeps a standard-library `ahto check` in entrypoint/check, and the mise postinstall hook builds dist/ahto and installs it as ~/.local/bin/ahto, so `mise install` is all a fresh clone needs."
---

## Asked

Owner, 2026-11-26, on the README quick start (`mise install && mise run build`, which wrote
`dist/ahto` and `dist/ahto-engine`): merge the engine into one binary if possible, and make
`mise install` all that is needed.

Owner, 2026-11-26, the same day: `mise install` should also install ahto on the system, so
`ahto` runs from any directory.

## Found

- Study 0008 (2026-11-25) split ahto into a front (`entrypoint/main.go`, standard library,
  `CGO_ENABLED=0`) and `ahto-engine` (`entrypoint/engine/main.go`, DuckDB and every command).
  The front answered a cached `files` listing in about 11 ms and `exec`'d the engine for
  everything else. Two files had to ship side by side, and every doc, script and deploy
  step carried both.
- The front had a second job since RFC 0015: CI built it in about 4 s with no module
  download to run `ahto check` and plan which caches a run needs.
- mise 2026.9.12 runs a `[hooks] postinstall` command after every `mise install`, also when
  every tool is already installed, with no experimental setting (tried in a scratch
  directory, 2026-11-26).
- On the owner's Mac `~/.local/bin` is on `PATH` and owned by the user; `/usr/local/bin` is
  owned by root, and a hook cannot ask for a sudo password. No `ahto` was on `PATH`.
- The only script named install, `scripts/speed-mac-install.sh`, installs a launchd job, not
  the binary, so there was nothing to extend.
- Measured on an M-series Mac, 2026-11-26, one binary of 143 MB: `ahto --version` 40 ms,
  a cached `ahto files --repo github.com/golang/example` 40 ms, `ahto query sql "select 1"`
  60 ms, `scripts/build.sh` 6 s with a warm Go cache.

## Decided

1. **One binary.** `entrypoint/main.go` is `ahto`: it tries the listing cache first (the
   same `parse`, `answer` and `cached` as the front, so DuckDB and the lake's views are not
   opened for a hit) and then calls `cli.Run` in process. `entrypoint/engine`,
   `exec_unix.go` and `exec_other.go` are gone. `scripts/build.sh` writes `dist/ahto`, or
   `dist/ahto-<os>-<arch>` per release target.
2. **`ahto check` for CI is its own small command**, `entrypoint/check`: package check and
   the standard library, built in seconds with `CGO_ENABLED=0`. CI runs it as
   `.cache/bin/ahto-check mtime|plan|run`. `ahto check` in the main binary is the same code
   (`cli/check.go`).
3. **`mise install` builds ahto.** `mise.toml` has `[hooks] postinstall` that runs
   `scripts/build.sh` unless `CI` is set. GitHub Actions sets `CI`; the CI image sets it
   on its `mise install`, which runs before the source is copied in.
   From the same day, the hook runs `scripts/install.sh` instead (see point 5).
4. **Deploy builds through `scripts/build.sh`** with `AHTO_VERSION` (the server copy has no
   `.git`), installs `dist/ahto` and removes the old `ahto-engine`. This removes the
   duplicate `go build` lines RFC 0015 listed.
5. **`mise install` builds ahto; installing it is a separate step.** (Amended 2026-12-13,
   issue 1642, study 0103: the first version of this item installed on `mise install`, and a
   build from any clone then replaced the release ahto on PATH.) The hook only builds
   `dist/ahto`. `scripts/install.sh --global` (`mise run install:global`) or `AHTO_INSTALL=1`
   installs it (`AHTO_BIN_DIR` only picks the directory: get.sh documents it, so an exported
   one must not switch installing on), and never over a release or a package-managed ahto
   unless `--force` / `AHTO_INSTALL_FORCE=1`. What follows is how the install step works.
   The original text: `mise install` installs ahto for the user. `scripts/install.sh` runs
   `scripts/build.sh`, then copies `dist/ahto` to `$AHTO_BIN_DIR/ahto`, default
   `~/.local/bin/ahto` (the XDG user binary directory, no root needed). The copy is written
   under a temporary name and renamed over the old file, so a running ahto keeps its
   binary. It never uses sudo: a directory it cannot write is an error that names
   `AHTO_BIN_DIR`, and a directory not on `PATH` gets a note. `mise run install:global`
   runs the same script after a change; `mise run build` still only writes `dist/ahto`.
   The server keeps its own system-wide install step in `scripts/deploy.sh`.

## Cost

- A cached `files` listing takes about 40 ms instead of about 11 ms: the binary now loads
  DuckDB's code and runs every package's init before the cache answers. It still skips
  opening the lake, which is the larger part of a full listing.
- A C compiler is still needed (cgo for DuckDB and the tree-sitter grammars).
  `mise install` cannot install Xcode's command line tools or gcc.

## Proof (2026-11-26)

- `go vet ./entrypoint/... ./cli/...` and `go test ./entrypoint/...` with
  `-tags=duckdb_arrow` pass; `CGO_ENABLED=0 go build ./entrypoint/check` builds, and its
  `plan` lists 16 checks.
- `scripts/build.sh` wrote only `dist/ahto`; `dist/ahto --version` and a cached
  `dist/ahto files` ran.
- `scripts/dev-all.sh`, which still built `./entrypoint/engine`, failed for the owner after
  the folder was removed; it builds `./entrypoint` now.
- Install, 2026-11-26: `mise install` built and wrote `~/.local/bin/ahto`, and
  `ahto --version` ran from `PATH`. `AHTO_BIN_DIR=<scratch dir> mise run install:global`
  installed there and printed the PATH note. A read-only directory failed with the
  AHTO_BIN_DIR message. `CI=true mise install` installed nothing.

## Follow-up: "mise install does not quit" (2026-11-29)

- **Asked.** The owner reported that `mise install` in the checkout does not quit.
- **Found.**
  - On a copy of `main`, `mise install` exited 0 every time. With an empty Go build cache it
    took 57 s; with a warm cache, about 10 s. It behaved the same with and without a terminal.
  - Most of that time is the postinstall hook's `go build`, which printed nothing until it was
    done. On a loaded machine that silence looks like a hang.
  - The owner's checkout was 19 commits behind `main`, and `scripts/get.sh` was deleted in its
    working tree. Without get.sh, the hook builds `dist/ahto`, then fails with exit code 127.
    mise shows that as a warning and exits; it does not hang.
- **Decided.** `scripts/build.sh` prints a "building" line before `go build`, and the line
  says that a build with an empty cache takes a minute or more. Nothing else changes: the Go
  build cache already makes a second `mise install` quick.

## Follow-up: probe of the published APT repository (#602, 2026-12-03)

Asked: a skipped or failed apt job leaves the release run green (found in the review of
#594), so a stale or broken `InRelease` would go unseen. Alert on a failed fetch, a bad
signature, or an expired or old Release date.

Found: the demo server already runs its checks as oneshot systemd units on timers, each with
`OnFailure=ahto-failed@%n.service`, which `scripts/unit-failed.sh` turns into a crit journal
line and an optional webhook post (#550, `scripts/demo-server.sh`). No monitor of a published
artifact existed, so there was nothing to extend but that alert path. gpg is on the build
server, not on every Mac, so the test skips without it.

Decided: one shell script and one timer, on that existing path, no new service.
- `scripts/apt-probe.sh [--base URL|HOST] [--compare URL|HOST] [--key FILE] [--max-age-days N]` fetches
  `dists/stable/InRelease` (default `https://lake.ahto.dev/apt`), verifies it with `gpgv`
  against a key the owner pins at `/etc/ahto/apt/ahto.gpg`, and exits 1 with one line on a
  fetch error, a bad or tampered signature, a missing `Date`, a `Valid-Until` in the past, or
  a `Date` older than 35 days (a monthly release plus slack). Exit 0 when healthy.
- The key is pinned on the server and never fetched from the repository it checks; otherwise
  a hijacked bucket would vouch for itself.
- `ahto-apt-probe.service` and `.timer` (daily, 06:00 UTC) are written by `demo-server.sh`
  but not enabled: the endpoint, the key secret and a first publishing release run do not
  exist yet. The unit skips while the key file is absent. Going live is placing the key and
  `systemctl enable --now ahto-apt-probe.timer`; then #602 closes.
- The unit keeps `DynamicUser=yes`, like `ahto-failed@.service`, the other small unit in
  `demo-server.sh` that reads nothing of the lake, and gets `MemoryMax=256M`.
  `ahto-bundle.service` uses the fixed user `ahto-publish` only because it needs the lake
  group and a state dir; the probe needs neither. So the pinned key must be a public key,
  mode 0644, in directories every user can traverse (`/etc/ahto` and `/etc/ahto/apt` mode
  0755). Stated in the script header too. Update 2026-12-21: the key moved to
  `/usr/share/keyrings/ahto-apt-probe.gpg` (root 0644) when `/etc/ahto` became root:ahto 0750 (Study 0139).
- An armored pinned key needs `gpg` to dearmor it; the probe checks `command -v gpg` and
  fails with one line when it is missing. A binary key needs only `gpgv`.
- A `Date` more than 1 day in the future fails (a wrong clock or a forged date); before, a
  negative age passed.
- The date parsing is GNU `date`. The BSD `date -j` fallback is best-effort and untested,
  and the test script is Linux-only (it uses GNU `date -d`).
- No `.github/` change.

Built and proved: `mise run apt:probe:test` (`scripts/apt-probe-test.sh`) makes a
throwaway key in a temp `GNUPGHOME`, signs small `InRelease` files, serves them on a free
loopback port and checks the healthy case (binary and armored key) and eleven failures: 404,
refused connection, wrong signer, tampered body, no `Date`, a `Date` 3 days ahead, expired
`Valid-Until`, 40 days old (and passing with `--max-age-days 60`), missing key file. Run on
the build server 2026-12-03: all 12 pass; the key, server and temp dir are removed at exit.

Where the test runs (review finding, 2026-12-03): it was in no gate. It is now the
`apt:probe:test` entry of `ci/checks.json` (inputs: the two scripts and `mise.toml`), run by
`ahto-check run` in the CI image, not by `mise run check`. The image had no `gnupg` and
`python3`, so `ci/Dockerfile` installs `gnupg`, `gpgv` and `python3` (a one-line package change
beats a CI-only code path), and the test now fails, not skips, when `CI` is set and gpg is
missing. The image is rebuilt on a push to main that touches `ci/Dockerfile`, so the entry
passes in CI only once that image exists (PR #626 added the packages).

Not proven: a fetch from the real `lake.ahto.dev`, and the timer firing on the server.

## Follow-up: smaller release downloads and a Linux binary that runs anywhere (2026-12-03, issue #578)

- **Asked.** Smaller release binaries, and an install on Linux and macOS that needs no Go or
  anything else. Part of #578; Homebrew, Windows and APT are later chunks.
- **Measured.**
  - v0.1.5 release assets, all raw binaries, in bytes: darwin-amd64 166,108,840, darwin-arm64
    158,499,874, linux-amd64 184,821,264, linux-arm64 173,787,576.
  - A local darwin/arm64 build at main 5f5c41c4, 2026-12-03: 160,088,674 bytes.
  - Composition of that Mach-O binary: `__TEXT` 135.8 MB (`__text` 72.7 MB, `__gopclntab` 29.0 MB,
    `__const` 17.9 MB, `__rodata` 12.2 MB), `__DATA_CONST` 14.3 MB, `__DATA` 37 MB. By symbol
    (an unstripped scratch build, rough): DuckDB's C++ about 45 MB, the Go runtime 12.6 MB,
    go-enry 6.8 MB, ahto's own packages 5.4 MB; every other Go package is 2 MB or less.
  - DuckDB dominates because its prebuilt static libraries are linked whole:
    `libduckdb_static.a` is 81 MB on darwin-arm64 and 127 MB on Linux, plus parquet, json, icu,
    tpch, tpcds and core_functions. They cannot be cut without a custom DuckDB build.
  - The release path already strips (`-s -w -trimpath`, `scripts/build.sh`). The embedded web
    app is 4.6 MB in 179 files with no source maps, so there is nothing to cut there.
  - Compression of the darwin/arm64 binary: gzip -9 50.5 MB, xz -9e 33.4 MB, xz -6 34.1 MB,
    zstd -19 38.6 MB. Of the static Linux/amd64 binary: gzip -9 56.8 MB, xz -6 39.8 MB.
- **Decided.**
  1. **A release asset is a `.tar.gz` archive** per target, `ahto-<os>-<arch>.tar.gz`, holding
     one file, `ahto-<os>-<arch>/ahto`, and `SHA256SUMS` covers the archives. Gzip over xz or
     zstd because xz is about 34% smaller but neither Alpine's busybox, `debian:bookworm-slim`
     nor Ubuntu 22.04 ships `xz`, while their `tar` reads gzip. The installer then needs only
     `sh`, `curl` or `wget`, `tar`, and `sha256sum` or `shasum`. The cost is about 17 MB more
     per download than xz would be; a later chunk (Homebrew) can offer xz where the tool exists.
  2. **`scripts/get.sh` and `ahto upgrade` read the archive.** `upgrade.Asset` names it and
     `Install` checks the archive's sum, then unpacks the `ahto` entry by its base name into a
     file beside the target. Old clients (v0.1.5 and earlier) look for the raw file, so the raw
     binaries stay published beside the archives for a transition, with their lines in
     `SHA256SUMS` (ADR 0018 says when they go). Asset names and the archive layout live in one
     file, `scripts/assets.txt`, which `build.sh` reads, `get.sh` carries a checked copy of, and
     a Go test holds `upgrade.Asset` to.
  3. **The Linux binary is static, built on musl.** `AHTO_STATIC=1 scripts/build.sh` links
     with `-linkmode external -extldflags "-static -Wl,--gc-sections <shim>"`. DuckDB's prebuilt
     libraries call four glibc-only functions, `malloc_trim`, `backtrace`, `backtrace_symbols`
     and `__res_init`, which the first static link reported as undefined; `scripts/musl-shim.c`
     defines them (the first three do nothing, the last calls musl's `res_init`). The link also
     sets the thread stack size to 8 MiB (`-Wl,-z,stack-size=8388608`, `AHTO_STACK_SIZE`),
     because musl gives a thread 128 KiB unless the binary says otherwise (`readelf` GNU_STACK
     size 0x20000 without the flag, 0x800000 with it). The release
     builds in `golang:1.27.4-alpine`, pinned by digest, as the SDK does for iohr (SDK ADR
     0010). `--gc-sections` took 4.3 MB (about 2.5%) off the raw binary.
  4. **No UPX.** Compression of the binary on disk would cost startup time on every run and
     breaks macOS signing; the archive already carries the saving.
- **musl result.** Linux/amd64, built on a x86_64 server on 2026-12-03: a static ELF, 171,437,544
  bytes raw, 55,898,135 bytes as an archive (v0.1.5: 184,821,264). `--version` ran on
  `alpine:3.22`, `debian:bookworm-slim` and `ubuntu:18.04`, so there is no minimum glibc.
  On Alpine a real crawl of a small local repository parsed 74 files and `ahto query sql`
  answered. Not proven: linux/arm64 (the release run builds it), and what the stubbed
  `malloc_trim` and `backtrace` cost (memory held after a big query, and no native stack in a
  crash).
- **musl under load (2026-12-03, review of PR #583).** Built in the pinned Alpine image and
  run in Docker on a 48-core x86_64 server, the web app not embedded (so about 14 MB smaller
  than a release build). The musl binaries ran in `alpine:3.22`, the glibc build
  (`golang:1.27.4-bookworm`, dynamic) in `debian:trixie-slim`; both with git, on a copy of a
  local 32 MB bare clone of this repository. Time and peak RSS, `/usr/bin/time`, three runs
  for the crawl and the cross join and the distinct count:

  | Workload | musl default malloc | musl and mimalloc | glibc |
  |---|---|---|---|
  | `crawl` of the clone | 20.7 to 21.2 s, 1.18 to 1.22 GB | 11.2 to 11.3 s, 1.49 to 1.55 GB | 8.9 to 9.1 s, 1.62 to 1.74 GB |
  | group by on `commits` | 0.15 s, 128 MB | 0.16 s, 151 MB | 0.15 s, 151 MB |
  | cross join, 48 threads | 8.25 to 8.29 s, 128 to 131 MB | 8.27 to 8.31 s, 140 MB | 8.25 to 8.26 s, 155 to 158 MB |
  | `count(distinct hash(i))` over 40 million rows | 1.77 to 1.82 s, 1.07 GB | 1.86 to 1.88 s, 1.10 GB | 1.66 to 1.71 s, 1.09 GB |

  - The heavy queries run as fast on musl as on glibc (the distinct count is 4 to 10% slower).
    The crawl is not: with musl's own allocator it takes 2.3 times as long as on glibc. The
    same musl binary in the trixie container took 19 to 21 s, so the gap is the binary, not
    git or the container. musl's malloc is known to be slow under many threads, and the crawl
    allocates heavily on many.
  - **Decided: the release links mimalloc over musl's malloc.** `AHTO_MALLOC_LIB` names
    Alpine's `libmimalloc.a` (`apk add mimalloc-dev`); it brings the crawl to 11.2 s, 1.2 times
    glibc's, for about 0.2 MB more binary and a higher peak RSS than plain musl but still below
    glibc's. mimalloc's `operator new` clashes with libstdc++'s, so the link allows multiple
    definitions; its C `malloc` family is what DuckDB's allocations use either way. The
    plain-musl numbers stay here as the reason.
    `--allow-multiple-definition` is global and the first definition wins without a warning,
    so a missing library or a changed link order would still build, with musl's slow malloc.
    The guard is in `build.sh`: with `AHTO_MALLOC_LIB` set it fails when the file is missing
    and, after the build, when the binary holds no `MIMALLOC_` string (mimalloc's environment
    variable names, which survive the strip). `apk add mimalloc-dev` is unversioned; the Alpine
    release of the pinned image decides the version, and that guard catches a wrong one.
  - **The 8 MiB stack was not what the workload needed.** A 128 KiB build ran the same crawl
    (20 to 24 s) and queries without a crash. It stays as a cheap guard
    for deep recursion on worker threads (a parse of a deeply nested file, a wide query plan),
    which this workload did not reach; no cost showed in time or RSS.
- **macOS.** A `curl` download of the v0.1.5 darwin-arm64 asset carries no
  `com.apple.quarantine` attribute (checked with `xattr -l`); a browser download does. Both
  that binary and a local build are ad hoc, linker-signed (`codesign -dv`: Signature=adhoc,
  flags 0x20002), which is what Apple silicon needs to run it. They are not notarized, so a
  browser download needs `xattr -d com.apple.quarantine`. `--version` took 1.35 s on the first
  cold run of the v0.1.5 binary and 1.8 s for a fresh local build, then about 40 ms.
- **Proof.** `scripts/get.sh --from dist` on the local darwin/arm64 archive installed it and
  `--version` ran; a changed sum stopped the install with "does not match SHA256SUMS". The
  same flow ran for linux/amd64 on the server: build in the pinned Alpine image, then
  `get.sh` and `ahto doctor` in clean Alpine and Debian 12. `go test -tags=duckdb_arrow
  ./src/upgrade ./cli` covers the archive install. The release workflow has the Linux smoke
  (Alpine and Debian) and a macOS smoke (get.sh, `codesign --verify`, doctor) for each target.
- **Not proven.** A real tag release run; the workflow runs only on a tag.
- **Duplicates.** `scripts/get.sh` and `src/upgrade` still each implement the download, the sum
  check (see ADR 0018). The asset naming is now one file, `scripts/assets.txt`, with a Go test
  that holds `upgrade.Asset`, the `get.sh` copy and `build.sh` to it. The two installers are
  still two implementations; folding them
  means `get.sh` running `ahto upgrade --from`, which needs an ahto to start from, so it is not
  done here.
- **Windows (issue #585, 2026-12-03).** Built natively on a `windows-2025` runner, not
  cross-compiled: duckdb-go ships `libduckdb/windows-amd64` for MinGW-w64, the runner has MinGW
  gcc, and `scripts/build.sh windows/amd64` runs under Git Bash, so no zig or mingw cross
  toolchain is needed. Result `ahto-windows-amd64.zip` (`ahto.exe` inside) in `SHA256SUMS`, and
  `scripts/get.ps1` (Windows PowerShell 5.1 and later) verifies the sum before `Expand-Archive`,
  installs into `%LOCALAPPDATA%\ahto\bin` and adds it to the user PATH. The job is
  `.github/workflows/windows.yml`, one definition that runs on pull requests and is called
  from `release.yml` (`build-windows`), so the release job and the proof are the same steps. It
  found three Windows faults the Unix builds could not: `mise exec` cannot run a script (use
  `bash scripts/build.sh`), a folder cannot be fsynced (`atomicfile.SyncDir` does nothing on
  Windows), and the lake needed a Windows file lock (`src/lake/lock_windows.go`, `LockFileEx`
  on one byte far past the pid line, sharing the retry loop in `lock.go` with Unix).
  Proof: the job's steps `version`, `doctor`, a crawl of the checkout and a `query sql`, the
  lake and upgrade Go tests, `get.ps1` install and bad-sum refusal, `ahto upgrade`.
- **Follow-ups.** Homebrew tap and APT (next section, #584 and #586), a Windows MSI/winget.

## Follow-up: Homebrew tap and APT repository (2026-12-03, issues #584 and #586)

- **Asked.** Install without Go on Linux and macOS through `brew` and `apt`, built on the
  archives and `SHA256SUMS` above, shipped the way the iohr CLI is (SDK ADR 0010, read
  2026-12-03).
- **Found.** The SDK does both: a formula written by `cli/release/formula.sh` and proposed to
  `inorbithr/homebrew-tap` as a pull request through the GitHub API (`tap.sh`, a GitHub App
  token for the tap only), and a static APT repository built by reprepro, signed by a
  subkey, uploaded to Cloudflare R2 with the package files first and `InRelease` last
  (`apt.sh`, `apt-sign.sh`). The tap repository already exists and holds `Formula/iohr.rb`.
  Its Rust `.deb` is built by cargo-deb, which ahto has no counterpart for.
- **Decided.**
  1. **Homebrew: the same tap, one more file.** `scripts/ahto.rb.in` is the template and
     `scripts/formula.sh <tag> SHA256SUMS` renders it; the four sums come from the release's
     `SHA256SUMS`, and a missing one stops it. The formula installs the archive's `ahto`, so
     the macOS and Linux (static musl) builds are the ones `get.sh` installs. The release job
     `tap` runs `scripts/tap.sh`, which opens a pull request on `inorbithr/homebrew-tap`
     (a person or the tap's CI merges it), as iohr does. It is skipped, with a warning that
     names the secret, until `AHTO_TAP_TOKEN` exists.
  2. **APT: dpkg-deb and apt-ftparchive, not nfpm, not reprepro.** The package is one file,
     `/usr/bin/ahto`, so `scripts/deb.sh` writes the control file and calls `dpkg-deb`; there is
     nothing for nfpm or cargo-deb to do. The static musl binary needs no dependencies, so the
     same `.deb` installs on any Debian or Ubuntu. `scripts/apt.sh` builds `dists/stable` with
     `apt-ftparchive` (apt-utils is on the runner) and signs `InRelease` and `Release.gpg` with a
     key from `AHTO_APT_KEY`, exports the public key as `ahto.gpg`, and needs no database.
     Each release indexes only its own debs (apt installs the newest anyway); older files stay
     in the bucket's `pool/`.
  3. **Hosting: R2, in the lake bucket, under `apt/`.** Public at `https://lake.ahto.dev/apt`
     (RFC 0044, Part B: one bucket, a public custom domain, no egress charge). The `apt` job
     runs `ahto bundle upload-apt`, which mints the same short-lived R2 credentials as
     `ahto bundle publish` (RFC 0044; one code path, scoped to `apt/`; no long-lived S3 key pair),
     under `environment: release` with the bundle job's variables and secrets, so the owner
     creates one new secret, the signing key. `AHTO_APT_KEY` is passed to the `apt.sh` step only. GitHub Pages was rejected: a `.deb` is 55 MB and a Pages site is
     limited to 1 GB with a soft 100 GB per month, and each release would have to commit or
     rebuild the whole pool. A separate `packages.ahto.dev` domain stays possible later because
     the apt line is the only place the host appears.
  4. **No second set of names.** The release assets are named once, in `scripts/assets.txt`
     (`asset_prefix`, `archive_ext`, `archive_entry`; #583). `formula.sh` (and so the formula
     template, through `@PREFIX@`, `@EXT@` and `@ENTRY@`), `deb.sh` and the apt job's checksum
     and build steps read that file (#595); none spells `ahto-<os>-<arch>.tar.gz` any more. A
     rendered formula is byte-identical to the one rendered before the change.
  5. **git is a dependency.** `crawl` runs git, so the formula has `depends_on "git"` and the
     `.deb` has `Recommends: git` (not `Depends`, so a machine that only queries a lake it
     already has still installs it; apt installs recommends by default).
  6. **Immutable pool, reproducible `.deb`.** Pool files are cached for a year. `deb.sh` clamps
     file times to `SOURCE_DATE_EPOCH` (the tag commit's time) so one tag builds one byte
     sequence, and the upload keeps a pool file that already exists rather than replacing it.
     The apt job checks the Linux archives against the release's `SHA256SUMS` before `deb.sh`.
  7. **Monitoring is deferred.** A skipped job is green, so a stale or failed `InRelease` would
     go unseen; a probe of the published `InRelease` is a follow-up (the endpoint does not exist
     yet).
- **Proof.** A local render for darwin/arm64 pointing at a locally built archive: `brew
  install` from a scratch tap, `brew test` and `brew audit --formula` passed, then removed (a
  path to a loose `.rb` file is refused by current Homebrew, so the scratch tap is how a local
  formula is installed). A `.deb` built from the static linux/amd64 archive (built on an x86_64
  server in the pinned Alpine image): `dpkg -i`, `ahto version`, `dpkg -r` in
  `debian:bookworm-slim`, `ubuntu:22.04` and `ubuntu:24.04`; and `apt-get install ahto` from
  a signed `file://` repository in `ubuntu:24.04`, checked against the exported key.
- **Not proven.** A tag release run; a real pull request on the tap; the upload to R2 and the
  public domain; arm64 (`deb.sh` takes the arm64 archive the same way, but none was built).
- **Owner creates (names only).** Secret `AHTO_TAP_TOKEN` in the `release` environment (write on contents and pull
  requests of `inorbithr/homebrew-tap`); secret `AHTO_APT_KEY` in the `release` environment (an armored
  signing-only key, no passphrase); the bucket, `lake.ahto.dev`, the variables
  `AHTO_PUBLISH_S3_ENDPOINT` and `AHTO_PUBLISH_S3_BUCKET` and the secrets
  `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_ACCOUNT_ID`, `AHTO_PUBLISH_R2_PARENT_KEY_ID` of RFC 0044.
- **Duplicates.** `scripts/tap.sh` repeats the SDK's `tap.sh` and `apt.sh` its `apt.sh`, in
  another language of the same shape; the SDK repo is not ours to change. The apt upload was
  a second S3 path (AWS CLI, long-lived key pair); it is now `ahto bundle upload-apt`, sharing
  the credential minting of `ahto bundle publish` (2026-12-03, workflow audit). Tag validation
  is one script, `scripts/checktag.sh`, used by `tap.sh`, `formula.sh` and `deb.sh`. `ahto upgrade` replaces
  a binary a package manager owns (follow-up).

## Follow-up: `ahto upgrade` and package managers (2026-12-03, issue #596)

- **Asked.** After `brew install` or `apt install` (#584, #586, PR #594), `ahto upgrade` would
  replace a file the package manager owns.
- **Found.** `cli/upgrade.go` resolved the running binary's path and installed over it, with
  one guard, a build from source, overridden by `--force`. Nothing looked at who owns the path.
- **Decided.** The same guard grows a second case, with the same override. `--force` already
  means "replace what the command would leave alone", so no new flag. The check is
  `upgrade.PackageManaged(exe, dpkgInfo)` in `src/upgrade/owner.go`: a `Cellar` directory in
  the resolved path means Homebrew (`brew upgrade ahto`); a line equal to the path in
  `/var/lib/dpkg/info/ahto.list` means apt (`sudo apt upgrade ahto`). The path is the one
  after symlinks, so Homebrew's `bin/ahto` link resolves into the Cellar. `--check` does not
  refuse; its note names the command. The dpkg directory is a parameter, so tests use a scratch
  directory.
- **Built.** The helper, a refusal in `runUpgrade` before any download, table tests for the
  path cases and for the three outcomes (refuse, check note, no manager), and the line in
  `docs/commands.md`.
- **Not proven.** A real brew or apt install (the packages are not released yet).

### Follow-up: tighter owner match (#606, 2026-12-03)

- **Asked.** Review of #601 found two gaps in `PackageManaged`.
- **Found.** Any path part named `Cellar` counted as Homebrew, so a script install below a
  user directory called `Cellar` was refused. On a usrmerge system a package listing
  `/bin/ahto` did not equal the resolved `/usr/bin/ahto`.
- **Decided.** Homebrew needs `Cellar/ahto/<version>/<file>`. The dpkg lines and the binary
  path are both compared after `filepath.EvalSymlinks` (a missing path stays as cleaned), in
  the one existing function, with no second matcher.
- **Built.** Table cases for a user `Cellar`, other formulae and a missing version part, and a
  temp-dir symlink test for the usrmerge layout. The test is renamed `TestUpgradePackageManaged`
  so `-run Upgrade` covers it.
- **Not proven.** A real brew or apt install.

## Follow-up: #595 merged onto main after #594 landed (2026-12-03)

- **Asked.** #609 was stacked on #594. #594 squash-merged to main as bb91cd76, so #609 now
  targets main and conflicted in the eight files both touched.
- **Found.** The only change #609 owns is five files: `release.yml` (apt job checksum and
  build steps), `deb.sh`, `formula.sh`, `ahto.rb.in` and this ADR. The other conflicts were
  squash artefacts: main already carries the same #594 content.
- **Decided.** Merge main in (no rebase, no force-push); take main's version of the eight
  conflicted files and re-apply #609's own five-file patch on top, so the scripts #594 put on
  main read `scripts/assets.txt` and there is still one asset list. `apt-probe.sh`,
  `apt-probe-test.sh`, `demo-server.sh`, `tap.sh`, `apt.sh` and `checktag.sh` spell no archive
  name, so they needed nothing.
- **Built.** The merge commit. `shellcheck -x -P SCRIPTDIR` is clean on the release scripts;
  `formula.sh` renders all four targets from a fake SHA256SUMS; Go tests for `src/upgrade`,
  `src/bundle`, `src/objstore` and `cli` pass.
- **Not proven.** `deb.sh` was proven in `debian:bookworm-slim` with a stub binary in the
  archive (builds, `dpkg -i`, runs, `dpkg -r`), not with a real arm64 archive; it uses GNU
  `touch`, so it does not run on a Mac. Neither is the workflow itself proven. `.github/workflows/release.yml` still has the legacy raw
  `ahto-linux-amd64` binary name in the publish and apt-upload steps (the transition names,
  ADR 0018).

## Note 2026-12-03: self-repository syntax for the Windows reusable workflow

`release.yml` calls `windows.yml` with `uses: $/.github/workflows/windows.yml` instead of
`./.github/workflows/windows.yml`. Reason: zizmor's `self-repository` audit (code-scanning alert
17) flags the workspace-relative form. GitHub added the `$/` form on 2026-07-30 (changelog
"Reference same-repository actions with self-repository syntax"; runner 2.336.0 or newer; works
for reusable workflow calls). zizmor docs read 2026-12-03. Known gap: actionlint 1.7.12 (latest,
2026-03-30) rejects `$/` in `jobs.<id>.uses`; CI does not run actionlint, so nothing fails.

## Follow-up: #609 merged with main after #591 landed (2026-12-03)

- **Found.** #591 (1aed5711) put Windows on main and added a self-repository note to this ADR.
  Only this ADR conflicted; both notes are kept. `release.yml`, `scripts/assets.txt` and
  `assets_test.go` merged cleanly, so there is still one asset list.

## Follow-up: release.yml verifies sums in one script (2026-12-03)

- **Found.** The apt job's checksum step piped a `grep` into `sha256sum -c` without pipefail,
  so an empty match could pass with nothing checked, and the bundle job ran
  `dist/ahto-linux-amd64` with no check at all (issue #642 item 1). The `$/` form of the
  windows.yml call stays as on main (see the self-repository note above); actionlint's complaint
  about it is known and tracked in #641.
- **Decided.** One script, `scripts/verify-sums.sh
  <dir> <SHA256SUMS> <pattern>`, takes the matching lines, fails when there are none, then runs
  `sha256sum -c` in the directory. The apt and bundle jobs call it with the prefix from
  `scripts/assets.txt`. The bundle job now checks out the repo and downloads SHA256SUMS.
- **Not shared.** `formula.sh` keeps its awk lookup: it reads one exact name and returns the
  sum to paste into a formula, it checks no file on disk.
- **Built.** `scripts/verify-sums-test.sh` proves good passes, empty match fails, bad sum fails.

## Follow-up: release.yml folds its repeated steps and gets a dry run (2026-12-03, #641, #642)

- **Asked.** #642 rest: use `$asset_prefix` instead of hard-coded names, fold the three secret
  gates and the download-and-verify pair into scripts, and make the bundle check exact. #641:
  prove the `$/` call to `windows.yml` resolves on a runner before the next tag.
- **Found.** A workflow audit (2026-12-03) saw that the bundle job verified with the prefix
  pattern `" ahto-linux-amd64"`. A prefix also matches `ahto-linux-amd64.tar.gz`, so the raw
  binary that then runs with the release secrets was unchecked if only the tarball had a sum
  line. `release.yml` had no dry-run path: it ran on `v*` tags only.
- **Decided.**
  - `scripts/verify-sums.sh --exact <dir> <SHA256SUMS> <name>` matches the name field exactly
    (also `*name` binary mode), and also fails when the file is listed but missing on disk.
    The prefix mode stays for groups of files. Anything that runs or is installed is checked
    by exact name.
  - `scripts/verify-release.sh <tag> <dir>` downloads the release's SHA256SUMS and checks the
    amd64 binary and both Linux archives by exact name; bundle and apt both call it.
  - `scripts/gate.sh <label> <VAR>...` is the one secret gate (bundle, tap, apt). The env of
    each gate step still names its own secrets, so a secret reaches no step that does not list it.
  - Dry run: `workflow_dispatch` on `release.yml`, no inputs. `build`, `publish`, `bundle`,
    `tap` and `apt` carry `if: github.event_name == 'push'`; only `web-app` and
    `build-windows` run, neither has secrets, an environment or a publish step (the Windows
    build only uploads a workflow artifact). Because no input turns publishing on, a dry run
    cannot publish by a wrong click. The Linux and macOS build is skipped in a dry run: its
    version check compares against the tag name.
  - Left as is: the `pattern: ahto-*` artifact downloads (artifact names are workflow names,
    not asset names, and `with:` inputs cannot read `scripts/assets.txt`) and the upload and
    attest paths `dist/ahto-*-*` for the same reason. A composite action for the download was
    not added: it would be a second `$/` use (unproven until the dry run), for a four-line step.
- **Built.** The scripts above, `scripts/gate-test.sh`, new cases in `scripts/verify-sums-test.sh`
  (exact match, tarball-only line, binary-mode line, listed-but-missing, tampered).
- **Gate for those tests (#646, 2026-12-03).** Asked: no check ran `scripts/verify-sums-test.sh`
  or `scripts/gate-test.sh`. Found: `apt:probe:test` already shows the pattern (a mise task plus
  an entry in `ci/checks.json` with path inputs); no other test wiring for these scripts exists.
  Decided: one task, `release:test`, runs both; its check entry runs only when a release script,
  its test, `.github/workflows/release.yml` or `mise.toml` change. Both need GNU `sha256sum`,
  which the CI image has. Built: `release:test` in `mise.toml` and its entry in `ci/checks.json`.
  Proof: the task passes; flipping `run=false` to `run=true` in `gate.sh` made it fail (reverted).

## Follow-up: Windows MSI and winget manifest, signing deferred (2026-12-03, issue #624)

- **Asked.** A signed MSI and a winget manifest, so Windows does not warn at install and
  `winget upgrade` works (follow-up of #585). Do everything that needs no certificate.
- **Found.** Windows has one definition, `.github/workflows/windows.yml` (also called by
  `release.yml`), which builds `ahto.exe` and the zip on a `windows-2025` runner and uploads the
  artifact `ahto-windows`. `publish` downloads `ahto-*` and already sums, attests and uploads
  `ahto-*-*`, so a second Windows file in a `ahto-*` artifact is released with no change to
  `publish`.
  The asset layout lives in `scripts/assets.txt` (kept equal to a copy in `get.sh` by a Go test).
  The Homebrew path (`ahto.rb.in`, `formula.sh`, `tap.sh`) is the model for a manifest filled
  from `SHA256SUMS`. No MSI, winget or signing code existed (searched `windows`, `msi`, `winget`,
  `goreleaser`, `zip` on 2026-12-03; there is no goreleaser).
- **Decided.**
  - WiX 5 (`wix build`, dotnet tool, pinned 5.0.2) in the Windows job, not a cross-build: the
    runner already has dotnet, and the MSI wraps the `ahto.exe` built there. WiX 6 is not used
    (its licence asks a maintenance fee for some uses; 5 is MS-RL).
  - Per machine: `ahto.exe` in `%ProgramFiles%\ahto`, that folder on the system PATH, a major
    upgrade replaces the old version. The zip and `get.ps1` stay for per-user installs, and
    `ahto upgrade` keeps using the zip.
  - One MSI file in its own artifact `ahto-windows-msi` (so a pre-release can upload the zip
    alone), `ahto-windows-amd64.msi` (`windows_msi_ext` in
    `assets.txt`), so it is in `SHA256SUMS` and attested like every other asset.
  - ProductCode is derived from the version (`scripts/lib/msi.sh`), never typed: the MSI build
    and `scripts/winget.sh` both call it, so the winget manifest names the MSI's own code.
    The UpgradeCode is one constant in `scripts/ahto.wxs`.
  - winget manifest (`InOrbit.Ahto`, three files, schema 1.9.0) from `scripts/winget/*.yaml.in`
    by `scripts/winget.sh`, from the release's `SHA256SUMS`; depends on `Git.Git` (crawl runs
    git). Release job `winget` writes it and keeps it as the artifact `winget-manifest`. It does
    not submit to microsoft/winget-pkgs: that needs a fork and a token.
  - Pre-releases get no MSI and no winget manifest (review of #659). `msi_version` keeps only
    the numeric part, so `v0.1.6-rc.1` and `v0.1.6` would share a version and a ProductCode, and
    MajorUpgrade could not replace the rc. The alternative, the rc number in a fourth field
    (`0.1.6.N`), was rejected: `0.1.6.1` sorts after `0.1.6`, so an rc would look newer than
    its own release. So `windows.yml` skips the MSI steps and the MSI upload for a tag with a
    `-`, the `winget` job in `release.yml` does not run for one, and `winget.sh` refuses one.
    Development builds on a pull request still build an MSI (never released) to prove it.
  - The MSI Manufacturer is "InOrbit", the winget Publisher.
  - The SHA-256 lookup (awk, the 64-character check, the refusal) is one `sum_of` in
    `scripts/lib/sums.sh`, used by `formula.sh` and `winget.sh`. `tap.sh` calls `formula.sh`
    and `apt.sh` has no such code. Copies that stay: `get.sh` (the installer is fetched alone
    and cannot source a library) and `verify-sums.sh` (checks files against the sums, a
    different job). Folding also fixed a latent bug: `formula.sh` took each sum inside a `$(...)`
    in the `sed` arguments, where a failed lookup does not stop the script, so a missing sum
    printed a formula with an empty one; the sums are now assignments, and the test covers it.
  - Signing is a marked, skipped step in `windows.yml` (needs a certificate). It never runs
    unless the variable `AHTO_WINDOWS_SIGNING` is `yes`, and then it fails until a signtool call
    is written. Until then the exe and MSI are unsigned and SmartScreen warns.
- **Built.** `scripts/ahto.wxs`, `scripts/msi.sh`, `scripts/lib/msi.sh`, `scripts/lib/sums.sh`,
  `scripts/winget.sh`, `scripts/winget/*.yaml.in`, `scripts/winget-test.sh` (in `release:test` and its `ci/checks.json`
  entry), the MSI and msiexec smoke steps in `windows.yml`, the `winget` job in `release.yml`.
- **Proof.** `winget-test.sh` (manifest fields, sum, ProductCode stable per version and
  different between versions, refusals). The Windows job on the PR builds the MSI, installs it
  with `msiexec /i /qn`, runs the installed `ahto.exe --version`, checks the machine PATH and
  uninstalls it, then checks that the ahto folder is off the machine PATH again. A further step
  runs `winget.sh` with the MSI's real sum and a fixed test tag (`v9.9.9`) and checks the three
  files exist and carry that sum. `winget-test.sh` also covers `sum_of`, the pre-release
  refusal and `formula.sh` stopping on a missing sum.
- **Checked, not a defect.** `release.yml` calls `uses: $/.github/workflows/windows.yml`;
  actionlint 1.7.12 reads `$/` as an error. It is the self-repository form (see the note
  above), present since #591, tracked in #641. Not changed here.
- **Skipped.** Verifying the hash of the wix nuget package after install: `dotnet tool install`
  has no hash-lock option, so it needs a hand-rolled download and compare, which is not cheap
  and pins no more than the exact version already does. Left as it is.
- **Not proven.** A tag release run (the `winget` job and the MSI in a published release),
  `winget validate`/install of the manifest, the submission to winget-pkgs, and any signing.
- **Left for the owner.** A code-signing certificate (an OV or EV certificate or a cloud
  signing service) and, for winget, a token for a fork of microsoft/winget-pkgs.

## Follow-up: macOS link strips unused C code (2026-12-03, issue #578)

- **Asked.** The next size step for #578 after archives, musl, brew and apt: what else can be cut
  from the binary without a custom DuckDB build.
- **Found.** The Linux static link has `-Wl,--gc-sections`; the macOS link had no equivalent,
  so ld64 kept every object of DuckDB's static libraries that the Go side pulls in. Adding
  `-extldflags=-Wl,-dead_strip` is the macOS counterpart. Go 1.27.4, darwin/arm64, main
  f5cd0969, same command both times (`go build -tags duckdb_arrow -trimpath -buildvcs=false
  -ldflags "-s -w -X main.version=t"`, no web app embedded):
  - raw: 155,994,418 bytes before, 151,817,122 after (-4.18 MB, -2.7%).
  - `gzip -9`: 49,258,027 before, 48,184,372 after (-1.07 MB, -2.2%).
  - `scripts/build.sh darwin/arm64` archive after: 48,393,041 bytes.
- **Decided.** Add it to the non-static branch of `scripts/build.sh` for darwin only. It is
  small, but free and the same idea as the Linux flag. Not taken: UPX (see above), dropping the
  tpch, tpcds and icu libraries (needs a fork of the DuckDB bindings; DuckDB stays the bulk of
  the file, about 45 MB of code plus its tables).
- **Proof.** Before and after binaries, each on its own data directory: `crawl` of this
  checkout gave identical counts (4,869 parsed, 776 commits), `query sql` on commits, a JSON
  operator, a `Europe/Berlin` time zone conversion (icu), list and regex functions, and a
  parquet write and read returned the same rows; `ahto doctor` ok; `codesign --verify` valid
  (ad hoc, linker-signed, as before); `scripts/get.sh --from dist` installed the archive.
- **Not proven.** A tag release run; the darwin/amd64 build (same flag, not built here); an
  MCP smoke on a served gateway (no parse, index, query or MCP code changed, only the link).
- **Left for the owner.** Secrets `AHTO_TAP_TOKEN` and `AHTO_APT_KEY`, the R2 bucket and
  `lake.ahto.dev` (listed above), and a first tag release to exercise the `tap` and `apt` jobs.
  The tap repository itself already exists. Notarization (an Apple developer identity) is
  optional and would remove the `xattr` step for browser downloads.

## Update 2026-12-04: ad-hoc sign darwin/amd64 in the build

- **Found.** The v0.1.6 tag release failed in "build darwin/amd64" on the Intel macOS runner.
  The macOS smoke step runs `codesign --verify` and got "code object is not signed at all, in
  architecture x86_64". Apple's linker signs arm64 output on its own, not x86_64. The check was
  added after v0.1.5, so this was its first run on Intel. The dry run skips the build matrix,
  so nothing caught it. The "Not proven" line above (darwin/amd64 not built here) was the gap.
- **Decided.** `scripts/build.sh` ad-hoc signs a darwin binary (`codesign --force --sign -`)
  when it does not already verify. It runs inside `build()`, so it comes before the archive and
  `SHA256SUMS`. arm64 is untouched, because it already verifies. No `.github/` change.
- **Proof.** On darwin/arm64: `scripts/build.sh` output verifies. A copy with its signature
  removed (`codesign --remove-signature`) fails verify, then passes after the same signing line.
- **Not proven.** The Intel runner itself; the next tag run proves it.

## Update 2026-12-04: the README lists every install path (issue #578)

- **Asked.** The owner asked for the README to carry the Homebrew and other install
  instructions, not only `docs/getting-started.md`.
- **Found.** The README quick start showed only the one-line `install.sh`. The Homebrew,
  APT and Windows commands were in `docs/getting-started.md` alone. On 2026-12-04 the tap
  `inorbithr/homebrew-tap` has no `Formula/ahto.rb` yet and the APT repository is first
  published by the next tag, so both are written as available from that release.
- **Built.** The README quick start now has the Homebrew, APT and Windows lines, copied from
  `docs/getting-started.md` so the two say the same, and the upgrade rule (the package
  manager upgrades its own install, `ahto upgrade` the one-line install).
- **Not proven.** `brew install inorbithr/tap/ahto` and `apt install ahto` until the first
  release that publishes them.

## Update 2026-12-04: gate names arrive intact in the apt and bundle jobs (issue #578)

- **Asked.** Fix the "apt repository" and "crawl bundle" jobs of release run 47316309307 (tag
  v0.1.7), which failed with `scripts/gate.sh: line 17: AHTO_PUBLISH_R2_API_TOKEN: invalid
  variable name`. v0.1.5 had passed.
- **Found.** Both gate calls in `release.yml` were plain YAML scalars with a `\` line
  continuation. A plain scalar folds the newline into a space, so bash got `\ NAME`, an escaped
  space, and the name reached `gate.sh` with a leading space; `${!n:-}` then crashed. Every other
  `run:` with a `\` in `.github/workflows/*.yml` (ci.yml, release.yml) is already a `|` block, so
  nothing else had the problem. `actionlint` 1.7.12 gives the same output with and without the
  bug (shellcheck sees valid shell after YAML folding), and zizmor does not check this either,
  so neither CI check could catch it. The dry run from #641 and #642 runs the gate on a
  fork-less env where the names are all set on one line, and so did not see it.
- **Decided.** Make both gate calls `|` block scalars (backslash continuation kept). Make
  `gate.sh` reject a name that is not `[A-Za-z_][A-Za-z0-9_]*` with `::error::` that names the bad
  argument in quotes, exit 2, no trimming. Names only, never values.
- **Built.** `scripts/gate.sh` (identifier check), `scripts/gate-test.sh` (bad names fail loudly;
  every `gate.sh` step of `release.yml` is parsed as YAML and its `run:` text is executed with all
  its names set, which must give `run=true`), run by `mise run release:test`. Before the fix the
  new test fails on the bundle job; after it passes.
- **Not proven.** The real apt and bundle publish, which only runs on a tag.
- **Also (same PR).** v0.1.6 was tagged but its build failed, so v0.1.7's generated notes started
  at v0.1.6 and listed only #671. `gh release create` now gets `--notes-start-tag` set to the
  current latest published release (`gh release view`), when there is one, so a failed tag drops
  no pull requests. Proven by the next tag run only.
- **Also (2026-12-04).** The v0.1.8 apt job failed at its `apt-ftparchive` presence check:
  `ubuntu-latest` has no `apt-utils`. The apt job now installs it (`apt-get install --no-install-recommends apt-utils`) before `scripts/deb.sh`, inside the gated step, and keeps the check. `dpkg-deb`, `gpg`, `gzip`, `tar` and `find` come with the image. Proven by the next tag run only.

## Update 2026-12-04: a container image people run (issue #578)

- **Asked.** A Docker image of ahto for people to run, not the CI image (`ci/Dockerfile`), built
  from source with the release's script and flags, for linux/amd64 and linux/arm64, with a compose
  example, a mise task, docs and a publish job.
- **Found (read 2026-12-04).** `ci/Dockerfile` and the root `.dockerignore` are the CI tool image
  and keep `.git`; nothing else built an ahto image. `compose.yaml` holds only the adapter test
  servers. The Linux release binary is static musl (`AHTO_STATIC=1`, mimalloc) built in a pinned
  Alpine Go image (`release.yml`), so it needs no glibc. `ahto serve` takes `--listen` and needs
  `protocol.allow_remote` for a non-loopback address; `/healthz` is the health endpoint; crawling
  runs `git` (2.42.0 or newer). `scripts/demo-server.sh` is a systemd setup, not reusable here
  beyond its config keys. No duplicates of an image build were found.
- **Decided.**
  - `deploy/docker/Dockerfile`, context the repository root, with its own ignore file
    (`Dockerfile.dockerignore`, which BuildKit prefers over the root one, so the CI image's
    context is untouched). `deploy/docker/` leaves room for a second image beside it.
  - Stages: the web app (pnpm 12.9.1, node 24 as in `mise.toml`), then `scripts/build.sh` with the
    release's environment in the same pinned Alpine Go image, then Alpine 3.22 (the release's
    clean-machine image) with `git` and CA certificates. Not distroless: `crawl` needs `git`.
  - Non-root user 10001, data under `/data` (one volume), `HEALTHCHECK` on `/healthz`, OCI labels
    with Apache-2.0, `ENTRYPOINT ["ahto"]`, `CMD serve --listen 0.0.0.0:8080`.
  - A second target, `release`, copies the Linux archive of a published release. The publish job
    uses it for both architectures with no emulated build. The default target, `source`, builds
    from source; a foreign architecture is built under emulation, which is slow.
  - Publish: job `image` in `release.yml`, after `publish`, to `ghcr.io/inorbithr/ahto` as `:<tag>`
    and `:latest` (not for pre-releases), provenance and SBOM, an attestation, with the actions'
    pins reused from `ci-image.yml` and `release.yml`.
  - The port is published on 127.0.0.1 in the docs and the compose file: the gateway has no sign-in.
- **Built.** The files above, `mise run docker:build`, `deploy/docker/compose.yaml`, a Docker
  section in `docs/getting-started.md` and a link in the README.
- **Proved 2026-12-04 (host arch, linux/arm64).** The image builds; `version` prints the stamped
  version, go1.27.4, git 2.49.1, cgo 1; `/healthz` and `/` answer 200; the health check turns
  healthy; the lake path is under `/data`; the process runs as user 10001. Size: 63.1 MB of
  content, 248 MB unpacked on disk (Alpine, git, the static binary with the web app).
- **Found while proving.** The docs build refuses public pages that name the private repository,
  so the Docker section sits in a private block (the public site does not show it).
  `go.mod` replaces `xid` with `third_party/xid`, so the build copies it before `go mod download`.
- **Not proven.** The publish job (tag runs only) and the amd64 image.

## Follow-up: actionlint runs in CI (#792, 2026-12-04)

- **Asked.** CI did not type-check workflow expressions; zizmor is a security audit. PR #787 added
  `replace()` to `release.yml`, GitHub Actions has no such function, and every check stayed green;
  actionlint run by hand caught it. A grep of `.github/`, `mise.toml` and `scripts/` found no
  actionlint step (and no earlier pin).
- **Decided.** A pinned actionlint run over `.github/workflows/*.yml` as the mise task `actionlint`
  (`scripts/actionlint.sh`), listed in `ci/checks.json` like `deploy:ansible`: the tool is pinned per
  task (actionlint 1.7.12, latest release, 2026-03-30) and the entry sets `MISE_DISABLE_TOOLS=`. It
  needs no `.github/` change, because CI runs every entry of `ci/checks.json`. Only the `$/`
  reusable call of `windows.yml` (the finding in the note of 2026-12-03, #641) is suppressed, by a
  message pattern that names that path; the comment in the script says why. Any other finding
  fails. shellcheck and pyflakes are off so the verdict does not depend on the machine.
- **Proved.** On main: no output, exit 0. With `${{ replace(github.ref, 'a', 'b') }}` added to a
  step of `release.yml`: `undefined function "replace"`, exit 1.
- **Not proven.** The check inside a real CI run (it runs when this PR's CI does).

## Update 2026-12-04: why the releases failed, and the image job hardened (issue #716)
- **Asked.** Harden the `image` job (environment gate, checksum, narrower download, one
  provenance) and find why `release.yml` runs failed, so that no ghcr image exists.
- **Found (`gh run list` and `--log-failed`, 2026-12-04).** `release.yml` runs on tags only (and
  by hand); main never starts it. Three tag runs failed, each for its own cause, all fixed on main
  except the last:
  - v0.1.6, run 47311960815: the darwin/amd64 install check, "code object is not signed at all"
    (fixed by #671, ad-hoc signing).
  - v0.1.7, run 47316309307: the `bundle` and `apt` jobs, `gate.sh: invalid variable name` from
    a folded YAML line (fixed by #680); the tap job failed as below.
  - v0.1.8, run 47347561186: the `apt` job, "apt-ftparchive is missing on this runner" (fixed by
    #695, installs apt-utils); the tap job failed as below.
  - v0.1.7 and v0.1.8, `homebrew tap`: `gh: Resource not accessible by personal access token
    (HTTP 403)` at the first call of `scripts/tap.sh`. The token `AHTO_TAP_TOKEN` is set but does
    not carry Contents and Pull requests write on the tap repository. Not a code fault; the owner
    re-issues the token. Still open.
  - The `image` job (#709) merged after the v0.1.8 tag, so it has not run on any tag yet: the
    missing ghcr image is that, not a failure. The `publish` job succeeded for v0.1.7 and v0.1.8.
- **Decided.** `image` gets `environment: release` (no secret of it is used; the gate is for a
  protection rule or tag rule the owner adds later; the environment has none today). The
  tarballs are checked with the existing `scripts/verify-release.sh` before the build. The Linux
  build artifacts are named `ahto-linux-<arch>`, so `image` downloads `ahto-linux-*` only.
  Provenance is attested once, by `attest-build-provenance`, so BuildKit's `provenance` is off;
  the SBOM stays. Permissions stay as they were: all four are used. The lighter image is not
  built here.
- **Built.** The edits in `.github/workflows/release.yml`. Not proven: the job runs on a tag only.

## Follow-up: jactionlint replaces actionlint (#808, 2026-12-04)

- **Asked.** `mise run actionlint` prints a deprecation warning: the mise tool `actionlint` is
  deprecated in favour of the `jactionlint` fork. Move the task to the supported tool, pin the
  current release, keep the check failing on a bad expression.
- **Found (2026-12-04).** The claim holds. `jdx/mise` added `jactionlint` and deprecated
  `actionlint` in the registry on 2026-10-05 (commit `5b57299ab`, #13960); the deprecation text
  reads "jactionlint is an actively maintained fork of actionlint ... Run `mise use jactionlint`
  instead". The registry of the mise build here (2026.9.12, older than that commit) lists
  `actionlint` without a deprecation and does not know `jactionlint`, so the warning does not show
  on this machine. `jdx/jactionlint` is a standalone repository (not a GitHub fork), created
  2026-10-05; its NOTICE says it is a fork of `rhysd/actionlint`, keeps its checks and its parser.
  Latest release: v2.7.0, published 2026-11-28. The upstream actionlint latest is still 1.7.12
  (2026-03-30).
- **Decided.** Use `github:jdx/jactionlint` at 2.7.0, pinned in the task, not the bare `jactionlint`
  shorthand: the shorthand needs a mise that knows the registry entry, and the aqua backend has no
  registry for `jdx/jactionlint`. Run `--profile correctness`, which is what actionlint checks; the
  default profile adds policy and security rules (timeouts, concurrency, pinning) that are not this
  check's job and that zizmor covers. Ignore the `shellcheck` and `pyflakes` rule IDs, as the old
  `-shellcheck= -pyflakes=` flags did. The `$/` suppression of #641 is dropped: with jactionlint
  the `windows.yml` call is not a finding (checked with `--no-ignores`), so the pattern would only
  hide a future finding of the same text.
- **Built.** `mise.toml` (the task `actionlint` now pins `github:jdx/jactionlint` 2.7.0) and
  `scripts/actionlint.sh` (same script, new binary and flags). `ci/checks.json` and `.github/` are
  unchanged.
- **Proved (2026-12-04).** On the repo's workflows: `mise run actionlint` exit 0, no output. In a
  scratch copy with `${{ replace(github.ref_name, 'v', '') }}` in a step: `undefined-function
  "replace"`, exit 1. Not proven: the warning is gone in a mise that prints it (the local mise is
  older than the deprecation); the tool no longer uses the deprecated `actionlint` shorthand, so
  the warning has no tool to attach to. The check inside CI runs with the PR's CI.
- **Gap, found in review (2026-12-04): no checksum from mise.** The reviewer held #844 because the
  pin `github:jdx/jactionlint` 2.7.0 has no `mise.lock` entry, so mise checks no checksum.
  `mise lock` (with the seven platforms of the lock) reports "0 platform entries (7 skipped)": mise
  2026.9.12 does not lock the github backend. `mise.lock` is unchanged.
- **Decided (same day).** `scripts/actionlint.sh` checks the binary itself before it runs: the
  sha256 of the installed `jactionlint` must equal the pinned sha256 of the binary inside the 2.7.0
  archive for that platform (Darwin arm64 and x86_64, Linux x86_64 and aarch64). The archives were
  checked against `jactionlint_2.7.0_checksums.txt` (sha256 OK, 2026-12-04); the installed binary
  equals the Darwin arm64 one. Other platforms fail with a message. The sigstore bundle
  (`packslip.sigstore.json`) is not checked here: it needs `cosign`/`sigstore` on the runner, which
  the repo does not install. The pin moves with the version.
- **Proved.** `mise run actionlint` exits 0 with the check. A fake `jactionlint` first on PATH fails
  with "does not match the pinned 2.7.0 release", exit 1.

### The Windows workflow runs on any cli/ change (issue #805, 2026-12-04)

- **Asked.** Run `windows.yml` on every pull request that touches `cli/`, and make sure it
  compiles every `./cli` test file.
- **Found.** `windows.yml` triggered only on `cli/serve_background*` among the `cli/` files. #798
  added a `./cli` test that used `syscall.Kill`, which does not build on Windows, and no PR
  check caught it; #799 fixed it without a Windows run to prove it. The serve `--background`
  step already runs `go test ... ./cli`, which builds the whole `./cli` test binary, so every
  `./cli` test file is compiled there.
- **Decided.** Widen the path filter to `cli/**`; no new step, because the existing `go test`
  step already compiles all of `./cli` on Windows.
- **Built.** The path filter and two comments in `.github/workflows/windows.yml`. Cost: one
  Windows job (up to 45 minutes) on each PR that touches `cli/`.

### The apt and tap jobs failed on v0.1.6 to v0.1.8 (issue #897, 2026-12-05)

- **Asked.** Find why the apt repository and homebrew tap jobs failed on the last three tags, and
  whether darwin/amd64 still fails; make the tap job say why.
- **Found** (runs 47311960815 v0.1.6, 47316309307 v0.1.7, 47347561186 v0.1.8, read 2026-12-05).
  - apt, v0.1.8: `apt-ftparchive is missing on this runner`. The v0.1.8 tag predates #695, which
    installs `apt-utils` before that check; main already has it, so no workflow change is needed.
    `apt-utils` on ubuntu 26.04 (the runner image of that run) ships `/usr/bin/apt-ftparchive`
    (packages.ubuntu.com filelist, 2026-12-05). v0.1.7: the job failed in the `gate.sh` step in
    11 seconds, before the apt step; gate.sh has since been hardened (#646).
  - tap, v0.1.8: `gh: Resource not accessible by personal access token (HTTP 403)` on the first
    call to the tap (`git/ref/heads/main`), then exit 1 with no label. Cause: the secret
    `AHTO_TAP_TOKEN` (release environment) is set, so the gate passed, but it cannot read or write
    `inorbithr/homebrew-tap` (it needs Contents and Pull requests read and write on that
    repository, and the organization must allow the token). The value is the owner's to fix.
  - darwin/amd64: failed only on v0.1.6. It passed on v0.1.7 and v0.1.8, after #671 ad-hoc signed
    the darwin/amd64 binaries. No further change.
- **Decided.** Make `scripts/tap.sh` label every call to the tap and name the secret on a 401, 403
  or 404; leave the workflow alone. The workflow's dry run (workflow_dispatch) skips every
  publish job by design, so it cannot reach these steps; `scripts/tap-test.sh` proves the tap
  script against a stub `gh` instead.
- **Built.** `step` in `scripts/tap.sh`, `scripts/tap-test.sh` in `mise run release:test` and in
  the `release:test` inputs of `ci/checks.json`.

### The v0.1.8 formula added to the tap by hand, and two template faults (2026-12-06)

- **Asked.** `brew install inorbithr/tap/ahto` answered "No available formula": the tap had no
  ahto formula, because the tap job above never reached it.
- **Done.** `scripts/formula.sh v0.1.8` was run on the v0.1.8 release's `SHA256SUMS` and the
  output was proposed to the tap as `Formula/ahto.rb` (inorbithr/homebrew-tap#54), while the
  token fix of #897 waits.
- **Found.** The tap's CI (`brew style inorbithr/tap` and `brew audit --strict --online`, then an
  install test on macos-15 and ubuntu-24.04) failed twice on the generated file:
  - `FormulaAudit/ComponentsOrder`: `depends_on` must come before `on_macos`.
  - "`version 0.1.8` is redundant with version scanned from URL": the release URLs carry the
    version, so the `version` line is not allowed.
  After both fixes the tap CI passed on all four jobs (2026-12-06). `scripts/tap-test.sh` never
  ran Homebrew's own style and audit, so it could not see either fault.
- **Decided.** Fix the template, not the generated file only, so the release job's next formula
  passes the tap's CI as it is.
- **Built.** `scripts/ahto.rb.in`: `depends_on "git"` right after `license`, no `version` line.
  `scripts/formula.sh v0.1.8` now writes exactly the file the tap CI accepted.
- **Still open.** The release job's tap step waits on the `AHTO_TAP_TOKEN` fix (#897); until then
  each release needs the same hand step.
- **Proof (2026-12-06, 13:51 UTC).** inorbithr/homebrew-tap#54 merged. On an arm64 Mac,
  `brew update && brew install inorbithr/tap/ahto` installed it and `ahto --version` from
  Homebrew's bin prints `ahto version v0.1.8`. Homebrew warns when another `ahto` sits earlier on
  `PATH` (for example a local build in `~/.local/bin`); that one then runs instead.

### The v0.1.9 release stamped `-dirty` and published nothing (2026-12-06)

- **Asked.** Release v0.1.9 with its assets, and the Homebrew formula with it.
- **Found.** The v0.1.9 release run failed before publish:
  - The darwin/arm64 full build and all four light builds failed their version check, for
    example `dist/ahto-darwin-arm64 says 'ahto version v0.1.9-dirty', want 'ahto version v0.1.9'`.
    Fail-fast cancelled darwin/amd64. Publish, tap and apt were skipped, so v0.1.9 has no assets.
  - The cause: `mise.toml` sets `lockfile = true` and `mise.lock` is tracked. On a runner,
    `mise exec` writes that runner's platform into `mise.lock`, the checkout turns dirty, and
    `scripts/version.sh` (`git describe --tags --always --dirty`) adds `-dirty`.
  - The Linux full builds run in a container without mise, so they passed.
  - A local light build at the tag on a clean tree printed `ahto v0.1.9 (light)`, so the
    bundle key and the build script were not the cause.
- **Decided.** A tag build stamps the tag itself. `scripts/version.sh` already prefers a
  non-empty `AHTO_VERSION`, so the workflows set it; no script change. The v0.1.9 tag stays as
  it is (no tag is moved or deleted). The next release is v0.2.0: the 0.1 line ends at v0.1.9
  and the version moves to 0.2 (decided 2026-12-06).
- **Built.** `.github/workflows/release.yml` sets a workflow-level `AHTO_VERSION` to the tag
  on a `v*` tag ref (empty in the hand-started dry run) and passes it into the Linux container
  build. `.github/workflows/windows.yml` sets the same in its build step.
- **Decided (the process).** The fault was caught only after the tag, because nothing ran the
  macOS and light builds before it. From 2026-12-06 no release tag is pushed without both:
  - a green rehearsal of the exact commit: release.yml started by hand with the tag it will
    get, running the tag check, the web app, every full and light build with its version
    check and install test, and the Windows build;
  - an overview, `docs/releases/<tag>.md`: what a user gains or must change, not only the
    list of pull requests. v0.1.8 went out with the generated list only; its overview was
    written afterwards and added to that release.
- **Built (the process).** release.yml takes `workflow_dispatch` with a `tag` input. The
  first job, `tag and highlights`, checks the tag's form, refuses a rehearsal of a tag that
  exists, and fails a release tag that has no `docs/releases/<tag>.md`. The build, light and
  Windows jobs run in the rehearsal and stamp the rehearsed tag; publish, image, bundle,
  winget, tap and apt still run only on a tag push, so the rehearsal reaches no secret.
  windows.yml takes a `version` input from release.yml in place of its own copy of the
  expression. `docs/releases/v0.1.8.md` and `docs/releases/v0.2.0.md` are written.
- **Still open.** `mise exec` still writes `mise.lock` on CI, so any other job that runs
  `git describe --dirty` sees a dirty tree. Either stop the write on CI or commit every runner
  platform to the lock.
- **Proof.** `AHTO_VERSION=v0.2.0 scripts/version.sh` prints `v0.2.0`; with it empty the
  script falls back to `git describe`. The live proof is the v0.2.0 release run.

### v0.2.0, the first release through the rehearsal (2026-12-06)

- **Asked.** Release v0.2.0 only once it is proven working, with an overview, and get
  Homebrew to install it.
- **Before the tag.** main 2eae0836 carried the overview `docs/releases/v0.2.0.md` (#1045,
  #1049). A local build of that commit with `AHTO_VERSION=v0.2.0` printed `ahto version
  v0.2.0`, `ahto doctor` showed DuckDB ok, a crawl and a query returned commits, and
  `mcp-tools` listed 113 tools. The rehearsal (release.yml started by hand with
  `tag=v0.2.0`, run 47704335080) passed every leg: tag and highlights, web app, the four full
  builds, the four light builds and the Windows build. Main did not move during it (other
  sessions held their merges).
- **The tag.** v0.2.0 was pushed at 2eae0836. The release run (47705650770) published 19
  assets, and the GitHub release notes open with the overview. The darwin-arm64 archive
  matches `SHA256SUMS` and its binary prints `ahto version v0.2.0`, so the `-dirty` fault of
  v0.1.9 is gone.
- **Failed, needs the owner.**
  - homebrew tap: `create branch ahto-v0.2.0` answered HTTP 403 "Resource not accessible by
    personal access token". The tap token needs Contents and Pull requests read and write on
    inorbithr/homebrew-tap. The formula was then generated by hand with
    `scripts/formula.sh v0.2.0` and opened as inorbithr/homebrew-tap#55 (its CI passed on
    macOS 15 and Ubuntu 24.04).
  - apt repository and crawl bundle: `objstore: temporary credentials: refused: status 403`.
    The object store credentials of the release environment are refused, so neither is
    published for v0.2.0.
  - Both are recorded on issue #897.
- **Proven on macOS arm64 (2026-12-07).** The formula PR was merged in the tap at 03:24 UTC. On macOS arm64,
  `brew upgrade inorbithr/tap/ahto` went from 0.1.8 to 0.2.0, Homebrew's `ahto --version`
  prints `ahto version v0.2.0`, and `ahto doctor` reports git, lake and DuckDB v2.0.1 ok. The
  tap token's rights and the object store credentials stay open on #897, so the next release's
  tap PR, apt repository and crawl bundle still wait on them.

### The release highlights rule written once (2026-12-07)

- **Found.** The rule for the release overview, `docs/releases/<tag>.md` (what goes in it, that
  the release's first job fails without it, and that a pre-release may go without it), was
  written twice in `docs/development.md`: in full under "Release highlights", and again in step
  1 of "Two things come before every tag". `README.md` carries no release-note guidance, only
  install links to the latest release.
- **Changed.** Step 1 now names the file and links to "Release highlights", which is the one
  place for the rule. The rule itself is unchanged.
- **Also written more than once, reported, not changed:**
  - That a pre-release may go without highlights: "Release highlights" in
    `docs/development.md`, the comment above the `tag` job in `.github/workflows/release.yml`,
    and the `case` in that job, which enforces it.
  - What the highlights hold: "Release highlights" and the same comment in `release.yml`.
  - What makes a tag a pre-release (a `-` after the version): `scripts/checktag.sh` (the form
    it accepts), "Release highlights", and the `*-*` tests in `release.yml` (`tag` job, image
    `:latest`), `scripts/winget.sh` and the winget job's `if` in `release.yml`.
  - That a pre-release gets no MSI or winget manifest: `scripts/winget.sh`, `release.yml`,
    `.github/workflows/windows.yml` and this ADR's review section.

### v0.2.1 release candidate and decisions (2026-12-08)

- **Asked.** Release v0.2.1 with an overview, proven the way v0.2.0 was, and say plainly what
  is not in it. No earlier atlas record covered 0.2.1 (searched 2026-12-08).
- **What ships.** main 080e9374 (#1268) is the release candidate, 136 commits after v0.2.0.
  The overview is `docs/releases/v0.2.1.md`: the signed-in `ahto ui` and one sign-in path, the
  `tasks.write`, `source.write` and `runs.dispatch` grants, memory and index stability, the
  web app's restart handling and home card, Docker restart-loop reporting, and the crawl that
  follows no redirect to another host. The lake schema is unchanged at 1, so no data migration.
- **Decided: ship without phone sign-in.** The browser on the same machine signs in. A phone
  through an invite link and a passkey on an https origin is next, issue #1265. The overview
  says so.
- **Decided: publish signs with the token's own S3 key pair.** The temporary-credentials call
  was refused (Cloudflare error 10000; an Object Read and Write token works only with the S3
  API), so `bundle publish`, `upload-apt` and `bundle probe` sign with the token's key id and
  the sha256 of the token, and make no Cloudflare REST call (#1266). The cost: the one-hour,
  nine-action credential is gone and the pair has the token's bucket permission.
- **Decided: multipart parts use Content-MD5**, not `x-amz-checksum-sha256`, which R2 refused
  (#1268). Neither change is user-facing; the overview has one maintainers line.
- **Decided: the demo memory proof (4 GiB) waits until after the tag**, run on a copy, not on
  the live demo.
- **Proof.** ops-check run 48120465479 (built from the candidate, bundle probe, doctor and the
  dry apt signing) is green. The usable checks are recorded on issue #1198. The rehearsal of
  release.yml with `tag=v0.2.1` on the tagged commit is still required before the tag.
- **Not proven.** A real tag run for 0.2.1, the tap PR, the apt and bundle upload, and the
  demo memory proof.

### ops-check proves the tap token's own write right (#1273, 2026-12-08)

- **Asked.** The tap step read `permissions.push` of the tap repository. For a personal access
  token that field is the owner's role, not the token's right, so a Contents-read fine-grained
  token would pass and the release tap job would fail at the push.
- **Found.** Checked 2026-12-08 against the live API with `POST /repos/{o}/{r}/git/refs`,
  ref `refs/heads/ops-check-probe`, sha of 40 zeros. On a repo the caller may write (inorbithr/ahto,
  admin): 422 `{"message":"Object does not exist"}`. On a repo the caller may not write
  (cli/cli): 404 `{"message":"Not Found"}`. GitHub's reference page for create-a-reference
  (docs.github.com/en/rest/git/refs, read 2026-12-08) lists 201, 404, 409 and 422 and does not
  say which message goes with which; the messages above are observed, not documented. A fine-grained token
  without Contents write is documented to be refused with 403 "Resource not accessible by
  personal access token"; that case was not run (no such token here). The probe ref was not
  created in either run.
- **Decided.** The step treats only 422 with the message "Object does not exist" as proof of
  write, 403 or 404 as no write, and any other answer (409 empty repo, 422 "Reference already
  exists" or "Validation failed", 5xx) as no proof and a failure, so an unrelated 422 is never
  taken as success. It prints `X-Accepted-GitHub-Permissions` when GitHub sends it. A 201 fails
  the step loudly (the probe must never create a ref). Dropped: `permissions.push`.
- **Built.** `.github/workflows/ops-check.yml` step `tap`; header comments; CREDENTIALS.md and
  docs/development.md. The stale "temporary credentials" header comment is now the token's own
  key pair (see the decision above).
- **Not proven.** The step with the real `AHTO_TAP_TOKEN`, and the 403 answer of a read-only
  fine-grained token. The first ops-check run after merge shows both.

### The tap PR body carries the Docs and Monitors lines (2026-12-08)

- **Found, decided, built.** The v0.2.1 tap PR (inorbithr/homebrew-tap#59) needed the `Docs in inorbithr/ahto` and `Monitors` lines by hand, as #55 had. `scripts/tap.sh` now writes both into the body (from a temp file) and `scripts/tap-test.sh` checks them (issue #1278).

### A pre-release tag skips the apt job (2026-12-10, #1438)

- **Asked.** A tag with a `-` must not change what `stable` serves.
- **Found.** The apt job ran for every pushed tag and `scripts/apt.sh` writes `dists/stable` from only that tag's debs. After v0.2.1-rc.1 and v0.2.2-rc.1, `stable` served only the rc, so `apt upgrade` gave every apt user the candidate until the final tag replaced it. Nothing downstream of the job (no `needs: apt`, no probe or release-overview step) expects it to have run for a pre-release; `apt-probe.sh` only checks the age and signature of what is served.
- **Decided.** Skip the apt job for a tag with a dash, exactly as winget does: one condition, no change to `apt.sh` or the bucket upload. A separate `testing` suite was not chosen: the script rebuilds the whole suite from one tag's debs, so a second suite would need both suites kept across releases first. Apt users do not see candidates; the tap and the bundle job still run for an rc.
- **Built.** `!contains(github.ref_name, '-')` on the `apt` job in `.github/workflows/release.yml` (needs a workflow audit); `scripts/gate-test.sh` fails when the condition is gone; `docs/development.md` and `docs/getting-started.md` say pre-releases do not reach apt.

### The apt skip check reads the job's own if: line (2026-12-10, #1442)

- **Asked.** The #1440 check could be satisfied by a comment that names `!contains(github.ref_name, '-')`.
- **Decided.** `scripts/gate-test.sh` finds the `apt` job, takes its one `    if:` line with a trailing comment cut off, and requires the dash check and `'push'` there. It also runs on three fixtures that must fail: a comment inside the job, a trailing comment, and the condition on the winget job instead.
- **Built.** The check and the fixtures in `scripts/gate-test.sh`. No `.github` change.

### The formula states its version (2026-12-10)

- **Asked.** Issue #1436: the formula test failed for a pre-release.
- **Found.** The formula had no `version` line. For v0.2.2-rc.1 (tap PR #60) Homebrew read the version from the URL `.../v0.2.2-rc.1/ahto-linux-arm64.tar.gz` as `64`, so `assert_match version.to_s` failed. v0.2.1-rc.1 (tap PR #58) did the same; final tags parsed correctly.
- **Decided.** The template writes `version "<tag without v>"` itself, so Homebrew never guesses. No workflow change: the tap job already runs `scripts/formula.sh`.
- **Built.** `version "@VERSION@"` in `scripts/ahto.rb.in`; `scripts/tap-test.sh` builds the formula for v0.2.2-rc.1 and v0.2.2 and checks one version line equal to the tag without the v, and `ruby -c`.

### The version line only for a pre-release (2026-12-11)

- **Asked.** The tap PR for v0.2.3 failed two brew checks, both from the `version` line added for #1436.
- **Found.** `brew style`: `FormulaAudit/ComponentsOrder`, version must come before license. `brew audit`: "Stable: `version 0.2.3` is redundant with version scanned from URL". Tap PR #61 (v0.2.2) passed without the line; the tap PR for v0.2.3 was fixed by hand by dropping it.
- **Decided.** `scripts/formula.sh` keeps the line only when the tag has a `-` suffix (a pre-release, where the URL parse is wrong) and places it after `homepage`, before `license`. A final tag gets none.
- **Built.** The marker `@PRERELEASE_ONLY@` on the line in `scripts/ahto.rb.in`, the `case` in `scripts/formula.sh`, and both cases in `scripts/tap-test.sh`.

## Update 2026-12-11: the mimalloc package is pinned by major and version

Asked: the release rehearsal (run 48696977750, main a9542f9e) failed in "build linux/amd64" with "dist/ahto-linux-amd64.tmp.11 does not contain mimalloc: the allocator override did not link".

Found, inside the pinned image `golang:1.27.5-alpine` (Alpine 3.25.0): `apk add mimalloc-dev` now installs `mimalloc3-dev` 3.6.1-r0 (mimalloc v3). It ships the same files at the same path (`/usr/lib/libmimalloc.a`, a link to the secure build), so the library did link, but its strings carry the option prefix as `mimalloc_` only, with zero `MIMALLOC_` strings, which is what the guard in `scripts/build.sh` greps for. `mimalloc2-dev` 2.5.2-r0 is still in that Alpine, installs the same file set, and its library has the `MIMALLOC_` name. The two packages conflict, so one is installed. The same unversioned line was in `deploy/docker/Dockerfile`, so the container image build had the same break.

Decided: keep the allocator and the guard as they are and pin `mimalloc2-dev=2.5.2-r0` by name and version in both places, so a later image bump cannot switch the major silently (an image bump that drops that version fails the apk step, not the link check). Moving to mimalloc v3 is a separate change: it needs a guard for v3's names and a crawl benchmark against v2, since the allocator is there for DuckDB's memory behaviour under many threads. No test or benchmark in the repository compares the two majors; only the guard and the release check cover that mimalloc is linked.

Built: `scripts/build-linux.sh` (the one recipe the release job and the new `build-check` workflow both run), the pin in the Dockerfile, and `.github/workflows/build-check.yml`, which builds linux/amd64 on a pull request that touches the build script, the image recipe, the release workflow or mise.toml.

Built (2026-12-13, RFC 0055 step (b) prerequisite): `apt-probe.sh` fails on a redirect with a message that says the apt paths are never redirected, and `--compare` (or `AHTO_APT_COMPARE`) fetches `InRelease`, `Release` and `ahto.gpg` from two names and fails unless they are the same bytes; `public-safety.sh` takes its sites as arguments or `AHTO_PUBLIC_SAFETY_SITES`. Both share `scripts/probe-lib.sh` for bare host names; `scripts/apt-probe-test.sh` proves it against loopback fixtures only, never a real host.

## Update 2026-12-22: a release's build line names a clean commit, built by CI

Diagram: art-390dca6a4818ad4b89d0 (artifacts/diagrams/release-build-line.json)

- **Asked.** `ahto version` of a downloaded release said `-dirty` in its build line. Find out why and fix it.
- **Found.** In the logs of the v0.2.10 release run (50939585995, 2026-12-22) the build line was wrong in two ways:
  - `darwin/arm64`, `darwin/amd64` and `windows/amd64` printed `677afed854bd-dirty ci`. The commit is right and nothing in it was changed. This is the open point of 2026-12-06 above, and the cause is now known. The setup step installs only Go (`mise install --locked go`). The first `mise exec` after it finds the other tools of `mise.toml` missing, installs nine of them (buf, gitleaks, golangci-lint, govulncheck, helm, node, pnpm and the two protoc plugins) and writes the tracked `mise.lock`, all before `scripts/build.sh` looks at the checkout. The build needs none of them. The lock already has an entry for each of the five release platforms. `AHTO_VERSION` corrected the version string then, not the commit, which RFC 0054 stamps separately.
  - `linux/amd64` and `linux/arm64` printed `677afed854bd local`. They are built in a container, and `scripts/build-linux.sh` did not pass `GITHUB_ACTIONS` into it, so the build did not know it ran on CI.
  - No job compared the build line with anything: the release printed it and checked `--version` only.
- **Decided.** Stop the write, and keep `-dirty` strict. On the runners that build a binary, mise installs only the tools a job names; a missing one fails the job instead of being installed quietly. Any changed tracked file makes the commit `-dirty`, on CI too, `mise.lock` included. An earlier form of this fix let CI ignore a changed `mise.lock`. It was dropped: the lock pins the toolchain, so a release built with another toolchain would have called itself clean.
- **Built.** `release.yml`, `windows.yml` and the check job of `ops-check.yml` set `MISE_EXEC_AUTO_INSTALL` and `MISE_TASK_RUN_AUTO_INSTALL` to false, as `ci.yml` already did; `windows.yml` sets its own because a called workflow does not get the caller's environment. This closes the open point of 2026-12-06 for the jobs that build a release. `scripts/lib/build-stamp.sh` answers the commit and the origin, and `scripts/build.sh` stamps them. `scripts/build-linux.sh` passes `GITHUB_ACTIONS`. `scripts/build-line-check.sh <binary>` refuses a binary whose build line is not this commit and origin; the release's full builds, the Windows build and `build-check` run it on every full binary they can start. The light binary's `version` prints one line and no build line, so there is nothing to compare there. `scripts/build-stamp-test.sh` proves both in a throwaway repository (`mise run release:test`).
- **Found in the rehearsal.** The first rehearsal of this change used the tag v0.2.10-rc.1 (run 50949735261). All five full builds printed `f02986d625e7 ci`. The Windows job then stopped at `TestInstallRealDist`: the test signed the files for the stable channel, and `Install` rightly refuses that for a `-rc` tag. The test now signs for the channel of the tag (`ChannelOf`, the function `ahto release sign` uses). Without this, any real `-rc` tag would have failed on Windows.
- **Found in the second rehearsal.** Same tag, run 50952527623. All five full builds printed `c65fa0da9af3 ci` and the Windows job passed. The signing job then stopped at `scripts/verify-statement.sh`: `ahto upgrade --verify-only --version v0.2.10-rc.1` answered that this is not a release version. `ahto release sign` signs a `-rc` tag, and `ChannelOf` says it is installed only by naming it with `--version`, but `ahto upgrade` checked the name with `IsRelease`, which leaves `-rc` out. It now checks with `IsTag`, the same rule the signer uses. So `ahto upgrade --version` takes a release candidate, which it refused before; a source build's version (`v0.2.10-3-gb937550`) is still refused, and an upgrade without `--version` is unchanged. The real signing job runs the same script, so a real `-rc` release would have stopped there too.
- **Found in review, 2026-12-22.** Taking a candidate with `--version` was half of it: the installed `v0.2.11-rc.1` was then called a build from source, so a plain `ahto upgrade` refused, `--check` said to use git, and going back to v0.2.10 was not refused as a downgrade. `Newer`, the downgrade guard, the update check, `ahto doctor`, the `ahto version` warning and the guard that keeps a dev build off a release now ask `IsTag`. A candidate goes to its stable release with a plain `ahto upgrade`; an older release needs `--allow-downgrade`. The `channel` and `installed-by` fields still say `source` for `-rc.N`: clients read those published values, so a new one is its own change.
- **Not changed.** Releases up to v0.2.10 keep the build line they were published with; no asset is replaced. `signer none` is right until a Developer ID signs the binaries.
