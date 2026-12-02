---
kind: study
number: 44
title: Scoped roles matched the text of a request, not the repository it reached
status: done
date: 2026-12-02
public: false
summary: "A scoped role matched its repo glob against the raw repo field of a request, while the source service resolved that field with the catalog's name-tail fallback, which treats everything before an '@' as a user. A name such as github.com/acme/x@secret matched the glob and resolved to another repository. Fix: authorization resolves the repo through the same catalog lookup and matches the glob on the identity key; an unresolved or ambiguous repo gets no scoped role; the tail fallback no longer reads an '@' after a '/' as a user."
---

## What was asked

Fix a defect in scope matching: a person's scoped role must apply to the repository a call
will use, and nowhere else. No new route, service or screen.

## What was found (2026-12-02)

- `src/identity/authorize.go` matched each scoped grant's glob against the `repo` field as
  the caller wrote it, with `protocol.Policy.Allows`.
- The source service later resolves that field with `crawl.Catalog.Find`: an exact ID, a
  display name or an identity key, else the `nameTail` suffix fallback. `nameTail` removed
  everything up to an `@` as a user, so `github.com/acme/x@secret` became `secret`, which
  names a repository outside `github.com/acme/*`.
- The two steps read different strings, so the glob was tested on text that the service did
  not use. Forms that already failed closed: a `.git` suffix, `..`, host case, a trailing
  slash, a scheme and a userinfo prefix.
- Other repo-glob users: `agents.dispatch.repos` (`src/agent/dispatch.go`) normalizes the
  repo first and then calls `repoglob.Any`; p2p shares (`src/p2p/shares.go`) use `repoglob`
  on identity keys. Neither matches a raw request field. `protocol.Policy.Allows` is left
  for rpc and tool names only. No other raw-repo authorization site was found.

## What was decided

1. Authorization matches the repository that will be used: `identity.Service.Resolve`
   (set by the gateway to `source.Server.ResolveRepo`) maps the field to one identity key
   through `Catalog.Find`, and the glob is matched on that key with `repoglob.Match`, the
   matcher shared with dispatch and shares. A nil resolver, an unknown repo or an ambiguous
   tail gives no scoped role. Roles held network-wide are unchanged.
2. `nameTail` strips a user only when the part before the `@` has no `/`, so `user@host/path`
   and `git@host:path` still resolve while `host/owner/name@tail` does not. Request input
   and stored remotes use the same rule.
3. One matcher: the repo use of `protocol.Policy` was removed from identity.

## What was built

- `src/identity/authorize.go`, `service.go`: the resolver and the key match.
- `src/source/source.go`: `ResolveRepo`; `cli/settings.go` wires it in `gateway`.
- `src/crawl/identity.go`: the `nameTail` rule and `NewCatalog` for tests.
- Tests: `TestScopedRoleMatchesResolvedRepo` (in scope, by name tail, the `@` form, unknown,
  ambiguous tail, the fail-closed forms, no resolver) and `TestFindAtSignIsNotAUserInAPath`.
  They failed before the change and pass after it.
- Checked against a gateway built from the branch over a real lake with two local
  repositories and a person holding a scoped role: the in-scope repo answered 200; the
  `@` form, a bare tail naming another repo and an out-of-scope repo answered 403.
- `atlas/rfc/0034-organizations-on-a-node.md` now names the matcher.
