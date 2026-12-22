---
kind: study
number: 120
title: The mise download answered 403 and failed one release rehearsal leg
status: done
date: 2026-12-16
public: true
summary: "The v0.2.5 rehearsal lost the light linux-amd64 leg because jdx/mise-action could not download the mise binary (HTTP 403 from github.com). The pinned action already defaults github_token to the automatic token and fetches the binary with a curl that carries no token, never retries a 403, and has its CDN fallback off. The cause and the options that would remove it are recorded here; the fix is open in #1743."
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

## What was decided

The explicit `github_token` lines (12 steps) were tried and reverted: they change nothing, since
the token is the default and the failing request carries none. No workflow changes in this
pull request. The fix stays open in #1743.

## Options that would remove the cause (open in #1743)

1. `minimum_release_age: 0s` on the steps: makes the checksum-verified CDN fallback eligible, at
   the price of dropping the 24 h delay before a new mise release is used. A supply-chain
   trade-off for the owner.
2. Cache the binary by its pinned version in a shared `.github/actions/mise`, which also removes the 12 repeated blocks.
3. Re-run only the failed leg (a rehearsal retry), which cleared the same kind of error before.

## Duplicates seen

The same four-line mise-action block (`install_args: go`, `cache: false`) appears 12 times with
no shared composite action; a local `.github/actions/mise` would hold the token, the pin and a
retry once. Left for a follow-up: it changes every job's step list.

## 2026-12-17: the fix chosen

Option 2 (cache the binary by its pinned version), as one shared composite action,
`.github/actions/mise/action.yml`. Every `jdx/mise-action` step in the seven workflows that used
it (release, ci, windows, sandbox, helm-kind, agent-path, ops-check; 12 steps) now calls it.

- It pins the mise version (input `version`, 2026.12.9, the one the failed run used) and restores
  mise's bin directory (binary, version record, signed checksums) with `actions/cache`
  (55cc8345, the sha the repo already uses), keyed on runner os, arch and that version. The job
  saves it on a miss. On a hit the mise-action finds the binary and downloads nothing from
  github.com.
- Why not the action's own `cache: true`: it caches the whole mise data dir (every tool, keyed on
  mise.lock), which the release jobs keep off on purpose (zizmor cache-poisoning). The binary
  alone is safe to cache: mise-action v5.5.0 (`src/index.ts`, `setupMise`) verifies an existing
  binary against the signed SHASUMS256 and minisig files before it runs it, and reinstalls on a
  mismatch, so a poisoned entry is rejected, not executed.
  The lines (read from GitHub at the pinned sha 7e2b3c3d1450331892809a84e22e30e3f52c1e92):
  `verifyExistingMiseAsset` (`src/index.ts` L1207-L1241) hashes the binary and throws
  `SHA256 mismatch` unless it equals the checksum in the minisign-verified SHASUMS256
  (`verifiedMiseShasums`, L1263-L1300, which re-checks the signature of the cached copy on every
  read); the call site is L628-L650. So a read-only restore was not needed.
- A failed first install (the 403 case on a cache miss) is retried once after 20 seconds: the
  first call runs with `continue-on-error`, the second only when it failed, so a second failure
  still fails the job.
- `minimum_release_age` is untouched (the owner's call). With `version` set the action ignores it
  and does not use the CDN fallback; the pin replaces both.
- The `cache: false` lines moved into the action (12 removed), and the duplicate blocks are gone.

Unproven: a release rehearsal on this change. A cache is read only from the same ref or the
default branch, so the first run on a ref still downloads (and now retries once); later runs
restore. A bump of mise is one edit of the default in the action.

## 2026-12-17: the rehearsal did not run the container image leg (issue 1773)

The v0.2.5 tag-push run 50039102057 failed in `container image` at `scripts/deploy-check.sh
claude-image` ("the user agent ran /usr/local/bin/ahto"), after the rehearsal of the same commit
had passed: the rehearsal skipped the whole `image` job (`if: github.event_name == 'push'`), so
the tag was the first run of that leg, which is what RFC 0054's rehearsal rule is meant to prevent.

- Reproduced 2026-12-17 on a Linux host (Docker 28.3.2, runc, overlay2, no user namespaces),
  `--target claude-release` with `AHTO_VERSION=v0.2.5` and the published linux-amd64 archive:
  the same line, exit 1.
- The image is as designed: `750 root:ahto`, `cap_chown,cap_setgid,cap_setuid=ep`, and `agent`
  is `uid=10002 gid=10002 groups=10002` (not in the group `ahto`). A process of `agent` started
  inside the container gets `CapPrm 0`, `CapEff 0` and `sh: /usr/local/bin/ahto: Permission denied`.
- The check's second probe started the binary as the container's first process
  (`docker run --user agent --entrypoint <bin>`). runc applies the user switch and then the
  container's default capability set, CAP_DAC_OVERRIDE included, before the exec, so that one exec
  passes the mode bits; the binary's own file capabilities then do not apply to `agent` (it
  has no inheritable or ambient set). The same start with `--cap-drop DAC_OVERRIDE` or `--cap-drop ALL` fails with
  "exec: permission denied", and `docker exec --user agent` behaves like the first case. The
  start is the operator's own, not something a program running as `agent` can do.
- A negative control (an image with `agent` added to the group `ahto`) is run by the old and the
  new check alike and is refused by the new one on the shell path.

Fix: the check now probes the two ways that matter and passes only when both are refused with
"permission denied": a shell inside the container (what the claude program is) and the
entrypoint start with CAP_DAC_OVERRIDE dropped. The image is unchanged. The `image` job's build and
check steps moved to `.github/actions/image-checks`, which a new `rehearse-image` job runs in the
rehearsal (no environment, no login, no push), so a tag is no longer the first run of the leg.

Unproven here: the arm64 image and the `claude-source` target (same Dockerfile pattern, not
built); the next rehearsal on a runner covers both runners' amd64 path only.

Review follow-up (2026-12-17), proven on a Linux Docker host with the v0.2.5 amd64 archive built as
`claude-release`: (a) the stub reads `/proc/$$/status`, its own process, not `/proc/self` of a
child (a child grep is another pid: seen pid 7 against the shell's pid 1); the uid comes from the
same file. (b) `claude_run_caps` is a subshell, so its EXIT cleanup never replaces another trap.
(c) `AHTO_CLAUDE_IMAGE_FAULT` is refused (exit 2) unless `AHTO_CLAUDE_IMAGE_NEGATIVE_CONTROL=1` is
set too. (d) Negative controls, each exit 1: the agent uid changed to 10003 (the record shows
10003), and file capabilities on `/bin/busybox` (CapPrm and CapEff 0x400). The unchanged image passes
(exit 0). A `setcap` on the stub script alone is not a fault: file capabilities do not apply to
scripts.

## 2026-12-22: the rehearsal still missed two checks of the container image (issue 1773)

What was asked: a tag must never be the first run of a check. The section above gave the rehearsal
the plain and the claude image. This one checks whether that is all the `image` job tests.

What was found, from the release runs on 2026-12-22:

- The v0.2.7 tag run 50309409988 failed in `container image`, after its rehearsal had passed. The
  claude image check passed there. The next step failed: `mise run agent:path`, "FAILED at step(s)
  4,5 on ahto:smoke" (a product fault, issue 1846, fixed in 0.2.8). That step was in the `image` job
  only, so the tag was its first run, although the workflow's comment said the rehearsal runs "the
  same steps". Nothing was pushed: ghcr.io answers 404 for 0.2.5 and 0.2.7, and 200 for 0.2.6,
  0.2.8, 0.2.9 and 0.2.10 (anonymous manifest requests).
- The query service image (`deploy/docker/Dockerfile.query-service`) was also built and started for
  the first time on a tag, and only after the ahto image had been pushed.
- `agent-path.yml` runs the same task every night and when its own files change, on an image built
  from the tree. It is not a required check, so it does not stop a release.

Decided: one list of checks. `agent:path` moves from the `image` job into
`.github/actions/image-checks`, and the action also builds the query service image on the plain
image it has just checked and asks it for its version. Both jobs already run that action, so a check
added to it is in the rehearsal from its first day. Copying the steps into `rehearse-image` was the
other choice; it would let the two lists drift apart again, which is how this happened.

Built: the two checks in the action; the `image` job loses its own `agent:path` step and keeps the
order (all checks, then the registry login). The query service check uses the runner's own builder
(`--builder default`), because the builder that setup-buildx makes runs in a container and cannot see
a local image. The check of the query service image on the pushed digest stays in the `image` job.

Still first run on a tag: the arm64 half of the pushed images, the push itself, the SBOM and the
attestations. They need the registry and a signing token, which the rehearsal must not have.

Diagram: art-a7dd49a7b5a23c7b9742 (artifacts/diagrams/rehearsal-image-checks.json)
