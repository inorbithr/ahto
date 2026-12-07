---
kind: study
number: 55
title: explain_symbol floor, the tree listed and scanned three times
status: built
date: 2026-12-07
public: true
summary: "A fresh explain_symbol call paid a fixed floor of about 530 ms before its main query, because the tree at the commit was listed and scanned for languages, listed again as f, and the definitions were read by a separate query. One combined query replaces the first and third, and a call that reads no uses or history skips them. section=definition went from 587 ms to 425 ms, the full call from 1247 ms to 1189 ms, with byte-identical rows."
---

Links: PRD 0001 (what ahto is for), RFC 0043 (fast answers on a laptop), ADR 0061 (symbol answers read comments and calls for their own files, amendment 2026-12-07).

## The question

Where does the fixed floor of `explain_symbol` come from, and how much of it is duplicated work?

## What was found

Measured 2026-12-07 on main d63e700b, golang/go, a CLI call on a copy of the lake, a loaded Mac, median of CLI runs (`scripts/speed.sh` now has the row).

- Full call 1252 ms. `section=definition` 580 ms. Process start and lake open about 50 ms.
- A section with no uses and no history still paid about 530 ms: `commitLangs` listed the tree (`FindQuery`) and scanned it for five language flags, `files()` built the same `FindQuery` as `f`, and `defsOf` ran a separate Arrow query over `d`, which `addDefinitions` also builds for the main query.
- The caches `langProbe` and `defProbe` never hit on a fresh process.
- Not duplicated by this change, found on the way (follow-up): a CPU profile of `section=definition` shows `warmHeads` (the chain warm-up of all 10 repositories of the lake, about 230 ms of CPU) running beside the query on a one-shot CLI call that names one repository.

## What was decided

One query for the languages and the definitions' facts, read from the `f` and `d` the call already builds, kept in the same two caches; and no probe at all when the sections asked for need neither. The main query still builds `d` itself (a second statement cannot share a CTE), which stays a follow-up. See ADR 0061, amendment 2026-12-07.

## What was built

`langsAndDefs`, `langsSelect`, `defsSelect`, `defKey` and `defFacts.read` in `src/source/agenttools.go`; `probeLangs` and `defsOf` use the same texts. An `explain_symbol` row in `scripts/speed.sh`.

## Results

Interleaved before and after, 7 CLI runs each, medians in ms (lower load than the first pass):

| call | before | after |
| --- | --- | --- |
| explain_symbol name=ServeMux.Handle | 1247 | 1189 |
| ... section=definition | 587 | 425 |
| explain_change name=ServeMux.Handle | 1203 | 1199 |

`explain_change` shows no saving beyond noise. Output before and after is byte-identical for 12 calls (ServeMux.Handle, Server.Close, Client.Do, Handle, explain_change, and the sections definition, doc and member, caller, reference, test, history, co_change). `go test -tags=duckdb_arrow ./src/source/ ./src/query/ ./src/queryservice/` passes.
