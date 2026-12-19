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

Two sides, one package, named at every call:

- Deny side (`repoglob.Deny`, `DenyAny`): ignore ASCII case in glob and key on every host, so a never_share entry fails closed. Callers: `Shares.Barred` and `CheckNeverShare` in `src/p2p/shares.go`.
- Allow side (`repoglob.Allow`, `AllowAny`): ignore ASCII case only when the key's host is in the one list `caseInsensitiveHosts` (github.com, gitlab.com, codeberg.org, bitbucket.org); byte-exact otherwise, because a file: path or a self-hosted host may tell `Acme/app` from `acme/app`. Callers: `Shares.Allows` (`src/p2p/shares.go`), the two scoped-grant checks in `src/identity/authorize.go`, `agents.dispatch.repos` in `src/agent/dispatch.go`, and task sync in `src/task/forge_sync.go` (both places allow: a repository not listed is skipped or refused).

`*` still stops at `/`. No stored key is rewritten: the fold happens at match time. The fold is the ASCII rule at every length (stack buffers up to 256 bytes per side, a heap slice beyond, same loop), so the Kelvin sign (U+212A) and the dotted capital I (U+0130) never match `k` and `i`, short or long.

## What was built

`Deny`, `DenyAny`, `Allow`, `AllowAny`, `caseInsensitiveHosts`, `matchFolded` and `fold` in `src/internal/repoglob`; `TestDenyIgnoresCaseOnEveryHost`, `TestAllowFoldsOnlyCaseInsensitiveForges`, `TestFoldIsASCIIAtEveryLength` and `BenchmarkDeny` there; `TestSharesNeverIgnoresCase` and `TestSharesAllowSideCaseByHost` in `src/p2p/shares_test.go`.

## What stays unproven

Non-ASCII case is not folded; repository hosts restrict names to ASCII. A key over 256 bytes allocates once per call. No live crawl was run.

Update 2026-12-19 (issue 1875): `foldHost` keeps `strings.EqualFold` behind a length check, which rejects the Kelvin sign, the dotted capital I and the long s in a forge host. `TestHostFoldIsASCII` locks it; test and comment only, no code change.
