---
kind: study
number: 12
title: The Query page lost the lake's tables
status: done
date: 2026-11-25
public: false
summary: "The Query page listed only fp_chain because the engine's lazy views (91ac13b) took the lake's tables out of information_schema; the page now reads GetSchema, which lists all 34."
---

## The question

On 2026-11-25 the owner reported that the Query page on the local lake showed "Tables: 1 in the lake", with only `fp_chain (chain, pos, commit_oid)`. Before that it listed every table in the lake, and the starter questions under Design were gone too. Why?

## What we believed

At first we suspected the lake itself: a sync that had not finished, or a failed migration.

## Method

- Read how the page loads its schema. `ui/app/src/query-data.ts` ran `SCHEMA_SQL`, a `SELECT … FROM information_schema.columns`, through RunQuery.
- Ran that same query against the local server (:8090), the dev gateway (:9090) and the public demo:
  - each returned only `fp_chain`;
  - on the demo, `count(DISTINCT table_name)` was 1.
- Ran `git log` on `src/query/query.go`. Commit 91ac13b (2026-11-25 19:56 +0100, "perf: … lazy views and macros") moved the lake's tables out of DuckDB's catalog and into a replacement scan. A table is now resolved when a query names it, so `information_schema` and `SHOW TABLES` no longer list it.
- `fp_chain` is the only table still created up front: `browse.go` makes it on first use.
- Called GetSchema (`GET /v1/source/schema`, `proto/ahto/source/v1/source.proto`) on all three servers. It returns 34 tables, and each column comes with its name, type and description.

## Result

- The lake was intact.
- The page asked the catalog a question the engine no longer answers since 91ac13b.
- GetSchema is the engine's own list of what RunQuery reads, and it holds more than the catalog did: a description for each column.

## What it means

- The Query page reads the schema from GetSchema (`getSchema()` in `source.ts`; `schemaOf()` in `query-data.ts` parses it).
- Private columns (`*_email`, `*_raw`) are still dropped before anything is shown.
- Column descriptions now appear in the column tooltips.
- After the fix, the local lake shows "34 in the lake" and the starter questions are back (screenshots at 1440 and 390, dark and light).
- Any other reader that lists tables through `information_schema` has the same problem and should use GetSchema.
- The generated TypeScript client predates GetSchema, so the UI parses its JSON by hand until the client is regenerated.
