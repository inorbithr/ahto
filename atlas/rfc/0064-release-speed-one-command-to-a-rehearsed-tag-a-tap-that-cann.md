---
kind: rfc
number: 64
title: "Release speed: one command to a rehearsed tag, a tap that cannot miss, a canary channel, a smoke test and a Mac update"
status: draft
date: 2026-12-17
public: false
summary: "v0.2.7 makes a release fast and automatable: one command from a green main to a rehearsed tag with one owner approval, a tap bump and release notes that are checked inside the release job so a miss fails it, a signed canary pre-release of every green main that `ahto upgrade --channel canary` installs, a post-release smoke test on clean macOS and Linux runners, and a supported script that updates the Mac gateway and CLI with a rollback."
---

# Release speed: one command to a rehearsed tag, a tap that cannot miss, a canary channel, a smoke test and a Mac update

Draft for v0.2.7. Docs only. Nobody creates or rotates a key or a secret because of this
document. The owner asked: "speed up the process of the development and testing releases so we
can automate it".

## Problem

A release works, but it is slow, and some steps depend on a person. Facts, read on 2026-12-17
at main 9cf6949c (v0.2.6 in progress):

- **The Homebrew tap moves only when a person merges its pull request.** For v0.2.5 the tap
  pull request merged about an hour after the tag. Until then `brew install` gave a 0.2.4 CLI
  that cannot read the `identity:` settings section, and nothing in the release run said so.
- **Release notes needed a hand edit.** The highlights file is checked before the tag
  (`scripts/release-notes.sh`, called at `.github/workflows/release.yml:93`), but nothing checks
  the text that lands on the published release.
- **The tag is several manual steps.** Write `docs/releases/<tag>.md`, run the rehearsal by
  hand, wait, tag, push (`docs/development.md`, section "Releases"). Each step is a person
  remembering the next one.
- **There is no build between tags.** A fix on main reaches nobody until the next tag, and the
  next tag is the first time the tag-only jobs run.
- **Nothing installs the release after it is published.** The install test runs on the build
  (`release.yml`, job `build`), before publish. A broken published asset is found by a user.
- **The Mac gateway is updated by a personal script.** It builds the image, swaps the
  container, checks `/healthz` and rolls back, but it is not in the repository, and it does not
  touch the host CLI.

### Why the tap step can land nothing and the release stays green

Three facts in the repository, each enough on its own:

1. **The job opens a pull request and stops.** `scripts/tap.sh:66` runs `gh pr create`. It never
   merges, never waits and never reads the tap's main afterwards. The formula is live only when
   somebody (or the tap's own automation) merges that pull request. If nobody does, the tap
   stays on the old version and the job is green.
2. **A closed or old pull request hides a new one.** `scripts/tap.sh:49` lists pull requests of
   the branch `ahto-<tag>` with `--state all`, and `scripts/tap.sh:50` opens a new one only when
   the list is empty. A branch that already has a closed pull request opens none.
3. **A missing token is a warning, not a failure.** `scripts/gate.sh:28` writes `run=false` and
   the script ends with success. The steps of the `tap` job carry
   `if: steps.gate.outputs.run == 'true'` (`release.yml:904`, `:909`, `:913`), so with
   `AHTO_TAP_TOKEN` empty the real steps are skipped and the job is green.

On top of that, the job is built not to block: `release.yml:881-883` says "a tap problem never
blocks the release". That is right for publish, and wrong for the question "did the tap move".
For v0.2.5 it was the first: the tap pull request was opened and merged by hand later. The
other two did not fire, but they would fail the same way, without a sound. The design closes all
three.

## What exists today, and what this RFC does not repeat

- **RFC 0054** (install, update, signed statement). It already built the signed `RELEASE.txt`
  with the `sign` job (`release.yml:304-346`), the `ahto/release/v1` prefix, `ahto upgrade
  --verify-only`, `--rollback` and `--allow-downgrade`, and it defines the `stable` and `edge`
  channels (`atlas/rfc/0054*.md`, section "Channels", open decision 2). In code, `ChannelOf`
  knows `edge` for `vX.Y.Z-edge.N` and `prerelease` for `-rc.N` (`src/upgrade/statement.go:146-154`),
  but `ahto upgrade` has no `--channel` flag (`cli/upgrade.go:55-64`) and `Latest` leaves
  prereleases out (`src/upgrade/upgrade.go:192`). **This RFC reuses all of it.** The delta is a
  third channel name and the publishing side.
- **RFC 0044** (signed bundles) owns the key and `ahto bundle key`. Not touched.
- **RFC 0055** (ahto.sh) moves the install address. Part 4 uses the address the code uses.
- **Issue #641** (the rehearsal, `workflow_dispatch`, `release.yml:26-40`) and **#1272**
  (release candidate notes) stay as they are; part 1 calls them.
- **ADR 0069** (restart by re-exec) is how the gateway restarts after the CLI is replaced.

Duplicates found: checksum and sums checks live in more than one script
(`scripts/verify-sums.sh`, `scripts/release-sums.sh`, `scripts/verify-statement.sh`; RFC 0054
already lists the fold), and `scripts/get.sh` and `src/upgrade` both install a release (RFC 0054
folds them too). Part 4 must call these, not add another. No RFC covers a canary channel, a
post-release smoke test, a one-command release or a Mac gateway update.

## Goals

- **One command** from a green main to a rehearsed tag, with one owner approval.
- **A tap miss fails the release,** loudly, in the run that caused it.
- **A signed build of every green main,** installable on purpose, never by default.
- **A published release is installed and used** on clean machines before the release is called done.
- **The Mac gateway and CLI update in one supported command,** with a rollback of each.
- **Fewer hours per release,** measured as the time from "main is green" to "tag is verified".

## Non-goals

- **No new key and no key rotation.** Canary builds are signed with the key RFC 0054 already uses.
- **Agents never sign the approval.** The owner does, on a device.
- **No change to what `stable` users get.** `get.sh`, `ahto upgrade`, Homebrew, apt and winget
  stay on final tags only.
- **No Developer ID or notarization** (#1632 stays the owner's call).

## Design

### 1. One command from a green main to a rehearsed tag, with one approval

- **Command.** `mise run release:cut -- v0.2.7`, a script `scripts/release-cut.sh` that an agent
  or a person runs. It does, in order, and stops at the first failure: check that main is green
  (`gh run list` on the head commit, `ci.yml`); check that `docs/releases/<tag>.md` exists and
  the "Known changes" list in `docs/releases/README.md` is empty (`scripts/release-notes.sh`);
  start the rehearsal (`gh workflow run release.yml -f tag=...`); wait for it; print the commit
  and the rehearsal link.
- **Approval.** It then files one ask in Term's Notifications: tag, commit, rehearsal run, the
  highlights and the token check of part 2. The owner's go is signed on a device for that exact
  commit, and the script checks the signature against that commit before it tags. The script
  waits for the decision. An agent can read it and never signs it.
- **Tag.** On approval the script checks that the approved commit is still the head of main and
  that the rehearsal ran on that same commit, then makes the annotated tag and pushes it. A
  commit that moved since the approval ends the run: the approval was for one commit.
- **Then it watches** the tag run, and runs parts 2 and 4 on the result. It ends with one report:
  tag, jobs, tap, smoke test, time taken.
- **Reuse.** The rehearsal workflow, `release-notes.sh`, `checktag.sh`, the approvals lane. No
  second rehearsal path.
- **Speed.** When a canary build exists for the commit (part 3), the rehearsal can reuse it and
  the tag does not rebuild what the canary proved. See open question 4.

### 2. The tap bump and the release notes are part of the release job, and verified there

- **The tap lands, or the release is red.** After `tap.sh` opens the pull request, the job asks
  GitHub to merge it when the tap's checks pass (the auto-merge setting of that pull request),
  then polls the tap's `Formula/ahto.rb` on main until it names the tag, with a timeout
  (proposed 15 minutes). No match: the job fails with the pull request link. This closes fact 1.
- **A stale branch does not hide a new pull request.** `scripts/tap.sh:49` decides on an open
  pull request, not on `--state all`. A closed one for the same tag is replaced. This closes
  fact 2.
- **A missing token is a failure on a final tag.** On a `v*` push without a `-`, `gate.sh` for
  the tap (and apt and bundle) exits 1 when a secret is empty, through a flag `--require` that
  the job sets. The skip stays for a first set-up and for the rehearsal. The token check that
  `ops-check.yml` already makes runs in part 1, so the owner learns a token is broken before the
  tag. This closes fact 3.
- **Verified from outside.** The last step reads the formula the way a user would (`brew info
  --json` on a runner, or the raw formula URL when brew is slow): the version equals the tag and
  the sums equal the release's `SHA256SUMS`. `scripts/formula.sh` stays the one writer.
- **Release notes are checked as published.** After `gh release create` (`release.yml:482`) a
  step reads the release body back and fails when it does not start with the highlights file
  (`scripts/release-notes.sh` output). A new case in `scripts/release-notes-test.sh` covers it.
  The hand edit stops being needed because the file is what is published, and the check says so
  when it is not.
- **Speed.** About three minutes on the tag run when the tap merges at once. The manual tap
  merge goes away.

### 3. A canary channel: every green main, signed, as a pre-release

- **Name.** The channel is `canary`. RFC 0054 has `stable` and `edge`; `edge` is the
  maintainer's daily channel and is chosen by a person. Canary is automatic. Tag shape
  `vX.Y.Z-canary.<n>`, where X.Y.Z is the next planned version and `n` is the run number.
  `ChannelOf` gets a `canary` case beside `edge` (`src/upgrade/statement.go:146`). Open
  question 1 asks whether to fold it into `edge`.
- **Publishing.** A job that runs when `ci.yml` is green on main calls the same build and `sign`
  jobs as the tag path with the tag `vX.Y.Z-canary.<n>` and publishes with
  `--prerelease --latest=false`. The existing rules for a tag with a `-` already hold it back
  from the container `:latest`, the MSI, winget and apt (`release.yml:579`, `:771`, and
  `docs/development.md`, "Release highlights"). The tap skips it too. Only the 10 newest canary
  releases are kept; a nightly job deletes the rest and their tags.
- **Signing.** The `sign` job is reused (`release.yml:304`), in the `release` environment.
  Which key signs is an open owner decision (open question 2), and no canary is built before it
  is made. With the same `AHTO_PUBLISH_KEY`, everything merged to main gets a release-key
  signature, and only the `channel` field keeps a canary off stable. It needs the deployment rule for `main` on that
  environment, which `CREDENTIALS.md` already lists as the owner's open step. Until it exists
  canary cannot sign. The statement carries `channel: canary`, so a canary file never installs
  as stable (RFC 0054, section 1).
- **Install.** `ahto upgrade --channel canary` lists releases including prereleases, takes the
  newest tag whose statement channel is `canary`, and runs the same checks: signature, tag,
  channel, issued-at floor, no silent downgrade. `update.channel` in settings is the sticky
  form. `--channel` is the flag RFC 0054 specified and the code still lacks
  (`cli/upgrade.go:55-64`); this part ships it for all channel names, so it is not a second
  mechanism. `ahto upgrade --check --channel canary` says what is newer.
- **Stable never sees canary.** `stable` keeps leaving prereleases out (`upgrade.go:192`), and a
  test pins that a canary tag is never offered on `stable`.
- **Cost.** One full build per merge window, not per commit (proposed: the last green main of a
  10-minute window), to keep runner minutes bounded. Minutes per day and assets per release go
  in the PR as numbers.
- **Speed.** Canary is the build the rehearsal and the Mac update (part 5) can use, so "build"
  leaves the release path.

### 4. A post-release smoke test on clean macOS and Linux runners

- **When.** A workflow `smoke.yml`, called by `release.yml` after `publish`, `tap` and `apt`,
  and by `workflow_dispatch` for any tag, including a canary. It runs on the GitHub-hosted
  `macos-latest` and `ubuntu-latest` images, with no cache and no checkout beyond the scripts.
- **Steps on each runner.** (1) Install the way a user does: `get.sh` from the published release
  on both, `brew install` from the tap on macOS (the check that would have caught v0.2.5) and
  the apt line on Linux. (2) `ahto version -o json` equals the tag. (3) `ahto serve` in the
  background on a free port, then wait for `/healthz` (`scripts/wait-ready.sh` exists; reuse
  it). (4) `ahto mcp-headers` prints a header block that parses. (5) `ahto upgrade --check`
  exits 0 and says it is up to date. (6) A small settings file with an `identity:` section for
  the mock network "studio" loads through `ahto doctor`, the exact thing the v0.2.4 formula
  failed at.
- **Result.** A failure marks the release run red, opens an issue with the log, and for a final
  tag asks the owner through the approvals lane whether to pull the release. It never deletes a
  release itself. The summary names the runner and the step.
- **Reuse.** `scripts/install-test.sh` and `scripts/verify-release.sh` already check an
  installed binary; the smoke job calls them instead of copying their checks.
- **Ports.** The job picks a free port. Nothing is hard-coded.

### 5. A Mac gateway and CLI update after a tag, with rollback

- **A script in the repository, then a command.** `scripts/update-local.sh` first, and an
  `ahto` subcommand when it settles (open question 5). It takes the approach of the personal
  script that exists today: get the image for a version, name it by that version, stop and
  rename the running container `ahto` to `ahto-prev`, start the new one with the same flags,
  wait for `/healthz` and a restart count of 0, and on failure remove the new one, rename
  `ahto-prev` back and start it. One exit code per outcome: current, updated, rolled back,
  needs a person. A hold file and a lock folder stop two runs from overlapping, and `--check`
  says what it would do and changes nothing.
- **What changes from the personal script.**
  - **No local paths and no secrets in the script.** Mounts, listen ports, memory limits and an
    optional push key come from a settings file in the user's config folder, with defaults from
    `deploy/docker/` and `scripts/compose-env.sh`. A key file is mounted read-only only when the
    setting names it.
  - **The source is a signed release or canary, not a git export.** The image is the
    `ghcr.io/inorbithr/ahto:<tag>` that the `image` job pushes, checked against the release's
    signed statement. A developer who wants "this branch" passes `--build` to build from a
    checkout, as the personal script does.
  - **The host CLI updates in the same command.** `ahto upgrade --channel <c>` runs first
    (signature, sums, no downgrade). The old binary is kept as a backup with its signed
    statement, the place `ahto upgrade --rollback` already reads (RFC 0054, section 2). A failed
    health check restores both the container and the binary.
  - **Package-managed installs are left alone,** as RFC 0054 says: a Homebrew or apt binary is
    reported and not replaced without `--force`.
- **Order and rollback.** Binary first (cheap to restore), then the container. If the container
  fails, the container rolls back and so does the binary. A summary prints both versions before
  and after. `--rollback` restores the previous pair on demand.
- **Trigger.** By hand, at the end of part 1 (`--channel stable`), or by a nightly timer on a
  developer Mac (`--channel canary`) on the dogfood network. The timer uses the launchd approach
  of `scripts/speed-mac-install.sh`, not a new plist writer.
- **Checks.** A shell test with a fake `docker` (the pattern of the `scripts/*-test.sh` files)
  covers: current, update, unhealthy start with rollback, a rollback that fails, a hold and a
  lock. One live run on a Mac proves a real swap.

## Rollout order

1. **Part 2** first. It closes the bug users hit and changes only the release job.
2. **Part 4** next. It proves part 2 from outside and runs on any tag, so it can run on v0.2.6.
3. **Part 3** after. It needs the owner's deployment rule for `main` and the `--channel` flag.
4. **Part 5**, using the signed release and canary from part 3.
5. **Part 1** last. It is the command that calls the other four.

Each is its own pull request, with tests. The channel is a field of the statement that RFC 0054
already specs, so part 3 checks `atlas/specs/` and changes the spec only if a rule changes.

## Risks

- **Canary builds cost runner minutes.** Mitigation: one per window, ten kept, numbers in the PR.
- **A canary signed by the release key puts a release-key signature on every merge to main.**
  A bad merge, or a leak of that key, then reaches every binary that trusts it, and only the
  `channel` field keeps a canary off stable. Mitigation: a separate canary key (open question 2).
- **Auto-merge on the tap can merge a bad formula.** Mitigation: the tap's own checks, and the
  smoke test runs a real `brew install` after.
- **Hosted runners are flaky** (image changes, slow brew). Mitigation: one retry of the install
  step only, never of a failure of `ahto`.
- **The update script replaces a running service.** Mitigation: hold file, lock, rollback, and
  it never touches a Docker, Homebrew or manual install it did not create.
- **The approval can go stale.** Mitigation: it names one commit and the script refuses another.

## Open questions

1. **Canary and edge: two channels or one?** Recommended: keep both. `edge` is chosen by a
   person and `canary` is automatic; folding is cheaper but loses that line.
2. **OPEN OWNER DECISION, before any canary is built: which key signs canary?** A separate
   canary key, which the owner creates, limits the blast radius and needs a second compiled-in
   key; the supervisor recommends it. The same `AHTO_PUBLISH_KEY` trusts nothing new, but signs
   everything merged to main. No agent creates or picks a key.
3. **Can the tap job merge its own pull request?** It needs the tap's branch rules to allow
   auto-merge with the token's rights. If the token needs more rights, the owner changes the
   token; an agent never does. If not, the fallback is one approval for the owner and a failure
   after 24 hours.
4. **Does the rehearsal reuse the canary build?** It saves the longest part of the rehearsal, and
   needs a rule that the canary and the tag are the same commit.
5. **Script, mise task or subcommand for the Mac update?** Recommended: script first, subcommand
   when stable.
6. **How many canary releases stay?** Ten is proposed.

## Estimate

Hours at agent speed: one worker, focused, with tests and the PR text, no padding. Review wait
and CI time are not in it.

| Part | Hours | What drives it |
| --- | --- | --- |
| 1. One command, one approval | 3 | The wait-and-verify loop on the approval and on commit identity, plus a fake `gh` for tests. |
| 2. Tap and notes inside the release job | 2 | Three small edits (`tap.sh`, `gate.sh`, `release.yml`) and a read-back check; live proof needs the tap's answer on auto-merge. |
| 3. Canary channel | 4 | The `--channel` flag and release listing in `src/upgrade`, a canary path in `release.yml`, a cleanup job, and tests that stable never sees canary. |
| 4. Post-release smoke test | 3 | A new workflow on two runners with brew and apt installs; most checks call existing scripts. |
| 5. Mac gateway and CLI update | 3 | Porting the swap and rollback, moving every path to settings, the CLI backup and the fake-docker test. |
| Total | 15 | About two working days for one worker; parts 2 and 4 alone (5 h) fix what v0.2.5 showed. |

## 29 December 2026: released programs in every trial run

Diagram: art-c1088e80a12660024579 (artifacts/diagrams/released-programs-in-the-trial-run.json)

**Found.** 0.2.16 and 0.2.17 came out with a gateway at which programs of 0.2.12 to 0.2.15 could not sign in. Every check was green:
each of them ran the new program against the new gateway. People update a gateway first and the programs on other machines later.

**Decided.** The trial run of a release, and the release itself, let released programs sign in at the gateway they
just built: 0.2.12, the oldest we support, and the newest one that is out. A program that fails ends the build, so nothing is published.

**Built.** `RELEASED` in `scripts/tester-live.sh`, which already made a throwaway gateway with sign-in on: it fetches each
program with `scripts/get.sh` (its sum is checked there) and runs `identity join`, `identity login`,
`mcp-headers` and `mcp-proxy`, each program with a home of its own. `release.yml` runs it for both Linux programs.

**Tried** on a Mac with the program of 0.2.17 as the gateway: 0.2.16 passes, 0.2.12 ends it with `unknown field "page_secret"`.
With the repaired gateway 0.2.12, 0.2.15 and 0.2.17 pass.

**Not proven.** The step in the workflow itself: it runs first in the trial run of the next release. When 0.2.12 is no longer supported, its
number in `release.yml` changes.
