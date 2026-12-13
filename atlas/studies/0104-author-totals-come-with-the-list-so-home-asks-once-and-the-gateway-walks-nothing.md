---
kind: study
number: 104
title: Author totals come with the list, so Home asks once per repository and the gateway walks no commits
status: built
date: 2026-12-13
public: true
summary: "ListAuthors gets active_since and answers active beside total; for the head's whole history a limit or active_since reads the kept list: 9 us and 28 allocs a call against 0.83 ms and 12.5k allocs for each of the two calls Home made, and 2.5 ms for listing 5,000 authors."
---

Links: issue 1554, study 0073 (web UI performance audit, its last item), RFC 0005 (ListAuthors), PRD 0013, ADR 0008.

## Asked
A gateway read that gives Home its two author numbers per repository (authors in all, active in the last 90 days) without listing every author.

## Found (2026-12-13, origin/main d761ed89)
- `ui/app/src/lake-data.ts` (people read) calls ListAuthors twice per repository: `limit` 8 with `total`, then `since` with `limit` 1 for the active `total`.
- ListAuthors already has `limit` and `total` (`proto/ahto/source/v1/source.proto`); the list is a page. The remaining cost is the second request and, in the gateway, a commit walk per call with a limit: `authors` in `src/source/workbench.go` kept only the argument-free call (`argless`, `src/source/service.go`).
- The kept list holds every author's last change, enough to count the active ones. Duplicates found: none (GetUpkeep and ListRepositories count authors at another grain, one per name; the UI's `peopleTotal` counts one per email, as ListAuthors does).

## Decided
One call: `active_since` in, `active` out; the head's whole-history call with a limit or `active_since` is cut from the kept list; other calls count `active` from the authors they walked. No new method, so REST, gRPC and MCP carry it with the same read grant.

## Built and proven
`TestListAuthorsActive` checks `active` against the count a `since` window lists, at each author's last change and a second either side, for the whole repository and a path, and an invalid moment; `TestKeptOnlyArgumentFree` still proves a varying argument cannot fill the kept cache. `BenchmarkListAuthorsTotals`, Mac M4 Pro, 5,000 authors, 200 calls of fresh keys x 5: every author 2.5 ms, 3.48 MB, 45,062 allocs; before, per call (two per repository) 0.83 ms, 969 KB, 12,563 allocs; after, one call 9 us, 1,613 B, 28 allocs.

## Not proven
Home's API KB and request count in a browser (the UI change is separate: `listAuthors(repo, commit, "", undefined, undefined, PEOPLE_SHOWN)` gains `active_since` and reads `active`, the second call goes).
