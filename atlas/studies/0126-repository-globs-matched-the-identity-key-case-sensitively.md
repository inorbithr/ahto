---
kind: study
number: 126
title: repository globs matched the identity key case-sensitively
status: done
date: 2026-12-19
public: true
summary: "never_share, shares, scoped grants, agents.dispatch.repos and task sync matched a repository identity key with path.Match, byte for byte, so github.com/acme/* did not match a key crawled as github.com/Acme/app (issue 1870). Repository globs now go through repoglob.Repo and Any, which ignore ASCII case and allocate nothing; names that are case-sensitive (refs, file paths, rpc names) keep the byte-exact Match."
---

## What was asked

Make a repository glob match its key whatever the case of the owner or repo name (issue 1870; PRD 0017, RFC 0062, ADR 0084).

## What was found

- `src/internal/repoglob/repoglob.go` (main b3556899, 2026-12-19): `Match` called `path.Match` on the raw strings. GitHub owner and repo names are not case-sensitive, so a `never_share: github.com/acme/*` entry did not bar a key crawled as `github.com/Acme/app`. The key is the crawled spelling, so the gap was a way out for a repository the owner meant to keep.
- `Match` has callers that must stay byte-exact: crawl ref globs (`src/crawl/select.go`), function manifest paths (`src/function/manifest.go`), rpc policy globs (`src/protocol/config.go`). Folding inside `Match` would have changed branch and file matching.
- Repository callers: `Any` (never_share in `p2p/shares.go` Barred and CheckNeverShare, `agents.dispatch.repos` in `agent/dispatch.go`, task sync in `task/forge_sync.go`) and `Match` on an identity key (`Shares.Allows` in `p2p/shares.go`, scoped grants in `identity/authorize.go`, two places). No second matching loop exists.

## What was decided

Add `repoglob.Repo(glob, key)` and make `Any` use the same rule: fold ASCII case in both, for every host (a case-only difference across hosts is not a distinct repository in practice). `*` still stops at `/`. The three repository callers of `Match` move to `Repo`; `Match` stays byte-exact for the rest. No stored key is rewritten: the fold happens at match time.

The fold uses stack buffers (256 bytes per side, heap beyond) so a mixed-case pair allocates nothing; an all-lower pair costs one scan of each side.

## What was built

`Repo`, `matchFolded`, `fold` and the reworked `Any` in `src/internal/repoglob`; `TestRepoIgnoresCase` and `BenchmarkRepo` there; `TestSharesNeverIgnoresCase` in `src/p2p/shares_test.go`.

## What stays unproven

Non-ASCII case (such as Turkish dotless i) is not folded; repository hosts restrict names to ASCII. No live crawl was run.
