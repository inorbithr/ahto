---
kind: study
number: 133
title: the windows winget smoke step hung once until the job limit
status: done
date: 2026-12-20
public: true
summary: "One Windows run hung in the winget manifest smoke step, which takes seconds, until the whole job was cancelled 43 minutes later with no log for the step. The step now has its own 5-minute limit, so a hang fails fast and names the step."
---

## What was asked

Issue #1902: the Windows workflow's step "smoke, winget manifest from the msi" hung on one pull request run until the job was cancelled.

## What was found (2026-12-20, main at e81f38c9)

- The run on #1886 (head 339d64a4) passed steps 1 to 15 by 07:41:18Z. Step 16, the winget manifest smoke, started then and never finished. The job was cancelled at 08:24:36Z, and the step kept no log.
- `scripts/winget.sh` (46 lines) makes no network call and reads no input. It hashes the msi and writes three yaml files, so a normal run takes seconds.
- None of the 40 Windows runs before it was cancelled. The run on #1899, which started 15 minutes later, passed in 11 minutes, and a re-run of the same #1886 job was started to confirm.

## What was decided

The step gets its own `timeout-minutes: 5`. A hang there then fails in minutes with the step named, rather than holding a Windows runner to the job limit and leaving the pull request with a cancelled check and no log. The cause of the one hang is not known. If it happens again, the next step is `set -x` in the step's bash to see which command waits.

## What was built

`.github/workflows/windows.yml`: `timeout-minutes: 5` on "smoke, winget manifest from the msi". Nothing else changes.

## What stays unproven

The cause of the hang. A single occurrence gives no way to reproduce it.
