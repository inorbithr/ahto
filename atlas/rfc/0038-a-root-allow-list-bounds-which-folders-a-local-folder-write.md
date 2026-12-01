---
kind: rfc
number: 38
title: A root allow-list bounds which folders a local-folder write may reach
status: accepted
date: 2026-12-01
public: false
summary: "A configurable root allow-list (protocol.local_roots) caps which folders on the gateway's machine a local-folder write — add repository, add function, the folder picker — may reach, enforced in one shared resolver; empty keeps today's behaviour."
---

A configurable root allow-list, `protocol.local_roots`, caps which folders on the gateway's
machine a local-folder write may reach. It is enforced in the one shared resolver every
local-folder path already calls, and it is empty by default, so behaviour is unchanged until
an operator sets it.

## Problem

The red-team study (study 0036) found, as finding #2, that a local-folder write can reach
**any** path the gateway's user can read. `source_add_repository`, `function_add` and the
folder picker (`source_list_folders`) all turn a client-supplied path into a folder the
gateway then indexes or reads. On a loopback gateway with identity off, local-folder crawling
is on by default (`AllowLocalFolders(!AllowRemote)`, `cli/settings.go`), and nothing bounds
the path to the lake. Finding #1 (RFC 0035) now puts a write token in front of these calls,
so an unauthenticated local process can no longer drive them — but a client that holds the
token, or any future identity-authorized caller, can still point `source_add_repository` at
`/Users/<me>/.ssh` or `/etc` and read the bytes back out through `source_get_file`. The write
gate authenticates *who* may write; it does not bound *where* a write may reach. The lake is a
curated set of repositories, yet a single local-folder write escapes it entirely.

The study's own proposed fix for finding #2 was: "Indexing a path outside the lake should need
`AllowLocalFolders` **and** an explicit allow-list of roots, default empty." This RFC records
that decision and how it was built.

## Proposal

Add `protocol.local_roots`, a list of absolute paths (or `~/`-prefixed). A local-folder write
must resolve to a path within one of them; otherwise it is refused with a clear error. Empty
(the default) allows any absolute path, so the control is opt-in and nothing an existing
operator relies on changes until they choose to set it.

Enforce it in exactly one place: the shared resolver `config.LocalFolder(raw, roots []string)`
(`src/config/folder.go`), which already turns every client-supplied folder string into a
cleaned absolute path. All three non-test call sites pass through it —
`source.Server.ListFolders` (the picker), `function.Server.readFolder` (add function), and
`syncer.Syncer.Add` (add repository) — so the boundary is enforced once and **cannot be
skipped by reaching another surface**. This is the owner's unify rule: one resolver, one
check, not a parallel path per caller (the exact anti-pattern the study flagged for finding
#3's `Shares.Allows`).

Symlinks are resolved on both the candidate and each root (`filepath.EvalSymlinks`) before the
containment test, so a link planted under a root that points outside it, or a candidate
reached through a link, is judged by where it really leads. Containment is by path segment, so
`/lake-of-secrets` is not taken to be under `/lake`. A path that does not exist yet falls back
to a lexical compare (it cannot be indexed or read until it exists).

Storage: the roots are held where the local-folder state already lives — in `Syncer` (shared
by `source` and `syncer`) and in `function.Server` — set from config at startup by
`cli/settings.go` right after the existing `AllowLocalFolders` lines, via `SetLocalRoots`.
They are stored in an `atomic.Pointer` so a later settings reload swaps them without a lock.

## Alternatives considered

- **A check at each call site.** Rejected: three (and any future) callers would each have to
  remember the check, which is how finding #2 arose in the first place and what finding #3
  warns against. One resolver makes the check unskippable by construction.
- **Default the roots to the lake directory.** The study leaned this way ("default empty
  restrictive"), but RFC 0035 recorded the owner's decision to keep local folders usable for
  the prototype. Defaulting to a non-empty root would break `source_add_repository` for any
  path outside the lake on upgrade, a behaviour change no one asked for. Empty-means-unchanged
  keeps the two decisions consistent: the write token is the authentication boundary that is
  on by default; the root allow-list is the blast-radius cap an operator opts into.
- **Bound only `source_add_repository`.** Rejected: `function_add` (a compiled local folder)
  and the folder picker reach the filesystem the same way; bounding one and not the others
  leaves the escape open.

## Trade-offs

- **Buys:** an operator who sets `local_roots` caps the blast radius of a leaked write token —
  a stolen token can still write, but only within the named roots, not across the whole disk.
  Defense in depth behind the write gate and `AllowLocalFolders`.
- **Costs:** one more config key to understand, and a symlink resolution per local-folder call
  (negligible — these calls already hit the filesystem). No cost to anyone who leaves it empty.

## Open questions

- Should a future non-empty default ship once ahto leaves the prototype phase and a sensible
  lake root exists? Deferred; tracked by the empty default here.
- Should the picker's starting directory default into `roots[0]` when set? It does, so the UI
  does not open on a directory the operator has walled off. Revisit if operators want a
  different landing folder.

## Decision

Accepted. `protocol.local_roots` is enforced in `config.LocalFolder`, empty by default,
wired at startup in `cli/settings.go`. See ADR 0033 for the one-resolver placement and
study 0036 for the finding it closes.

## Status log

- 2026-12-01: opened with `iohr atlas new`.
- 2026-12-01: accepted; built and shipped (see study 0036, "What was built: the local-folder
  root allow-list"). Tests: `TestLocalFolderRoots`, `TestAddLocalRoots`, and the folder-roots
  assertions in `function` fail before the change and pass after.
