---
kind: adr
number: 18
title: ahto upgrade replaces the binary with the newest release
status: accepted
date: 2026-11-30
public: false
summary: "One command, `ahto upgrade` (alias `ahto update`), replaces the running binary with the newest GitHub release. It takes the same steps as scripts/get.sh: the file for this OS and CPU, checked against the release's SHA256SUMS, run once with --version, then moved over the old file. A build from source is left alone unless --force. The update check of the base service now compares a release build with the newest release and tells it to run `ahto upgrade`."
---

## Context

- Asked on 2026-11-30: a way for an installed ahto to update itself, "ahto upgrade and ahto
  update or just one to keep it simple".
- What already existed, read on 2026-11-30 at main 38c88d9:
  - `scripts/get.sh` installs the newest release. It finds the tag, downloads
    the `ahto-<os>-<arch>.tar.gz` archive and `SHA256SUMS`, checks the sum, installs into `~/.local/bin`
    without sudo, and runs `ahto doctor`.
  - `.github/workflows/release.yml` publishes, for each tag `v*`, binaries for linux and
    darwin on amd64 and arm64, `SHA256SUMS`, `get.sh` and build attestations. Each binary
    prints `ahto version <tag>` for `--version`.
  - The base service's `CheckUpdate` (`src/base/update.go`) compared the commit of the
    running build with the head of the default branch and always suggested
    `git pull && mise run build`. For a release build that is wrong twice: main is nearly
    always ahead of the last tag, and an installed binary has no checkout to pull.
- A version stamped by `scripts/version.sh` is either a tag (`v0.1.2`) or
  `git describe` output (`v0.1.2-3-gb937550`, `-dirty`). Both are valid semver, so semver
  alone cannot tell a release from a source build.

## Decision

- **One command.** `ahto upgrade`, with `update` as an alias, in the Setup group next to
  `version` and `doctor`. Flags: `--check` (only report), `--version vX.Y.Z` (a given release,
  also an older one), `--from <url|dir>` (a release mirror or directory, the same as
  `get.sh --from` and the same `AHTO_DOWNLOAD_URL`), `--force`, `--output`.
- **One implementation, `src/upgrade`,** used by the command and by `CheckUpdate`:
  - `Latest` reads `/releases/latest` from the GitHub API through `forge.GetJSON`, without a
    token. GitHub leaves drafts and prereleases out of that answer.
  - `Install` reads `SHA256SUMS`, downloads the binary into a temp file in the target's
    directory while hashing it, refuses it on a sum mismatch or a missing sum, makes it
    executable, runs it with `--version` (it must say `ahto version <wanted tag>`), and only
    then renames it over the target. A failure at any step leaves the old binary and no
    temp file. The rename is atomic on one filesystem, and a running `ahto serve` keeps its
    old file until it is restarted.
  - Downloads use https only; plain http only to a loopback host, for a local mirror and
    tests.
  - A release is a version matching `^v\d+\.\d+\.\d+$`; `golang.org/x/mod/semver` orders
    them.
- **Source builds are left alone.** A version that is not a release (a `git describe`
    version or `dev`) is refused with the `git pull && mise run build` hint; `--force`
    replaces it with the release.
- **No sudo.** When the binary's directory is not writable, the command says so and points
  at `get.sh --bin-dir`. It never escalates.
- **CheckUpdate** answers a release build from `Latest`: `latest` is the tag, `latest_time`
  its publish time, `update_available` when the tag is a later release, `install` is
  `ahto upgrade`. A source build keeps the commit comparison. Public mode still refuses it.
  The proto comments of `CheckUpdateResponse` say both.

## Consequences

- Updating is `ahto upgrade` for anyone who installed with `get.sh`.
- The sum check guards against a broken or swapped download from a mirror, not against a
  compromised release; the build attestations (`gh attestation verify`) remain the way to
  check where a binary came from. Verifying them inside the binary would need Sigstore
  libraries and is not done.
- `get.sh` and `src/upgrade` take the same steps in two languages. They are kept together
  by the release layout (`ahto-<os>-<arch>.tar.gz` archives with one file inside,
  `SHA256SUMS`; raw `ahto-<os>-<arch>` files before 2026-12-03, ADR 0008), which both read;
  a change to that layout changes both.
- Windows (issue #585, 2026-12-03): the release carries `ahto-windows-amd64.zip` holding
  `ahto-windows-amd64/ahto.exe`, no raw binary (no old client ran there). `upgrade.Asset`
  returns the `.zip` name for `windows`, `unpack` picks `archive/zip` by the extension, and the
  new exe replaces the running one by renaming the old file to `ahto.exe.old` first (Windows
  cannot overwrite a running exe but can rename it), then deleting it; if Windows still holds it, the next start deletes `ahto.exe.old` (issue #625, `upgrade.RemoveOld`, one `os.Remove`, errors only logged at debug level). The zip's names are the
  `windows_archive_*` lines of `scripts/assets.txt`, held by the same layout test. The zip
  install tests run on Linux and macOS (their fake binary is a shell script); the Windows job
  runs the real thing: `ahto upgrade --from dist --force` on a copy of `ahto.exe`.

## Proof

- `go test -race ./src/upgrade ./src/base ./cli` on 2026-11-30: install, sum mismatch,
  missing sum, wrong version, not ahto, a 404 release, plain http off loopback, no release;
  the command's choices (check newer, same, source; refused source; forced; `--version`
  with and without `v`); CheckUpdate for v0.1.1, v0.1.2 and v0.2.0 against v0.1.2.
- `golangci-lint run` on the three packages: 0 issues.
- End to end on 2026-11-30 against the real v0.1.2 release (published 12:26 UTC), on a Mac
  (darwin/arm64), with this branch built and stamped `v0.1.1` in a scratch directory:
  - `ahto upgrade --check` and `ahto update --check -o json`: current v0.1.1, latest
    v0.1.2, "a newer release exists", exit 0, the file untouched.
  - `ahto upgrade`: downloaded `ahto-darwin-arm64` (153 MB) in about 20 s, upgraded true;
    `ahto --version` then said `ahto version v0.1.2`, and the file's sha256 matched the
    release's `SHA256SUMS` line.
  - A second `ahto upgrade` was answered by v0.1.2 itself, which has no `upgrade` command
    yet (it was tagged before this change). The first release that carries the command is
    the first one that can upgrade itself; until then `get.sh` installs it.

## Transition from raw binaries to archives (2026-12-03, issue #578, PR #583 review)

- **Problem.** v0.1.5 and older clients fetch the raw `ahto-<os>-<arch>` asset and look for its
  line in `SHA256SUMS`. An archive-only release would make `ahto upgrade` fail for every
  installed copy, with no way to repair itself.
- **Decided.**
  1. The release publishes the raw static binaries beside the archives, and `SHA256SUMS` lists
     both (and `get.sh`). New clients read only the archives.
  2. **When the raw files can go.** After the second release that carries an archive-aware
     `ahto upgrade`: by then a client on the first one has had a release to move to the second,
     and anyone left can run the `get.sh` of any release. Dropping them is a change to
     `scripts/build.sh` (stop listing the raw name in `names`) and to the release workflow's
     upload and attest paths; the first release without them should say so in its notes.
  3. **A new client against a release before the archives is not made to work.** `upgrade
     --version v0.1.5` fails in `Install` with "SHA256SUMS has no sum for ..." and now adds that
     those releases have only raw binaries and that the `get.sh` of the release installs one.
     A fallback to the raw name was weighed and left out: it needs its own download and verify
     path with no unpack, for a downgrade to a release this client has no reason to want, and
     the raw files are dropped later anyway. The hint costs one wrapped error.
  4. Names and layout are in `scripts/assets.txt`; a test (`src/upgrade/assets_test.go`) holds
     `upgrade.Asset` and `upgrade.Entry`, the copy inside `get.sh` and `build.sh` to it.
- **Proof.** `go test -tags=duckdb_arrow ./src/upgrade ./cli` (the layout test and the archive
  install tests).
