---
kind: study
number: 46
title: Scoped roles match the resolved repository
status: done
date: 2026-12-02
public: false
summary: "An address form could pass a scoped role's repository check yet resolve to another repository. Authorization now resolves the repository the way the source service does, matches the glob on its identity key, and serves the call for the repository it checked. An unresolved or ambiguous repository gets no scoped role."
---

## What was asked

A person's scoped role must apply to the repository a call reaches, and nowhere else. No new
route, service or screen.

## What was found (2026-12-02)

- Authorization tested a scoped glob on the repository text of the request, while the source
  service resolves that text through the catalog's lookup. The two steps read different
  strings, so an address form could pass the scope check yet resolve to another repository.
- The check and the handler each resolved the repository on their own, so a catalog change
  between them could, in principle, serve a different repository than the one checked.
- Other repo-glob users: `agents.dispatch.repos` (`src/agent/dispatch.go`) normalizes first,
  then calls `repoglob.Any`; p2p shares (`src/p2p/shares.go`) match identity keys. Neither
  reads a raw request field. `protocol.Policy.Allows` stays for rpc and tool names only.

## What was decided

1. Authorization resolves the repository with the same lookup (`identity.Service.Resolve`,
   set by the gateway to `source.Server.ResolveRepo`) and matches the glob on the identity key
   with `repoglob.Match`, the matcher shared with dispatch and shares.
2. Resolve once: when a scoped role holds, the request's `repo` field is set to the
   repository's id, so the handler serves the repository that was checked.
3. Fail closed: a nil resolver, an unknown repository or an ambiguous name gets no scoped
   role. A repository that was removed is refused even though the lookup still finds it by id;
   `TestResolveRepoRefusesRemoved` (`src/source`) proves it on `source.Server.ResolveRepo`, the
   resolver the gateway uses, where the refusal lives.
4. The lookup's tail fallback reads a user part only before the first `/`.
5. Only the field `repo` gets a scoped role. A call that names its repository in another field
   (`repository`, `repository_id`, `repos`, `repositories`, `repo_url`, `repo_name`) is denied
   for scoped roles. This was already so before the change: authorization only read `repo`.
   Scoped roles for those fields are a follow-up.

## What was built

- `src/identity/authorize.go`, `service.go`: the resolver, the key match and the pin.
- `src/source/source.go`: `ResolveRepo`; `cli/settings.go` wires it in `gateway`.
- `src/crawl/identity.go`: the tail rule and `NewCatalog` for tests.
- Tests: `TestScopedRoleMatchesResolvedRepo` (`src/identity`: in-scope calls allowed,
  out-of-scope, unknown, ambiguous and no-resolver refused, the served repo is the checked one),
  `TestResolveRepoRefusesRemoved` (`src/source`: a removed repository, removed through
  `RemoveRepository`, no longer resolves by name or id while a live one does; it failed with the
  removed-run check dropped and passes with it) and `TestFindAtSignIsNotAUserInAPath`.
- A gateway built from the branch, with a person holding only a scoped role: over REST, gRPC and MCP (all routed through Authorize) in-scope calls were served with the
  in-scope repository's id and out-of-scope calls were refused (403, permission denied), each
  refusal journaled as `call.denied` (2026-12-02).
- `atlas/rfc/0034-organizations-on-a-node.md` names the matcher.

## Follow-ups

- Scoped roles for the other repo fields (`repository`, `repository_id`, `repos`, `repositories`, `repo_url`, `repo_name`).
- Product gap, not changed here: accepting an invite creates a network-wide role equal to the
  invite's role, and revoking a role (`ungrant`) only finds grant entries, so that join role
  cannot be revoked. Roles are additive, so a scoped grant cannot narrow a member who joined by
  invite. This already behaved this way before this change; it needs its own design.

## Addendum: a scoped tasks.write caller could clear a task's repository (issue #1326, 2026-12-09)

Found in the confirm review of #1249 (2026-12-09). Source: the review of
`Authorize` / `scopedForTask` in `src/identity/authorize.go` against UpdateTask.

- A scoped `tasks.write` caller could send UpdateTask with `update_mask` naming `repository_id`
  and an empty value. The task it names is in scope, so the check passed, and the task then lost
  its repository, which moves it out of every scope. The nested `task.repository_id` was checked
  but, unlike AddTask's `repository_id`, not pinned to the resolved id.
- Decided: for a scoped caller `scopedForTask` gives no scoped role when the mask names
  `repository_id` with an empty value (PermissionDenied), so only a network-wide writer may
  clear a repository. A non-empty `task.repository_id` is checked like any named repository and
  pinned to its resolved id by one helper (`pinRepository`), shared with AddTask.
- Built: `src/identity/authorize.go` (`maskNames`, `nestedMsg`, `pinRepository`),
  `TestScopedUpdateTaskRepositoryID`; RFC 0047 and ADR 0066 carry the same note.
- Proven (2026-12-09, Mac): `Authorize` over all 153 rpcs for six callers (reader, tasks
  writer, source writer, runs holder, admin, scoped tasks writer) and four request shapes
  (empty, task id, clear repository, set repository), on main and on this branch: 3672 rows,
  one differs. UpdateTask for a scoped tasks writer clearing the repository goes allow to deny.
  Nothing goes from deny to allow. The table is a throwaway run, not committed.
