---
kind: study
number: 36
title: "Red-team of the ahto gateway: the loopback write gap and the P2P share chokepoint"
status: running
date: 2026-12-01
public: false
summary: "An authorized red-team of a throwaway ahto instance confirmed the four most recent hardening commits (client-SQL sandbox, email mask, MCP read-only default, Origin check) hold, found one critical gap — the MCP write-gate guards only /mcp while /rpc and the other loopback surfaces serve every write RPC unauthenticated, so an unauthenticated local caller can index an arbitrary path and read its bytes back — and found that the P2P share ACL Shares.Allows, called 'the one check every path that lets data out asks', has zero production callers because the serve path is still RFC 0008 chunk 5."
---

## The question

ahto is being hardened for agents, engineers, and especially its P2P network. Owner asked
for an authorized red-team: enumerate the attack surface, build working proof-of-concept
exploits against an isolated instance, measure impact, and write each finding up with a
reproduction and a proposed fix. No code changes in this pass — findings only; fixes follow
as reviewable PRs. Which of the recent hardening commits actually hold under attack, and what
is still open, on the local surfaces and on P2P?

## What we believed

The four most recent `main` commits were meant to close known gaps: `e872ed7` keeps client
SQL to the views and hides emails, `35159c0` makes MCP list read-only tools by default,
`5686a0e` verifies build provenance on upgrade, `365a44a` accepts only the gateway's own
Origin and listed ones on loopback. We believed, going in, that MCP read-only-by-default
protected *writes* (it does not — it protects only the `/mcp` surface), and that the P2P
share list `Shares.Allows` was enforced on every data-out path (its own doc comment says so).

## Method

A throwaway instance was built from the current `main` (971acb7) into the session scratchpad,
fully isolated from the real host: a private `XDG_DATA_HOME` (so the lab never touches the real
gateway's `~/.local/share/ahto/{tasks,runs,debug}.duckdb`), a private lake, a throwaway
loopback port (127.0.0.1:18080), and two seeded repos — an ordinary `victim` repo crawled into
the lake, and a `secret-private` repo **outside** the lake holding fake secrets (an AWS key, a
DB password, a token, all clearly marked `LAB_FAKE`). The real gateway on :8080 was confirmed
down throughout. No real data, services, or credentials were touched. Each probe was a `curl`
to a surface; the P2P findings are from reading `src/p2p/` against RFC 0034 and RFC 0008,
since a two-node P2P serve path does not yet exist to attack (see Result 2).

## Result

### 1. CRITICAL — unauthenticated writes on every loopback surface except `/mcp`

`35159c0` gates which **write** tools the MCP surface lists and serves: write tools are hidden
from `tools/list` and a direct MCP call to one returns "unknown tool". But that gate lives in
`src/protocol/mcp.go` and guards only `/mcp`. The sibling surfaces on the same port —
`/rpc` (JSON-RPC), `/graphql`, `/ws`, and REST — are gated instead by `settings.Rpcs.Allows`
(`src/protocol/registry.go:333`), which returns true when the allow-list is empty (the default,
`src/protocol/config.go:93`). There is no auth token on loopback. The commit message for
`35159c0` says as much: "REST and the other surfaces still serve every allowed rpc."

Proof of concept, run against the lab, no credentials of any kind:

```
# 1. index an arbitrary path that is NOT in the lake (the secret repo)
curl -s http://127.0.0.1:18080/rpc -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"source_add_repository",
       "params":{"path":"<LAB>/repos/secret-private"}}'
# -> returns a new repository id (01a23179-...)

# 2. read the secret bytes back out
curl -s http://127.0.0.1:18080/rpc -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"source_get_file",
       "params":{"repo":"01a23179-...","path":"token.txt","start_line":1,"end_line":5}}'
# -> "lab-fake-token-12345"
```

An unauthenticated caller added a repository outside the configured lake and read a file's
contents out of it. This combines three things that are each benign alone and dangerous
together: `Policy.Allows` is permissive by default (empty allow-list → everything), there is
no token on loopback, and local-folder crawling is on in the default mode
(`cli/settings.go:122-123` sets `AllowLocalFolders(!AllowRemote)`, and `AllowRemote` defaults
to false). **Impact:** any process that can reach `127.0.0.1:8080` — another local program, a
compromised or over-eager MCP client, a browser-less agent — can index and read any file the
ahto user can read, anywhere on disk, bypassing the lake boundary entirely, and can call every
other write RPC the same way. The MCP read-only default gives a false sense that writes are
guarded; they are guarded on exactly one of the five surfaces.

Proposed fix (smallest first, for a reviewable PR, not done here):
- **Unify the write-gate across surfaces.** The read-only-by-default decision in `mcp.go`
  should be one function the `/rpc`, `/graphql`, `/ws`, and REST dispatch all call, so a write
  RPC is refused by default on every surface, not just `/mcp`. This is the owner's unify rule:
  one gate, not a parallel permissive path per surface.
- **Require a loopback token for writes.** Even on loopback, a write RPC should need a bearer
  token minted at startup (printed to the log / a file the real client reads), so a second
  local process cannot drive writes. Reads can stay open on loopback if desired.
- **Default `source_add_repository` to the lake.** Indexing a path outside the lake should need
  `AllowLocalFolders` **and** an explicit allow-list of roots, default empty.

### 2. P2P — `Shares.Allows` is the stated chokepoint but has zero callers

RFC 0034 (`status: draft`, today) gives each network a `share` list of repo globs with read/run
access, "nothing shared by default". The enforcement primitive is `Shares.Allows(network, repo,
access)` in `src/p2p/shares.go:74`, whose doc comment calls it "the one check every path that
lets data out of the node asks". It is correct and well-tested (`shares_test.go`): unknown
network, empty repo, and `AccessNone` are all refused; default deny.

But a repo-wide search found **no production call site** for `Shares.Allows` — only the test
file calls it. The complete P2P serve surface is three stream handlers (`node.go:227`
`members`, `cosign`, `lease`); there is no `serve`, `fetch`, or `dispatch` handler. This is not
a live hole: RFC 0034 line 212 and line 228 place "announce, serve, fetch and dispatch" in
**RFC 0008 chunk 5**, which is not yet built, so `Shares.Allows` is scaffolding ahead of its
enforcement sites — the right order to build in. The risk is a sequencing one: when chunk 5
lands, nothing at compile time forces the four data-out paths to call `Allows`, and the doc
comment already asserts an enforcement that does not yet exist (zero paths ask the "one check
every path asks").

Proposed fix (for when chunk 5 is built):
- **Make the check unskippable by construction.** Route every data-out path through one typed
  function that takes the `(network, repo, access)` and returns a capability/handle the serve
  code needs to emit bytes, so a serve path that forgets `Allows` does not compile, rather than
  relying on each author to remember the call.
- **Add a wiring test** that asserts each of announce/serve/fetch/dispatch denies by default on
  a node with an empty `share` list — an end-to-end test over the real handlers, not a unit
  test of `Allows` alone.
- **Soften the doc comment** until the call sites exist, so it describes intent, not a
  guarantee the build does not yet make.

### 3. Confirmed-holding (the recent hardening works) — add regression guards

Each of these was attacked on the lab and held; worth a regression test so they cannot quietly
regress:

- **Client SQL sandbox (`e872ed7`).** `read_text('/etc/hosts')`, `query('...')`,
  `query_table`, `WITH RECURSIVE`, and schema-qualified names (`main.commits`,
  `information_schema`) are all refused with a clear message; `information_schema.tables`
  returns no lake tables to the client. No path to read host files or run SQL-from-a-string.
- **Email mask (`e872ed7`).** `author_email` returns `hidden:<hash>`; `author_raw` is null;
  derived expressions (`upper`, `substr`, concat) operate only on the already-masked value, so
  there is no unmask-by-expression. The base (unmasked) table is unreachable.
- **Origin check (`365a44a`).** A cross-site `Origin: https://evil.example` gets 403; no-Origin
  (a non-browser client) and the gateway's own Origin get 200. This is the intended loopback
  model — and is precisely *why* finding #1 matters: a non-browser local caller has no Origin
  and sails straight through, so Origin is not an auth boundary against local processes.
- **Upgrade provenance (`5686a0e`).** `gh attestation verify` is wired into the upgrade/get.sh
  path (verified by code read, not re-run in the lab). Follow-up: confirm the behaviour when
  `gh` is absent or offline — provenance checks must fail closed, not skip.

## What it means

The recent hardening is real and holds where it was aimed. The one critical gap is a surface
mismatch, not a broken control: the MCP read-only default was read as "writes are guarded" when
it guards only `/mcp`, leaving `/rpc` and three other surfaces serving every write RPC
unauthenticated on loopback. The fix is the owner's unify rule — one write-gate every surface
calls — plus a loopback token for writes. That is the next PR.

On P2P, the news is good: the access model is default-deny, glob-scoped, membership-log-gated,
with v2 revocation, and the share ACL is built and tested before the serve path it guards. The
one thing to carry forward is to make `Shares.Allows` unskippable by construction when RFC 0008
chunk 5 wires the serve, fetch, announce, and dispatch paths, so the chokepoint cannot be
bypassed by a forgotten call — and to not let the doc comment promise enforcement before the
call sites exist.

Scope note: this was a lab-and-study pass by owner's choice; no code was changed. The code
fixes (unify the write-gate, loopback write token, lake-default indexing, the chunk-5 wiring
guard) are left as reviewable PRs.

## What was built (2026-12-01): the loopback write gate

The critical finding (#1) is fixed. One write gate now lives at `Gateway.Invoke`
(src/protocol/invoke.go), the single chokepoint every network surface funnels through, so no
surface can be reached around it:

- A write is any rpc where `ReadOnly(rpc)` is false. On a loopback gateway with identity off,
  `allowWrite` requires the gateway's write token in the `Ahto-Write` header and compares with
  `crypto/subtle.ConstantTimeCompare`. With identity on, or a remote-capable gateway, the gate
  is off (identity decides every call). An in-process call (nil `Caller`) passes.
- `callerOf` reads the header into `Caller.WriteToken`; the gateway never forwards it to a
  backend. `Settings.WriteToken` carries it; the CLI mints one for a loopback gateway without
  identity (config, else `$AHTO_WRITE_TOKEN`, else persisted `0600` under the data dir) and
  logs it once.
- Clients send it: `.mcp.json` sets the header from `$AHTO_WRITE_TOKEN`, `scripts/dev-all.sh`
  pins and exports one for the dev session. The UI's own `api.ts` header wiring is handed to
  the UI session (it owns `ui/app`).
- The app the gateway serves itself (`src/webui`, embedded) is same-origin with no proxy, so
  it cannot inherit the token from the environment. When the gate is live the gateway injects
  the token into its own `index.html` (`src/protocol/ui.go`, `injectWriteToken`): a small
  inline script adds the `Ahto-Write` header to the page's own same-origin `/api` requests.
  The same-origin policy keeps a cross-site page from reading this page's HTML, so the attacker
  never sees the token; the token is HTML-escaped so it cannot break out of the script, and
  only `index.html` (never a static asset) carries it.
- `src/protocol/writegate_test.go` proves the gate through `Invoke`: write+no token and
  write+wrong token are `PermissionDenied`; write+right token, every read, the self-call, a
  no-token gateway (gate off), and an identity-on gateway (gate off) all pass. Removing the
  gate makes the test fail (fail-before confirmed). `TestWebAppWriteToken` (src/protocol/
  ui_test.go) proves the served page carries the shim only when the gate is live and that the
  token is HTML-escaped.

This is the Jupyter token model: a secret in a custom header a cross-origin page or
DNS-rebinding attacker can neither set nor read. Decision recorded in RFC 0035 and ADR 0027.
Still open from this study: the lake-default indexing scope (finding #2) was since fixed too
(see "What was built: the local-folder root allow-list" below); the RFC 0008 chunk-5
`Shares.Allows` wiring guard (finding #3) remains, correctly deferred until chunk 5 exists.

## External check (2026-12-01): M8ven's MCP Trust Index and the open-world hint

Alongside the hands-on red-team above, an outside vendor, M8ven, ran its automated "MCP Trust
Index" against the public gateway (`inorbithr-ahto`) and graded it **B**. The owner forwarded
the result and asked to fix the real findings and carry M8ven's badge on the README. Taking an
external scanner as a second pair of eyes, each of its items was checked against the code.

### What M8ven reported, and what was real

- **Incomplete tool annotations (real, now fixed).** The one genuine defect. `tool()`
  (`src/protocol/mcp.go`) set `readOnlyHint`, `idempotentHint` and `destructiveHint` but left
  `openWorldHint` unset. The MCP spec reads an unset `openWorldHint` as **true** (open world),
  so a host treated every ahto tool — the purely-local lake tools included — as reaching the
  open internet, against ahto's "runs on your machine, nothing leaves it" promise. Fixed: the
  builder now states the hint, `false` for the local lake (a closed world) and `true` only for
  the few tools that reach the network. See ADR 0031 and RFC 0002 (Addition: every MCP tool
  states its open-world hint).
- **"Only one tool exposed" (false positive).** M8ven saw a single tool because ahto's MCP
  tool list is deliberately brief (one line per tool); the full list and schemas come from
  `describe_tools`. A crawler that lists tools once, without the follow-up, undercounts by
  design, not by defect.
- **Graded a stale commit (false positive).** M8ven's annotation finding was raised against a
  commit that is not an ancestor of `main`; on `main` three of the four hints were already set.
  The read-only GitHub App the owner connected should re-crawl the real `main` and see the
  stated hints and the full tool set.
- **"Credentials handling" (informational).** No action: the item is advisory, not a finding
  against the code; ahto's local-data rule and the loopback write gate (above) already govern
  the sensitive paths.

### What it means

An external MCP scanner is a cheap, standing second opinion worth keeping in the loop, but its
grade is only as good as its crawl: here one real, standards-aligned gap (the missing
open-world hint) sat among three artefacts of a partial crawl. The fix is the narrow, correct
one — complete the annotations — and the residual B reflects M8ven's view of a non-`main`
commit with one visible tool, which the connected GitHub App's re-crawl of `main` should lift.
The badge is an outward-facing README change and is handled separately under the public-safety
rule. Nothing in M8ven's report reopens a loopback or data-egress gap beyond those already
tracked in this study.

## What was built (2026-12-01): the local-folder root allow-list

Finding #2 is fixed. A local-folder write — `source_add_repository`, `function_add`, or the
folder picker (`source_list_folders`) — can now be bounded to a configured set of roots, so a
caller cannot point it at `~/.ssh` or `/etc` and read the bytes back out. The control is
`protocol.local_roots` (RFC 0038), enforced in the one shared resolver every local-folder path
already calls, and empty by default so nothing changes until an operator sets it.

- The boundary lives in `config.LocalFolder(raw, roots)` (`src/config/folder.go`), the single
  function that turns a client-supplied folder string into a cleaned absolute path. The three
  non-test callers — `source.Server.ListFolders`, `function.Server.readFolder`,
  `syncer.Syncer.Add` — pass the roots they hold, so the check is enforced once and **cannot
  be skipped by reaching another surface**. This is the owner's unify rule, and the exact
  "unskippable by construction" shape finding #3 asks for: a new local-folder caller inherits
  the boundary because it has to go through the resolver to touch the filesystem.
- When `roots` is non-empty the folder must lie within one of them. Symlinks are resolved on
  both the candidate and each root (`filepath.EvalSymlinks`) before the containment test, so a
  link planted under a root that points outside it does not escape; containment is by path
  segment, so `/lake-of-secrets` is not taken to be under `/lake`. A refused path returns
  `ErrOutsideRoots`, which the tools map to `InvalidArgument`.
- Roots are held where the local-folder state already lives — in `Syncer` (shared by `source`
  and `syncer`) and in `function.Server`, each an `atomic.Pointer[[]string]` — and set at
  startup by `cli/settings.go` from `cfg.Protocol.LocalRoots`, right after the existing
  `AllowLocalFolders` lines. The folder picker also defaults its starting directory into the
  first root when set, so the UI does not open on a walled-off folder.
- Defense in depth, not the only line: the write token (finding #1, RFC 0035) authenticates
  *who* may write; `local_roots` caps *where* a write may reach. Empty-means-unchanged keeps
  the two consistent — the token is on by default, the root cap is an opt-in that shrinks the
  blast radius of a leaked token.
- `src/config/folder_test.go` (`TestLocalFolderRoots`) proves the resolver: no roots passes any
  absolute path; the root itself and a child pass; an outside path and a prefix-sibling
  (`lake-of-secrets` vs `lake`) are refused with `ErrOutsideRoots`; a symlink escaping the root
  is caught; a relative path is still refused before the root check runs. `TestAddLocalRoots`
  (`src/syncer`) proves `Add` refuses a folder outside the roots and accepts the root itself,
  and that clearing the roots reopens it; the `function` folder test asserts the same through
  `readFolder`. Each fails before the change and passes after. Decision recorded in RFC 0038
  and ADR 0033.
