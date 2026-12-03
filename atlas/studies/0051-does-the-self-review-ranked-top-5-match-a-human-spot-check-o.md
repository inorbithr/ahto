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

First live run, 2026-12-03, `ahto self-review --top 10` (dry run) over a lake holding ahto's own
repository at origin/main 5bc0e6f5 (all branches crawled, 1376 commits, 5490 source files).
The engine's ranked top five:

| Rank | Score | Signal | Where | What |
|---|---|---|---|---|
| 1 | 0.300 | hotspot | `ui/app/src/views/workbench.tsx:1823` | 46 commits, longest function `TimeBar` is 679 lines |
| 2 | 0.250 | risk | `third_party/treesitter/cairo/src/parser.c` | does not parse: line 4829, missing identifier |
| 3 | 0.196 | risk | `third_party/treesitter/solidity/src/parser.c` | does not parse: line 5249, missing identifier |
| 4 | 0.188 | risk | `third_party/treesitter/sway/src/parser.c` | does not parse: line 5662, missing identifier |
| 5 | 0.182 | risk | `third_party/treesitter/noir/src/parser.c` | does not parse: line 2275, missing identifier |

Owner's verdict per item (leave empty until the owner marks it; agree or disagree, with a reason):

- 1 workbench.tsx TimeBar: verdict:
- 2 cairo parser.c: verdict:
- 3 solidity parser.c: verdict:
- 4 sway parser.c: verdict:
- 5 noir parser.c: verdict:

Agreement count (owner fills): __ of 5.

What the engine author saw while running it, before any verdict. Items 2 to 5, and ranks 6 to 10
(more `third_party/treesitter` parser and `array.h` files, one duplicate cluster of
`_array__splice`), are vendored generated tree-sitter C. Their parse errors come from our own
parse step on generated code, not from a bug a person would fix in ahto. If the owner reads them
as noise, the first correction is the one this study predicted: exclude vendored and generated
paths (`third_party/`, `parser.c`) from the risk and duplicate passes. Only rank 1 is plainly a
real, defensible finding. The weak-test pass found 0 untested symbols but probed 80 symbols of
500 and 80 failed to explain, so its silence is not proof (the run's note says so).
Run: gateway not needed, scratch data dir, one crawl then one dry run, 12.7 seconds.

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
