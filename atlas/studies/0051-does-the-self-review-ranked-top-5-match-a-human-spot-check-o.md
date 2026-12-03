---
kind: study
number: 51
title: Does the self-review ranked top-5 match a human spot-check of ahto
status: running
date: 2026-12-01
public: false
summary: "Runs the self-review engine (RFC 0040) over ahto's own lake and checks whether its ranked top-5 agrees with a human reading the same repository: are the items real, evidenced, and in a defensible order, or does the ranking surface noise? The engine is trusted to write a backlog only if a person would act on its top of list."
---

## The question

The self-review engine ranks where ahto should improve next and files the top items as tasks. Is
that ranking any good? Concretely: over ahto's own repository, do the top five ranked items name
real, worth-fixing problems, each backed by evidence a person can verify, in an order a person
would defend — or does the normalization and weighting float noise (a generated file, a vendored
copy, an intentionally long function) to the top?

## What we believed

The exact-signal passes (duplication by body-hash, untested exported symbols) should produce items
a person agrees with immediately, because the evidence is concrete and checkable. The churn ×
complexity hotspot is the one most at risk of surfacing something defensible-but-not-actionable
(a big switch statement that is simply large), so we expect the first disagreement there. We
believed at least four of the top five would be items a human would independently flag.

## Method

1. Start the gateway; confirm ahto's own repository is in the lake (`source_list_repositories`).
2. Run `ahto self-review --repo <ahto> --top 10` (dry run, no `--write-tasks`), capturing the
   ranked list with per-signal component scores and the evidence rows for each item.
3. Independently, a human reads the same repository for the same four signals without seeing the
   ranking, and writes their own top five.
4. Compare: for each of the engine's top five, is the problem real, is the evidence valid, and
   would the human have flagged it? Record agreement count and every disagreement with its cause.
5. Re-run after a fix lands for one item and confirm that item drops out (signal cleared).

## Result

Spot check for the owner (issue 514). `ahto self-review --top 10` (dry run, no --write-tasks) over a
scratch lake holding ahto's own repository at origin/main 07582c4b (current branch only, 729
commits, 4858 source files; vendored and generated files are already dropped, issue 519). Fill
the last column with agree or disagree and a reason. Four agrees out of five turns the nightly run
on (see Nightly run).

| Rank | Score | Signal | Where | What | Owner verdict |
|---|---|---|---|---|---|
| 1 | 0.300 | hotspot | `ui/app/src/views/workbench.tsx:1823` | 46 commits, longest function `TimeBar` is 679 lines | |
| 2 | 0.250 | risk | `cli/bench.go:164` | medium `go-exec-variable`: exec.Command with a non-constant argument | |
| 3 | 0.250 | risk | `cli/setup.go:76` | medium `go-exec-variable`: exec.Command with a non-constant argument | |
| 4 | 0.250 | risk | `src/adapters/secret.go:86` | medium `go-exec-variable`: exec.Command with a non-constant argument | |
| 5 | 0.250 | risk | `src/agent/mcp.go:64` | medium `go-exec-variable`: exec.Command with a non-constant argument | |

Agreement count (owner fills): __ of 5.

What the engine author saw, before any verdict. Rank 1 is a defensible finding. Ranks 2 to 10 are
mostly the same security rule (`go-exec-variable`, and two `go-math-rand-secret`) tied at 0.250, so
their order is arbitrary and a person may call them noise when the command is built from a fixed
list. The weak-test pass found 0 untested symbols but probed 80 of 500 and all 80 failed to
explain, so its silence is not proof. Run: scratch data dir, one crawl, one dry run, about 30
seconds. The earlier list (vendored tree-sitter files) is superseded by the 519 fix; see the status log.

## What it means

If four or more of the top five agree, the engine is trusted to file a backlog a person acts on,
and the nightly `--write-tasks` run is turned on: set `self_review.nightly: true` (or
`AHTO_SELF_REVIEW_NIGHTLY=true`), see Nightly run below. If fewer, the disagreements name which pass or
which weight is wrong, and the weights or a pass's filter (excluding generated/vendored paths, for
instance) are corrected before the engine files anything on its own.

## Nightly run

Built (issue 514), off by default. `ahto self-review --nightly` is the scheduled form: while
`self_review.nightly` is false (the default) it prints one line and exits 0, files nothing; when
true it runs as `--write-tasks` (use `--gateway host:port` when `ahto serve` holds the task
file). The switch to flip after four of five agree is the one setting:

```yaml
self_review:
  nightly: true
```

The schedule itself is the host's, not the gateway's. The gateway scheduler (`src/syncer`) syncs
repositories on an interval and has no job table for other work, and the engine runs in the CLI
(it reads security findings through the analysis, then hands the lake to the function service),
so folding it into `ahto serve` would be a second scheduler plus a second lake owner. A timer or
cron line runs the command that already exists:

```
17 3 * * *  ahto self-review --nightly --gateway 127.0.0.1:PORT
```

Ship it in the cron or systemd timer of the machine that holds the lake; with the setting off
the line is harmless, so it can be installed before the spot check.

### Where the nightly run can run (re-review, 2026-12-03)

Found in the code: a public gateway refuses the whole task service. `task.Server.store`
(`src/task/service.go`) answers PermissionDenied "tasks are the owner's own; this gateway is
public" for every call while public mode is on, and there is no loopback exception: the write
token only opens the write gate of a non-public loopback gateway, and `resolveWriteToken` returns
none when `protocol.allow_remote` is set (the demo's setting). `TestTaskCommandGatewayPublic`
(`cli/task_test.go`) proves it: a public gateway plus a loopback caller with the token, `task
add` refused; the same call on a non-public gateway works. Decision: no new auth path. The
timer needs a non-public gateway and stays disabled; the unit, the PR and the configuration page
say so. Also checked: the analysis (`readLakes`), `selectRepo` and the function service
(`source.open`) all open the lake through `lake.OpenAll`, which is `lake.Read`. `lakedir.Default()`
is `$XDG_DATA_HOME/ahto/lake`, else `$HOME/.local/share/ahto/lake`; for user `ahto` that is
under `/var/lib/ahto/.local/share/ahto`, not `/var/lib/ahto/lake`. The server and the nightly
unit run as the same user with the same HOME, so both find the same token file, and no
`Environment=` is needed; the lake itself comes from `lake.dir` in the config.

## Status log

- 2026-12-01: opened with the engine. Method fixed; result pending the first live run.
- 2026-12-03: the engine now runs end to end over a one-commit fixture repository (one hotspot,
  no other signal), which proves the plumbing only. The ranked top-10 over ahto's own lake and
  the human's top-5 are still to be recorded; the status stays running.
- 2026-12-03: renumbered from 0044 to 0051 (two studies shared 0044; the MCP decoder study keeps
  it). First live run recorded above with the owner's verdict lines empty. The nightly switch
  (`self_review.nightly`, `self-review --nightly`) is built and off.
- 2026-12-03 (issue 519): the first live run ranked vendored tree-sitter `parser.c` parse errors
  at 2 to 5 and `array.h` duplicates in 6 to 10. Decision: the hotspot, duplicate and risk passes
  (parse errors, security findings, FIXME/HACK/XXX) drop a file whose role is vendor or
  generated, using the one classifier the lake already has (`src/filerole`: the row's `role`
  column when it has one, else the path's role). No second classifier was added; `stale_files`
  and `code_scan` already skip the same roles. Limit: a file only generated by its content,
  with no vendor-looking path, is caught only where the row carries `role` (hot_files).
  Re-run over origin/main 5bc0e6f5 (one crawl, dry run), new top five: 1 hotspot
  `ui/app/src/views/workbench.tsx:1823` (0.300); 2 to 5 risk, medium `go-exec-variable`
  at `cli/bench.go:165`, `cli/setup.go:76`, `src/adapters/secret.go:86`, `src/agent/mcp.go:64`
  (0.250 each). No `third_party` path is left in the top ten. The owner's verdict lines are
  still empty and refer to the earlier list. Not fixed here: the weak-test pass still probes
  80 of 500 symbols and all 80 fail to explain, so its 0 is not proof.
- 2026-12-03 (issue 514): the nightly service and timer are built the way the demo's bundle timer
  is (`scripts/demo-server.sh`, the one place that installs units): `ahto-self-review.service`
  runs `ahto self-review --nightly` as user `ahto`, and `ahto-self-review.timer` (05:30 UTC) is
  installed but not enabled. `systemd-analyze verify` is clean (container on the build server).
  Going live is two owner steps after the spot check: `self_review.nightly: true`, then
  `systemctl enable --now ahto-self-review.timer`. Spot-check table re-run on 07582c4b and put
  at the top of this study with an empty verdict column. Issue 514 stays open until the verdict
  and the enable.
- 2026-12-03 (issue 514, review fixes): can self-review run while `ahto serve` runs? The lake: yes,
  `readLakes` opens in `lake.Read` (no lock, no write), as the bundle unit does. The task file:
  serve holds it, so the run writes through the gateway. A local run (scratch lake, scratch
  gateway, own data dir) found a bug: `ahto task` and `self-review --write-tasks` against a
  loopback gateway with identity off were refused ("needs the write token"), because
  `viaGateway` sent no token and its callback dropped the metadata. Fixed in `cli/task.go` (sign
  in, and the connection carries the metadata). After the fix the same run filed 10 tasks through
  the live gateway. The unit now has `Wants=ahto.service`, `--gateway 127.0.0.1:8080`,
  `OnFailure=ahto-failed@%n.service` (the alert path), PrivateDevices, ProtectKernelTunables and
  RestrictAddressFamilies. Not run under systemd itself, only `systemd-analyze verify`.
- 2026-12-03 (issue 600, part 1): which repository does the nightly review? Decided: a
  `self_review.repo` setting, applied by `--nightly` when no `--repo` is given. A dedicated lake
  was rejected: it would crawl the same repository twice and leave a second lake to keep fresh.
  `--repo` on the command line still wins, and a name the lake lacks is refused with the list of
  names (`Catalog.Select`). The unit carries no repository name; the host's config does.
