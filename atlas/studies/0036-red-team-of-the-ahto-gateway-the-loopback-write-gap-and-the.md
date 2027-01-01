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
  says once that it made one (never the value; see the 2026-12-02 section).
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

## Surfaces cleared (2026-12-01): rebind, the WASM sandbox, and guest SQL

After finding #1 (the write token, RFC 0035, on main) and finding #2 (local-folder roots,
RFC 0038 / ADR 0033, shipped as PR #249, merged), the next red-team pass examined the three
surfaces a leaked-token or hostile-guest attacker would reach next. Each is sound by
construction; none is a finding. Recorded here so the next reviewer does not re-walk them.

### DNS rebinding cannot reach the write gate or read the token

The write token is injected into `index.html` at serve time (`src/protocol/ui.go`
`injectWriteToken`) with no Origin/Host check *there*, so in isolation the token is readable
from the page. The check that matters is upstream: `guard()` in `src/protocol/http.go` wraps
the whole router (`Router()` returns `g.guard(g.withUI(...))`), so it runs before any file is
served or any write handler is reached. `guard` requires
`loopback.Addr(r.RemoteAddr) && loopback.Addr(r.Host) && (origin == "" || g.ownOrigin(origin, r.Host))`.
A DNS-rebind request carries `Host: <attacker-domain>` — the browser keeps the original
hostname after the IP rebinds to 127.0.0.1 — and `loopback.Addr` (`src/internal/loopback`)
accepts only `localhost` or an IP where `net.IP.IsLoopback()` is true, so
`net.ParseIP("attacker.com") == nil` → false → **403 before `index.html` or any write
handler runs**. `fetch` cannot override the `Host` header (it is a forbidden header name), so
a page cannot spoof it. The attacker therefore reads neither the token nor the page, and
cannot POST a write. The `ownOrigin` tightening (commit 1c4ccc5) closes a *different*,
same-machine threat — another localhost port's page riding the browser's "all ports of
localhost are one site" cookie behaviour — not rebinding, which the `Host` check already
closes. Not a finding.

### The function WASM sandbox exposes three grant-gated host imports, nothing ambient

Functions run under wazero with no network, no files and no clock (`src/function/function.go`).
The only host imports (`src/function/host.go`) are `read_blob`, `query` and `log_line`.
`read_blob` requires `GrantBlobs`, serves only batch blobs through `opts.Blobs.ReadBlob`, and
caps the result at the manifest's `MaxBytes`. `query` requires `GrantSQL` (see below).
`log_line` only logs. Memory is bounded (`WithMemoryLimitPages`, `MaxMemory` 4 GiB cap in the
manifest, `nearLimit` OOM detection) and execution is bounded per batch
(`context.WithTimeout(ctx, DeadlinePerBatch)`, `WithCloseOnContextDone(true)`). A guest has no
ambient capability to escape; the sandbox boundary is the three named imports. Not a finding.

### Guest SQL is scoped more tightly than a normal MCP client, not less

The `query` host function (grant `sql`) runs through `functionSQL.QueryArrow`
(`src/source/function.go`), which calls `admitQuery` (admission/rate), `acquire` (lake state),
then `st.engine.SelectArrow(ctx, sql, query.MaxSelectRows)` — the validated, row-capped,
read-only workbench path, the same one the MCP `source_run_query` client uses, **not** the raw
`Engine.QueryArrow`. On top of that sits the unconditional engine lockdown set once at
`src/source/source.go:296` (`Engine.LockDown`: `enable_external_access=false`,
`allowed_directories=[lake dirs]`, `lock_configuration=true`), which a guest query cannot
re-open because the configuration is locked. So a granted function has the same read-only,
non-egressing SQL surface as any client, bounded to the caller's own lake. Not a finding.

### Net

Two real findings were found and both shipped: the write token (on main) and the
local-folder root allow-list (PR #249, merged). The reachable surfaces a leaked token or a
hostile guest would touch next — rebinding, the WASM sandbox, and guest SQL — are closed by
construction. No further golden fix is warranted from this cluster; the next red-team pass
should move to a different trust boundary (idempotency replay, the sync/clone path, or the
upgrade channel) rather than re-walk these.

## Surfaces cleared (2026-12-01, second pass): the upgrade channel and the sync/clone path

Following the "Net" above, the next pass walked the two highest-value boundaries it named:
the self-upgrade channel (which commit 724779b had just touched) and the sync/clone path
(where untrusted external input — arbitrary git repositories — actually enters). Both are
sound. Recorded here so the record is complete.

### The self-upgrade channel verifies build provenance before it installs, and never installs unattended

`src/upgrade/upgrade.go` `Install` downloads the binary, checks its SHA256 against the
release's `SHA256SUMS`, then — before `chmod`, the `--version` check and the final
`os.Rename` — runs the attestation switch (commit 724779b): `skip` records "not checked";
`auto` (the default) checks a GitHub-release download and records why it skipped a non-release
source; otherwise `attest()` runs `gh attestation verify <file> --repo inorbithr/ahto
--signer-workflow <release.yml>`. A bad attestation returns an error and **nothing is
replaced** (fail-closed, correct ordering: verify the exact bytes that will be installed,
before they are installed). In `auto`, a missing or signed-out `gh` degrades to sha256-only
and records the reason — this is the documented, intended trade-off (the commit message:
"auto … when gh is installed and signed in, require always, skip never"), and `require` is
available to fail closed. Crucially, there is **no unattended install path inside the
gateway**: `src/base/update.go` `CheckUpdate` only *reports* whether a newer release exists
(`Install: "ahto upgrade"`); the install is the operator-run `ahto upgrade` command, where the
provenance result is printed to the operator. A compromised release artifact is caught by
sha256 (integrity) always, and by provenance whenever `gh` is present or `require` is set.
Not a finding.

### The git sync/clone path is doubly protocol-fenced and fetches no hostile code

Repository URLs are **operator-set** (adding a source is a gated write — see finding #1), so
URL argument-injection is not a privilege boundary here; nonetheless the git-invocation layer
(`src/git`) is hardened as if it were. `NormalizeURL` (`src/git/url.go`) rejects control
characters and refuses remote helpers (`ext::`, `transport::…`) outright. `NewRunner`
(`src/git/runner.go`) enforces a scheme allow-list (`https`/`ssh`/`git`; `http` gated by
`allow_http`, `file` by `allow_local`). Independently, every git process
(`src/git/env.go`) runs with `GIT_PROTOCOL_FROM_USER=0`, `GIT_ALLOW_PROTOCOL=<allowed>`, and
`-c protocol.allow=never` plus explicit per-protocol allows and `-c protocol.ext.allow=never`
— so even if the Go parse and git disagreed, git itself fails closed. Fetches use `--` before
the URL (no flag-injection), `--no-recurse-submodules` with `fetch.recurseSubmodules=false`
(no submodule-URL RCE), `core.hooksPath=/dev/null` (a fetched repo runs no hooks),
`safe.bareRepository=explicit`, `GIT_NO_LAZY_FETCH=1`, and `transfer.fsckObjects`/
`fetch.fsckObjects` driven by `lake.git.fsck`, which **defaults to true** (object-content
validation on; only the explicit `crawl --no-fsck` operator flag turns it off for one run).
Not a finding.

### Net (updated 2026-12-01)

Seven boundaries have now been walked: the two that produced shipped fixes (the write token,
on main; the local-folder root allow-list, PR #249, merged) and five that are closed by
construction (DNS rebinding, the WASM sandbox, guest SQL, the upgrade channel, the sync/clone
path). The gateway's untrusted-input surfaces are, on this evidence, well-hardened and visibly
already threat-modeled by their authors. No further golden fix is warranted from this review;
a later pass could examine idempotency/replay of writes and the identity/p2p multi-party
admission path, which this review did not reach.

## Follow-up (2026-12-02): the write token was logged, and the registration hint failed

Found:

- The first mint of the write token logged its value at info level to stderr
  (`AHTO_WRITE_TOKEN=<token>`, cli/settings.go). It fired on `ahto serve` and on any command
  that builds a gateway. With no data dir a fresh token was minted and logged on every run.
- The refusal text for a write without the token (src/protocol/invoke.go) and the argv that
  `ahto setup` runs for Claude Code and Gemini CLI put `--header` before the server name.
  `--header` takes several values, so it swallowed the name and URL and the command failed.

Why it matters: the token is the write gate (ADR 0027, RFC 0035) and MCP headers are secrets
(ADR 0022). Anyone who could read the logs, such as a terminal, journald or a log file, could
write to the gateway.

Changed:

- The log line now says a write token was created, where it is kept (the file beside the
  lake, or that it lasts this run when there is no data dir) and that `ahto write-token`
  prints it. The value is never logged. `ahto write-token` still prints it on stdout, on
  purpose. A test mints a token with the logger writing to a buffer and asserts the value is
  absent and the message present.
- `--header` now goes last in the refusal text and in the `claude` and `gemini` argv, with
  tests for both.
- Left for the follow-up below: `scripts/dev-all.sh` still printed the per-session dev token
  (issue 342).

A token that was already logged should be replaced: delete the `write-token` file beside the
lake, restart `ahto serve`, then register clients again (`ahto setup`, or the `claude mcp add`
line in the refusal text) so they carry the new token. A token set through `$AHTO_WRITE_TOKEN`
or the config is replaced there instead.

## Follow-up (2026-12-02): `scripts/dev-all.sh` printed the dev token (issue 342)

Asked: generate and export the dev token without printing it, as the gateway's first mint
already does.

Found: the script echoed `export AHTO_WRITE_TOKEN=<value>` on every start, so the value
reached scrollback and any captured output, the same exposure the gateway log line had. The
earlier note above called that a developer's own terminal, which is not safe once output is
piped to a file or a CI log. No other file under `scripts/` and no `mise.toml` task prints a
token (`webhook-forward.sh` prints the path of its secret file, never the value).

Decided: the script prints that a token was created, that it is exported as
`AHTO_WRITE_TOKEN` to the gateway and the UI dev server, and that it is not shown. A token
already set in `$AHTO_WRITE_TOKEN` is used as it is and nothing is printed. A script cannot
export into the shell that started it, so a client in another shell gets the same value by
exporting its own token before running the script; the message says so.

Built: the echo is replaced by that message, inside the branch that generates the token.
Checked by running the token block with the variable unset: the 64 character value was not
in the output (`bash -n` and shellcheck clean).

Later (2026-12-09): the `go-exec-variable` calls in ahto's own code (issue 1389) are triaged in study 0063.

## Follow-up (2026-12-03): posture sweep: the grade rests on one non-applicable advisory (issue 572)

Asked: with the red-team backlog above fixed or deferred, is there an outstanding, genuine,
small security bug to fix? Sweep the live posture and classify every finding.

Found (gateway `security_get_posture` / `security_list_findings` at `adbaf74`, 39 findings):

- **Grade C is driven by exactly one finding**, a medium advisory on `go-libp2p-kad-dht`
  (GHSA-mqr9-hjr8-2m9w / CVE-2023-26248, CWE-352, CVSS 5.3, Kademlia content censorship).
  It is **not applicable**: the vector abuses DHT provider records, and ahto builds its DHT
  with `DisableProviders()` + `DisableValues()` and uses it for `FindPeer` only
  (`src/p2p/dht.go:40-75`). Upstream has **no fixed version** (`fixable: 0`), so it never
  clears on its own.
- The 2 low secret findings are by-design test fixtures (`src/bundle/publish_test.go`,
  `src/git/login_test.go`); they are low, so they do not drive the grade.
- Of the 36 "dangerous calls listed, not graded": 30 are inherent `exec.Command` use; the
  3 `go-math-rand-secret` are two bench fake-data generators and one secscan self-match; the
  md5, sha1 and `dangerouslySetInnerHTML` entries are, respectively, secscan's **own rule
  regex literals** (`src/secscan/secscan.go:290/292/298`) and a purpose-built sanitizing
  markdown renderer (`ui/app/src/markdown-render.ts`, a tag/entity allowlist mirroring
  GitHub's html-pipeline). None is a genuine bug.

Decided: there is **no small golden fix outstanding**, the posture is honestly good. The one
real improvement is a **VEX-style "not affected / accepted" record** so the grader
(`src/query/analysis.go:157-210`, which already excludes `KindDangerous`) can exclude a
justified, evidence-backed finding from the worst-severity roll-up and move ahto C -> A
truthfully. That is a feature and goes through `prd-intake`, so it was filed as
**issue 572** rather than built blind. It was then built: #581 "feat(security): justified VEX
records leave a finding out of the grade" merged on 2026-12-03 and closed issue 572 the same
day. Before #581, no VEX/accept/waiver/suppress mechanism existed (confirmed by reading the
grader and the finding model).

Also noted for a separate precision pass (not filed as its own issue): the secscan `raw:true`
rules match their own quoted import strings, giving 3 permanent self-inflicted false positives
on ahto's own repo; anchoring those rules to an import context would clear them.

Built: nothing in code: the honest output of this sweep is issue 572 and this record. A
standing 5-minute idle monitor now re-runs the sweep to catch new findings.

### Sweep catch (2026-12-03, after #545/#570 merged)

The idle sweep caught three new findings from the merged code and triaged them benign:
`src/objstore/objstoretest/fake.go:9` (md5, LOW, S3 ETags are MD5 by spec, `//nolint:gosec`);
`cli/bench.go:164` (`go-exec-variable`, MEDIUM dangerous call, runs the configured claude
binary, `//nolint:gosec`, correctly *listed, not graded*); and
`src/objstore/objstoretest/fake.go:32` (`generic-secret`, **MEDIUM**,
`Secret = "s3cr3t-<redacted>…"`, a deliberate fixture; the package doc says
"No real credential is ever involved"). The last is a false positive `placeholderMark`
does not catch, and the canonical VEX case: recorded as a concrete example on issue 572.
No code change: the fixture and the nolint'd calls are correct as written.

### Fix (2026-12-06): the fixture declares itself a fake

Revisited for the smallest concrete fix. VEX (`.ahto/security.vex.yaml`, `src/query/vex.go`)
is already the central, reviewed, versioned allowlist, but `VEXFile.Apply` matches only
`KindDependency`/`KindCommit` advisories ("a code finding has no advisory id and is never
matched"), so it cannot reach this `KindSecret` hit. The `fake.go:32` fixture was un-graded
anyway (`objstoretest` → `Aside=tests`), so nothing was broken — but it still showed in the
listing because `placeholderMark` saw no stand-in marker in `s3cr3t-do-not-print-0123456789`
(verified: `placeholderMark` returns `""` for it). The scanner's own convention is that a
stand-in value carries a marker; the package doc already says no real credential is involved,
so the fixture should say so too. Changed the constant to
`Secret = "s3cr3t-do-not-print-fake-0123456789"` — `placeholderMark` now returns `"fake"` and
`dismissal` drops the hit before the entropy check. Zero behavioural risk: `Secret` is the
symmetric SigV4 key both the fake S3 and its callers use through the `objstoretest.Secret`
constant (callers `src/bundle/publish_test.go`, `src/objstore/multipart_test.go`), never the
literal. Proven: re-scan of `fake.go` drops to one hit (the md5 dangerous call, still correctly
listed-not-graded); `go test ./src/objstore/... ./src/bundle/` green; `mise run lint` 0 issues.
The earlier-sweep `atlas/studies/...:483` generic-secret was stale: the study's rendered
`s3cr3t-<redacted>…` is already dismissed by `placeholderMark` (the `…` marker).

## Follow-up (2026-12-09): go-exec-variable triage, src/git (issue 1389, part B)

Asked: for each `go-exec-variable` call, where the variable comes from and whether a remote caller can
influence it; fix what it can. A remote caller here is anyone who can add a repository by URL or name a
ref to a gateway. Read at d3f74c91, git 2.56.1.

| Call | The variable comes from | A remote caller can influence it? | Result |
| --- | --- | --- | --- |
| `src/git/runner.go:119` `Runner.Command` (every git call) | the binary: `lake.git.binary`; the arguments: callers. Revisions are typed `OID` (`ParseOID`: 40 or 64 hex). The URL and refspecs come after `--` (`mirror.go` Fetch, `lsremote.go` LsRemote). The URL is `NormalizeURL`'s: scheme allowlist, `GIT_ALLOW_PROTOCOL` and `protocol.allow=never` (`env.go`) | The URL and the ref patterns, yes; the binary no: `settings.runsProgram` withholds `lake.git.binary` from a write while the gateway takes remote callers | No option can be injected: after `--` git reads a URL and refspecs, not options. `ssh://-oProxyCommand=x/y` was taken by `NormalizeURL` and git 2.56.1 refuses it ("strange hostname blocked"); `NormalizeURL` now refuses a host that starts with a dash too, so ahto does not rely on git's check |
| `src/git/login.go:226` (`config --get-urlmatch credential.helper base`) | binary: settings; `base` is `scheme://host/path` of the target, scheme from the allowlist | host and path, yes | An argument after fixed words, starts with `http`; no shell |
| `src/git/login.go:237` `git credential fill` | binary: settings; stdin: `protocol`, `host`, `path`, `username` of the target | yes, and this one was a real problem: the user name of the URL is percent-decoded, so `%0A` added a line (`host=github.com`) and the helper answered for that host; ahto then sent that login to the URL's host (issue 1393, repro in it) | Fixed: `NormalizeURL` refuses a control character in the user name or password, `fromHelper` refuses an address with one; test `TestHelperInputHoldsNoInjectedLine` failed before and passes now |
| `src/git/login.go:286` (`config --get-urlmatch`, in the save of a login) | as 226, the host only | host, yes | An argument starting `http`; no shell |
| `src/git/login.go:298` `git credential approve` | stdin: host and path of the target, user name and token of the person who signs in | host and path, yes, but they are kept by `NormalizeURL` as escaped text; the user name is the settings' `username` | No newline can come from the URL (the same refusal as above) |
| `src/git/login.go:337` `fromCLI` (`gh auth token --hostname H`, `glab config get token --host H`) | the program: `LookPath` of a fixed name; H: the target's host | host, yes | H is the value of a flag, never a program or a shell word; a host cannot start with a dash now |
| `src/git/gittest/gittest.go:49` | arguments from the test that calls it | no: a test helper | none |

2026-12-09 (#1402, refs #1393): the review of #1397 found the credential input built in three places and checked in one (only inside the user-name branch of `fromHelper`). Now `credentialInput` (src/git/login.go) writes the input for both `fill` and `approve` and refuses a control character in the protocol, host, path, user name and token; `fromHelper`, `StoreLogin` and the `ahto login` target (bare host or URL, now through `NormalizeURL`) all use it. Tests: `TestCredentialInputRefusesControlInEveryField`, `TestCredentialCallersRefuseControlInEveryField`, `TestLoginTarget`.

Built: `src/git/url.go` (`hasControl`, dash host), `src/git/login.go` (`fromHelper`), tests in
`src/git/url_test.go` and `src/git/login_test.go`. Nothing is suppressed.

## Follow-up (2026-12-04): the write token over `/ws`

Asked: does a write over `/ws` reach the write gate with no Caller, and can the app write over `/ws` at all?

Found, in code and by a test on the code as it stood:

- `/ws` runs behind the same guard as every other route, so each call already carried the upgrade request's Caller, with an empty `WriteToken`. A write over `/ws` with the gate live was refused (permission denied), not let through. The test `no auth frame` passed on the old code.
- The cost was the other way round: a browser cannot set `Ahto-Write` on an upgrade, so the app served by the gateway could not write over `/ws` when the gate was live. Only the dev server worked, because its proxy adds the header to upgrades.
- The handler itself did not guarantee a Caller: reached without the guard, a write ran with a nil Caller, which `allowWrite` lets through. Test `TestWebSocketHandlerWithoutGuard` failed on the old code (`frame = {"type":"data",...echo: x}`, want permission_denied).
- Origin, before: the guard (`http.go`, `guard`) accepted a request whose socket, Host and Origin are loopback (`LoopbackOrigin`), any port, and `/ws` and `/mqtt` accepted with `InsecureSkipVerify` because that check was already done. The gateway sends no CORS headers, so over HTTP a page on another loopback port cannot read an answer, but over a WebSocket (which has no CORS) it could open `/ws` or `/mqtt` and read every read rpc. The write token kept it from writing only. With `allow_remote` the check is off by design.

Decided and built: `/ws` keeps one Caller per connection (`upgradeCaller`, or an empty Caller when there is none). The first frame may be `{"type":"auth","token":...}`; a correct token (same constant-time comparison as `allowWrite`, now `writeTokenOK`, with one shared `errWriteToken`) is attached to the connection's Caller, a wrong one gets the same refusal as HTTP, and a later auth frame is refused. A client may still set the header on the upgrade. The page the gateway serves keeps its injected token as `window.ahtoWriteToken` and `StreamSocket` sends it as the auth frame on open; the dev server needs none.

Origin, now enforced: a WebSocket upgrade (`Upgrade: websocket`, so `/ws` and `/mqtt`) is taken by the guard only with no Origin (a program) or an Origin whose host and port equal the request's Host (`OwnOrigin`, next to `LoopbackOrigin`); an Origin on another loopback port or name gets 403, like any other site. Clients: the built UI is served by the gateway, so its origin is the gateway's; the dev server (`vite.config.ts`) now sends the gateway's origin on a proxied call that came from its own page and leaves any other Origin as it came, so the gateway refuses it; SDKs, the generated snippets and other programs send no Origin. Tests: `TestWebSocketOrigin` (fails before on the other-port cases for both surfaces).

Follow-up, not built here: a monitor that probes a loopback gateway for a write without the token.

## Follow-up (2026-12-09): go-exec-variable triage, src/bench/history (issue 1389, part B)

Read at d3f74c91. `src/bench/history` is imported by `cli/bench.go` only; no gateway surface starts it, so a
remote caller reaches it through one input: a tasks file the person gives to `ahto bench`
(`--tasks`, or the embedded sets), and a patch an agent in a peer sandbox sends back (`FixDispatch`).

| Call | The variable comes from | A remote caller can influence it? | Result |
| --- | --- | --- | --- |
| `claudecode.go:147` `path auth status` | the claude binary the person configured | no | none |
| `fix.go:39` `git clone ... b.clones[t.RepoID] dir` | a path the bench made from the task's `repo_id` | the task file only | `repo_id` is now refused when it holds a slash, or is `.`, `..` or starts with a dash |
| `fix.go:51` `git -C mirror show t.Fix:p` | `t.Fix` and each `t.Tests` path, from the task | the task file only: a `fix` starting with a dash was an option | `LoadTasks` now takes a fix task only with full object ids for `commit` and `fix` and test paths inside the repository (`fs.ValidPath`); also stops `fix.go:55` writing a test file outside its folder with `../` |
| `fix.go:65` `bash -c t.TestCmd` | `test_cmd` of the task | the task file only | By design: a tasks file names a command to run, like a Makefile; not changed |
| `fixdispatch.go:102` `gitDir` (`git -C dir args`) | arguments the bench builds from OIDs and fixed words | the agent's patch is data given to git, not an argument | none |
| `fixdispatch.go:155` `CutLake` `init`, `push` | `ft.Source` and `ft.Base` from the task | the task file only | none further (`commit` is an object id for a fix task now) |
| `fixdispatch.go:265` `git clone d.Clone dir` | paths the bench made | no | none |
| `historytest/historytest.go:45` | the test's arguments | no: a test helper | none |
| `run.go:780`, `run.go:788` `git` | arguments the bench builds (mirror paths, OIDs, fixed words) | task file only | none |
| `truth.go:41` `git` on the lake mirror | as above, `RepoID` in the mirror path | task file only | covered by the `repo_id` check |

Built: `Task.validate` in `src/bench/history/task.go`, test `TestLoadTasksRefusesValuesThatEscape`. Nothing is
suppressed.

## Scorecard code-scanning triage (2026-12-06)

What was asked: go through the 14 open OpenSSF Scorecard alerts on the repository's
code-scanning page, close the ones a code change can close, and record the rest with the
reason. Checked on 2026-12-06 against main.

Fixed in this change (the alerts should close on the next Scorecard run):
- #14 `atlas/studies/0030-probe-spike/run.sh` and #15 `run2.sh`: `go install delve@latest`
  now pins `dlv@v1.27.2`, the latest tag on the Go proxy on 2026-12-06.
- #5 `atlas/spikes/0006-code-city/run.sh`: `npm i` is now `npm ci`, with a
  `web/package-lock.json` generated from the exact versions already in `web/package.json`.
- #19 `deploy/docker/Dockerfile`: `npm install --global pnpm@12.9.1` is now
  `corepack enable && corepack prepare pnpm@12.9.1 --activate`, the same exact version
  (mise.toml's). The web stage was built on the build host and reports pnpm 12.9.1; the
  frozen-lockfile install and `pnpm build` ran to the end.
- #20 `scripts/deploy-check.sh`: the `ubuntu:24.04` of the role-check container is pinned
  by digest (`sha256:168a88cc...`, the index digest of the tag on 2026-12-06). The apt
  installs inside that throwaway container stay as they are: the distro's own repository,
  and `ansible-core` is already pinned.

Stays, with the reason:
- #22 `deploy/docker/Dockerfile.query-service` `FROM ${AHTO_IMAGE}`: the default
  `ghcr.io/inorbithr/ahto:latest` is an ARG that the build overrides with the image of the
  same release. That image changes with every release, so a digest in the file would be
  stale at once; the image is built from this repository.
- #4 (`ci-image.yml`, `packages: write`), #16 (`ci.yml`, `actions: write`),
  #18 (`release.yml`, `contents`, `id-token`, `attestations: write`) Token-Permissions: each is
  a job-level write the job needs (push the CI image, delete caches, publish and attest a
  release). The top level of each workflow is read-only or empty. Scorecard counts any write.
- #2 Branch-Protection, #7 Code-Review (one maintainer), #8 Maintained (the repository is
  under 90 days old; the signal clears with age), #9 CII-Best-Practices (badge): structural,
  no code change.
- #13 Vulnerabilities: `GO-2024-3218`, the kad-dht advisory that does not apply (ahto
  disables providers and values and uses `FindPeer` only); covered by the VEX work in
  issue #572.

No alert was dismissed; the ones above that stay remain visible on the page.

### Dismissal (2026-12-07, owner-approved)

The owner gave the explicit go to dismiss the file-level alerts if safe. The five file-level
Token-Permissions and Pinned-Dependencies alerts are by-design and already-mitigated (verdict
and evidence above and re-verified against `origin/main`: each workflow's `permissions:` is
job-scoped least privilege; `Dockerfile.query-service`'s `AHTO_IMAGE` is an overridable ARG
that deploy pins by digest; `deploy-check.sh`'s `apt-get` runs in a throwaway `ahto-role-check`
container whose base is digest-pinned). They were dismissed on the code-scanning page as
`won't fix`, each with a one-line evidence comment pointing here: #4 (`ci-image.yml`),
#16 (`ci.yml` prune-cache), #18 (`release.yml` publish), #20 (`deploy-check.sh`),
#22 (`Dockerfile.query-service`). The five structural, no-file alerts stay open by design:
#2 Branch-Protection (gated — branch protection stays off until the owner says), #7 Code-Review,
#8 Maintained (clears with repo age), #9 CII-Best-Practices (badge), #13 Vulnerabilities (the
non-applicable kad-dht advisory, covered by VEX / issue #572). The standing posture is unchanged
— alerts stay visible and none is dismissed without the owner's explicit approval; this records
the one approved exception so a sweep does not re-flag or re-ask.

## Follow-up (2026-12-09): a provider echoed the configured key in its error (issue #1321)

Found while proving #1311 (the end-to-end agent test, 2026-12-09): a provider whose 401 body
echoes the API key was relayed unchanged in the ask error (`acme: 401 Unauthorized: bad key
sk-...`). The chat agent put the provider's text straight into the error, the events and
the run record. The rule of ADR 0022 (secrets never in an answer) held for what ahto wrote,
not for what a provider or tool wrote back.

Fixed in PR #1325. Every event of an agent passes through `redact.Values` (the existing
`src/internal/redact` package) before it leaves the agent package. Covered:
- Event text, the error and done events, tool input and output, and streamed deltas (the
  end of a stream is held back by the longest form of any secret, so a key split across two
  deltas is still caught).
- The values: `api_key`, MCP header and env values, and the CLI agents' proxy token of the
  run. Config has no other secret field today; a new one must be added to `agentSecrets`.
- The forms: as is, JSON-escaped, URL-encoded, and the bare credential after a Bearer,
  Basic or Token prefix. Longest secret first. Values under 8 bytes are left alone: they
  would mangle ordinary text.

Not covered:
- (Closed by #1327, 2026-12-09: `sandboxRun.scrub` now masks the run's secrets through
  `redact.Values`; see "Sandboxed runs" below.)
- A key echoed base64-encoded, or only in part, is not caught.
- The peer dispatch path has no local key, so it masks nothing of its own.

The `.gitleaksignore` line for this PR names commit 08e76a09, which exists only on the
branch of PR #1325 (a fake test value in its history); a squash merge drops that commit, so
the line is then dead and can be removed.

## Sandboxed runs fold onto the same rule (issue #1327, 2026-12-09)

`sandboxRun.scrub` had its own ReplaceAll for the run's MCP session and MCP route token and
the model credential, then `secscan.Redact`. It now is `secscan.Redact(redact.Values(text,
secrets))`, with the secrets the model credential, the route's per-run token, the MCP route
token and the run's ahto session. So the sandbox masks the JSON-escaped and URL-encoded
forms of them too, which the plain ReplaceAll missed (test `TestSandboxScrubRunSecrets`).
The diff copied out of the guest masks the model credential through the same call.

Length check against `redact.MinSecret` (8 bytes): the route tokens are 43 characters
(32 random bytes, base64url) and the ahto session is 64 hex characters, all above 8. The
model credential is a real API key or OAuth token, also longer. The one value that comes
from outside is the session a `RunCredential` function returns; one under 8 bytes cannot
be masked without mangling text, so `run` now refuses it (fail closed, the credential is
revoked by the run's own defer) instead of running unmasked.

## Run-credential sweep race (issue #1323, 2026-12-09)

`TestRunCredentialSweep` failed with `-race` in about 1 run in 20 in the first measurement and about 1 in 30 in the second (two diagnostic runs, 2026-12-09). Instrumenting it showed the
live run's session was valid after it was made and after the orphan was admitted, and dead
after the next run's sweep. Cause: the lock of a live run credential is an `os.File` held
only by the run's revoke closure. A caller that drops the closure (the test does) leaves
the file unreferenced; the garbage collector closes it (finalizer), which releases the
flock, and the next sweep sees a free lock and revokes a live run. Fixed in `newRunKey`:
the key is kept in a package map until `release`, so the lock cannot be collected. In the
gateway the closure is held by the run's `defer`, so this was latent there. The test now forces `runtime.GC()` twice between the orphan's admit and the next sweep, so it fails every time (3 of 3) when `liveRunKeys.Store` is removed; with the fix it passes `-race -count=5` and the earlier `-count=100` run. The diff copied out of the guest is masked with every run secret (credential, route token, MCP token, session) before its hash is made; `TestSandboxedDiffMasksRunSecrets` and `TestSandboxedShortSessionFailsClosed` cover both.

### Note (2026-12-09): MCP secrets go through `redact.ValuesAny`, and `Values` keeps its floor (PR #1361)

- MCP header and env values (`TestMCPServer`, its error text and the tool names) are masked through `redact.ValuesAny`, which has no length floor. They are credentials an operator wrote, and they were masked at any length before.
- `redact.Values` keeps `MinSecret` = 8, so a short configured value such as "true" or "1" does not mangle ordinary provider text. The sandbox scrub of #1357 relies on that.
- Both share one mask loop. There is no second masker in `src/agent`.
- The mask string for MCP changed from `***` to `secscan.Mask` (`[secret]`). Anything matching on the old string is affected.

## Update 2026-12-09: the gateway rule for writes on an open gateway (issue #1380, ADR 0071)

The audit of #1380 (2026-12-09) found 22 of 55 non-read-only rpcs open with sign-in off and `protocol.allow_remote` on: `resolveWriteToken` gives no token, so `allowWrite` passed every write. Decision: option B, owner approval apr_01M9DRN21Z0NEMJ9BNBGNB1EV4, 2026-12-09 16:02 UTC. `allowWrite` now refuses a write from a caller that is not on this machine when `allow_remote` is on and the listen address is not loopback, with sign-in off and no write token. A write token, sign-in, a loopback bind, a read and the self-call are unchanged. `protocol.trusted_proxies` (off by default) lists socket addresses that count as this machine, for a same-host proxy or container port publish; no header is trusted. Built: src/protocol/invoke.go, config.go, http.go; tests in cli/remote_write_test.go (each audit class over REST, gRPC and MCP; forged `Ahto-Loopback`, `X-Forwarded-For`, `Forwarded` and `Host` still refused) and src/protocol/remotewrite_test.go. No existing test needed a change: the tests that set `AllowRemote` either bind loopback or do not write. Docs: docs/gateway.md.

## Follow-up (2026-12-09): the UI blamed a folder for the remote write refusal (issue #1383)

- What the UI showed: after the remote write gate (#1382), adding a Git URL from another machine with sign-in off and no write token is refused with `permission_denied`. The Repositories add form and a repository's sync showed "This server accepts other machines, so it adds from Git URLs only: a folder would be read on the server's disk." The gateway's own message, which names the fix (sign in, use the write token, or call from this machine), was dropped.
- Why: `syncRefusal` in `ui/app/src/sync.ts` returned that fixed text for any `permission_denied` or 403, written when the only such refusal was a folder add.
- Fix: `syncRefusal(e, folder)` keeps the folder text only when the input was a folder, and shows the server's line (`serverText`) otherwise. Tests in `ui/app/test/sync.test.ts`. Not checked against a live gateway behind a real peer. Chunk 118 of PRD 0002.

## Follow-up (2026-12-09): scanner precision, ahto's own page graded C on one false positive (issue 1389, part A)

Asked: ahto's security page for github.com/inorbithr/ahto (demo, d3f74c91, 2026-12-09) shows grade C with
59 findings; the grade comes from one counted finding, and it is a false positive. Make `src/secscan` more
precise with the smallest changes, and show what each change removes.

Found (the demo's findings at d3f74c91, and a scan of this checkout before and after, same files):

- `generic-secret` fired on `atlas/rfc/0014-enterprise-identity-and-membership-log-v2.md:4023`: prose, the
  word token, a colon, and a backticked Go name (`protocol.Settings.WriteToken`). The value passes the
  entropy floor (3.5) and `mixed`, so nothing dismissed it.
- The `raw` rules (md5, sha1, math/rand) matched `"crypto/md5"` anywhere a string starts: the rule table's
  own `keyword:` field and regexp source (`secscan.go:291, 293, 299`).
- `go-math-rand-secret` asked only that the file import math/rand and hold a word like token anywhere; the
  import line then fired (`make.go:11`, `report.go:11`, `filelock/lock.go:10`).
- `go-weak-hash-md5` fired on `src/objstore/multipart.go:6` and `objstoretest/fake.go:10`, which carry
  `//nolint:gosec // ...` with a reason (S3 ETags are MD5 by spec).

Decided and built (`src/secscan/secscan.go`, `src/query/codescan.go`):

1. A value in backticks that is a dotted code name (`^[A-Za-z_]+(\.[A-Za-z_]+)+$`) in a Markdown file is not
   a secret (`dismissal`, so Candidates shows the reason). Narrow on purpose: only Markdown, only backticks,
   only letters and dots, so a JWT or a made token in prose, a code block or a code file is still caught.
2. The md5 and sha1 rules match an import spec on a line of its own (`importSpec`), so the rule table, a
   message or a comment no longer match.
3. `go-math-rand-secret` needs a call of `rand.X(` with a secret-like name (token, secret, password, passwd,
   nonce, salt, session, apikey) on the same line, in a file that imports math/rand. A jitter, a shuffle or a
   seeded pick is not a secret. Not decided: a flow over several lines (`rand.Read(b)` then `token := hex(b)`)
   is not seen; it was kept out to stay small.
4. A reasoned suppression is honoured as set aside, not hidden: a Go hit whose line carries
   `//nolint:gosec` followed by `//` or `--` and a reason gets `Hit.Suppressed`, and the finding is listed
   with `aside: "suppressed_in_code"` (`query.AsideSuppressedInCode`), so it is out of the counts and listed on request
   like a finding in tests. A bare `//nolint:gosec` gives no reason and does not count. The comment is the
   repository author's claim: for an untrusted repository it can hide a call from the counts, which is why
   it is set aside with the line to read, never dropped, and why no rule other than the Go ones honours it.

Measured (scan of this checkout, non-test files, base d3f74c91 against the change):

- generic-secret 1 -> 0 (the RFC line); math/rand 4 -> 0 (the three import lines and the self-hit
  `secscan.go:299`); the md5 and sha1 self-hits `secscan.go:291, 293` gone; md5 on `multipart.go:6` and
  `fake.go:10` still listed, now set aside; `go-exec-variable` 48 calls, 44 of them carry a reasoned
  nolint and are now set aside.
- True positives stay: on Go's standard library (`$GOROOT/src`, a part of golang/go) generic-secret
  stays 26 (non-test), math/rand 12 -> 0 in non-test files (all imports; none made a secret) and the 5
  test hits remain (`crypto/tls/handshake_messages_test.go`, `rand.Read` into session ids and nonces),
  md5 8 -> 5, sha1 9 -> 6 (the gone ones are strings that are not imports).
- A hit is a hit in the tests: `TestImportRulesNeedAnImport`, `TestMathRandNeedsASecret`,
  `TestReasonedNolint`, `TestMarkdownProseIsNotASecret` (the exact RFC line, and a real token in a
  Markdown code block, in prose and in a Go file).

Added the same day, for code a person has read and judged (the UI session proved `ui/app/src/markdown.tsx:185`
`dangerouslySetInnerHTML` safe, study 0062, PR 1391): the comment `ahto-scan: reviewed <reason>` (the reason
names the evidence, such as `(atlas/studies/0062-...)`), in a comment on the line or on a comment-only line
directly above, in any language the scanner reads (`//`, `#`, `/* */`, and `{/* */}` in JSX). It sets `Hit.Reviewed`
(two states, decided 2026-12-09: a reasoned linter comment is `suppressed_in_code`, only this note is
`reviewed`, `query.AsideReviewed`, added after a per-call triage; neither is graded, both stay listed, and a
line with both is `reviewed`). `Hit.Reason` keeps the text. The 44 exec calls with reasoned nolint comments
show as `suppressed_in_code` until their package's triage adds the note.
It needs a reason after "reviewed"; the same words in a string, or in a trailing comment of another line above,
do not count (`TestReviewedNote`, with the shape of markdown.tsx:185). The reason text is the finding's
`aside_reason` (security.proto field 25, `query.Finding.AsideReason`, set from `Hit.Reason`), so the API answer
carries it (`TestAsideReason`).

## Red team (2027-01-01): one file of a repository, or one reader, could use up the gateway's memory (GHSA-g66f-97w6-j6r9, GHSA-wgx2-wf67-m58q)

Diagram: art-fdfd61cd0aae06bbe102 (artifacts/diagrams/limits-for-one-file-of-a-repository.json, of RFC 0004)

**What was believed.** Since the limit on parser work (study 0148) and the walk after it (the section of 2026-12-23),
one file costs about what its size allows. Reads have limits for the items they return, so one caller cannot take
much either.

**Method.** Reading of the way from a file to its rows, and from a call to its answer, by the red team,
the blue team and the Engineer. Then runs of 0.2.20 and of each candidate in throwaway processes and containers with the memory
of our default container. Two attackers were assumed: somebody who can push to a branch or a tag of a repository that
a gateway reads, or whose change is merged there; and somebody who can read from a gateway, which in public mode is
everybody who reaches it. No shared gateway was used.

**Result.** Both beliefs were wrong.

- **A file could end the whole gateway (High, `AV:N/AC:L/AT:P/PR:N/UI:N/VC:N/VI:N/VA:H/SC:N/SI:N/SA:N`, 8.2).** The
  limit counted the parser's work. It did not count how deep a source may be nested, what the parser holds in memory,
  or the rows made of one file; and a file that ran into it was not always given up cleanly. The readers of lock and
  project files had no limit for size, for keys or for nesting. A gateway that had such a file at the head of a
  branch ended again after each start, because it reads the heads by itself. 0.2.20 was run with three such files, a
  JavaScript file, a Rust file and a `pyproject.toml`, and did so with each.
- **One reader could take the memory too (High, `AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:H/SC:N/SI:N/SA:N`, 8.7).**
  Several reads held a file, its lines, its syntax tree or its history whole, each caller for itself, with no bound on
  how many at once. A stream collected into one answer was limited by its items and not by its bytes.

Nothing could be read or changed in either way. The notices name the versions from which each part holds.

**Where we were wrong on the way.** Three corrections are worth more than the findings.

- The first limit we asked for on nesting, 50,000 levels, would have refused a Swift test of our own that is right. It
  became 130,000: three times the deepest file we found in large public repositories, and with room on the stack.
- We first wanted to leave the size of lock files for a later release. Runs of the reader showed that a file within
  every other limit still took gigabytes, so it went into this one.
- A limit for one file says nothing of several at once. The repair held for each file alone and not for six workers
  together, so files over 64 KB now take turns by the memory the machine has.

**What was built (#2179, `662ae086`, first released in 0.2.21).** RFC 0004, addition of 2026-12-30, has every limit
with its reason; `docs/security.md` and `docs/parsing.md` have those a user meets. In short:

- One clock, one count of rows and text, and one bound on the parser's memory for a source file in every language.
- The size of a lock or project file is asked from git before its content is read, and its keys and values are
  counted before it is decoded.
- Large files, syntax trees, blame, history and searches without an index take turns. Who gets no turn is told to try
  again, and holds nothing meanwhile.
- The answers of one request share one bound in bytes.
- A file over a limit is listed with the reason, and the rest of the repository is read.

Of 171,487 real files in 13 languages all give the same rows as before; the slowest took 0.6 s. Tests, among others:
`TestParseNestedDeep`, `TestDeepStackEnds`, `TestParseHeld`, `TestKeyLimits`, `TestLargeManifests`,
`TestLargeFilesTakeTurns`, `TestHistoryReadsAreBounded`, `TestRequestAnswersTogether` and `TestGraphQLAnswerSize`.

**Checked after the release.** Every archive and installer of 0.2.21 against its sums and its attestation, and the two
public notices against the texts we had read. Not read: the inside of the Windows installer.

**What stays.** The limits lower the memory that files and calls take. They do not promise that every push, or any
number of calls, fits into a gateway with 4 GB or less: keep public mode off there, and read only repositories whose
writers you trust.

**Lesson.** Ask of each step what it holds, not only how long it takes, and ask it again for as many at once as the
program allows. And when the thing that fails is read again by itself after a start, a crash is not one crash.

## Red team (2026-12-30): a page that could be framed, a search that took the engine's memory, and a short text that held a long line

Diagram: art-ca346304e811ad3a9910 (artifacts/diagrams/page-frame-headers.json)

Three faults, all repaired in 0.2.20. All three were in 0.2.19. Since when the first was there stands below; for the
other two the first version was not looked for.

### The web page could be shown inside another page (Medium)

**What was believed.** Another origin cannot read ahto's page, and a write needs the gateway's own origin and a secret
that only that page has. So a page of another origin could do nothing.

**Result.** The gateway did not say who may show its page in a frame. A page that did could not read ahto, but it could
lay ahto invisibly over something harmless, and a click of the person then pressed a button of ahto. The write came from
ahto's own page, so every check let it through. There are two cases:

- **Sign-in off, and no remote callers: the usual start on one's own computer (CVSS 4.0: 5.9).** The gateway puts the
  write token into the page it serves, and no cookie is needed. So the outer page could be one of any website, as far as
  the browser lets that website load an address of this computer.
- **Sign-in on (CVSS 4.0: 4.1).** The session cookie is `SameSite=Strict`, so a page of another site did not get a
  signed-in ahto. A page on another port of the same host did, because it is the same site for the browser.

By the code, versions 0.1.2 to 0.2.19 have the first case (until 0.1.3 a write from this computer needed no token at
all), and every version with sign-in up to 0.2.19 the second.

**Method.** The first case was shown with the released programs in a lab, sign-in off, with Chrome 159 on macOS and an
outer page of another site. With 0.2.19 one click changed what Claude Code may do when ahto starts it, from reading only
to editing the workspace, and it was saved. With 0.2.20 the frame stayed empty and nothing was sent. For the second case
one click was shown on a build that was not released, with a stand-in for the gateway.

**What browsers do, as of 30 December 2026.** They have begun to ask the person before a website may load an address of
this computer. It makes the first case harder and does not replace the update.

- Chrome does since version 142, for frames too
  ([Chrome's blog](https://developer.chrome.com/blog/local-network-access), note of 29 September 2025). In our lab we
  told Chrome 159 to treat the outer page as one from the internet. It refused the frame to a page without https, and to
  one with https as long as the person had not allowed it. Once it was allowed, the click worked. A page that Chrome was
  told to treat as one from the local network got the frame without a question. No real website was used.
- Firefox does for everybody since version 153
  ([release notes](https://www.firefox.com/en-US/firefox/153.0/releasenotes/), 21 July 2026). We did not try it, and the
  notes do not name frames.
- For Safari we found no such question and did not try it.

**What was built (#2125, merged as `08655558a`).** Each answer that carries the page has
`Content-Security-Policy: frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN`. The web server in our Ansible role
sets both too, because there it serves the page itself. `TestWebApp` checks ahto's answers and
`deploy/ansible/tests/render-caddy.yml` checks a real Caddy.

**For you.** After the update, look once at the settings of a gateway that ran without sign-in, above all at what the
agents may do. If a web server of your own serves ahto's page as files, set the two headers there.

### A search without its index could take the memory of the query engine (Medium)

**What was believed.** The engine has a memory limit, so one question cannot harm the others.

**Result.** The limit is one for the whole engine, not for each question. In a very large repository, the first search
and the building of its index could need most of it. Searches in two very large repositories failed after some seconds,
on a gateway with 3 GB for the engine, and the answer carried the engine's own error text. Other questions share that
limit, so they could lack memory too; that was not shown. On a public gateway any visitor can search. It was found by
those who build ahto; the red team measured it. In our lab nothing failed while the engine had much room on disk; with
little room, searches and index builds failed. No data was lost or shown to anybody who may not see it.

A second fault was found beside it. When one repository of several could not be read, the answer did not say so, and it
was kept as if it were whole.

**What was built (#2154, merged as `943feb89e`, and #2174, merged as `fc44ee47d`).**
- The index build counts first and stops when the symbols cannot fit. Else it reads them in slices.
- A search without its index waits for its turn, as the other questions do, and reads long texts only for the rows it shows.
- A search that lacks memory says so in plain words.
- An answer names each repository that could not be read, and is not kept.

In the lab, with little room on disk and the first repair in, up to 8 of 9 searches without an index still failed in one
run without turns; with turns none of 136 did. Tests: `TestSearchIndexInSlices`, `TestLackOfMemory`,
`TestSearchWithoutAnIndexTakesATurn` and `TestSearchNamesARepositoryItCouldNotRead`.

**What stays.** A turn is given back after two seconds, so that a slow question does not stop the others. A gateway with
little memory and very large repositories can still be slow, or tell a search to come again.

### A short reason kept its whole line in memory (Low)

**Result.** The security scan keeps the reason that a comment gives for a reviewed line, at most 200 characters. In Go a
piece of a text holds the whole text in memory, so a short reason on a very long line held that line. The size the scan
counted did not show it: 40 made-up files held 36 MB while it said 11 KB. It takes a hostile repository that somebody
adds to the gateway, and it costs memory only.

**What was built (#2164, merged as `b12a7291f`).** The reason is a copy. The same measurement shows nothing above the
noise now.

### Checked, and not checked

The red team ran its attacks on the heads of the repairs and compared each merged change with them. In the released
0.2.20 the two headers were seen on the demo's answers. The red team did not try the searches or a click on a gateway in
use; ADR 0045 has the numbers of searches that others ran after the release.

**Lessons.** Say in each answer that carries a page who may frame it: a secret inside the page protects it from being
read, not from being clicked. One memory limit for all questions does not share the memory out between them; what may
wait has to wait for a turn. And measure what a program holds, not what it counts.

## Red team (2026-12-29): a web page's session was one cookie, and cookies are shared by all ports (GHSA-6x2v-6cv4-5wxv)

Diagram: art-424d95042e61ccb4ea0e (artifacts/diagrams/page-session-two-parts.json)

**Result.** A signed-in web page kept its whole session in the cookie `ahto_session`. Cookies are not separated by
port (RFC 6265, 8.5), so a browser also sent it to any other server on the same host name. `HttpOnly` and
`SameSite=Strict` do not change that. The gateway took the secret from any client and did not tie it to the page it was
made for, so whoever ran such a server could act as the signed-in person. Shortly after a sign-in they could also add a key of
their own to that person's account, or, as an admin, invite a person of their own; both outlive the sign-out and the update. Other sites never received the cookie, and a page
on another port could not write from inside the browser, since the gateway asks for its own origin.

Until then `HttpOnly`, `SameSite=Strict` and the check of the origin were believed to be enough.

Every version with sign-in up to 0.2.15 is affected. Rated Medium.

**What was built (#2117, merged as `09f865146`, first released in 0.2.16).** A page's session has a secret in two parts.
The cookie holds one and has the port in its name; the page gets the other once, keeps it in its own storage, which
browsers do keep apart by port, and sends it as a header or as a WebSocket subprotocol. The gateway asks for both,
however the first one arrives. A program's session is a secret of its own kind and is not taken from a page.

**After the update.** It removes no key and no person, so an admin of every gateway that had sign-in on looks once through its
people, open invites and keys, and revokes those nobody knows. The advisory has the calls, tried on the released 0.2.16.

**Checked.** In automated tests on macOS. Safari, Firefox and Linux were not checked by hand.

**Lesson.** A cookie belongs to a host, not to a server. On a computer where many programs listen, a session needs a part
that the browser keeps for one origin only.

## Red team (2026-12-23): never_share after a cleanup, in debug records and on an open stream

Diagram: art-2172cfb9fd24d8c6c3df (#2033); art-5b729962f39736adc1c6 (#2043)

**What was believed.** After 0.2.11 a repository on the `never_share` list leaves the node in no answer: every
record that names one is judged, and a removed repository stays on the list (RFC 0062).

**Method.** Code reading of the storage cleanup, the bundle install, the share list and the debug service, then
in-process tests. The Engineer's acceptance test with two gateways on one machine found the gaps in crashes,
traces and streams; the red team confirmed the first two in the code and did not run that test. The caller
assumed is an admin on a second node, whom the list also bars. Ratings are judged, without a CVSS vector.

**Result.** The list was right, but some data did not say which repository it belonged to.

- **After a cleanup.** `ahto storage gc` left the rows of a removed repository in two kinds of table, and free
  SQL was open again while they were there. Low.
- **After a bundle install.** Repositories that only the replaced lake held were not remembered, so a task or
  an artifact that named one was no longer withheld. Low, read in the code.
- **A local folder written another way.** A repository added by its `.git` path did not match an entry for the
  folder, and there was no warning. Low, read in the code.
- **Crashes and traces.** A crash with no frame in the lake's code, and a trace in a list, named no repository.
  Their text and the commit of the build went out. Medium.
- **An open stream.** The list was asked once, when a stream opened. An entry added later did not hold for a
  stream that was already open. Medium, shown on the artifact stream; the others used the same code.

All five are in v0.2.11. Review of the fix found three more points before it was merged, so they were in
no release: totals and page tokens must not count withheld records (Medium), a withheld id must answer like a
missing one (Low), and a trace list must not tell that a withheld span failed (Info).

**What was built.** #2033 (`c255000a`): the cleanup takes out every row of a removed repository, also those an
older cleanup left; a bundle install keeps the node's list of removed names; an entry and a folder match however
the git directory is written. #2043 (`29aa2508`): a debug record is judged by every commit its build sent, in the
query and again in the answer, and one whose repository cannot be told is withheld while the list has an entry.
A stream asks for the list on each message. Tests: `TestGCDropsDerivedRows`, `TestGCDropsRowsAnEarlierGCLeft`,
`TestBarredGitDirectory`, `TestBuiltFrom`, `TestFilteredCallerPages` and `TestNeverShareTwoNodes`.

The red team reviewed each head and checked each squash tree. First released in v0.2.12. A node that removed a
repository before needs one `ahto storage gc` after the update. Not proven live: two machines; the two-node test
runs over loopback, by hand and not in CI.

**Lesson.** A list of repositories can only judge data that names its repository. Where the name cannot be told,
withhold the record.

## Red team (2026-12-23): an MQTT answer went to everybody who listened

Diagram: art-9ab576e9bdf2676a40a8

**What was believed.** Every surface gives an answer to its caller only, and sign-in decides each call.

**Method.** Code reading of `src/protocol/mqtt.go`, then an in-process test with the real identity service and
two clients, one signed in and one not.

**Result.** The broker published each answer to a topic, and any client could subscribe to all topics. Opening
the connection asked for no session. The signed-out client's own call was refused, but it received the answer to
the signed-in client's call. Medium (judged, without a CVSS vector): it needs a gateway that others can reach with
MQTT on, and somebody who calls over MQTT. On a gateway that only listens on loopback, only programs on that
machine could listen. v0.2.11 has the gap.

**What was built.** #2038 (`a9e43c29`): an answer is written to the connection that asked. Each connection has an
id of its own, its session ends with it, and a last will is not sent (study 0149). `TestMQTTClientsApart` fails on
the code before. The red team's listener hears nothing on the fixed head, and the squash tree was checked. First
released in v0.2.12.

**Lesson.** A check on who may ask is not a check on who hears the answer. A surface built on a message bus needs
both.

## Red team (2026-12-23): a small source file could keep the parser busy

Diagram: art-599e5300fe50a610bf0a

**What was believed.** With the new limit on parser work (study 0148), the time for a file fits its size.

**Method.** In-process parses of generated files, at sizes that are safe for the machine. The attacker assumed is
the author of a repository that somebody crawls.

**Result.** The limit held for every input tried, but it covered the parser and not the walk of the tree after it.

- A valid Rust file of 4 MiB with very many small functions took about 30 seconds, because the walk looked through
  all items for each one. Medium.
- Modules nested very deep kept their whole path at each level, so memory grew with the square of the depth. The
  Engineer found this one and measured about 800 MB for a file of 128 kB; the red team confirmed the growth at
  smaller depths. Medium.

Both ratings are judged, without a CVSS vector. Both are in v0.2.11.

**What was built.** #2035 (`14ddada5`): the walk no longer looks for an item among all others; the same file takes
about one second, with all its symbols. #2045 (`8304de37`): a module path is kept up to 4,096 bytes, and all paths
of a file up to a limit that follows its size; 16,000 nested modules now keep 2.5 MiB. Tests:
`TestTablesOfManyItems`, `TestParseStoppedAnywhere` and `TestLongPaths`. First released in v0.2.12.

**Lesson.** A limit covers the step it is around. Measure the whole way from the file to the rows.

## Red team (2026-12-23): private lessons on a gateway without sign-in

Diagram: art-9902a0a5de8bd2f98fc5

**What was believed.** Only the holder of a role reads its lessons, and an admin who asks for them (RFC 0068).

**Method.** Review of the change before its merge, with in-process calls over every surface.

**Result.** No release had these gaps. With sign-in off, no admin check ran, so on a gateway with `allow_remote`
another machine could ask for the lessons without a token. Low. The gateway's call log in memory could also keep a
lesson's words, when the request was written in an unusual but valid way or an error quoted it. Very low.

**What was built.** #2041 (`a03e076e`): with sign-in off and `allow_remote` on, asking for private rows needs the
write token, by the rule writes follow (ADR 0071), in one place for all surfaces. The log keeps no
answer of a role call, and of an error only its code. The red team's calls over JSON-RPC, MCP, GraphQL, WebSocket, MQTT, gRPC and REST were
answered or refused as they should be. First released in v0.2.12.

**Lesson.** "Sign-in is off" does not mean "the caller is the owner". A private read needs the same proof as a write.

## Red team (2026-12-22): the never_share list held for lists, not for every record that names a repository

Diagram: art-777aaa4dae151eb7b3a1 (drawn with the fix in #1990); art-977ba7cae4ddba4f8a32 (#1998)

**What was believed.** RFC 0062 says that nothing about a repository on the `never_share` list leaves
the node: a remote call that names one is refused, and an answer about many repositories has the
listed ones taken out.

**Method.** Code reading of the request check and the answer filter (`src/identity/authorize.go`), then
in-process tests with the real task store and an invented repository. The attackers assumed are a
signed-out visitor of a public gateway, and a remote caller with the admin role, whom the list also
bars. No running node was attacked.

**Result.** The filter worked on rows of a list, but it decided by field names, one case at a time. Five
kinds of record were not covered:

- An answer that is one record. A visitor could read the run record of a function that ran on a listed
  repository: its status, times, repository id and error text. Medium (CVSS 4.0
  `AV:N/AC:L/AT:P/PR:N/UI:N/VC:L/VI:N/VA:N/SC:N/SI:N/SA:N`, vector set by hand).
- A record about several repositories. A task linked from an open one showed its title and state, and the
  history of a deleted task could still be read by its id. Medium, same vector.
- A request that names a task in a field the check did not read, such as the two ends of a link. A remote
  admin who knew the id of such a task could read its title. Low.
- An artifact of a listed project. Medium.
- A child task that names no repository itself, although the task above it belongs to a listed one. Low.
  The Engineer stated this one and the red team read it in the code; the proof is the fix's own tests.

All five were in v0.2.10. The first four were shown in process.

**What was built.** #1987 (`685accc2`) judges a single record like a row. #1990 (`7a436b13`) replaces the
separate cases with one list of naming fields, used for requests and for answers, and judges a record by
every repository it names. #1998 (`04e1d94f`) judges a task by its issue and by every task above it.
Two changes of the same kind came with the same work: #1993 (`4cd22668`) judges a file by the projects that
hold it, and #2014 (`3f9fda5f`) is about the names of removed repositories. `TestEveryNamingFieldIsJudged` fails when a new API field names a repository, a task or an
artifact and is not judged. The other tests are in `src/identity/neverrecord_test.go`, `rtlinks_test.go`
and `nevertree_test.go`.

The red team reviewed each head, broke the fixes on purpose to see the tests fail, and checked each squash
tree. First released in v0.2.11 (`6017f32e`), which the demo runs (one signed-out GET, 2026-12-23).
Not proven live: a second node and a signed-in person against a running node with a list.

**Lesson.** A filter that lists the cases it knows is open for the next one. Name the fields once, use them
in both directions, and let a test fail when a new field is not in the list.

## Red team (2026-12-22): three ways a peer's standing was read wrongly

Diagram: art-2fc3c3e7d1b1dcbee4ae (#1988); art-56d061d6185d73b3e7bf (#2009)

**What was believed.** An admin's approval of a waiting device checks the key in its request; a node whose
membership ended is disconnected at the next check; and a node removed from the membership log stays out.

**Method.** Code reading of `src/p2p`, then in-process tests with nodes on loopback made by the test
itself. The attackers assumed are a device that asks to join and a former member.

**Result.** All three are Low, and none gave a stranger access.

- **Admitting a device.** A peer id has two written forms. With the second form the waiting request was not
  found, so the check of its key did not run. An admin still had to approve, and no right was gained.
- **A member whose time had ended** kept its open connection past the regular check while it held a pairing
  slot. Its streams were already limited to joining, and the paths that give out data ask for membership
  on each request, so the gain was a later disconnection.
- **A removal and an older node.** When the membership log asked for a newer version of ahto, an older node
  left every decision to the older rules. A removed node could then connect again if those rules still
  knew it. The removed node cannot cause this state; an entry by an admin does.

**What was built.** #1988 (`28935e52`) reads both forms of a peer id the same way, and closes the connections
outside the pairing slot while the pairing itself goes on. #2009 (`3b5b9231`) keeps each removal, and each
end of an admission, that the node has already read. What an older node cannot read is written in RFC 0014,
section 2026-12-23. Tests: `admit_form_test.go`, `enforce_slot_test.go` and `rtfallback_test.go` in
`src/p2p`; the red team's own tests pass on the release source. First released in v0.2.11. Not proven
live: two nodes with different versions on one network.

**Lesson.** When a node cannot read all of a record, the part it has read still counts, above all a removal.

## Red team (2026-12-21): a private artifact was hidden in one read and open in the others

Diagram: art-4a28465cea049839260d

**What was believed.** A private artifact is seen by those who may write tasks on the node; a reader sees
what the network's peers see (RFC 0066).

**Method.** Code reading on main `c5fa3f75`, then an in-process test that asks every read method as a
signed-in caller with read rights only.

**Result.** Only `WatchArtifacts` applied the rule. `GetArtifact`, `ListArtifacts`, `ListVersions`,
`ListComments`, `ListArtifactOps` and `GetBlob` answered such a caller in full. Medium (CVSS 4.0
`AV:N/AC:L/AT:P/PR:L/UI:N/VC:L/VI:N/VA:N/SC:N/SI:N/SA:N`, vector set by hand; higher when the content is
sensitive). The artifact API was first released in v0.2.10, with this gap.

**What was built.** #1956 (`14f18927`): every read follows one rule. To a reader without the right, a private
artifact and its files are not found, and the list leaves it out. Content added while an artifact was
private stays hidden after it is shared again. The limits that remain are in RFC 0066. The red team's
probes passed on the merged head and again on the source of v0.2.11, the first release with the fix.

**Lesson.** A rule for who may read belongs in the store that all reads share, not in one method.

## Red team (2026-12-21): the founder's first sign-in trusted any caller on the loopback socket

**What was believed.** #1943 (founder_signs_in_first) lets a freshly founded network's first
provider sign-in become the founder's person, with the founder's roles, when "a browser on this
machine" starts it. `StartProviderSignIn` marked a sign-in as the founder's when
`caller.LocalSocket()` was true: the socket peer is loopback, the Host is loopback and the Origin
is loopback or absent. `Caller.SocketLocal`'s own doc said it never opens a write.

**Method.** Code reading on main `c5fa3f75` compared the founder rule with the HTTP guard
(`src/protocol/http.go`). The attacker assumed is someone on another machine who reaches a node's
HTTP port through a raw TCP forward that delivers every caller from loopback and adds no
forwarding header: a VM's port forward, `ssh -L`, `socat`. The attacker chooses the Host header.
The attack needs a network founded with SSO providers whose founder has not signed in yet. Two
existing tests were composed in the lab: `TestGuardLoopback` shows that such a request (loopback
peer and Host, no token, no forwarding header) is `SocketLocal` on a gateway with `allow_remote`,
and `Loopback` without it; `TestFounderSignsInFirst` binds the founder for exactly that caller. No
shared host, gateway or network was touched, and it was not run end to end through a real forward.

**Result.** Proven by composition on `c5fa3f75`: in the window between founding and the founder's
first sign-in, such a caller could sign in with their own provider account and be bound to the
founder's person, with the founder's roles (admin). The real founder would then wait for an admin.
Rated about High if reached (CVSS 4.0 `AV:N/AC:H/AT:P/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N`),
with a narrow window and a setup it depends on. #1943 was in no released tag: the first tag that has it, v0.2.10,
also has the fix.

**What was built.** #1954, merged as `c7b7ba58`: the founder claim needs the node's console, not
just the socket. `Caller.Console()` is a caller on this machine's socket that sends the gateway's
write token (or, with none set, the token `ahto write-token` keeps in a 0600 file), compared in
constant time; the guard sets it only after the proxy rules. The token opens no write by itself
and is never returned by an API or put on the identity-on web page. While the founder window is
open, a socket-local start without the token is refused with `write_token_required` before any
work, and nothing is written. Tests: `TestGuardConsole`, `TestFounderSignsInFirst` (a socket-only
start now waits for an admin), `TestFounderWindowRefusalWritesNothing`,
`TestConsoleTokenGatesNoWrite`. The docs say to forward a gateway's HTTP port only on 127.0.0.1.

The red team reviewed two heads (`8e7c4886`, then `79268997`) against the composed proof, ran the
protocol and identity suites, and checked that the squash tree of `c7b7ba58` equals the reviewed
head merged onto its parent. #1957 (sign-in from a gateway in Docker, `protocol.sign_in_peers`)
was reviewed against the same rule: a bridge peer, even with the write token, is never the console
and never claims the founder. The demo runs `v0.2.9-71-g677afed85` (checked by one signed-out
GET), which contains `c7b7ba58`. First released in v0.2.10.

**Lesson.** A rule that grants roles must not rest on where a socket comes from: any forwarder on
the same machine looks like loopback. Ask for something only the node's own console holds.

Diagram: art-8bf0a7bf748ea54d2b7a (artifacts/diagrams/rt009-founder-console.json)

## Red team (2026-12-19): a phone frame was gated as one body and handled as another

**What was believed.** RFC 0052's phone stream picks a frame's size cap and rate limit from the
kind of body it carries, so a paired phone cannot send more requests or answers than its budgets
allow, nor a larger body than its kind permits. `PhoneFrame.Body` is a oneof, so a frame has one
body.

**Method.** Code reading on main `4d0af163` found that the stream gate (`src/p2p/phonestream.go`)
looked only at a frame's first tag, while `HandleFrame` (`src/p2p/phonelink.go`) read every field
and dispatched by a fixed priority. The attacker assumed is an admitted phone, a paired member that
writes raw frames on its own stream. A lab test in package `p2p` wrote such frames over a real
stream to a hub with a fake app: first a run of oversized requests that spends the per-phone request
budget, then frames whose first tag is a detail with a request behind it, then a plain request as a
control. A second test sent a request-tagged frame with an answer behind it. No shared host,
gateway or phone was touched.

**Result.** Proven on `4d0af163`, 3 of 3 runs. The requests behind a detail tag were relayed to the
app without the per-phone request budget, while the control request right after was refused as
rate limited. On two streams that is about 8 extra requests a second. The answer behind a request
tag was handled as an answer, so the answer limiter was skipped. An attestation behind an answer
tag got the 128 KiB frame cap instead of 16 KiB, once per challenge, which is negligible. A frame
that held only a sign-in (field 20) had no gate case and reset the stream. Rated Low (CVSS 4.0
`AV:N/AC:L/AT:N/PR:L/UI:N/VC:N/VI:N/VA:L/SC:N/SI:N/SA:N`): a paired phone can send its member
somewhat more requests and answers than the budgets allow. It cannot read, sign or approve anything
it could not already.

**What was built.**
- #1896, merged as `834c44f3` (Study 0131): `HandleFrame(c, frame, want)` takes the tag the gate
  admitted and resets the stream on a second body field or a different one; sign-in gets its own
  gate case (4 KiB, the detail limiter). Tests in `src/p2p/phone_frame_gate_test.go`.
- #1895, merged as `2053ff67` (Study 0130): one protowire walker for phone requests and answers. A
  frame with a malformed tail, invalid UTF-8 in a string field or a malformed nested element is
  refused for every kind instead of being read as far as it parsed. While reviewing it the red team
  found two cases it first missed (invalid UTF-8, then a malformed artifact element); both were
  fixed before merge. Tests in `src/p2p/phonewalk_test.go`.

The red team ran its lab tests against each fix head (`57f97a8b`, then `07b18f89`): the smuggled
frames reset the stream with nothing relayed, and every malformed case was refused. Both tests
get through on `4d0af163`. Each squash tree was checked against the reviewed head, and the tests
were re-run on main `e81f38c9` (174 phone tests pass). The demo runs `v0.2.9-27-ge81f38c9`
(checked by one signed-out GET), which contains both merges.

**Lesson.** When a message type is a oneof, the reader that enforces limits and the reader that
acts must agree on which single field the frame holds. Make the dispatcher refuse anything the
gate did not admit.

## Red team (2026-12-19): the demo proxy read a client address from X-Forwarded-For

**What was believed.** The demo's Caddy (deploy role `Caddyfile.j2`) hands the gateway one client
address per visitor, so a visitor cannot pick a fresh per-client rate-limit bucket by sending
address headers. It trusts only the CDN's published ranges (`trusted_proxies` with
`trusted_proxies_strict`), reads the client from `client_ip_headers CF-Connecting-IP
X-Forwarded-For`, and overwrites `CF-Connecting-IP`, `X-Real-IP` and `X-Forwarded-For` with
`{client_ip}` before the gateway's loopback-trusting limiter (`clientOf`) reads them.

**Method.** First a read-only header check against the demo itself, approved by the owner. It
compared how many sign-in starts a plain run and a forged-header run got before the gateway's own
429. The first run's FAIL came from the script: it counted every non-429 answer as an answer. The
fixed script (#1856, #1866, #1869) showed that the CDN edge refuses any client request that
carries `CF-Connecting-IP` (403, "error code: 1000"), so neither forged form reaches the origin.
The owner confirmed the zone has no Workers, Snippets, Transform rules or Tunnel. The Caddy rule
itself was then tested without the CDN: a real Caddy 2.11.8 with the template's global block and
proxy lines, in front of a gateway with a per-client bucket of 3, in a throwaway test (#1871) and
in a separate lab with an echo upstream. No shared host was attacked.

**Result.** A request from an untrusted peer had every address header overwritten with the socket
peer. A trusted peer's real `CF-Connecting-IP` won over a forged `X-Forwarded-For`. A trusted
peer that sent no `CF-Connecting-IP` and one `X-Forwarded-For` entry was keyed on that entry:
Caddy takes the right-most address outside the trusted ranges, so each forged value got a fresh
bucket (four 200s on a bucket of 3). `trusted_proxies_strict` does not cover this shape. Reaching
it needs a sender inside the CDN ranges that omits `CF-Connecting-IP`, plus the origin address;
none was found. Rated Low (CVSS 4.0 `AV:N/AC:H/AT:P/PR:N/UI:N/VC:N/VI:N/VA:L/SC:N/SI:N/SA:N`):
if reached, the request and sign-in-start limits stop counting per client, and the sign-in-start
pool can be crowded out. Nothing can be read or written.

**What was built (#1871, merged as `78b9d893`, on the demo since 2026-12-19).**
- The template reads the client address from `CF-Connecting-IP` only; a trusted peer that sends
  none is keyed on its own address. Strict mode and the three overwrites stay.
- `TestProxyClientAddressRule` (`src/protocol/limit_test.go`) runs a real Caddy with the
  template's rules and covers an untrusted peer, a trusted peer with the header, and a trusted
  peer without it, with and without a real client appended. With the old line only the
  no-header shape fails.
- `deploy/ansible/tests/render-caddy.yml` asserts the line is exactly
  `client_ip_headers CF-Connecting-IP`, since CI has no Caddy and the test skips there.

The red team re-ran the Caddy test on the merged head with a real Caddy (all four shapes pass;
the old line fails the no-header shape) and checked the demo's version by one signed-out GET
(`v0.2.9-12-gb3556899`, which contains `78b9d893`).

**Lesson.** A proxy rule is only checked by sending requests through it. Name one address header,
the one the trusted proxy always sets, and key everything else on the socket peer.

## Red team (2026-12-18): a signed-out invite peek before the identity log was read

**What was believed.** A node that restarts serves its public identity routes safely while its
identity log is still empty.

**Method.** Code reading of the invite records added in 0.2.7 (#1832), then a throwaway
in-process test on main `36269842`. No live instance was used.

**Result.** `Snapshot.Invite` and `Snapshot.Invites` had no guard for a nil snapshot, which is
what the log answers before its first entry is read. `PeekInvite`, which a signed-out caller may
call on a node with sign-in on, reached them and panicked. Over HTTP the panic was recovered per
request; over gRPC a process exit was suspected and not proven. The window is a restart before
the log first publishes, or a sign-in node with an empty log. Rated Low (CVSS 4.0
`AV:N/AC:H/AT:P/PR:N/UI:N/VC:N/VI:N/VA:L/SC:N/SI:N/SA:N`).

**What was built (#1846, merged as `eb8aa371`, first released in 0.2.8).**
- `Snapshot.Invite` and `Snapshot.Invites` answer nothing on a nil snapshot, as `CertStale` and
  `HasLinks` already did.
- `TestPeekInviteBeforeTheLogIsRead` and `TestNilSnapshotInvites` are the regression tests; with
  the guard removed both fail.

The red team re-ran the probe on the PR head (`3091ccdf`): a peek before the log is read answers
NotFound (HOLDS). The merged content equals that head, and the demo ran it from 2026-12-18.

**Lesson.** A method on a snapshot that can be nil must answer on nil; the earlier methods did,
and the new ones did not copy that.

## Red team (2026-12-16): the raw and Arrow HTTP routes skipped authorization (GHSA-v4gm-j8rq-p9p8)

**What was believed.** Every read on the gateway is decided by `protocol.Options.Authorize`:
role rules, scoped grants, the share list and `never_share` (RFC 0034, RFC 0062). That held for
the rpcs on REST, gRPC, MCP and `/rpc`, because they all go through `Invoke`.

**Method.** Code reading, then a throwaway in-process Go test on main `f20c60bc`. No live instance
or shared host was used. The test took the source fixture, set an `Authorize` that refuses every
call, and asked the same repository through each HTTP surface. It was built with
`-tags duckdb_arrow`, since the Arrow routes answer 501 without it.

**Result.** The REST control (`GET /v1/source/tree`) answered 403. The surfaces mounted with
`protocol.NewSurface` answered 200 with the data: `/raw/v1/<repo>/blob/<oid>`,
`/arrow/v1/<repo>/files` and `/arrow/v1/<repo>/query`. Their mount guard checked only where the
caller was (loopback or remote), and `Invoke` was never reached, so `Authorize` was never asked. On
a gateway with sign-in on and `allow_remote` set (the container image sets it), a signed-out remote
visitor could read file contents and run lake SQL. The same path let a scoped or remote member read
beyond its grant. Two further points:
- The answers carried `Cache-Control: public, immutable`, so a shared cache could hand a private
  blob to another caller.
- The raw route's 304 answer (`If-None-Match`) came before any check, so it confirmed that an
  object id exists.

Rated High (CVSS 4.0 `AV:N/AC:L/AT:P/PR:N/UI:N/VC:H/VI:N/VA:N/SC:N/SI:N/SA:N`, CWE-862).

**What was built (#1737, merged as `a3683ab5`, first released in 0.2.5).**
- Each HTTP surface declares how it is authorized: `NewRoutedSurface` (authorized as its rpc),
  `NewInvokingSurface` or `NewPublicSurface`. An undeclared surface is refused with 403 when sign-in
  is on.
- `Gateway.AuthorizeHTTP` runs the rpc's lookup, the rpc allow and deny lists (`protocol.rpcs`) in
  every mode, the write and caller-code checks, and then `Authorize`.
- The check comes before the 304.
- Under sign-in, cached answers are `private`, with `Vary` on the cookie, `Authorization` and the
  session header.
- Study 0118 and ADR 0086 hold the design.

The re-test ran the same in-process test on each head of the PR:
- the first head still served raw and Arrow with sign-in off when the rpc deny list named the rpc,
  and was held for that;
- on the merged code, deny-all refuses all five routes, the 304 included;
- the deny list answers 404 on all five with sign-in on and off, as REST does.

The advisory was published after the release that carried the fix: affected < 0.2.5, patched 0.2.5.

**Lesson.** A route mounted beside `Invoke` inherits none of its checks. The mount now refuses a
surface that does not say how it is authorized, so the next such route fails closed rather than
open.

## Red team (2026-12-14): a member's reads did not follow the node's share list (GHSA-rpwg-cjvh-r8hx)

**What was believed.** A node's share list (RFC 0034) says which repositories the node makes
available to a P2P network, and a signed-in member from another machine reads only those. The
first red team already noted that the share list's own doc comment claims it holds on every
data-out path (see "What we believed" above).

**Method.** Code reading on main `566da9a4` found that `protocol.Options.Authorize` decided a
member's read from the member role alone: `Shares.Allows` was not consulted for gateway reads. The
attacker assumed is a remote session holding the network-wide member role, on a node with
sign-in on and a share list that leaves some repositories out. A throwaway in-process Go test on
main `e2fce6c8` (deleted afterwards) built such a session and asked for a repository the share list
does not share. No live instance or shared host was used.

**Result.** The remote member was allowed `GetTree` on the unshared repository and
`ListRepositories` over every repository on the node; repository names also showed in the build
record that `GetInfo` and `WatchStatus` return. Admin sessions, sessions on the node itself and
scoped member grants that name a repository were allowed by design and still are. Rated High
(CWE-863, CVSS 4.0 `AV:N/AC:L/AT:N/PR:L/UI:N/VC:H/VI:N/VA:N/SC:N/SI:N/SA:N`, about 7.1 from the
4.0 table):
anyone given the member role could read every repository on the node, not only the shared ones.
Nothing could be written.

**What was built (#1701, merged as `3f2a8414`, first released in 0.2.5).**
- A member's read of a named repository is allowed only when the share list shares it with the
  network for reading. Reads across repositories (`ListRepositories`, `RunQuery`, `StreamQuery`,
  `ListFolders`, `WatchSnapshots`) are refused for such a session, and a read that names no
  repository fails closed except for a fixed list of node-level reads (`Ping`, `GetInfo`,
  `ListServices`, `WatchStatus`, `GetAuthorityStatus`).
- The exemption for a caller on the node itself needs the loopback flag; with `allow_remote` on,
  that flag needs the write token, so a proxy on the same machine does not count as local.
- Repository names in build records are shown only to an admin or a loopback caller.
- Tests in `src/identity/authorize_test.go`: `TestMemberReadFollowsShares`,
  `TestMemberReadsLocalSocketFollowShares`, `TestBuildRecordNamesNeedListRepositories`.

The red team checked that the fix's regression test fails on main before the fix and passes on
the fix head and on the merged commit, and that a remote member is still refused on later mains.
The advisory GHSA-rpwg-cjvh-r8hx was published on 2026-12-17 with 0.2.5 as the patched version.
Two later changes touch the same rule: after #1701 the agent credential's network-wide grant was
refused through a containerized gateway's published port (Study 0115), and only a member node,
not a relay or bootstrap node, gets repositories from the share list (#1813, `c9a73c1a`).

**Lesson.** A doc comment that says a check holds everywhere is a claim to test, not a fact. Put
the share list in the one place every read is decided, and fail closed for any read that names no
repository.

## Red team (2026-12-14): the requester of a co-signed action was not proven (RFC 0050)

**What was believed.** RFC 0050 says the person who asks for a destructive action may not approve
it ("NoSelfApproval"), that the request is an entry authored by the caller, and that the payload
binds the caller's person.

**Method.** Code reading of `src/p2p/cosign.go` (`openAction`, `ActionPayload`) and the
`KindAction` entry (`src/p2p/logv2.go`) on main `566da9a4`, then a throwaway in-process test.
It used four holders with k = 3, and assumed an attacker that writes to the log and lies: an admin
node key whose person is also a holder (Study 0107). No live instance was used.

**Result.** The requester was a field of the entry, not a signature. Honestly, a request by h1 and
then an approval by h1 was refused. A lying writer could instead name as requester a credential
that never asked and signed nothing. h1, h2 and h3 then approved, and the action reached 3 of 3
with the real asker among them. Naming an honest holder (h4) as requester barred that holder from
approving. The payload the holders signed carried neither the requester nor the executor, so a
holder did not sign who asked.

Nothing was reachable at the time: no service wrote the co-sign kinds, and no rpc was gated on
them. Rated Low then (CVSS 4.0 `AV:N/AC:H/AT:P/PR:H/UI:N/VC:N/VI:L/VA:N/SC:N/SI:L/SA:N`), and
Medium once step 3 gates an action on k approvals: a lying writer would need only k-1 other
people, and could bar any holder it chose.

**What was built (#1699, merged as `31b0bc3e`, first released in 0.2.5).**
- A `KindAction` entry carries the requester's own signature under a new domain `ahto-request-v1`,
  over the network, the expiry, the operation digest and the executor. `openAction` checks it
  against the key the entry names, as it does for an approval.
- `ActionPayload` adds the requester's key hash and the executor, so each holder signs who asked
  and who will run it.
- `actionVersion` is 3, and older payloads do not verify.
- A signed request opens at most one action until its signed expiry. The used set is bounded per
  person, and a full share refuses rather than evicts.
- `TestSignDomainsArePrefixFree` keeps every signing domain from being a prefix of another.

Regression tests are `TestCosignRequestIsSignedByRequester`, `TestCosignRequestBindsExecutor`,
`TestCosignSignedRequestUsedOnce` and `TestCosignUsedSetPerPerson`. The red team re-ran the lab
test against the PR head (`287bd10b`): the unsigned request was refused (HOLDS).

**Lesson.** A field a writer fills in is only that writer's claim. When a rule depends on who did
something (here, who asked), that person's own signature has to carry it, the same as an approval.
