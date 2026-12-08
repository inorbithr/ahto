---
kind: adr
number: 65
title: A nightly agent benchmark timer, capped at 3.5 dollars and off until the claude CLI is on the host
status: accepted
date: 2026-12-07
public: false
summary: "ahto-bench.timer runs the lookup and cross_repo History bench on the demo each night after the speed pass, keeps every night's raw runs, and publishes bench/latest.json the way speed publishes server.json. Written always, enabled only with ahto_bench_enabled."
---

## Context

The site's bench numbers (`bench/latest.json`, schema `ahto.bench.history/v1`) were placed by
hand, while the speed numbers refresh every night through `ahto-speed.timer`
(atlas/rfc/0010). The bench is the History bench of atlas/rfc/0031 and the study in
atlas/studies/0009; `bench history report -json` already writes the document the site reads.

## Decision

Mirror the speed job, with one script and two units in the Ansible role
(`deploy/ansible/roles/ahto`):

- **What runs nightly.** `scripts/bench-publish.sh` runs `bench history run -only
  lookup,cross_repo -seeds 3 -parallel 4 -max-usd 3.5` against the demo's lake and its local
  MCP URL (`-only` takes one comma list, so one run covers both families), then `bench history
  report -json`. `ahto-bench.timer` fires at 04:30 UTC with `RandomizedDelaySec=15min`, an hour
  after the speed timer (03:30) and before self-review (05:30).
- **The cap.** `ahto_bench_max_usd` defaults to `3.5`. The bench counts the runs already in its
  `-out` file, so the cap is per night: it stops before a run could cross it and the report
  covers what ran.
- **Raw runs are kept.** Each night writes `<archive>/<UTC date>/runs.jsonl`, never over an
  older day. A rerun on the same day resumes, because the bench skips runs already in the file.
- **Publishing is the speed mechanism.** The report goes to a temporary name in the site
  folder, is checked (schema, no address, no home path), then renamed over
  `bench/latest.json`. The folder is created by the same task that creates `speed/`.
- **Failure** goes through `OnFailure=ahto-failed@%n.service`, like the other jobs.
- **Disabled until the host has the claude CLI.** The units are always written. The timer is
  enabled only when `ahto_bench_enabled` is true (default false), and the service has
  `ConditionPathExists` on the claude binary, the bench binary and the credentials file, so it
  fails closed. Credentials come from `ahto_bench_env_file`, which the owner creates on the
  host; no key or token is in the repository.

## Consequences

Until the owner installs the claude CLI and the bench binary (`go build ./entrypoint/bench`) and
fills the env file, nothing changes on the demo. Not run on the host yet. The timer needs
`ahto_bench_enabled=true` and a deploy of the role.
