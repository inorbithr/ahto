---
kind: study
number: 120
title: The mise download answered 403 and failed one release rehearsal leg
status: done
date: 2026-12-16
public: true
summary: "The v0.2.5 rehearsal lost the light linux-amd64 leg because jdx/mise-action could not download the mise binary (HTTP 403 from github.com). Every mise-action step now passes github_token explicitly. Reading the pinned action shows the token is already its default and is not used for the binary download, so this does not remove the cause; the cause and the options that would are recorded here."
---

## What was asked

Issue #1743: a release must not fail on one download from github.com. Pass `github_token` to
every `jdx/mise-action` step (RFC 0054, ADR 0008: the release is one binary built by these jobs).

## What was found

- Run 49883393265 (2026-12-16, commit cfd3845e), leg `light linux-amd64`, step `jdx/mise-action`:
  `Could not download github.com/.../mise-v2026.12.9-linux-x64.tar.zst (HTTP 403 from github.com)`.
  Every other leg passed.
- The pinned action (jdx/mise-action 7e2b3c3d, v5.5.0, `action.yml`): input `github_token`
  defaults to `${{ github.token }}`, so every step already ran with the automatic token.
- The same version's `src/index.ts` downloads the mise binary with `curl -sSL <url>` and no
  header, so the token never reaches that request. It is used for later tool installs and API
  calls only. Passing it explicitly is therefore a no-op for this failure.
- `src/download-retry.ts`: a 403 is a permanent 4xx and is not retried (only 408, 429, 5xx and
  broken transfers are).
- `src/index.ts` falls back to the verified mise.jdx.dev binary only when `version` is unset and
  `minimum_release_age` is off. The input defaults to `24h`, so with our steps (no `version`, no
  `minimum_release_age`) the fallback is not eligible and the 403 is final.

## What was decided and built

The brief asked for the explicit token, so all 12 mise-action steps in ci.yml, release.yml (6),
windows.yml, ops-check.yml, helm-kind.yml, sandbox.yml and agent-path.yml pass
`github_token: ${{ github.token }}`. Every one of those jobs already holds `contents: read`;
no permission was widened and no pin changed. The explicit line documents the intent and
survives a change of the action's default.

## Not decided here (options that would remove the cause)

1. `minimum_release_age: 0s` on the steps: makes the checksum-verified CDN fallback eligible, at
   the price of dropping the 24 h delay before a new mise release is used. A supply-chain
   trade-off for the owner.
2. Cache the mise binary with actions/cache keyed by version (needs `version` pinned).
3. Re-run only the failed leg (a rehearsal retry), which cleared the same kind of error before.

## Duplicates seen

The same four-line mise-action block (`install_args: go`, `cache: false`) appears 12 times with
no shared composite action; a local `.github/actions/mise` would hold the token, the pin and a
retry once. Left for a follow-up: it changes every job's step list.
