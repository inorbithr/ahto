---
kind: adr
number: 38
title: The spec check runs in CI and release notes start with a highlights file
status: accepted
date: 2026-12-02
public: false
summary: "`.github/workflows/tla.yml` runs scripts/spec-check.sh on a pull request or push to main that changes atlas/specs, src/p2p or the script, with 120 s per cfg and the pinned, SHA-256-checked tla2tools.jar cached. It is not a required check. The release workflow passes docs/releases/<tag>.md, when it exists, to gh release create with --notes-file, so the release notes start with that text and go on with the generated notes."
---

## Context

- Asked on 2026-12-02 (issues 285 and 291, found in a review of the pull requests merged
  from 2026-11-15 to 2026-12-02): run the TLA+ spec check in CI, and read release
  highlights from a file in the repository.
- Read on 2026-12-02 at main 7567d73:
  - `scripts/spec-check.sh` and `mise run spec:check` existed; no workflow ran them.
    RFC 0036, chunk 6, designed a workflow of its own, `tla.yml`, apart from `ci.yml`.
  - `ci.yml` runs in a container with no Java, and the repository keeps one workflow per
    concern (`sandbox.yml` has the same path-filter shape). `ci.yml` was therefore not
    extended.
  - `release.yml` created the release with `--generate-notes` only. v0.1.4 needed
    highlights written by hand. There was no CHANGELOG and no release docs folder.
  - `gh release create` prepends `--notes-file` text to generated notes when both are given
    (`gh release create --help`, gh 2.105.0).

## Decision

- **Spec check.** `tla.yml` runs on `atlas/specs/**`, `src/p2p/**`, the script and the
  workflow itself, with `contents: read` only, every action pinned to a commit. The jar's
  version and SHA-256 stay in the script, the single place that holds them; the workflow
  caches `~/.cache/ahto/tla` under a key made from the script's hash, and the script checks
  the sum of a restored jar before it runs it. `SPEC_CHECK_TIMEOUT=120` fails a cfg that runs
  longer; the script refuses the variable when `timeout` is missing instead of failing
  silently. It is not required, so a skipped run never blocks a merge.
- **Release highlights.** `docs/releases/<tag>.md` is optional. `release.yml` adds
  `--notes-file` when the file exists in the tagged commit, together with
  `--generate-notes`. No file means the generated notes only, as before. The rule and when
  to edit are in `docs/development.md`, Releases.

## Built and proven

- Local: `scripts/spec-check.sh` passed, 11 spec runs (2026-12-02). With `GaterAdmission`
  weakened to `FALSE` in a scratch copy (not committed), `MembershipLog.bootstrap` failed:
  `FAILED GaterAdmission violated (exit 12)`, the trace printed, exit 1.
- The release snippet, run with a stub `gh`, gave `--notes-file docs/releases/v9.9.9.md
  --generate-notes` for a tag with a file and `--generate-notes` alone for one without.
- `actionlint` and `zizmor` (offline, v1.31.1) report nothing on `.github/workflows`.

## Used

- v0.1.5 (2026-12-03): `docs/releases/v0.1.5.md` is the first highlights file. It was written
  from the 147 commits in `v0.1.4..origin/main` and the merged pull requests, five changes
  that matter most plus an Also paragraph, in the form of the v0.1.4 notes. Each claim was
  checked against the pull request that made it.
