---
kind: study
number: 44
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

Not measured yet — pending the first live run over ahto's own lake once the engine is built and
the gateway has ahto's repository indexed. This section records the ranked top-10, the human's
top-5, the agreement count, and each disagreement's cause.

## What it means

If four or more of the top five agree, the engine is trusted to file a backlog a person acts on,
and the nightly `--write-tasks` run is turned on. If fewer, the disagreements name which pass or
which weight is wrong, and the weights or a pass's filter (excluding generated/vendored paths, for
instance) are corrected before the engine files anything on its own.

## Status log

- 2026-12-01: opened with the engine. Method fixed; result pending the first live run.
- 2026-12-03: the engine now runs end to end over a one-commit fixture repository (one hotspot,
  no other signal), which proves the plumbing only. The ranked top-10 over ahto's own lake and
  the human's top-5 are still to be recorded; the status stays running.
