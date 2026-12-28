---
kind: rfc
number: 46
title: "A task links to a forge issue, can file it, and the two states stay in step"
status: accepted
date: 2026-12-07
public: false
summary: "Today a task (`ahto.task.v1`) and a GitHub issue for the same work are two records a person keeps equal by hand. This RFC adds a typed `Task.issue` link; an opt-in create that files the issue once (a body marker plus a search make a retry, a restart or a second node safe); and a sync, a timer in `ahto serve` plus `ahto task sync`, that moves the task from the issue (open pull request to review, merged to done, not planned to dropped, reopened to doing) and mirrors only two things back (dropped closes the issue as not planned; done with a merged pull request closes it as completed; no word of the task goes out). Writes to the forge are off unless a setting lists the repositories, by the same globs as `agents.dispatch.repos`, and the token never reaches a log, an error or the call log. Gerrit is link only. Decided 2026-12-08: the node holds the token and makes the calls (Q1 = A, the gh sign-in is one token source), and an issue is created only when asked (Q2 = A). Built in three chunks: link and sync, create on request, token sources."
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
4. task to issue: a dropped task closes the issue as not planned; a task done by hand closes it
   only with a merged pull request (changed 2026-12-28, last section);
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
| 6 | set `dropped` by a person, with a reason | open | a fixed sentence, without the reason, then close as not planned | a dropped task is work nobody will do; leaving the issue open lies to its readers |
| 6b | same | already closed | nothing | including the echo of row 3 |
| 7 | set `done` by hand, its pr is merged in the issue's repository | open | "Done with #N.", then close as completed | the merge shows that the work shipped |
| 7b | set `done` by hand, it names a pull request of the issue's repository that is not merged, or one is open on the issue | open | nothing | the pull request speaks for itself |
| 7c | set `done` by hand, no pull request there | open | "The work on this is finished.", the issue stays open | a reader learns that nobody works on it any more (last section) |
| 7d | set `done` or `dropped` by a person while another task linked to the issue is open | open | nothing yet | the issue is about their work too (last section) |
| 8 | any other change: comments, edits, `review`, `doing`, reopen of the task, moves | any | nothing | not mirrored |

Echo and loop control: a change made by the actor `forge-sync` is never mirrored back, and a
write checks the freshly read issue state first (row 6b), so the pair of directions cannot
chase each other. Each mirrored write is recorded in the local table by op id, so the same
node does not write twice after a restart. A second node finds the issue closed and writes
nothing. The comment also carries a marker (`<!-- ahto-task:<task id> op:<op id> -->`) that
names the task and the op for a reader; the sync does not search for it.

**Why `done` without a merged pull request does not close an issue.** (Until 2026-12-28 this held for every `done`.)

1. The merge is what completes an issue. GitHub closes it when the linked pull request merges,
   and row 2 reads that as `done`. If `done` closed the issue too, the two would be one fact
   written from two sides, and any disagreement (a task marked done on a note before the code
   landed) would become a closed issue with no pull request.
2. `done` needs only "evidence or a pr". Evidence may be a note or a command's output. That is
   enough to say the task is done in ahto. It is not enough to tell a reader of the repository
   the work shipped.
3. Closing an issue is visible to everyone who follows the repository and sends notifications.
   The issue's own workflow (a pull request, a person) decides the close.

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

## Update 2026-12-17: a pull request's follow-ups become tasks and issues (design only)

Docs only. Nothing in this update is built; the build steps are issues #1757, #1758 and #1759
(see "Build steps"). The design reuses this RFC's create path (D2), its opt-in (D4) and its
actor (D8); it adds no second way to file an issue.

### Asked (owner, 2026-12-17)

When switched on, `ahto check` turns each pull request follow-up into an ahto follow-up task,
and from that task into a GitHub issue. It runs locally too. The design comes first.

### Found (a study of 150 PRs merged 2026-12-03 to 2026-12-17, read 2026-12-17)

The contributing rule is that "Follow-ups links an issue for each piece of work left for
later" (`CONTRIBUTING.md`, `.github/PULL_REQUEST_TEMPLATE.md`). Nothing enforces it:

| What | Count |
|---|---|
| PRs studied | 150 |
| Follow-ups is "None" | 59 |
| every bullet links an issue or PR | 2 |
| some bullets link | 14 |
| no bullet links | 75 |
| follow-up bullets in all | 232 |
| of which link an issue or a PR | 22 (9 percent) |
| of which exist only as text in a merged PR body | 210 |

Of the issues filed in the same weeks, 165 of about 300 mention a PR, so the work is tracked
on GitHub when someone files it by hand; the follow-ups are the part that is not. The tasks
tree is little used at this step either (RFC 0046's link exists and nobody calls it from a PR).

What the repository has today (read on origin/main at 448eee0b, 2026-12-17):

| Piece | Found | Where |
|---|---|---|
| The PR body check | Greps for the three headings only (`## Proof`, `## Not proven live`, `## Follow-ups`); it never reads what is under Follow-ups. Skips drafts and bots. The body arrives through an environment variable, never interpolated. | `.github/workflows/pr-body.yml` |
| `ahto check` | Knows commits and git paths only. A check is a command keyed by a hash of the tracked files its `inputs` match; `PullRequestBase` is "HEAD^1" of the merge commit GitHub checks out. A PR body is not a git input. | `src/check/check.go:178`, `ci/checks.json`, `docs/checks.md` |
| Filing an issue from a task | `IssueSync.Create` (marker `<!-- ahto-task:<id> -->`, search, intent row), `--issue create`, the `tasks.issues.repos` opt-in and the one token resolver (D2, D4, chunk 2 and 3 above) | `src/task/forge_sync.go` |
| Any parser of a PR body or of "Follow-ups" | None. `git grep` over `src`, `cli`, `scripts` and `.github` finds the heading only in the workflow, the template and `CONTRIBUTING.md`. The one script that reads a PR body, `scripts/tap-test.sh`, greps three fixed doc lines of a body it wrote itself. | read 2026-12-17 |
| Writing a PR body | None in the forge client (its writes are create issue, comment, close as not planned). | `src/forge` |

So there is no duplicate to fold; the risk is making two: one parser in the CI job and one in
the local command. The design has one parser and both call it.

### Decisions

**F1. One parser, one small package.** `src/internal/prbody` (beside `repoglob`) holds
`Follow-ups(body)`: it returns the section's items, each with its line, its text, its links
and whether it reads "None". `ahto check follow-ups` (CI and local) and the filing code in
`src/task` both import it. `src/check` does not gain a parser of its own, and `ci/checks.json`
does not change: a PR body is not a git input, so a check keyed by tracked files would be
cached against the wrong thing (a body edit with no commit would still read "cached pass").
The command is a subcommand of `ahto check` because that is where checks live
(`ahto check plan`, `run`, `affected`, `key`), but it runs outside the cache, like `affected`.

Parsing rules, each a table test in the build step:

- The section is the lines after the exact heading `## Follow-ups` up to the next `## `
  heading or the end. HTML comments (the template's hint) and blank lines are removed first,
  so an untouched template fails (it has no bullet and no "None").
- An item is a line that starts with `- ` or `* ` at column 0; indented lines below it belong
  to it. Prose that is not an item and not "None" is an error ("write each follow-up as a
  bullet").
- An item is linked when its text holds `#<n>` (not the PR's own number), `owner/repo#<n>`,
  or a `https://github.com/<owner>/<repo>/(issues|pull)/<n>` URL. A link to a PR counts, as
  the study counted it: work that lives in another open PR is tracked.
- "None" is the section's only item or its only text, case-insensitive, with an optional
  full stop. "None" next to other items is an error.

**F2. CI fails on an unlinked bullet.** `pr-body.yml` keeps its heading check and adds the
rule from F1: every item has a link, or the section reads "None". Why this rule and no
softer one: the template already says it; the study shows that without a gate 9 percent
comply; and the failure message can name the local command that fixes it (F4), so the gate is
not a dead end. Why not `warn`: nobody reads a warning on a green run, and the 210 lost
bullets are the evidence. The job still skips drafts and bots, and runs on the events it has today (`opened`, `edited`, `reopened`, `ready_for_review`,
`synchronize`); `edited` is what re-runs it after the local write-back.
It runs the shared command, not a shell copy of the parser:

```yaml
- uses: actions/checkout@<pinned sha>
- uses: actions/setup-go@<pinned sha>
- env:
    BODY: ${{ github.event.pull_request.body }}
    PR: ${{ github.event.pull_request.number }}
  run: printf '%s\n' "$BODY" | go run ./cmd/ahto check follow-ups --stdin --pr "$PR"
```

The body still reaches the script through an environment variable. The step builds only the
packages `check` imports (the parser has no dependencies beyond the standard library), so it
does not need the CI image; the build step measures the job time and keeps the old grep if
`go run` costs more than 30 seconds, in which case the command ships as a prebuilt binary
from the same commit. The build step measures the `pr-body.yml` job time before it decides
between `go run` and the prebuilt binary; the threshold is 30 seconds.

**F2a. Rollout.** The gate applies only to PRs opened after it merges: the workflow carries a
cutoff timestamp and skips the lint when the PR's `created_at` is earlier, so PRs already open
do not go red on their next push or edit. The gate also lands after the v0.2.5 tag, so no
release PR meets a new failure mid-release. Older PRs can still be fixed with the same local
command if their authors want to.

**F2b. Choice: always-on gate or gate behind the switch.** The owner asked for the behaviour
"when switched on". Two readings are possible and the choice is explicit:

| Option | What it is | For | Against |
|---|---|---|---|
| A. Always-on gate (recommended, with the rollout in F2a) | The CI lint runs on every PR in this repository; only the local filing (F3) sits behind `tasks.issues.follow_ups` | The rule is already in the template and `CONTRIBUTING.md`; without a gate compliance was 9 percent (22 of 232 bullets, 2 of 150 PRs fully linked); the CI lint reads text only and writes nothing, so it has nothing to opt out of | A repository that copies the workflow gets the rule without a setting |
| B. Gate behind the same switch as filing | The lint fails only where `tasks.issues.follow_ups` is on | One switch for the whole feature | CI has no ahto settings (no node, no token), so the switch would be a second flag in the workflow; and a switch that is off by default repeats the state the study measured, 9 percent |

Recommendation: A. The "switched on" of the owner's direction is kept where it matters, for
everything that writes: tasks, issues and the PR body edit need the setting and the repository
opt-in. A reads nothing but the body. If the owner prefers B, the change is one line in the
workflow (run the lint only when a repository variable is set) and F3 is unchanged.

**F3. Local ahto: one command, switched on by a setting.** Setting, in the block D4 made:

```yaml
tasks:
  issues:
    repos: [github.com/acme/*]   # unchanged: forge access is opt-in per repository
    follow_ups: false            # true: `ahto check follow-ups --file` may create tasks and issues
```

Both must hold: the repository is in `repos` (RFC 0046 D4, so the token reaches only listed
repositories) and `follow_ups` is true. Either missing, the command is read only: it prints
the lint result and files nothing, and its exit code is the same as CI's. `--file` is the
filing flag; without it the command never writes anywhere. The run for each unlinked item,
in order, with every step idempotent:

1. Find or make the PR's task (F5).
2. Find a child task of it that carries the item's marker; else add one with `AddTask`
   (title from the item, label `follow-up`, parent the PR's task, `pr` set to the PR URL,
   actor `follow-up`, D8). Marker in the child task's body:
   `<!-- ahto-followup:<owner/repo>#<pr>:<key> -->`, where the key is the first 8 hex
   characters of the SHA-256 of the item text lowercased with whitespace collapsed and any
   trailing link removed. The same text on the same PR is the same task.
3. File the issue through `IssueSync.Create` (D2), unchanged: the task marker, the search, the
   intent row and the cross-node rule all apply. The issue body is the item text, a line
   `Follow-up of #<pr>.`, then the D2 marker. It is never the whole task body.
4. Write the link back to the PR body (F6).

Running it again finds the child task by its marker, finds the issue by D2's marker, and
finds the item already linked: it changes nothing and says so (`0 items to file`).
Two nodes can both run it: the cross-node race of D2 applies and is closed the same way (only
the node that was asked files; the second node's lint reads a linked body and files nothing).

**F4. When it runs.** On demand, once per PR, at one of two moments: when the PR leaves
draft, and before the merge ask. Not on every push, for three reasons: a draft's Follow-ups
change with the work, so a task and an issue filed on a push would be edited or orphaned by
the next one; a push does not change the body, so the lint result is the same; and each filing
costs a forge write (D5 serializes them at one a second). The command therefore refuses a
draft unless `--draft` is given, and the CI message for a red run is
`run: ahto check follow-ups --pr <n> --file`. The ahto lead's role calls it at the same two
moments (a separate step of the build, #1759). A timer pass in `ahto serve` that files for
open non-draft PRs is possible with the existing `tick.Every`, but is left out of the first
build: it would write to PR bodies nobody asked it to, and the explicit command is enough to
close the gap the study found. It can follow once the command has run on real PRs.

**F5. Where the task hangs.** Under the PR's task, found by its `pr` field equal to the PR's
URL (the `pr` field exists today; a task made for the work usually has it set once the PR opens). The command finds it in this order: a `pr` match, then a task named by a marker
`<!-- ahto-task:<id> -->` in the PR body, then none. With none, the command makes a task for
the PR once: title `PR #<n>: <title>`, state `review`, `pr` set, label `follow-up`, repository
from the PR; the next run finds it by `pr`. The follow-up tasks then always have the same shape
(a child of a PR task) and one lookup finds them. Rejected: a standing parent such as "PR
follow-ups" per repository, because it grows without end and its children carry no hint of
which change they came from; a parentless task, because the lookup then has two shapes.

**F6. Writing the link back.** The command rewrites each filed item to end with the issue
link, `- <text> (#<n>)` or `(owner/repo#<n>)` for another repository, and edits only the
Follow-ups section. The write is one new narrow call in `src/forge`, `UpdatePullBody`
(PATCH of `body` only), allowed by the same `repos` list, built by the same `request`, with
the same token rules and canary test as D4. It is the first write to something other than an
issue, so it is named here, not left to D4's "no PATCH anything". It re-reads the body
immediately before the write and does nothing if it differs from the body the lint read; the
next run starts from the new body. A concurrent human edit in the few milliseconds between that
read and the PATCH can still be lost, because the REST API has no precondition on a PR body;
this is why the write is limited to the section and only appends a link to lines that already
exist. The edit raises an `edited` event, which re-runs the CI lint (F2) and turns it green.

**F7. Host-step follow-ups.** A follow-up that only a person with a host can do (apply a role
to a host, restart a service, admit a node) is marked in the PR body with a leading `[host]`.
It is treated as any other item with three differences: the task gets the label `host-step`
and state `ready`; the issue gets the label `host-step`; and nothing in ahto asks the owner.
Raising an approval ask for a host step is the ahto lead's duty (their role already files
one per host step); the label is how they find the task, so the ask follows the task and not a
guess in the PR text. Never host names in a public issue: the item text is already public in
the PR body, and the worker rule that keeps private host names out of PR text applies to it
first. Ahto adds a last guard in `--file`: an item that holds an IPv4 or IPv6 literal, or a
path under `/Users/` or `/home/`, is not filed and not rewritten; the command prints the item
and the reason, exits non-zero, and CI stays red until the text is neutral. Anything private
that a person needs for the step belongs in the task body, which only a later `UpdateTask` may
write and which D2 sends to the forge only at creation, so the first issue never carries it;
the build step adds a test that a task body edited after the issue is filed is never sent.

**F8. Failure and rate limits.** No token, a repository not in `repos`, `follow_ups` false, a
rate limit, a 5xx: the command stops that item, keeps the tasks it made, prints the sentence
(`not filed: <why>`, the same `issue_error` family as D2) and exits non-zero. The next run
continues where it stopped, because every step looks first for what it would make. A body edit
that fails after the issues were filed leaves the issues linked to tasks; the next run finds
the issue by marker and only repeats the write-back.

### Sequence

```mermaid
sequenceDiagram
    autonumber
    participant Dev as Author or lead
    participant PR as GitHub pull request
    participant CI as pr-body job
    participant CLI as ahto check follow-ups
    participant Task as src/task (Store, IssueSync)
    participant Forge as src/forge

    Dev->>PR: mark ready (draft off)
    PR->>CI: ready_for_review
    CI->>CLI: lint the body (--stdin)
    CLI-->>CI: 2 items have no link
    CI-->>PR: red: run ahto check follow-ups --pr N --file
    Dev->>CLI: ahto check follow-ups --pr N --file
    CLI->>Forge: read the PR body
    CLI->>Task: find or make the PR task (pr field)
    loop each unlinked item
        CLI->>Task: find child by marker, else AddTask
        Task->>Forge: IssueSync.Create (search marker, then POST)
        Forge-->>Task: issue number
    end
    CLI->>Forge: re-read body, UpdatePullBody (links appended)
    Forge->>PR: body edited
    PR->>CI: edited
    CI->>CLI: lint again
    CLI-->>CI: every item linked
    CI-->>PR: green
    Dev->>CLI: run again
    CLI-->>Dev: 0 items to file (nothing changed)
```

### Hot path

Not on a request path. The lint reads one PR body (a few kilobytes) once per CI run, and the
filing runs once per PR on request, bounded by the forge's one-write-a-second rule (D5). Nothing
runs in `ahto serve`, in a query, in an MCP call or on the crawl. The build step still adds a
benchmark of the parser over the largest body among the 150 studied PRs (ns/op, B/op,
allocs/op), because the parser runs in CI on every body edit and a regression there would
be a slow job, not a slow server.

### Test plan

| Test | Proves |
|---|---|
| Table test of the parser over bodies from the 150 PRs (kept as small fixtures, text only) | All four cases (linked, "None", unlinked, prose); template untouched fails; the PR's own number is not a link |
| Command against a fake GitHub (the D2 test server, plus PATCH of a body) | An unlinked item makes one PR task, one child task, one issue, one body edit; a second run makes nothing |
| Kill after the issue, before the body edit; run again | One issue, the link written; no second task |
| `repos` empty, or `follow_ups` false, or no token | Read only; zero requests to the forge write paths |
| `[host]` item; item with an address or a home path | Label and state as F7; the second is refused with the reason and nothing filed |
| Body changed between read and write | No write; the next run starts from the new body |
| Token canary through the new PATCH | The token is in no error, log or `last_error` (D4) |
| Parser benchmark | ns/op, B/op, allocs/op on the largest body |

Proven live only by a throwaway repository and token: one real PR with two bullets, run
twice, the issue numbers and the task ids shown in the implementing PR.

### Build steps

- #1757: `src/internal/prbody`, `ahto check follow-ups` (lint only), `pr-body.yml`, the
  template and `CONTRIBUTING.md`, `docs/checks.md` section made true.
- #1758: `--file`: the PR task, the child tasks, `IssueSync.Create`, `forge.UpdatePullBody`,
  `tasks.issues.follow_ups`, `docs/configuration.md`, `.env.example` check, the live proof.
- #1759: the ahto lead's role and the worker rules call the command at ready and before the
  merge ask; the `host-step` label is read for the ask (a docs and skill change, after #1758).

### Not built (and not decided here)

- A timer pass in `ahto serve` that files for open PRs (F4).
- Backfilling the 210 bullets already merged without a link. A one-off query over merged PR
  bodies could file them with the same command; it is a separate decision because it would
  open hundreds of issues at once.
- A check that the linked issue exists or is open. CI has no token by design; the local run
  reads the issue it files.
- Marking a PR's task done when the PR merges: RFC 0046's sync moves a task from its issue;
  a task whose only link is `pr` has no sync yet.
- Other forges: GitHub only, as in D6.

### Status log (addition)

- 2026-12-17: update written from origin/main at 448eee0b after a study of 150 PRs merged
  2026-12-03 to 2026-12-17 (232 follow-up bullets, 22 linked). Design only; the three build
  steps are filed as issues.

## Update 2026-12-23: the pull request text check is built (in shell)

Diagram: art-b577c4d7ab0154dbb41d

### Asked (owner, 2026-12-23)

Follow-ups are written but nothing is assigned: the check must require it. And a change that
has a diagram should show the picture in its pull request. A drawing GitHub cannot read should
be caught (on #2058 a semicolon in a sequence diagram's message ended the line and GitHub showed
an error box).

### Found (2026-12-23)

- The only check of a pull request's text was three headings in `pr-body.yml`. F1 and F2 of the
  2026-12-17 update were not built (#1757). No other code parses a pull request's text.
- Mermaid 11 parses all 63 blocks of the last 100 merged and the open pull requests. It rejects
  `;` followed by more text in a message, a note, a block label or a participant alias. It
  accepts bare `<` and `>`. DOMPurify, which it cleans labels with, removes `<head commit>`.
- A picture at `raw.githubusercontent.com/<repo>/<head commit>/<path>` is still served after the
  pull request is squash merged (tried on three merged ones).

### Decisions

- **T1. Shell in `scripts/pr-text.sh`, not the Go parser of F1 and F2.** `go run` in the
  workflow would run the pull request's copy of code under `src/`, which `gate-files` does not
  hold, so a pull request could weaken its own check. `scripts/` is held until a code owner's
  yes. A script also needs no toolchain, and is tested by `mise run pr-text:test`. When #1758 is
  built there must still be one parser: it takes these rules to Go in a place `gate-files` holds,
  or the script goes.
- **T2. `pull_request`, read only.** The workflow and the script are the ones of the merge commit.
  A fork's token can only read there and no secret is in reach; the permissions are `contents:
  read` and `pull-requests: read`, and the text arrives in an environment variable. A pull
  request that changes the workflow or the script is held by `gate-files`. Not
  `pull_request_target`: the owner's Actions policy allows that event for `gate-files.yml` only
  (RFC 0015), so each run would end as `startup_failure` without a job, and since `sections` is
  not a required check nobody would see that the headings are no longer checked either.
- **T3. A point needs where the work is kept and who has it.** A task id or an issue (not the
  pull request itself), and `ahto-<lane>`, `@login` or "the owner". "None" passes when it is
  followed by nothing or by punctuation; "None in code. ..." does not. "Done in #n" passes. A
  line that only introduces sub-points passes when each of them does.
- **T4. The check prints the picture's line; it does not write it.** A job that writes into the
  text needs `pull-requests: write` on a run that pull requests from forks start. That token
  can edit any pull request's text and title, the text update has no precondition so it can
  overwrite the author's edit, and its own edits start no new run. Reading is enough: the red
  line is pasted once. An older commit in the address stays good while it holds the same
  picture, so only a changed picture asks for a new line.
- **T5. Drawings: four mistakes, no parser.** A block that is never closed, an unknown first
  word, a `;` that ends a sequence line early, and `<like this>` in a sequence text. Bare `<`
  and `>` pass, because they render. A full parser would be a package from the network in a
  check that has none.
- No cut-off date (F2a): the pull requests open on 2026-12-23 pass, except a bot's, which is
  skipped.

### Built and measured

`scripts/pr-text.sh`, its test, the workflow, the `pr-text:test` task and its `ci/checks.json`
entry. Over the last 100 merged pull requests (text rules only): 51 would have been stopped by a
follow-up with no task or name (90 points, among them four that start "None in ..." or "None
for ..."), one by a drawing (#1997, `<head commit>`), five by a missing heading (all from a bot,
which the workflow skips). No false alarm of the drawing rules was found.

Not covered: the check does not look the task up, so a made-up or unassigned id passes; work
written after "None." in the same paragraph passes; a name is taken on its form; mistakes in
other kinds of drawing and other sequence mistakes pass.

## Update 2026-12-28: a task that ends says less, and a merged one closes its issue

Diagram: art-6fb74a9e2ef7bd03d3cf (artifacts/diagrams/task-sync-what-an-ended-task-does-to-its-issue.json)

Asked: the issues of this repository stay open after their work is merged, and somebody closes them by hand.

Found (main 733e71ab): row 7 left the issue open also when the task named a merged pull request, because GitHub closes an
issue only when the pull request carries a closing word. Rows 6 and 7 sent the reason and the evidence as they were
written. Those words are for the people of the task tree; an issue may be read by everybody.

Decided:
- `done` with a pull request that is merged in the issue's repository: "Done with #N." and closed as completed. The
  issue's own timeline answers first; the sync asks GitHub for the pull request only when it is not there.
- `done` without one: nothing is written. The reasons above still hold for a note.
- `dropped`: one fixed sentence, closed as not planned.
- No title, body, evidence, reason, label or acceptance line goes out in either case, only the two ids in the
  hidden marker. Filing an issue from a task (`--issue create`) still sends the
  title, the body and the acceptance lines: the caller asks for it each time.
- The issue is closed first and the comment follows. The closed issue, and the record of the op on the same node, stop
  a second write. A close that fails is tried again at the next pass and leaves no comment behind; a comment that fails
  is not sent again, and the reason GitHub shows for the close still says why.
- A pull request that is still open when the task is set done is not waited for: its merge is read by row 2 when it
  closes the issue.

Built: `IssueSync.mirror`, `forge.Client.CloseIssue` (one call for both reasons), `forge.PullNumber`. Proof: `TestMirror`
in `src/task/forge_sync_test.go`, with a planted word in every field of the task.

Not proven live: a close as completed on a real issue.

## Addition (2026-12-28): an issue hears once, when the last of its tasks ends

Diagram: art-6fb74a9e2ef7bd03d3cf (artifacts/diagrams/task-sync-what-an-ended-task-does-to-its-issue.json)

Asked: a task that is done without a merged pull request left its issue open and silent, so its readers cannot
know that the work is over.

Found on the way (main 133ecf99, by a test with two tasks on one issue): dropping one of them closed the issue as not
planned, and the next pass read that close and dropped the other task, which somebody was still working on. A merge
that one of them named did the same with `done`.

Decided:
- While another task linked to the issue is open, nothing is written. The end of the first one waits and is looked at
  again at each pass; a reopen forgets it.
- When all of them have ended: a merged pull request of the issue's repository closes it as completed. Else, when
  one of them is done and none of the done ones names a pull request there, the fixed sentence "The work on this is
  finished." is left and the issue stays open. Only when all were dropped it is closed as not planned.
- The reasons above against closing an issue without a merge still hold: a person closes it.
- Nothing is said when any of its done tasks names a pull request of the issue's repository that is not merged, or when
  one is open on the issue.
- A pull request of another repository is not named: it may be private.
- The note is said once for an issue. Before it is sent, the sync reads the issue's comments and looks for it. So a second
  gateway with the same tasks, a second task, a call that failed after the comment had arrived, and a stop in that
  moment write no second one. Work taken up and finished again is not told again.
- No state set before the sync last looked is told: an update writes nothing about old tasks.

Known limits: two gateways that look in the same seconds can both write the note; the first 1,000 comments are read.

Built: `IssueSync.sayFinished`, `Store.othersOnIssue` in `src/task/forge_sync.go`, `forge.Client.Commented`. Proof: the 7b and
"two tasks on one issue" cases of `TestMirror`, and its case with a stop and a second gateway.

Not proven live: a comment on a real issue.
