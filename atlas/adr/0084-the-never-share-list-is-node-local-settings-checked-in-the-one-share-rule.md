---
kind: adr
number: 84
title: The never-share list is node-local settings, checked in the one share rule
status: proposed
date: 2026-12-16
public: true
summary: "The list of repositories that may never leave a node is a setting of that node, not an entry in the network's membership log, and it is asked inside the existing share check, not beside it."
---

## Context

A node may hold the owner's closed code beside public repositories. Nothing marks a repository
private (RFC 0034), and several paths could let one out: a wide share glob, a bundle publish, a
scoped grant, a remote admin, a dispatch list and, later, peer fetch (RFC 0061).

## Decision

1. The list is `never_share` in the node's settings. The membership log is shared by every member
   and changed by the network's admins (RFC 0014); a property of this node's own data does not
   belong there, and an admin elsewhere must not be able to remove it. RFC 0034 already put what a
   node shares in node settings for the same reason.
2. It is checked inside `p2p.Shares` (`Allows`, `Barred`), the object every data-out path
   already asks. A separate gate would be a fourth rule beside `share`, `agents.dispatch.repos`
   and the scoped grant, and RFC 0056 step 10 asks for fewer.
3. A bar beats every grant. Only the owner's own callers (loopback, the node's agent list) are
   exempt.
4. A config that names a barred repository outright in a share or the dispatch list does not
   start; a wildcard is filtered when asked.

## Alternatives rejected

- A flag on the repository row (`Repository.private`): the lake would carry it into a bundle and
  a copy, and a re-crawl or another lake could lose it.
- A log entry: seen and editable by other admins.
- A deny rule at each path: one more place to forget; peer fetch would have to remember it.

## Consequences

- One more atomic load on each share check; the list costs path matches only when it is set.
- A change to the list needs a restart or a SIGHUP reload of the p2p settings.
- The lake files themselves stay readable by anyone on the machine; the list is about what leaves
  through ahto.

## Update 2026-12-19: globs ignore ASCII case

A never_share glob matches the repository identity key without regard to ASCII case on every host (`repoglob.Deny`, `DenyAny`), so `github.com/acme/*` bars `github.com/Acme/app`. The allow lists (share globs, scoped grants, `agents.dispatch.repos`, task sync) fold case only for a key on a case-insensitive forge (`repoglob.Allow`, `AllowAny`) and stay byte-exact on other hosts (Study 0126, issue 1870). `*` still stops at `/`; stored keys are not rewritten. Ref names, file paths and rpc names keep the byte-exact `repoglob.Match`.

Update 2026-12-19 (issue 1875): the host check that picks the case-insensitive forges keeps `strings.EqualFold` behind a length check. That is safe because the forge names are ASCII and a non-ASCII rune that folds to an ASCII letter is 2 or more bytes. `TestHostFoldIsASCII` locks it; no code change.
