---
kind: rfc
number: 46
title: "A task links to a forge issue, can file it, and the two states stay in step"
status: accepted
date: 2026-12-07
public: false
summary: "Today a task (`ahto.task.v1`) and a GitHub issue for the same work are two records a person keeps equal by hand. This RFC adds a typed `Task.issue` link; an opt-in create that files the issue once (a body marker plus a search make a retry, a restart or a second node safe); and a sync, a timer in `ahto serve` plus `ahto task sync`, that moves the task from the issue (open pull request to review, merged to done, not planned to dropped, reopened to doing) and mirrors only two things back (dropped closes the issue as not planned; done with evidence adds a comment and never closes). Writes to the forge are off unless a setting lists the repositories, by the same globs as `agents.dispatch.repos`, and the token never reaches a log, an error or the call log. Gerrit is link only. Decided 2026-12-08: the node holds the token and makes the calls (Q1 = A, the gh sign-in is one token source), and an issue is created only when asked (Q2 = A). Built in three chunks: link and sync, create on request, token sources."
---

# A task links to a forge issue, can file it, and the two states stay in step

Tracking issue: #1139. Builds on RFC 0020 (the native task tree). Docs only until reviewed.

## Asked (owner, 2026-12-07)

A supervisor keeps two records by hand for the same work: a task in ahto and a GitHub issue.
On 2026-12-07 four issues got pull requests (#1137, #1138 among them) within twenty minutes
and their tasks still said `ready` until someone ran `ahto task state` by hand. The wanted
behaviour, from the issue:

1. a typed link from a task to an issue, not a label;
2. create: `ahto task add ... --issue create` files the issue from the task, and
   `--issue owner/repo#123` links an existing one; a retry never files a second issue;
3. issue to task: a sync moves the task as the issue and its pull request move;
4. task to issue: a dropped task closes the issue as not planned; a task done by hand adds a
   comment and does not close it;
5. writes are opt-in and narrow, and the token never leaks;
6. rate limits and failures back off and show; Gerrit is link only.

The issue says an RFC comes first and names this RFC as the place that records the direction
of each transition and why `done` does not close an issue.

## What exists (read on origin/main at 20403f82, 2026-12-07)

Each claim of the issue was checked. File and line are on that commit.

| Claim in the issue | Found | Where |
|---|---|---|
| `message Task` has `repository_id` (13), `acceptance` (14), `evidence` (15), `pr` (16, one string) and no issue field | Confirmed. Field numbers run to 21 (`updated_at`), so 22 is free. | `proto/ahto/task/v1/task.proto:233-282` |
| `AddTask` and `UpdateTask` set fields; the mask lists them | Confirmed. The mask comment lists "title, body, size, hours, start_on, due_on, labels, assignee, repository_id, acceptance, evidence and pr"; `issue` would be added there. | `task.proto:440-492`, `src/task/write.go:17-146` |
| `SetState` has the evidence rule: `done` needs evidence or a pr | Confirmed, and it also refuses `done` with open children, `doing` with open dependencies, and `dropped` or leaving `done` without a reason. `force_reason` skips these four and is kept in the op. | `src/task/write.go:204-258`, `src/task/guards.go:13-30` |
| Ops per task, `AddComment`, `WatchTasks`, `Export`/`Import` | Confirmed. | `src/task/write.go:340-362`, `src/task/service.go:132-140`, `src/task/export.go:21-107` |
| Each sync change is an op "by a named actor (`forge-sync`) so history shows it" | **Correction.** An op has a node (`peer_id`), a `seq`, an `hlc`, a task, a kind and a body. It has no actor. History cannot name `forge-sync` today. | `src/task/store.go:224-233`, `task.proto:309-322`; the body struct, `store.go:251-282` |
| `src/forge` "reads public answers only", is the one place ahto asks GitHub REST for JSON; `Client.token()` and `HasToken()` exist; no POST or PATCH | Confirmed, with one nuance: `graphql.go` already sends one authenticated POST (a GraphQL read of commit authors), so "no POST" holds for REST writes only. The token is `GitHubToken`, else `GH_TOKEN`, else `GITHUB_TOKEN`. | `src/forge/forge.go:1-4, 73-113`, `src/forge/graphql.go:24-25, 68-76` |
| Rate limits are known | `status()` turns a 403 or 429 with `X-RateLimit-Remaining: 0` or a `Retry-After` into `ErrRateLimited` and drops the reset time. No retry anywhere in `forge`. | `src/forge/forge.go:141-153` |
| `ahto task` "has no `--listen`, so it needs `AHTO_PROTOCOL_LISTEN`" | **Partly wrong.** `ahto task` has `--gateway host:port` (shared `gatewayFlag`), and with the store held by a running `serve` it falls back to the gateway at `protocol.listen`. The environment variable is one way to set that setting, not the only one. The link to #1128 was not checked. | `cli/task.go:38-45, 679-692`, `cli/agent.go:358-363` |
| The glob is "the same glob form as `agents.dispatch.repos`" | Confirmed: `path.Match` over the normalized `host/path` key, no `**`, via `src/internal/repoglob`; `agents.dispatch.repos` checks with `repoglob.Any` and validates each glob at start. | `src/agent/dispatch.go:374`, `src/agent/settings.go:86-90, 618`, `src/internal/repoglob/repoglob.go` |
| The issue is filed "on the repository of `repository_id`" | **Gap.** `repository_id` is the catalog id (`RepoID`), not `host/path`. The glob matches the identity key. The two are joined by `source.Server.ResolveRepo(name) (id, key, ok)`, and `forge.githubRepo` wants `host/path`. | `src/source/source.go:695-708`, `src/forge/github.go:20` |
| A label such as `gh-1128` is the only link today | Not checked beyond the proto, which has no other field. | |

### Pieces to reuse, and duplicates found

| Need | Reuse | Duplicate or gap |
|---|---|---|
| A timer in `serve` | `src/internal/tick` (`Every`, `Until`, `Sleep`): "the one loop" for upkeep, leases and heartbeats. `src/source/source.go:260` and `src/syncer/jobs.go:241` use it. | None. Do not add a ticker. `src/base`, `src/p2p/service.go` and `src/syncer/watch.go` still hold their own `time.NewTicker` loops; not touched here. |
| Task writes by a program | The `Store` methods (`SetState`, `UpdateTask`, `AddComment`) called in process, so every rule of `guards.go` and the op log apply. | Ops have no actor (see above): one field to add, not a second history. |
| Repository globs | `repoglob.Any` and `repoglob.Valid`; the settings validation pattern at `src/agent/settings.go:618`. | None. |
| Token | `forge.Client.token()`. | **Two token resolvers.** `src/git/login.go` (`tokenVars`, then git credential helpers, then `gh auth token`, with a `Login` whose `String` and `GoString` hide the password) resolves GitHub and GitLab tokens for fetches; `forge.Client.token()` resolves `GH_TOKEN` then `GITHUB_TOKEN` for the API. They can disagree. Proposed: the forge client takes one token source and keeps both callers on it (see the open question on the token). |
| Retries and backoff | None for GitHub. Elsewhere: `src/objstore/r2temp.go:128-190` (a fixed `Backoff`, 30 s), `src/syncer/jobs.go:146, 756-777` (a failed scheduled sync retried after `min(interval, 10m)`), `src/protocol/limit.go:256-293` (the server's own `Retry-After`, the other direction). | **Three unrelated retry rules, no shared helper.** This RFC needs a fourth; it should be one small helper with a fake clock, in `src/internal/tick` beside `Sleep`, that the others can adopt later. |
| Secrets out of logs | `src/internal/jsonmask` masks secret-looking keys in the MCP call log (`src/protocol/calllog.go:16, 260-271`). | None. The task tools never take a token, so there is nothing to mask in a call; see the token rules. |
| One GitHub request shape | `forge.GetJSON` sets the Accept, User-Agent and Authorization headers; `graphql.go:68-76` sets the same by hand. | **Two copies of the request setup.** The write path must not be a third: one `do` in `forge` builds every GitHub request and is the only place the token touches a header. |

## Proposal

### D1. A typed link: `Task.issue`

```proto
message Task {
  ...
  // The forge issue or change this task is linked to. Unset is none.
  IssueRef issue = 22;
}

message IssueRef {
  // github_issue or gerrit_change.
  string kind = 1;
  // The repository's identity key, as host/owner/repo (github.com/acme/app).
  string repo = 2;
  int64 number = 3;
  string url = 4;
  // What the node last read; node-local, see below.
  IssueObserved observed = 5;
}

message IssueObserved {
  // open, closed_completed, closed_not_planned, or unknown (never read).
  string state = 1;
  string pr = 2;                           // the open or merging pull request, if any
  google.protobuf.Timestamp read_at = 3;
  google.protobuf.Timestamp synced_at = 4; // last pass that reached the forge
  string last_error = 5;                   // sanitized; empty when the last pass worked
  google.protobuf.Timestamp next_try = 6;
}
```

- The link (`kind`, `repo`, `number`, `url`) is task data. It is set by `AddTask` and
  `UpdateTask` (`issue` joins the `update_mask` paths), travels as a field of the `create` and
  `set` op bodies, and goes through `Export`, `Import` and P2P like `pr`. `checkOp` already
  unmarshals the body, so an older node ignores the new key.
- `observed` is **not** task data. What one node read from GitHub, when, and how the last pass
  failed differ per node and change every few minutes. Writing them as ops would fill the log
  with noise and make nodes disagree. They live in a node-local table of the task database
  (`task_issue_sync`, keyed by task id) and are merged into `Task.issue.observed` when a task
  is read. `Export` leaves them out.
- One link per task. A second `--issue` replaces the first through `UpdateTask`, as any field.
- `ListTasks` gets a filter `issue` (a task with or without a link) and `ahto task get` prints
  the link, the last state read, the last sync time and the last error. REST, gRPC and MCP
  follow because they are generated from the same proto.
- A label such as `gh-1128` stays as it is; nothing reads it.
- `--issue owner/repo#123` and `--issue <url>` parse to the same ref. A GitHub issue URL or
  `owner/repo#n` makes `github_issue`; a Gerrit change URL makes `gerrit_change` (D6).

### D2. Create, and why a retry files nothing twice

`ahto task add <title> --repo <id> --issue create` (and `AddTaskRequest.issue_create = true`,
also on `UpdateTask` through a `CreateTaskIssue` call so an existing task can be filed later)
does, in order:

1. Refuse before any request unless the repository of `repository_id` resolves
   (`ResolveRepo`) to a GitHub key and that key matches the allowed list (D4). A refusal does
   not stop the task being made (D4, "the answer says why").
2. Build the issue: the title; the body, then the acceptance criteria as a Markdown checklist
   (`- [ ] ...`), then a last line, the marker `<!-- ahto-task:<task id> -->`; the task's
   labels. The body is the task's `body` as written, so a task with private notes in its body
   must not be filed (see the open question on automatic create).
3. **Search for the marker.** Look for an issue of the repository that carries the marker. The
   marker holds the ULID, which is unique to the task across nodes. If one is found, link it
   and file nothing.
4. Otherwise `POST /repos/{owner}/{repo}/issues`, then store the link with the number.

GitHub's search index lags a new issue by seconds, so "search, then post" alone can file twice
if a retry comes inside the lag. Two guards close that:

- The node records an intent row (task id, started at) in the local table before the POST. A
  retry or restart on the same node finds the intent and, before it posts, also scans the
  repository's issue list with `state=all&since=<intent time>` (the list endpoint is not
  indexed; it is read-your-writes), looking for the marker in each body.
- A task has one create in flight in a process (a mutex per task id).

The remaining race is two nodes creating for the same task inside the index lag, with no
shared intent. It cannot happen when create is only run by the node that was asked (the
default), because the second node only syncs a task that already has a link. It can happen
under automatic create, which is one reason the open question recommends against that.

`--issue owner/repo#123` links an existing issue and creates nothing. It reads the issue once
to check it exists and to take the baseline state (D3); a missing issue refuses the link.

With no token, no allowed repository, a repository that is not GitHub, or a failed request,
the task is still made; the response carries `issue_error`, a short sentence that says what
was not done and why ("not filed: github.com/acme/app is not in tasks.issues.repos"). Nothing
is retried by `add` itself; `ahto task add` prints the line, and `ahto task sync` or the next
timer pass picks up a task whose create was asked and failed, using the same idempotent path.

### D3. Sync: each transition and its direction

A pass is `tick.Every` in `ahto serve` (default every 5 minutes) and `ahto task sync` once. It
visits only tasks with a `github_issue` link on an allowed repository. It reads the issue and
its linked pull requests (REST for an issue and its timeline, or one batched GraphQL query for
up to 50 issues when a token exists; both are conditional, see D5). It compares the read with
`observed` and writes through the `Store`, in process, with the actor `forge-sync` (D8).

**A link is a baseline, not a transition.** When a link is first read, only `observed` is
stored. Linking a closed issue to a `backlog` task does not mark it done. Transitions fire on
the change from the last read to this one, so a human who moved the task meanwhile is not
overridden by an old fact. The one level rule is the pull request (row 1).

#### Issue to task

| # | Issue now | Task now | Writes | Why |
|---|---|---|---|---|
| 1 | an open pull request is linked to it | backlog, ready, doing | `review`; `pr` set to the pull request URL when `pr` is empty | work has reached review; this is what went stale on 2026-12-07 |
| 1b | same | review | `pr` set if empty; nothing else | already there |
| 1c | same | done, dropped | nothing | a human closed it; an open PR does not reopen work |
| 2 | closed, and a merged pull request closed it | any except done and dropped | `done`; the merged PR URL as `pr` and as evidence | the merge is the strongest evidence there is, and it satisfies the evidence rule |
| 2b | closed as completed, no merged pull request | any except done and dropped | `done`; evidence is the issue URL and "closed as completed" | a person closed it as completed; the task should say so. Decision made here, easy to change: it is the one place the issue's list is silent |
| 3 | closed as not planned | any except dropped | `dropped`, reason "closed as not planned on GitHub: <url>" | the rule needs a reason; the reason is the fact |
| 3b | same | done | nothing | done work stays done |
| 4 | reopened (it was closed at the last read) | done or dropped | `doing`, reason "issue reopened: <url>" | leaving done needs a reason; this is it |
| 4b | same | any other state | nothing | the task is already open |
| 5 | none of the above | any | only `observed` | the common case; no op |

Rules for every row:

- **No forcing.** The sync never passes `force_reason`. If a rule refuses (a merged PR but the
  task has open children; a reopen to `doing` while a dependency is open), the task is left as
  it is, `last_error` says which rule and why, and the next pass tries again. A forced skip
  would hide in the log a thing a person should see. The same refusal text is not logged each
  pass: the error is stored and logged when it changes.
- A write that would not change the task (the state is already the target) is not made, so
  two nodes running the timer do not write the same op twice. If two do race, ops apply in
  `(hlc, peer_id)` order and the later one is a no-op by the same check.
- `AddComment` is not read from the issue. Issue comments, title edits, labels and assignees
  are not read or mirrored.

#### Task to issue

| # | Task change | Issue now | Writes | Why |
|---|---|---|---|---|
| 6 | set `dropped` by a person, with a reason | open | comment with the reason, then close as not planned | a dropped task is work nobody will do; leaving the issue open lies to its readers |
| 6b | same | already closed | nothing | including the echo of row 3 |
| 7 | set `done` by hand with evidence or a pr | open | one comment with the evidence; the issue is **not** closed | see below |
| 8 | any other change: comments, edits, `review`, `doing`, reopen of the task, moves | any | nothing | not mirrored |

Echo and loop control: a change made by the actor `forge-sync` is never mirrored back, and a
write checks the freshly read issue state first (row 6b), so the pair of directions cannot
chase each other. Each mirrored write is recorded in the local table by op id and carries a
marker in the comment (`<!-- ahto-task:<task id> op:<op id> -->`), so a restart or a second
node does not post the same comment twice.

**Why `done` does not close an issue.**

1. The merge is what completes an issue. GitHub closes it when the linked pull request merges,
   and row 2 reads that as `done`. If `done` closed the issue too, the two would be one fact
   written from two sides, and any disagreement (a task marked done on a note before the code
   landed) would become a closed issue with no pull request.
2. `done` needs only "evidence or a pr". Evidence may be a note or a command's output. That is
   enough to say the task is done in ahto. It is not enough to tell a reader of the repository
   the work shipped.
3. Closing an issue is visible to everyone who follows the repository and sends notifications.
   A comment is the narrowest thing that still records the evidence; the issue's own workflow
   (a pull request, a person) decides the close.
4. It keeps the write path small: create, comment, and one close, used only for `dropped`,
   where nothing else will ever close the issue.

The task side of the same idea: a task set back out of `done` does not reopen the issue.

### D4. The write path is opt-in and narrow

Setting (in the `tasks` block, next to `path`):

```yaml
tasks:
  issues:
    repos: [github.com/acme/*]   # globs, as agents.dispatch.repos; empty: off
    sync_every: 5m               # 0 turns the timer off; `ahto task sync` still works
```

- **Off by default.** With `repos` empty no sync runs, no request is made, and `--issue create`
  answers `issue_error`. `repos` governs both reads and writes: a link on a repository not in
  the list is stored and shown with `observed.state = unknown`, and never contacted.
- Globs are validated at start with `repoglob.Valid` as `agents.dispatch.repos` is, and matched
  with `repoglob.Any` against the identity key. The check runs **before the request is built**,
  and a test proves a refused repository sends zero requests.
- `src/forge` gains a write path: `CreateIssue`, `CommentIssue`, `CloseIssue(notPlanned)`. They
  are used only by `src/task`'s forge sync. No generic "PATCH anything" and no label, assignee
  or edit calls.
- **The token.** It is read where `forge.Client.token()` reads it today. Rules, each with a
  test:
  - It is a `secret` type whose `String`, `GoString` and `Format` print `***` and that has no
    `MarshalJSON`, the way `git.Login` hides its password.
  - One function in `forge` sets the `Authorization` header, and nothing else formats a header.
  - The client pins the host: it sends the token only to the configured GitHub API host, and
    its `CheckRedirect` refuses a redirect to any other host.
  - An error carries the method, the path and the status code, and never a request, a header,
    or the response body. Rate-limit and 4xx answers are mapped to fixed sentences.
  - `last_error` and every log line use that error text only.
  - The task tools have no token argument, and the forge sync runs in process, not through
    the MCP surface, so no call-log record holds it. The call log still masks secret-looking
    keys (`jsonmask`) as a second wall.
  - A canary test sets the token to a known string, runs every path (success, 401, 403,
    429, 404, a redirect, a transport error), and fails if the string appears in an error, the
    captured log, `last_error`, an op body, or a call-log record.
- **Scope.** A fine-grained token limited to the allowed repositories with Issues read and
  write; Pull requests read for private repositories (the linked pull request is read from the
  issue timeline); nothing else. The RFC does not need the token to push code. The docs say so.
- No token: the read half still works for a public repository at the anonymous limit (60 an
  hour, so it is slow), the write half answers "no token", and the task is made.

### D5. Rate limits and backoff

- **Cost kept low.** A pass reads only linked tasks that are still open or were closed in the
  last 30 days; a closed link is read one pass in twelve (to catch a reopen). Reads are
  conditional (`If-None-Match` with the stored ETag); an authenticated 304 does not count
  against the primary limit. With a token, up to 50 issues go in one GraphQL query (the
  `loginBatch` pattern in `graphql.go`, with its own batch size).
- **One backoff rule, per repository.** The failures that retry are a rate limit (403 or 429
  with `X-RateLimit-Remaining: 0` or a `Retry-After`), a 5xx and a transport error. The wait is
  the larger of the forge's `Retry-After` or `X-RateLimit-Reset`, and an exponential from 1
  minute doubling to 1 hour, with jitter. `forge.ErrRateLimited` carries the reset time so the
  caller does not guess. A 401 or 403 that is not a rate limit, and a 404, do not retry: they
  are shown as `last_error` ("the token was refused", "the issue is gone") and tried again
  only at the next full interval.
- **Writes are serialized**, one at a time with at least one second between them, as GitHub
  asks for mutating requests (secondary limits).
- **Visible.** `ahto task get` shows `synced_at`, `last_error`, `next_try`. A pass with an
  error logs once per change of error. `ahto task sync` prints how many tasks it read, wrote
  and skipped, and which waited.
- The backoff is one small helper with a fake clock beside `tick.Sleep`, so the tests do not
  wait, and the three older retry rules found above can adopt it later.

### D6. Gerrit: link only

`--issue <gerrit change URL>` stores a `gerrit_change` link and shows it. The sync does not read
it and no write is made; `observed.state` stays `unknown`. `--issue create` on a Gerrit
repository answers `issue_error`. `src/forge/gerrit.go` already reads a change for the review
view; reading its state into `observed` is a follow-up, not part of this work.

### D7. Where it lives

- `proto/ahto/task/v1/task.proto`: `IssueRef`, `IssueObserved`, `Task.issue = 22`, the mask
  paths, the create fields, `SyncIssues` (one pass; the timer calls the same function), and the
  `ListTasks` filter. Regenerate with `mise run proto`.
- `src/forge`: the write path, one request builder, the typed rate-limit error.
- `src/task`: a `forge_sync.go` (the table above as one function from `(observed, read, task)`
  to a list of writes, so the whole matrix is a table test), the node-local table, the settings.
- `cli/task.go`: `--issue` on `add` and `update`, `ahto task sync`, the printed link.
- `serve`: one `tick.Every` for the pass, started only when `repos` is not empty.

### D8. History names the actor

Add `string actor = 10` to `Op` and an `actor` key to the op body (`omitempty`, so existing ops
and hashes are unchanged). The `Store`'s in-process callers set it through the context
(`task.WithActor(ctx, "forge-sync")`); the gateway's own callers leave it empty and the history
keeps showing the node. `ListHistory` and `ahto task get` print it. This is the one change to
the op model, and it is needed for the issue's "history shows it".

## Test plan

From the issue's Acceptance, with a fake GitHub server in `httptest` that implements issue
create, list, search, comment and patch, a timeline, ETags and rate-limit headers, and a fake
clock:

| Test | Proves |
|---|---|
| Add with create, run twice, then restart the store and run again | Exactly one issue exists across two retries; the second run links the found issue |
| Search lag: the fake search hides a new issue for N seconds | The list-since scan finds it; still one issue |
| Two stores, one fake server, create asked on each | Documents the residual race and that the node that was not asked files nothing |
| Row 1, 2, 3, 4 (and 1b, 1c, 2b, 3b, 4b, 5) as a table test over `(observed, read, task state)` | Each issue-to-task transition and its no-op cases; the op has actor `forge-sync` and a reason |
| Row 6, 6b, 7, 8 | A dropped task closes the issue as not planned with a comment; the echo of row 3 writes nothing; done with evidence comments and leaves the issue open |
| A repository outside the allowed list; an empty list | Refused before any request: the fake server's request counter is 0 |
| Guard refusal: merged PR with an open child | The task is unchanged, `last_error` names the rule, no forced op |
| Rate limit 403 with `Retry-After`, 5xx, then success | Backoff by the header, then 1 m, 2 m with a fake clock; `next_try` shown; one log line per change |
| ETag 304 | No op, no `observed` change but `synced_at` |
| Token canary through every path | The token appears in no error, log, `last_error`, op or call-log record; a redirect to another host sends no token |
| Export, then Import into a fresh store | The link travels; `observed` does not; `checkOp` accepts the body |
| Import of tasks with `issue_create` set | Creates nothing: import never calls the forge |
| Gerrit link; `--issue create` on Gerrit | Stored, no request, `issue_error` |
| Proto compatibility (`buf breaking`) and REST, gRPC and MCP show `issue` | Field 22 is additive; the surfaces agree |

Plus a live proof on a scratch repository (a throwaway repository, a throwaway token limited to
it): create, open a pull request, merge it, and show the issue and task ids and the history in
the implementing PR. Docs to update with the code: `docs/commands.md`, `docs/mcp.md`,
`docs/configuration.md` and `skills/ahto-mcp/SKILL.md`. Heavy runs (race, count loops) go to
the build server; these are small and need only a quick targeted run.

## Decided by the owner (2026-12-08)

The two questions of the first draft were answered on 2026-12-08. The tables and the
reasoning stay below as the record of the options; the design holds as written.

- **Q1 = A (decided 2026-12-08).** The ahto node holds the GitHub token and makes the calls
  itself. The `gh` sign-in is allowed as one token source. Settings and the secret store come
  first, `gh auth token` is the fallback.
- **Q2 = A (decided 2026-12-08).** An issue is created only when asked (`--issue create`),
  never by a label and never automatically.

### Q1 (decided A, 2026-12-08). Does the node hold the GitHub token, or does it call out through `gh` on the host?

| Option | What it is | For | Against |
|---|---|---|---|
| A. The node holds it | `GH_TOKEN` or `GITHUB_TOKEN` read by `forge.Client.token()` (and, with `local_logins`, `gh auth token`, already supported in `src/git/login.go`); ahto makes the HTTPS calls | One code path; ahto sees `Retry-After`, ETags and rate-limit headers; the fake-server tests are exact; works on a server with no `gh`; batching through GraphQL | The token is in ahto's process memory, so D4's secret rules carry the whole weight |
| B. Call out through `gh` | The write and read run `gh api ...` or `gh issue ...` on the host | The token never enters ahto; the owner's existing sign-in is used | Needs `gh` on every node that syncs; a process per call; output and error parsing; rate-limit headers visible only with `gh api -i`; the tests need a fake `gh` binary; the token could still reach a child process's environment and ahto's own error text |

**Recommendation: A, with `gh auth token` as one source of the token.** ahto makes the calls, and
the token comes from the one resolver in `src/git/login.go` that already knows the environment,
the credential helpers and `gh`, so the owner's `gh` sign-in is used without ahto shelling out
per request. That also removes the duplicate resolver found above. The reason is the rate limit
and the tests: D5 depends on reading headers and on 304s, which a `gh` call hides.

What changes per answer:

- **A:** the design stands as written. The forge client takes a token source (one function), so
  `forge.Client.token()` and `git/login.go` become one resolver.
- **A without `gh auth token`:** the same, with only the two environment variables; slightly
  smaller change, and a signed-in `gh` alone does nothing.
- **B:** D4's secret type shrinks to nothing held, but the host must have `gh`. `forge` gets a
  runner seam in place of the HTTP client for the write path; D5 loses ETags and batching, so
  a pass costs one call per task and the default `sync_every` rises to 15 minutes; the test
  fake is a script; a node without `gh` shows `issue_error` and never syncs. Nodes in a
  sandbox or on a server would need a second path, so a mixed fleet would carry both.

### Q2 (decided A, 2026-12-08). Is create automatic for every task with a repository, or only when asked?

| Option | What it is |
|---|---|
| A. Only when asked | `--issue create` (or the rpc field). The issue assumes this. |
| B. By label | A task with a chosen label (for example `issue`) gets an issue on the next pass. |
| C. Automatic | Every task with a `repository_id` on an allowed repository gets an issue. |

**Recommendation: A.** Create files text, from a private task tree, into a repository other
people read. A task's body and acceptance lines are written for a team, not for the public
issue list; an automatic create would publish notes nobody chose to publish, and it would file
an issue for every backlog idea. Create from a human's request is also the case where the
cross-node race (D2) cannot occur, and `Import` of a tree can never fan out into hundreds of
issues. B is a reasonable later step for a team that wants it, since a label is a deliberate
act.

What changes per answer:

- **A:** as written.
- **B:** the timer creates for tasks with the label that have no link, so create moves from
  one rpc into the pass. The cross-node race becomes real, so D2's search must run on every
  node with the list-since scan always on, or only one node (named in settings) may create.
  A cap on creates per pass (say 10) and the rule that `Import` never creates still hold.
- **C:** as B, plus an opt-out label, a per-pass cap, a first-run dry run that lists what would
  be filed, a body policy (file the title and a link back only, not the body), and the issue
  of tasks that were made before the setting existed. I recommend against it until the body
  policy is decided.

## Not built (and not in this RFC)

- Automatic create or create by label (Q2 was decided A on 2026-12-08).
- Mirroring comments, titles, bodies, labels, assignees, milestones or projects in either
  direction; closing an issue as completed; reopening an issue from the task.
- Reading or writing a Gerrit change's state; any other forge (GitLab, Gitea).
- Webhooks. The sync polls. A webhook needs a reachable endpoint on the node and a secret to
  keep, which is a separate decision.
- Creating or merging a pull request, or adding a closing keyword to one.
- A leader election between nodes that both run the timer; idempotent writes and the HLC order
  are what keep two nodes safe here.
- UI changes. The UI lane shows `issue` from the generated types when it wants to.
- The #1128 `--listen` question: `--gateway` already covers it, and nothing here changes it.

## Status log

- 2026-12-07: written from the code at 20403f82 and issue #1139. Nothing built. The two open
  questions are left for the owner. Items to confirm in the live proof, not before: how the
  linked pull request is best read (the GraphQL `closedByPullRequestsReferences` field against
  REST timeline cross-reference events), and how GitHub treats a label that does not exist
  on the repository at create time.
- 2026-12-08: the owner answered both questions: Q1 = A (the node holds the token, the `gh`
  sign-in is one source) and Q2 = A (create only when asked). Chunk 1 built (issue #1139):
  - `Task.issue` (`IssueRef`, `IssueObserved`), stored as the `tasks.issue` column
    (`github.com/owner/repo#123`) and as an `issue` key of the `create` and `set` op bodies;
    what the node read is the node-local table `task_issue_sync` (migration 00014).
  - `Op.actor` (field 10) and `task.WithActor`: the sync writes as `forge-sync`.
  - `forge`: `GetIssue` (REST issue and timeline), `CommentIssue`, `CloseIssueNotPlanned`,
    `ParseIssueRef`. One `request` builds every GitHub request (REST, GraphQL and the new
    writes), which removes the duplicate header setup found in `graphql.go`.
  - `task.IssueSync` (`forge_sync.go`) and `SyncIssues` (rpc, `ahto task sync`, a `tick.Every`
    timer in `ahto serve`), settings `tasks.issues.repos` and `sync_every`. The matrix rows 1
    to 8 are tests over a real store and a fake forge.
  - Read from the timeline, a pull request that only mentions the issue also counts as linked;
    the GraphQL closing-reference field would be exact but needs a token for every read. To
    confirm in the live proof.
  - Left for the later chunks and follow-ups: create (chunk 2), the token sources and the
    secret rules of D4 (chunk 3), ETags, GraphQL batching and the backoff helper of D5 (a
    rate limit now ends the pass and is shown as `last_error`), the `ListTasks` issue filter,
    Gerrit links.
- 2026-12-08, chunk 2 (create on request): `AddTaskRequest.issue_create` and
  `AddTaskResponse.issue_error`, rpc `CreateTaskIssue` (`ahto task add|update --issue create`).
  `IssueSync.Create` refuses before any request unless the sync is on and the repository of
  `repository_id` is a GitHub repository matched by `tasks.issues.repos` (in `ahto serve` the id
  is resolved by `source.Server.ResolveRepo`; a process with no lake reads it as an identity
  key). It finds an earlier try by the body marker (search, then a scan of issues changed since
  the note or the last hour), keeps a note in `task_issue_intent` (migration 00015) before the
  create call, and refuses a retry while a note under two minutes old finds no issue. The
  residual cross-node race of D2 stays as described: only the node asked files. Nothing else
  files: a test asserts zero requests for an add with a repository, a label and an allowed glob.
- 2026-12-08, chunk 3 (token sources): `tasks.issues.token` is an `adapters.Secret`, the
  pointer type of `lake.git.credentials[].password` (env, file or command), so the existing
  secret handling covers it and the settings service already shows any key ending in `token`
  as a fingerprint. `task.TokenSource` asks it first, then the one login resolver,
  `git.Settings.Token` (new, a thin reader of `Logins`): `lake.git.credentials`, the token
  variables, the git credential helper, then the `gh` sign-in, the last three only with
  `lake.git.local_logins`. `forge.Client.Token` takes that function; the node's task sync is
  the one caller wired so far. Rules of D4 now in code, each with a test: the token is a
  `forge.secret` that prints `***` however it is formatted or encoded; `request` is the only
  place a header is set; a redirect to another host is refused (`pinned`); a write with no
  token makes no request and answers `ErrNoToken`; errors carry the method, the path and the
  status and never a header or a body; a canary test runs success, 401, 403, 404, 429, 500, a
  redirect and a transport error and finds the token in no error, `last_error`, op body or log
  line.
  Duplicates found and left: the other `forge.Client{}` users (`source`, `syncer`,
  `cli/storage.go`) still read `GH_TOKEN` and `GITHUB_TOKEN` directly instead of the shared
  resolver, so they ignore the gh sign-in and `tasks.issues.token`; moving them to
  `Client.Token` is a follow-up. The `git.Login` and `forge.secret` types are two hiding
  wrappers of one idea.
