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
    `ahto-<os>-<arch>` and `SHA256SUMS`, checks the sum, installs into `~/.local/bin`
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
  compromised release. Since 2026-12-01 both also check the build attestation with
  `gh attestation verify` (see the addition below); verifying it inside the binary would
  need Sigstore libraries and is not done.
- `get.sh` and `src/upgrade` take the same steps in two languages. They are kept together
  by the release layout (`ahto-<os>-<arch>`, `SHA256SUMS`), which both read; a change to
  that layout changes both.
- No Windows build is published, so the command has nothing to install there yet; its
  tests skip on Windows.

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

## Addition: the build provenance is checked (2026-12-01)

- Asked: a security pass on 2026-12-01 found that the install and upgrade paths checked
  only `SHA256SUMS`. That file comes from the same release as the binary, so whoever can
  change one can change the other; it proves an intact download, not where the binary was
  built.
- Found:
  - `.github/workflows/release.yml` already signs a build provenance attestation for every
    `dist/ahto-*` binary with `actions/attest-build-provenance` (not for `get.sh`).
  - `gh attestation verify <file> --repo inorbithr/ahto --signer-workflow
    inorbithr/ahto/.github/workflows/release.yml`, run on 2026-12-01 against the real v0.1.3
    binary for darwin/arm64: exit 0 for the release file and for a copy of it (attestations
    are found by the file's sha256), exit 1 for a copy with one byte changed (no attestation
    for that digest), exit 4 when gh is signed out. Each run took about 5 s.
- Decided:
  - Both paths ask gh, the same command and the same answers, after the sum check and before
    anything is replaced. A Go Sigstore verifier would add a large dependency tree to every
    build; gh is already what GitHub documents for this check.
  - `--attestation` (env `AHTO_ATTESTATION`) on `ahto upgrade` and `get.sh`:
    - `auto`, the default: checks a binary downloaded from GitHub releases when gh is
      installed and signed in. Without gh it says why and goes on with the sum check, so an
      install on a machine with no gh still works. A check that fails refuses the binary.
    - `require`: always checks, also a `--from` release, and fails when gh cannot check.
    - `skip`: the sum check only.
  - A `--from` release (a mirror or `dist/`) is not checked in `auto`: a build from
    `mise run release` has no attestation.
  - `ahto upgrade` reports the outcome in a `provenance` field and in its note.
- Built: `src/upgrade` (`Client.Attestation`, `Client.GH`, `Installed{Version,
  Provenance}`, `attest`), `cli/upgrade.go` (the flag), `scripts/get.sh` (`--attestation`,
  `attest`), README, `docs/commands.md`, `docs/development.md`.
- Proof on 2026-12-01:
  - `go test ./src/upgrade ./cli ./src/base`: `TestAttest` runs a fake gh for a pass, a
    failure, signed out and missing, in `require`, `auto`, `skip` and an unknown mode; a
    refused binary leaves the old one and no temp file, and gh is asked with this
    repository and workflow.
  - `get.sh` with a fake gh and a `--from` release: `require` refused on exit 1 and on exit
    4 with the messages above, `auto` and `skip` installed without asking gh, an unknown
    mode failed, and `--dry-run` named the provenance step.
  - `get.sh --version v0.1.3` from GitHub with the real gh: "checked the build provenance of
    ahto-darwin-arm64 with gh attestation verify", then installed.
- Not built: `get.sh` itself is not attested, so a fetched `get.sh` is trusted as served by
  GitHub over TLS; attesting it means adding it to the `subject-path` in `release.yml`.
