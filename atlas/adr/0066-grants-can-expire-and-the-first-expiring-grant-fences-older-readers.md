---
kind: adr
number: 66
title: Grants can expire, and the first expiring grant fences older readers of the membership log
status: accepted
date: 2026-12-09
public: false
summary: "A grant in the membership log may carry an end time. Authorization checks it on every call, an ended grant gives nothing, and admin is never time-limited. The first expiring grant writes a minimum reader of 7, so an older binary stops reading the log instead of treating the grant as permanent."
---

## Context

Grants in the membership log (atlas/rfc/0014, atlas/rfc/0047) were permanent until revoked. Two needs
came up on 2026-12-08 and 2026-12-09:

- A repository-scoped `tasks.write` grant for a person who should only work for a while
  (issue #1191).
- The credential a sandboxed agent run uses to read ahto's MCP (issue #1253, chunk 3). It is
  revoked when the run ends and swept after a crash, but a key folder deleted by hand left a
  person with read on one repository that nothing would ever revoke (issue #1309). The owner
  chose expiry over a log label or accepting the gap (decision on 2026-12-09).

## Decision

- **A grant may carry an end time** (`Expires`). A grant without one behaves as before.
- **Checked on every call.** The credential and grant lookups the authorizer, the held-roles list
  and the peer gater use filter by the current time, so an ended grant gives nothing, whatever
  was cached at load time.
- **Bounds.** A time to live of zero or less means no end; a negative value or more than 365
  days is refused. An admin grant cannot expire. Only an admin grants.
- **Partial revoke keeps the end.** When a revoke removes part of a timed grant, the part that
  stays keeps its end time, and grants that have already ended are skipped, so a revoke can
  never make a timed grant permanent or bring an ended one back.
- **Reader fence.** End times count only once the log's minimum reader is at least 7. The first
  expiring grant writes that minimum. A binary that reads only up to 6 refuses the entry and
  stops reading the log there (the same fence readers 4 to 6 used), instead of treating the grant
  as permanent. Its view of membership then freezes until it is upgraded.
- **Run credentials use it.** A sandboxed run's credential carries an end of the run's own time
  limit plus 15 minutes (25 minutes by default); revoke at the run's end and the sweep still end
  it sooner.

## Consequences

- Mixed fleets: the first sandboxed run with MCP, or the first timed grant, fences every older
  peer reading that log. Upgrade peers before using either.
- `LogV2.methods` was dropped in the same change; it was never written to the log, so no reader
  loses information.
- A scoped `tasks.write` caller cannot clear a task's repository with UpdateTask (2026-12-09, #1326); only a
  network-wide writer can, and a repository a scoped caller sets is pinned to its resolved id.
- One proto path walk (2026-12-09, #1343): `fieldAt` in `src/identity/authorize.go` replaces the
  three copies (`field`, `nestedField`, `nested2Field`) and the walks in `maskNames` and `nestedMsg`.
  It fails closed (nil request, empty path, missing field, list, map, unset or non-message step).
  No behaviour change for the grants; `maskNames` no longer panics on a nil request.

## Sources

- Built in pull requests #1249 (expiring grants, reader 7, issue #1191) and #1314 (run credential
  expiry, issue #1309); security reviews of both on 2026-12-09.
