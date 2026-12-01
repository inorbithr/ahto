---
kind: prd
number: 7
title: "Every rpc is described the same way, and the API covers what the CLI and UI do"
status: draft
date: 2026-11-30
public: false
summary: "The proto comments feed the OpenAPI, llms.txt, /api/agent, the MCP tool list and the explorer, but were written in many styles. This PRD fixes one style, makes the OpenAPI summary the first sentence, and audits the CLI, the UI and the MCP extras against the rpcs, with what was added and what was left."
---

## Asked (ahto session, 2026-11-30)

"i believe we are missing api's ... and description of the methods we should be more clear what
they do and how we write currently it's all over the place".

## The style

The proto comment of an rpc, message or field is the only source of every description, so it is
written once, for a person and a model who have not seen the code.

1. The first sentence says what the call does and what it returns, and starts with a verb:
   "Lists ...", "Returns ...", "Starts ...". It stands alone and is what the summary shows.
2. After it, in this order and only what applies: what the caller passes, what the call changes,
   limits and paging, errors (the gRPC code and when), and stream behaviour (what the first
   message holds, what the next ones hold, when it ends).
3. A field comment gives its meaning, its unit and its default ("0 is 200, at most 1000").
4. Every claim is checked against the Go code; the comment never promises what the server does
   not do. Public mode, identity and permissions are named where they change the answer.
5. No private host, organisation or repository name appears in a comment.

## What each surface does with the first sentence

`firstSentence()` in `src/protocol/discovery.go` takes the first paragraph, joins its lines and
cuts at the first ". " that does not follow "e.g.", "i.e.", "etc." or "vs.". It is the call and
field summary of the llms.txt guide, the one-sentence MCP tool brief and, from this change, the
OpenAPI operation `summary`. The OpenAPI `description` stays the full comment, so the explorer
does not change.

## Audit: capability to rpc

Compared: `docs/commands.md` and `cli/`, the UI data calls, the MCP extras and the 116 rpcs.

| Capability | Rpc | Verdict |
|---|---|---|
| Repositories, files, history, search, SQL, schema | source service | covered |
| Branches and tags (`repo show`, refs) | none, only SQL on `refs` or Resolve one at a time | gap, added: `ListRefs` |
| Table size in `ahto tables` (files, rows, bytes) | `GetSchema` has name and columns only | gap, small and additive; left, see below |
| `query explain` | none | gap, left (needs a plan format decision) |
| Remote URLs and crawl runs of `repo show` | none beyond SQL | gap, left: a `GetRepository` rpc, recommend |
| Storage status | none | gap, left: recommend a read-only `GetStorageStatus` |
| One setting by name | `ListSettings`, `UpdateSettings` | gap, left: low value, `ListSettings` covers it |
| Sync, jobs, watch | source service | covered |
| Tasks, identity, security, functions, agents, debug | their services | covered |
| `doctor`, `check`, `cas`, `p2p init/psk/publish`, `upgrade apply`, `function new`, `parse`, `security scan`, storage maintenance | none | local only on purpose: they act on the machine, not the lake; a public gateway must not offer them |

## Built

- `ListRefs` (`GET /v1/source/refs`): branches and tags of the last snapshot in name order, each
  with its target, the commit it peels to and whether the crawl selected it. `kind` filters,
  paging follows ADR 0004 (`page_size` 0 is 200, at most 1000). It reads the lake only, so it is
  allowed on a public gateway; it shows no email. Test: `src/source/refs_test.go` failed to
  build before the rpc and passes after (order, branch, annotated tag peeling, kind, paging, 400
  for a bad kind, size and token, 404 for an unknown repository).
- Every rpc, message and field comment in `proto/ahto/*/v1` rewritten in this style.
- OpenAPI `summary` from the first sentence, with a test; `firstSentence` no longer cuts at an
  abbreviation.

## After review (2026-11-30)

Review found three faults, fixed in the same PR. The `GetSyntax` comment said Go only, but the
rpc parses every language in `parse.Languages()` and answers FAILED_PRECONDITION ("is not in a
language ahto parses") for the rest; the comment and the `path` field now say so.
`ListRefsResponse` gained `total_size` (field 5, the match count before paging, as ADR 0004
asks and as `ListRepositoriesResponse` does). `TestListRefs` now checks `selected`,
`total_size` (all, by kind, and on a later page) and a public-mode answer. A ref with an
invalid UTF-8 name could not be built in the test (git refuses on macOS, and a packed ref
never reached the lake rows), so that claim rests on the code (`lake.Text` leaves `name` NULL,
`Refs` filters it) and is not tested.

## Left, with a recommendation

- Add `files`, `rows` and `bytes` to `SchemaTable`: additive, do it next with the explorer.
- `GetRepository` (remotes, last crawl runs): do it; it is `repo show` and the UI repository
  page.
- `GetStorageStatus` (read-only): do it, owner-gated like the other storage reads.
- `ExplainQuery`: wait until the plan output is stable across DuckDB versions.
- Duplicate found: the CLI `repo show` and `tables` read the lake directly instead of calling
  the rpcs; fold them onto the API when `GetRepository` lands.
