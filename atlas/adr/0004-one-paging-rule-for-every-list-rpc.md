---
kind: adr
number: 4
title: One paging rule for every list rpc
status: accepted
date: 2026-11-25
public: false
summary: "Every list rpc that pages takes page_size and page_token and answers next_page_token, through one Go helper with one token codec, one size rule and one bad-token error; limit stays only where it was already public or where it caps a list that does not page."
---

## Context

The owner asked for "one source of the truth for paging where we can" (relayed by the
UI session on 2026-11-25). On that date the gateway had three ways to page:

- `src/source/posture.go` and `src/source/security.go` (ListDependencies, ListFindings,
  SearchAdvisories): `page_size` and `page_token`, the token an opaque base64 of `o` plus
  an offset (`pageArgs`, `pageOffset`, `nextToken`, `page`). SearchAdvisories had its own
  copy of the size check and of the token encoder.
- `src/source/repositories.go` (ListRepositories): `page_size` and `page_token`, the token
  the bare offset as a decimal string, its own size check and its own error text.
- `src/source/service.go` (ListHistory): `limit` and `page_token`, the token a raw commit
  id, the size check in `limitArg`.

Three error texts for one mistake, two token formats a client could read and start to
depend on, and a field named `limit` on one rpc and `page_size` on the others. Other rpcs
take `limit` too (FindFiles, ListFileStats, Search, RunQuery, StreamQuery), but there it
caps a list that has no next page; it is not paging.

## Decision

- An rpc that pages takes `page_size` and `page_token` and answers `next_page_token`
  (empty on the last page), plus a total where it is cheap: `total_size` on new messages,
  the existing `total` fields stay as they are.
- One helper, `src/internal/paging` (moved from `src/source/page.go` on 2026-11-27), does it for every such rpc:
  - one token codec: base64url (no padding) of a one-letter kind and a value, `o` and an
    offset, `c` and a commit id, between them a short hash of the request that made it (every
    field but `page_size` and `page_token`, `paging.Scope`), so a token is tied to the request:
    one sent with another repository, filter or sort is refused with the one error below, and
    tokens made before 2026-12-06 are refused too. Clients treat it as opaque. `agent.ListRuns`
    was the last list rpc with its own rule (the raw run id as token, issue #998, 2026-12-06):
    it now sends kind `a` (the id of the last run of the page) through `paging.Size`,
    `paging.Decode` and `paging.Encode`, and the run store still takes the decoded id;
  - one size rule, `paging.Size(field, n, def, max)`: 0 means the rpc's default, 1 to max is
    taken, more than max is max (revised 2026-12-02 to AIP-158: a caller that asks for
    everything gets a full page and a `next_page_token`, not an error and a second call), and
    a negative size is `invalid_argument` "`<field>` N is not 0 or more". Each rpc keeps
    its own default and maximum;
  - one error for a token this server did not give: `invalid_argument` "page_token is not
    one this server gave".
- `limit` stays as an alias only where it was already public: ListHistory gains
  `page_size` (field 8), and `limit` keeps working (it is used when `page_size` is 0). A cap
  that does not page (FindFiles, ListFileStats, Search) keeps `limit` and goes through the
  same `sizeArg`. RunQuery and StreamQuery keep `query.SelectArgs`, which the CLI shares;
  their `limit` caps a SQL result, not a list.

## Consequences

- One place to change how tokens look; the old decimal (ListRepositories) and raw-commit
  (ListHistory) tokens are refused after this change. Clients only ever passed back the
  token they were given, so a reload is all it costs.
- ListRepositories with `page_size` 0 now means "up to 1000", not "all": the same rule as
  the other lists. Lakes in use hold far fewer.
- A new list rpc reuses the helper instead of writing its own; review checks that.

## Status log

- 2026-11-25: accepted and built (see the commit that adds `src/source/page.go`). Folded:
  the second size check and token encoder in SearchAdvisories, the decimal token and size
  check in ListRepositories, `limitArg` (ListHistory, FindFiles, ListFileStats) and the
  limit check in Search. Proof: `src/source/page_test.go` (token round trip, foreign and
  bad tokens refused, a walk of 5 rows by 2, size bounds and the error text), the existing
  ListRepositories and SearchAdvisories bad-token tests, and `mise run ci`.
- 2026-11-27: moved to `src/internal/paging` (exported: `Size`, `Args`, `Next`, `Slice`,
  `Encode`, `Decode`) so a list rpc outside `source` uses the same rule. Folded the
  decimal token and size check `ListSessions` had (RFC 0014 chunk d1). Proof:
  `src/internal/paging/paging_test.go` and `TestSessionRPCs`, which refuses a bare offset
  token.
- 2026-11-29: the helper moved to `src/internal/paging` so services other than source use it;
  `ListTasks` and `ListHistory` of the task service (RFC 0020) page with it. No change to the
  rule, the token codec or the errors.
- 2026-12-06 (follow-up to #995, carries the parts of #996 that #995 did not): asked: a
  client must be able to change the page size between pages, and the `ListHistory` commit
  token must be bound through the one helper. Found: `paging.Scope` cleared `page_size` and
  `page_token` only, so `limit` (a size too, on `ListHistoryRequest`, `FindFilesRequest`,
  `ListFileStatsRequest`, `SearchRequest` and others) was in the hash; `ListHistory` worked
  around it by cloning the request and zeroing `Limit` before calling `Scope`
  (`src/source/service.go`). The commit token itself was already bound through `Scope`,
  `Encode` and `Decode`. Decided: `Scope` clears `limit` as well, and `ListHistory` calls
  `paging.Scope(req)` like every other list, so there is one rule and no clone. No new
  helper. Built: the one-word change in `Scope` and the removed clone. Proof:
  `TestTokenBoundToRequest` (another `limit` accepted, another path refused) and
  `TestListHistoryTokenBound` (another `limit` or `page_size` accepted; another path,
  order or commit refused with `paging.ErrToken`).
- 2026-12-06 (issue 1017): `ListAgentTraffic` (`src/debug/tap.go`) still wrote the negative
  check, default and clamp by hand and answered "page_size is negative". It now calls
  `paging.Size("page_size", n, trafficPage, trafficMaxPage)`, so a negative size gets the
  shared InvalidArgument that names the field. `ListRuns` already used `paging.Size` on
  main (token and size). Search of `src/` for other hand-rolled size checks found:
  `ListRunEvents` (a negative-only check on a limit with no default or cap),
  `selectArgs` in `src/source` and `args` in `src/light` (row limits owned by the query
  limits package), and `blameAuthors` (a cut, not a page). None is a page-size default and
  clamp, so they stay. Proof: `TestListAgentTrafficPageSize` (default, in-range, clamp) and
  the negative-size message check in `src/debug/tap_test.go`; `src/agent/runs_test.go`
  already checks the same message for ListRuns.
