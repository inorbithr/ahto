# The v0.2.3 tap formula failed the tap's checks on a version line

- Date: 2026-12-11
- Issues: #1436, #1437; fix in #1489
- Read at: origin/fix/formula-version-only-prerelease 317f2bc9 (2026-12-11). Read-only on the code: no brew command was run, nothing was started on any host.
- Related: ADR 0008 (ahto ships as one binary; the tap history), PRD 0011 (packaging), RFC 0044 (publish path)

## What was asked

PR #1489 makes the generated Homebrew formula state its version only for a pre-release. It needs a root-cause study before it is filed: what broke, why, how it was fixed by hand, what the generator fix is, and what stops the next generator change from breaking the tap the same way.

## Short answer

- The v0.2.3 release's generated tap pull request (inorbithr/homebrew-tap #62, generated head 4a7fafda, 2026-12-11) failed the tap's CI on both formula jobs (macos-15, ubuntu-24.04).
- Cause: #1437 (commit 39680922, 2026-12-10) put an explicit `version` line into `scripts/ahto.rb.in`, after `license`. That line is needed only for a pre-release URL. v0.2.3 was the first release rendered with it.
- Nothing in ahto's own CI runs Homebrew's style or audit checks on the rendered formula, and the release run is green when the tap leg only opens the pull request. So the break showed up only in the tap's CI, after the release.
- `scripts/tap-test.sh` can run `brew style` on the rendered file when `brew` is present. `brew audit` cannot run on a bare file; it needs the formula in a tap. Recommendation at the end.

## 1. What broke

The tap pull request for v0.2.3 failed on two checks in order.

| Step | Job result | Message (as the tap's CI printed it) |
|---|---|---|
| 1. `brew style` | failed on macos-15 and ubuntu-24.04 | FormulaAudit/ComponentsOrder: `version (line 6) should be put before license (line 5)` |
| 2. `brew audit` (after step 1 was fixed by hand) | failed on both | `Stable: version 0.2.3 is redundant with version scanned from URL` |

The two messages are two separate faults in one line. Homebrew wants `version` before `license`, and it refuses a `version` that the URL already gives.

## 2. Why

- Issue #1436: for a pre-release URL such as `.../v0.2.2-rc.1/ahto-linux-arm64.tar.gz`, Homebrew read the version as `64` (the number at the end of the file name). A pre-release formula therefore needs an explicit `version`.
- #1437 (commit 39680922, 2026-12-10) added `version "@VERSION@"` to `scripts/ahto.rb.in`, after `license`, for every tag. `scripts/tap-test.sh` was extended to check one version line equal to the tag, and `ruby -c`; it checked neither the position nor whether Homebrew accepts the line on a final tag (ADR 0008, update of 2026-12-10).
- v0.2.2's tap pull request (#61) passed because the template had no version line then. v0.2.3 was the first release rendered with the new template, and a final tag is exactly the case where the line is redundant.
- The release run was green. The `homebrew tap` job (`.github/workflows/release.yml`, job `tap`) only runs `scripts/tap.sh`, which writes the formula to a branch and opens the pull request through the API. It does not run any Homebrew check, so a bad formula still ends in a green release.

## 3. The hand correction

On the tap pull request, with the owner's approval:

1. Commit 4441e72c reordered the line (before `license`). That cleared `brew style` and exposed the audit message.
2. Commit 24a52166 dropped the line. A local `brew style` showed no offenses, the tap CI went green, and the pull request merged as 4049e8cf.

Homebrew offered 0.2.2 until the merge, about 20 minutes after the release.

## 4. The generator fix (#1489)

- `scripts/ahto.rb.in` marks the line `# @PRERELEASE_ONLY@` and puts it after `homepage` and before `license`.
- `scripts/formula.sh` keeps the line (marker stripped) only when the tag has a `-` suffix, and deletes the line for a final tag.
- `scripts/tap-test.sh` renders both `v0.2.2-rc.1` and `v0.2.2`. For the rc it checks exactly one version line equal to the tag without the `v`, after `homepage` and before `license`. For the final tag it checks there is none. Both get `ruby -c`.

This fixes the two known faults. It does not check what Homebrew thinks of the file.

## 5. The gap and the options

The test proves the generator's own rules. Homebrew's rules (component order, redundant version, anything added in a later Homebrew) are checked only in the tap's CI, after the release has happened. The next template change can break the tap the same way.

What the script can run (read from `scripts/tap-test.sh` and the brief; not run here):

| Check | Can it run in `tap-test.sh`? | Notes |
|---|---|---|
| `brew style <file>` | yes, when `brew` is on PATH | It works on a file path. It is the check that failed first (ComponentsOrder). It may fetch Homebrew's style gems on first use, which is slow and needs network. |
| `brew audit` | not on a bare file | It audits a formula by name, so the file has to sit in a tap first (a throwaway local tap with the rendered file, `brew tap-new`, then `brew audit --strict <tap>/ahto`). That is the check that failed second (redundant version). Newer audit rules may also want network. |
| `ruby -c` | already runs | Syntax only. |

Where it would run:

- `tap-test.sh` runs in `mise run release:test` (`mise.toml:394`, `ci/checks.json:53`), on every pull request that touches the release scripts or the template. A guarded block (`if command -v brew`) costs a few lines and no workflow change; on a runner or Mac without `brew` it is skipped silently, so it must print that it was skipped.
- A `release.yml` or CI step with `brew` would need a runner that has Homebrew (the tap's own CI uses macos-15 and ubuntu-24.04, which do). Whether the plain `ubuntu-latest` runner of the `release:test` job has `brew` was not checked. A new job on a `.github` workflow also needs a workflow audit and costs a runner start of a few minutes on each release-script pull request.

## Decided and recommended

- Decided in #1489: the version line is for a pre-release only, before `license`.
- Recommended, not built here (this pull request is docs only): add a `brew style` run on the rendered final and rc formula to `scripts/tap-test.sh`, guarded by `command -v brew`, and a `brew audit` of the same files through a throwaway local tap when `brew` exists. Run it on a Mac or host with Homebrew before any change to `scripts/ahto.rb.in` or `scripts/formula.sh`, and let the tap's CI stay the final gate. Do not add a CI job until the script step has shown it is stable; if it is added, put it on the existing release-script path filter, not on every pull request.
- Follow-up to file: the script step above (area release, priority p2).

## Update 2026-12-11: the guarded step exists

- `scripts/tap-test.sh` now runs `brew style` on the rendered final and rc formula when `command -v brew` succeeds, and fails on any offence; without brew it prints one line saying the step was skipped.
- The file is copied to `<tmp>/Formula/ahto.rb` first, because `brew style` on a path outside a `Formula` directory adds non-formula rules (Sorbet sigils, frozen string literal) that the tap's own file does not meet.
- Where it runs: `release:test` (`ci/checks.json`) runs on `ubuntu-latest`, which has no brew, so in CI the step is skipped. It runs only locally, on a Mac or host with Homebrew. The tap's CI stays the final gate; `brew audit` is still not covered.
- Proof: a run with brew passes; a temp copy with the version line moved after `license` (and the script's own order check removed) fails with `FormulaAudit/ComponentsOrder`.
