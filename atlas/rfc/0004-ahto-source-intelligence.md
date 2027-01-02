---
kind: rfc
number: 4
title: Ahto source intelligence
status: draft
date: 2026-11-23
public: false
summary: "A plan for ahto to crawl Git repositories with the git binary into a Parquet lake, keep complete history deduplicated by object id, parse code (Go with go/parser, other languages with tree-sitter), and answer SQL through DuckDB, in five phases."
---

# Ahto source intelligence

## What was asked

A brief of 2026-11-23 asked for one planning document with 14 parts: an
assessment that marks every item as existing or proposed; default-branch and ref semantics
(`--branch`, `--commit`, `--tag`, `--ref`, `--all-branches`, `--baseline=default|none|<ref>`),
with branches never merged physically and the indexed data merged and deduplicated; complete
history (DAG, merges, annotated tags, trees, blobs, modes, symlinks, renames and copies as
derived data, SHA-1 and SHA-256, force-pushes, LFS, submodules); incremental crawling; a
DuckDB and Parquet lake with a schema for 21 named tables; analysis with tree-sitter and
go-enry; symbol lineage as an inference; a CLI review; a query engine; benchmarks with no
invented numbers; security with the exact environment and `-c` settings; phases 1 to 5 with
acceptance criteria; a Phase 1 task breakdown; open questions; and a final critical review.
The brief requires five decisions to be explicit: Git access and the minimum Git version,
cgo, folding the duplicates, where the lake config lives, and how `mcp` and `serve` relate to
the existing `serve` and `mcp-tools`.

Owner decision of 2026-11-23, recorded here as decided:

1. The crawler runs the real `git` binary as a subprocess from Phase 1 on (`ls-remote
   --symref`, `fetch` into a bare mirror, `rev-list`, `cat-file --batch-command`,
   `diff-tree -z`). go-git is not a dependency.
2. The memory problems found in the research (go-git issues #1601 and #1673) are bugs in
   go-git, a reimplementation of Git in Go. They are not bugs in Git.
3. A bug in Git itself is fixed upstream first: no local fork, no patched binary.
4. The same holds for a bug in a dependency (tree-sitter, duckdb-go, parquet-go): an
   upstream issue or pull request and a local workaround, never a vendored fork.
5. The minimum Git version goes into the Security and Phase 1 sections, with a `doctor`
   check.

Owner decision on the build of 2026-11-23, recorded here as
decided: from 2026-11-23 the ahto release builds use cgo (`scripts/build.sh` moves to
`CGO_ENABLED=1`). The CLI links DuckDB directly, and native code such as eBPF is expected
later. A static or `CGO_ENABLED=0` build is not a constraint of this plan. Cross builds need a
C cross compiler (`CC`) per target.

Owner input on packaging, 2026-11-23: a packaged release following the iohr CLI release
pattern (SDK ADR 0010) is a late step before production. It is not planned here; it is a
design constraint (Architecture).

## What was found (2026-11-23)

### In this repository

The full assessment, item by item, is in [Assessment](#assessment-existing-versus-proposed).
In short:

- ahto has no Git, tree-sitter, language detection or crawler code. A search for go-git,
  git2go, libgit, tree-sitter, enry, linguist and packfile found nothing.
- The CLI (`cli/cli.go`, urfave/cli v3.14.0) has three commands: `config`, `serve` and
  `mcp-tools`. `serve` already serves MCP at `/mcp` over HTTP next to JSON-RPC, REST, gRPC
  and the other surfaces. MCP tools exist only through protos (one tool per rpc).
- `src/adapters/parquet` writes a whole in-memory slice per file (temporary file, fsync,
  rename) and reads a whole file. There is no streaming writer.
- `src/adapters/duckdb` needs cgo. On 2026-11-23 `scripts/build.sh` still builds `ahto` with
  `CGO_ENABLED=0`, and RFC 0003 decision 8 keeps the adapters out of the `ahto` command for
  that reason. Both change with the owner's cgo decision above; the build script change is
  not part of this RFC.
- `cli.Settings` is `config.Config` plus `protocol.Settings`. The named `adapters:` section
  exists as a type in `src/adapters/adapters.go` but no field of `cli.Settings` uses it, and
  the environment source does not reach inside it.
- The environment source (`src/config/source.go`, `Env`) maps a key path to
  `AHTO_` plus the path in capitals joined with `_`, so `lake.git.fsck` would be
  `AHTO_LAKE_GIT_FSCK`.
- Go 1.27.4 has `os.Root.Rename` and `os.Root.Link` (checked with `go doc`). urfave/cli
  v3.14.0 has `EnableShellCompletion` and `ConfigureShellCompletionCommand`.
- The release targets are linux/amd64, linux/arm64, darwin/amd64 and darwin/arm64; there is
  no Windows target, so `flock` is available on every target.

Claims of the first assessment that were wrong or need a correction:

| Claim | Correction |
|---|---|
| "58 Test functions" | True at HEAD `a116efd`. The working tree has 71, because the DuckDB work in progress adds tests. |
| go.mod has arrow-go v18.9.0 | That is the working tree. HEAD has v18.5.1 as an indirect dependency. |
| "Three codec lists" | Two Parquet codec lists (parquet adapter, duckdb `ParquetCodecs`). The ClickHouse list (none, lz4, zstd) is wire compression of the native protocol, not Parquet, and stays as it is. |
| The `adapters:` section is the config | It is a type only; `cli.Settings` has no field for it. |
| PRD 0001 describes the product | It is a stub. |
| `config.keys` and duckdb `keys` are duplicates | Same name, different jobs: one walks yaml tags by reflection, the other sorts map keys. Not a duplicate. The duckdb helper could be `slices.Sorted(maps.Keys(m))`, a cleanup for the owner of that package. |

Duplicates found: two Parquet writers (`parquet.Write` and `duckdb.ExportParquet`), two
Parquet codec lists with different names, allow and deny validation written twice in
`src/protocol` (rpc policy and MCP), and `mcp-tools` next to a planned `mcp` group.

### Measured on github.com/golang/go (2026-11-23)

A blobless bare clone (`--filter=blob:none`) of github.com/golang/go took 10 s and held
471,997 objects (commits and trees) in a 110.25 MiB pack, HEAD `refs/heads/master`.
Objects were read with a Python script (`python3 -I`) over
`git cat-file --batch-all-objects --batch --unordered`, with `GIT_CONFIG_GLOBAL=/dev/null`,
`GIT_CONFIG_NOSYSTEM=1` and `GIT_NO_LAZY_FETCH=1`, in 75 s. Local Git was 2.55.0.

| Measure | Value |
|---|---|
| Commits on all refs | 73,706 |
| Commits on the default branch | 68,999 |
| Merge commits | 534 |
| Root commits | 1 |
| Branches, tags | 65, 502 (no annotated tag objects) |
| Trees | 398,291 |
| Tree entries | 23,052,692 (average 57.88 per tree, largest 2,162) |
| Raw tree bytes | 900,735,510 |
| Entries by mode | 100644: 16,541,800; 040000: 5,721,775; 100755: 789,117; no 120000 or 160000 |
| Distinct blob ids in trees | 258,669 |
| Files at HEAD | 16,513 |
| Sum over commits of files in the commit's tree | 567,332,465 (24.6 times the tree entry rows) |
| `rev-list --all \| diff-tree --stdin -r --root --no-renames --raw -z` | 295,968 rows (M 241,771, A 35,783, D 18,414) in 10.6 s; merges give no rows in this form |
| Distinct paths in those rows | 33,711 |
| Distinct (path, blob) in those rows | 266,398 |

`diff-tree --stdin` was checked in two input forms: a line `<tree1> <tree2>` prints raw lines
with no header, so many pairs in one stream cannot be told apart; a line `<commit> <parent>`
prints the commit id and then its raw lines. The plan uses the second form.

Per commit (golang/go, all refs): 5.40 trees, 3.51 new blobs, 4.02 change rows, 9.91 objects.

### Outside facts (research of 2026-11-23)

Git plumbing (git-scm.com/docs, checked 2026-11-23; local `git/git` master `f7de8145`,
2026-11-19):

- Current Git is 2.56.1 (2026-10-26). It fixes CVE-2026-111760, backported to 2.50.2 through
  2.55.1. 2.56.0 was tagged 2026-09-27. The CVE details and the exact backport versions
  between 2.50.2 and 2.55.1 are not verified.
- First versions: `cat-file --batch-all-objects` and `--buffer` 2.6.0, `--unordered` 2.19.0,
  `--batch-command` 2.36.0, `-Z` 2.42.0, `--filter=` 2.50.0; `rev-list --filter` 2.16.0,
  `--no-object-names` 2.23.0; `ls-remote --symref` 2.8.0; `core.hooksPath` 2.9;
  `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` 2.32; `GIT_CONFIG_NOSYSTEM` 1.5.5;
  `GIT_TERMINAL_PROMPT` 1.7.9; `protocol.allow` 2.12; `fetch.fsckObjects` and
  `transfer.fsckObjects` 1.7.8. The first version of `rev-list --missing` is not verified.
- `cat-file --batch-all-objects` goes in hash order unless `--unordered`, includes alternates
  and unreachable objects, and ignores replace refs. With `--batch-command --buffer` nothing
  is printed until `flush`.
- `diff-tree` raw format is `:srcmode dstmode src dst status[score] TAB src [TAB dst]`. `-M`
  has a 50% default threshold, rename detection is O(N²) and bounded by `diff.renameLimit`,
  and `-z` turns off path quoting.
- `ls-remote --symref` (tested with Git 2.55.0): a normal repository prints
  `ref: refs/heads/main TAB HEAD` before the HEAD line; a detached HEAD has no `ref:` line; an
  empty repository prints nothing; a dangling HEAD has no HEAD line; only HEAD is shown as a
  symref.

Untrusted repositories (git(1) SECURITY section, git-config(1)):

- Cloning an untrusted repository and running `git log` on it is "generally safe"; running
  Git inside an untrusted `.git` is not, and `clone --no-local` sanitizes a local one.
  gitsecurityboundary(7) is on master only.
- `protocol.allow`: http, https, git and ssh are `always`, ext is `never`, everything else
  including file is `user`. `GIT_PROTOCOL_FROM_USER=0` blocks `user` protocols.
  `GIT_ALLOW_PROTOCOL` is an allowlist. `transfer.fsckObjects` defaults to false.
  `safe.directory` is honoured only in protected config. Credentials in a URL persist in
  `remote.origin.url`.

SHA-256: usable since Git 2.29, "no breaking changes" planned since 2.42, the default is
planned to flip at Git 3.0, and SHA-1 and SHA-256 interop started in 2.52. GitLab has it
behind a flag since 16.7 (about.gitlab.com, 2024-08-19). GitHub and kernel.org support is not
verified.

go-git: v5.19.3 and v6.0.0-beta.1 (2026-10-04). Issue #1601 (open): cloning Linux freezes the
system with 20 GB of swap. Issue #1673 (open): about 3 GB of RAM for a 750 MB repository, v6
about twice the memory of v5. These are bugs in go-git. git2go v34.0.0 is dormant.

Tree-sitter: the official `github.com/tree-sitter/go-tree-sitter` v0.24.0 (2024-10-14) needs
cgo, grammars are separate modules, and every object needs `Close()`. Core v0.27.2
(2026-11-07) has ABI 15, minimum 13. smacker/go-tree-sitter is stale (2024-08-27).
`github.com/odvcencio/gotreesitter` v0.58.0 (2026-11-20, MIT, pure Go) has 206 grammars, 34
of them "ccore" claimed to match C, correctness shown only on smoke samples, and a build tag
`gotreesitter_no_copyleft`. `tags.scm` captures `@definition.*`, `@reference.*`, `@name` and
`@doc` with no name resolution; `locals.scm` resolves by name within one file. github
stack-graphs is archived.

go-enry v2.9.6 (2026-04-04, Apache-2.0, linguist v9.5.0, RE2 by default, oniguruma behind a
tag): `GetLanguage`, `IsBinary`, `IsVendor`, `IsGenerated`, `IsTest`, `IsDocumentation`.

DuckDB 2.0.1 LTS (2026-11-20), supported to 2027-10-22; `duckdb-go/v2` v2.20000.0. COPY has
`PARTITION_BY`, `FILENAME_PATTERN`, `FILE_SIZE_BYTES`, `RETURN_FILES`. Parquet defaults:
snappy, `ROW_GROUP_SIZE` 122,880 rows; `KV_METADATA` exists. Guidance: files of 100 MB to
10 GB, row groups of 100K to 1M rows. One read-write process per database file, or many
`READ_ONLY` ones. DuckLake 1.0 (April 2026) keeps its catalog in a database and data in
Parquet. parquet-go v0.32.1: `GenericWriter[T]`, `MaxRowsPerRowGroup` (default unlimited),
`PageBufferSize` 256 KiB, `Close` writes the footer.

Scale and comparable systems: torvalds/linux has 1,508,063 commits on its default branch, 955
tags, 1 branch and a 6,471,984 KB GitHub size (HEAD `b6a9fa34`, 2026-11-22); Linux 6.8 had
9.996 million objects (theregister.com, 2024-03-11, a secondary source). Software Heritage
(export of 2026-06-04): 58.7 billion nodes, 1.1 trillion edges, 33 TiB of ORC tables. gitbase
is dead; its tables included per-commit file lists (`commit_files`, `ref_commits`). No
published benchmark compares packfile deltas with per-blob zstd.

LFS, modes, URLs: an LFS pointer starts with a `version` line, has `oid sha256:` and `size`,
and is under 1024 bytes. Gitlinks have mode 160000. fsck accepts modes 100644, 100755, 120000,
040000 and 160000 (100664 tolerated) and warns on `.`, `..` and `.git` names. Git's
`url_normalize` lowercases scheme and host, uppercases percent escapes, drops the default
port and resolves dot segments; it does not strip `.git` or a trailing slash.

## What was decided, and why

1. **Git access is the git binary, minimum 2.42.0.** The crawler runs `git` as a subprocess:
   `ls-remote --symref`, `fetch` into a bare mirror, `rev-list`, `cat-file --batch-command
   --buffer`, `diff-tree -z`, `update-ref --stdin -z`. go-git is not a dependency, because
   its memory problems at Linux scale (#1601, #1673) are bugs in go-git, not in Git; the git
   binary handles repositories of any size. 2.42.0 is the floor because it brings
   `cat-file -Z` and the stable SHA-256 format, and includes `--batch-command` (2.36.0).
   `ahto doctor` errors below 2.42.0 and warns when the Git found may lack the fix for
   CVE-2026-111760.
2. **Upstream first, never a fork.** A bug in Git is reproduced with a minimal script,
   written as a failing test in Git's `t/` suite and sent as a patch by
   `Documentation/SubmittingPatches` (the git mailing list or GitGitGadget). Until a Git
   release has the fix, ahto works around it in its own code, with a version check in
   `doctor` and a fallback path. A bug in tree-sitter, duckdb-go, parquet-go or another
   dependency gets an upstream issue or pull request and a local workaround. No vendored
   fork, no patched binary. Sending anything upstream is outward-facing: the owner sends it
   or approves it first.
3. **One binary with cgo; the crawl writes Parquet, DuckDB reads it.** Following the owner's
   decision of 2026-11-23, `ahto` is built with `CGO_ENABLED=1` and links DuckDB through
   `src/adapters/duckdb`. There is one build and one command tree, with no build tags. The
   crawl still writes Parquet with a parquet-go streaming writer. Linking DuckDB does not
   force that choice; the reasons are on merit: memory stays bounded by one row group, rows
   are typed Go structs, and no intermediate database file has to be written, checkpointed
   and exported. DuckDB, in the same process, serves `query`, the read commands that need
   SQL, and compaction, from Phase 1. RFC 0003 decision 8 (no cgo adapter in the `ahto`
   command) is replaced by the owner's cgo decision; this RFC does not amend it further.
   Cross builds need a C cross compiler per target (see Security and Performance).
4. **The lake is a typed `lake` section of `cli.Settings`,** with defaults and validation
   called like `protocol.Settings`. It is not an entry of the `adapters:` section, because
   the environment does not reach inside that section and the lake is a fixed part of the
   app, not a named, replaceable store. Keys map to `AHTO_LAKE_*`.
5. **Objects are global and keyed by object id; repositories, refs and runs are scoped.**
   One lake holds many repositories. A commit, tree, blob or tag is stored once per lake,
   whichever repository or branch it came from, so forks and branches deduplicate for free.
   Branches are never merged physically: refs point into the shared object graph, and
   "merged" means the union of what selected refs reach. There are no per-commit file lists
   (567 million rows for golang/go against 23 million tree entries).
6. **Source bytes stay in the Git mirror.** A bare mirror per repository holds the canonical
   bytes in packfiles. The lake holds metadata, plus an optional `blob_contents` table of text
   blobs up to 1 MiB for the baseline snapshot (all history on request). There is no `lines`
   table.
7. **One writer per lake, immutable files, a manifest swap.** A crawl stages files, renames
   them into `data/`, writes a numbered manifest and swaps `manifest/current`. Readers never
   lock. A crash leaves the previous manifest current, and recovery deletes what no manifest
   references.
8. **History has one knob, `--depth`.** `0` (the default) is the complete history of the
   selected refs; `N` is a shallow fetch. The separate "reachable", "full" and "snapshot"
   modes are dropped: for a fetched mirror, reachable and full are the same set, and snapshot
   is `--depth 1`.
9. **Parsing uses the official tree-sitter binding behind a registry, from Phase 3.** With cgo
   available, the two options are compared on merit (table in Parsing): the official
   `github.com/tree-sitter/go-tree-sitter` runs the reference C runtime with the upstream
   grammars and their `tags.scm` queries; gotreesitter is a single-author port whose
   correctness is shown only on smoke samples. The official binding wins on correctness,
   which matters more than build simplicity now that cgo is a given. A grammar is
   registered only with golden extraction tests. Parsing runs in a child process of the
   `ahto` binary, because C code then handles untrusted input (see Security). The registry
   keeps a second backend possible. References and calls are syntax-based candidates with a
   resolution method and a confidence; ahto never claims an accurate call graph.
   Changed 2026-11-23 for Go (owner): Go is parsed in process with the standard library's
   go/parser (`ParseComments|SkipObjectResolution`) and a scope pass of ahto's own, because
   go/parser is exact for Go, adds no cgo and has no grammar ABI to pin. The tree-sitter plan
   stays for the other languages. See [Built (Phase 3 for Go)](#built-phase-3-for-go-2026-11-23).
10. **Folding the duplicates.** The parquet adapter gets a streaming `Writer[T]`, and `Write`
    is rebuilt on it. The two Parquet codec lists become one in the parquet adapter, which
    the duckdb adapter uses, once the DuckDB work in progress lands. `mcp-tools` becomes
    `mcp tools` and stays as a hidden alias. `serve` is unchanged and remains the only MCP
    server; lake tools reach it through a proto service in Phase 5. The duplicated allow and
    deny validation in `src/protocol` is a separate change outside this plan.

The rest of this document is the design. Each section says what exists today and what is
proposed.

## Assessment: existing versus proposed

| Item | Status | Where, or what is proposed |
|---|---|---|
| CLI root, global flags `-e`, `-c`, `--log-level`, `--log-format` | existing | `cli/cli.go` `New`, `Before[T]` |
| `config` command | existing | `ConfigCommand[Settings]()`, kept |
| `serve --listen` with MCP at `/mcp` | existing | `cli/settings.go`, `src/protocol`, kept |
| `mcp-tools` | existing | kept as a hidden alias of `mcp tools` |
| `mcp tools` | proposed | Phase 1, same output as `mcp-tools` |
| `version` command | proposed | Phase 1; urfave's `--version` flag exists |
| `completion` command | proposed | Phase 1, urfave `EnableShellCompletion` |
| `doctor` | proposed | Phase 1 |
| `crawl`, `repo` | proposed | Phase 1 |
| `files`, `inspect`, `history`, `query`, `storage` | proposed | Phase 2 |
| `index`, `code`, `search` | proposed | Phase 3; `ahto parse` and `inspect --ast` built 2026-11-23 |
| `graph` | proposed in the brief, dropped | folded into `history --graph` and `code calls` |
| Layered config with strict keys, `AHTO_` env | existing | `src/config` |
| `lake` config section | proposed | `src/lake.Settings` as a field of `cli.Settings` |
| `adapters:` named section | existing type, unused | not used by the lake |
| `Secret{Env, File}` | existing | `src/adapters/secret.go`, reused for Git credentials |
| Parquet store on `os.Root`, whole-file `Write`, `Read` | existing | `src/adapters/parquet` |
| Streaming Parquet `Writer[T]` | proposed | Phase 1, same package |
| One Parquet codec list | proposed | Phase 1, after the DuckDB work lands |
| DuckDB adapter, Appender, COPY export and import, Profile | existing | `src/adapters/duckdb` |
| DuckDB-backed query engine | proposed | `src/query`; `query sql` and `query tables` in Phase 1, the rest in Phase 2 |
| Git subprocess layer | proposed | `src/git`, Phase 1 |
| Bare mirrors, keep refs | proposed | `src/git`, `src/crawl`, Phase 1 |
| Lake layout, lock, manifest, recovery | proposed | `src/lake`, Phase 1 |
| Seen index | proposed | `src/lake/seen.go`, Phase 1 |
| Object tables (commits, trees, blobs, tags, ...) | proposed | Phase 1 |
| changes, file_versions, languages, blob_contents, submodules | proposed | Phase 2 |
| Parsing tables | built for Go 2026-11-23; Rust, C, C++, PHP, JavaScript, TypeScript, TSX, Python, Java 2026-11-26 | `src/parse`: go/parser for Go, in-process tree-sitter (cgo) for the others; blockchain languages in progress |
| change_renames, history rewrite handling at scale | proposed | Phase 4 |
| symbol_lineage, call candidates view, SourceService | proposed | Phase 5 |
| Protocol gateway, `protocol.Local` in-process services | existing | `src/protocol/registry.go`, reused in Phase 5 |
| Atomic file write (temp, fsync, rename) | existing | `parquet.Write`, reused by the streaming writer |
| File locks, worker pools, ids, hashing helpers | missing | `flock` in `src/lake`; std `uuid.NewV7`; `errgroup` |
| Benchmarks, fuzz tests | missing | Phase 1 adds the first ones; `mise run bench` exists |
| Tests | existing | 58 Test functions at HEAD, 71 in the working tree |

## Architecture

```
                         ahto (one binary, CGO_ENABLED=1)
  +-----------------------------------------------------------------------------+
  | cli: crawl repo doctor version completion mcp config serve                  |
  |      query files inspect history storage index code search                  |
  +---------------------+---------------------------------------+---------------+
                        |                                         |
              +---------v---------+                     +---------v---------+
              | src/crawl         |                     | src/query         |
              |  select, ingest,  |                     |  views from the   |
              |  identity         |                     |  manifest, scope, |
              +----+---------+----+                     |  export           |
                   |         |                          +---------+---------+
         +---------v--+   +--v-----------------+                  |
         | src/git    |   | src/lake           |<-----------------+
         | runner,env |   | layout, lock,      |   reads manifest/current
         | ls-remote, |   | manifest, seen,    |   and the Parquet files it lists
         | fetch,     |   | schema, recover    |
         | cat-file,  |   +--+-----------------+
         | rev-list,  |      |
         | diff-tree  |   +--v-----------------------+
         +-----+------+   | src/adapters/parquet     |
               |          | Writer[T] (streaming)    |
        git subprocess    +--------------------------+
               |
   <lake>/git/<repo_id>.git  (bare mirror, canonical bytes)
```

- `src/git` knows Git and nothing about the lake. It runs every command through one
  `Runner` that builds the sanitized environment and the `-c` settings (see
  [Security](#security)).
- `src/lake` knows files, the manifest and the schema, and nothing about Git.
- `src/crawl` joins them: select refs, fetch, list new objects, parse, write rows, publish.
- `src/query` (Phase 1 for `query sql` and `query tables`) opens DuckDB in memory through
  `src/adapters/duckdb`, creates views over the files of the current manifest, and runs SQL.
- `src/analysis` (Phase 3) holds the parser registry and language detection. Its parse
  workers run as child processes of the `ahto` binary (see Security). Built for Go as
  `src/parse` (2026-11-23), in process: go/parser is pure Go, so no child process.

`src/git`, `src/lake` and `src/crawl` need no cgo, which keeps them fast to test, but that is
a property, not a rule: the build is one cgo binary. Only `src/query` imports
`src/adapters/duckdb`, so SQL access has one home, and only `src/analysis` imports
tree-sitter.

Packaging constraint (owner, 2026-11-23): a packaged release, following the iohr CLI
release pattern (SDK ADR 0010), is one of the last steps before production. The design
therefore keeps one `ahto` binary with shell completions (`ahto completion`) and no
undeclared runtime dependency: DuckDB and the tree-sitter grammars are linked in, there is
no system libgit2, and the `git` binary is a declared package dependency. Nothing is
downloaded at run time on the default path, which also rules out a DuckDB extension
installed at run time (see DuckLake under Storage). `ahto doctor` checks what the binary
needs. Whether duckdb-go links DuckDB statically into the binary on every release target,
and whether it builds against musl for a static Linux binary, is not verified; Phase 1
task 8 checks the host target.

## CLI review

### Today (existing)

```
ahto [-e env] [-c file]... [--log-level L] [--log-format F] [--version]
  config        print the merged settings
  serve         --listen ADDR; gateway with MCP, JSON-RPC, REST, gRPC, ...
  mcp-tools     print the MCP tool list as JSON
```

### Proposed tree, smallest that covers the brief

```
ahto [global flags] [--lake DIR]
  crawl <url|path>...         fetch and index repositories                       P1
  repo list                   repositories in the lake                           P1
  repo show <repo>            remotes, refs of the last snapshot, last runs      P1
  repo rm <repo>              remove a repository (objects stay until gc)        P1
  files <repo>                files at a ref or commit                           P2
  inspect <repo> <what>       one object, ref or path                            P2
  history <repo> [path]       commits, optionally of one path                    P2
  query sql|file|explain|tables|schema|export                                    P1 (sql, tables), P2
  storage status|compact|gc|verify                                               P2 (status P1)
  index <repo>                run analysis on blobs                              P3
  code symbols|imports|refs|calls|comments|lineage <repo>                        P3, lineage P5
  search <pattern>            text search                                        P3
  serve                       existing, unchanged                                existing
  mcp tools                   existing output, new name                          P1
  mcp-tools                   hidden alias of mcp tools                          existing
  config                      existing                                           existing
  doctor                      checks Git, the lake and the linked DuckDB         P1
  version                     ahto, Go, Git, DuckDB, schema version              P1
  completion bash|zsh|fish    shell completion                                   P1
```

`graph` is dropped: the commit graph is `history --graph` and calls are `code calls`. A
separate command would duplicate both.

`--lake DIR` is a global flag that sets `lake.dir` through the flag layer that `Before[T]`
already applies, like `--log-level`.

### Flags

`crawl <url|path>...`:

| Flag | Meaning |
|---|---|
| `--branch NAME` (repeatable, glob) | `refs/heads/NAME` |
| `--tag NAME` (repeatable, glob) | `refs/tags/NAME` |
| `--ref REF` (repeatable, glob) | a full ref name such as `refs/notes/commits` |
| `--commit OID` (repeatable) | a commit that may not be at any ref |
| `--all-branches` | every `refs/heads/*` |
| `--baseline default\|none\|REF` | the ref that "current" views use; default is the default branch |
| `--depth N` | `0` complete history (default), `N` shallow |
| `--object-format sha1\|sha256` | only for an empty remote, where the format cannot be seen |
| `--no-fsck` | turn off object checks for this crawl; recorded in `crawl_runs` |
| `--as REPO` | attach the URL to an existing repository, or force a new one with `--as new` |
| `--lock-timeout D` | wait up to D for the lake lock; default 0, fail at once |
| `--dry-run` | ls-remote and selection only; print what would be fetched |
| `-j N` | repositories crawled in parallel (fetch in parallel, publish one at a time) |

Query and read commands take `--repo`, `--at REF|OID` and `--snapshot ID` where they apply.

### Output

- `-o, --output text|json|jsonl|csv` on every command that prints records; `text` is the
  default. Parquet output is only `query export`, where a file path is given.
- Errors go to stderr through the existing logger. Logs never contain a credential (see
  [Security](#security)).
- Exit codes: `0` success, `1` failure, `2` usage error (urfave), `75` lake locked
  (`ErrLocked`, EX_TEMPFAIL).
- `crawl` prints one summary per repository: repo id, snapshot id, refs selected, new
  commits, trees, blobs and tags, and whether the run was `published` or `unchanged`.

## Ingestion algorithm and ref semantics

### Ref discovery

Every crawl starts with:

```
git ls-remote --symref <url> HEAD 'refs/heads/*' 'refs/tags/*' [--ref patterns]
```

The output gives the advertised refs, their object ids, the peeled `^{}` ids of annotated
tags, and the HEAD state. The object format comes from the id length: 40 hex digits is SHA-1,
64 is SHA-256. Whether the pattern arguments filter exactly as written here is checked by a
Phase 1 test (`TestLsRemotePatterns`); the local check was blocked on 2026-11-23 and is not
verified.

HEAD states:

| ls-remote output | State | Behavior |
|---|---|---|
| `ref: refs/heads/X TAB HEAD` then `OID TAB HEAD` | normal | the default branch is X |
| `OID TAB HEAD`, no `ref:` line | detached | the baseline is that commit; it is fetched by id |
| nothing at all | empty | a snapshot with no refs is recorded; exit 0 |
| refs but no HEAD line | dangling (unborn) | error, unless `--branch`, `--ref`, `--tag`, `--commit` or `--baseline=none` is given |

ahto never assumes `main` or `master`. With no HEAD there is no default branch, and the
command says so.

### Selection

`selectRefs` is a pure function of the advertisement and the flags, so it is tested without
Git:

1. No selection flag: the default branch.
2. Otherwise the union of `--branch`, `--tag`, `--ref`, `--all-branches` and `--commit`.
3. The baseline is added: `default` adds the default branch (an error when there is none),
   `REF` must be advertised, `none` adds nothing.
4. A glob that matches nothing is an error; `--all-branches` on a repository with no
   branches is not.
5. The result is sorted by ref name; duplicates collapse.

Every advertised ref is recorded in `refs`, selected or not, with a `selected` flag. Only
selected refs are fetched.

### Fetch

The mirror is `<lake>/git/<repo_id>.git`, created with
`git init --bare --object-format=<fmt> --template=` (no hooks or sample files copied). Selected
refs are fetched with explicit, forced refspecs into a namespace ahto owns:

```
git --git-dir=<mirror> fetch --no-tags --prune --no-write-fetch-head \
    --no-recurse-submodules --no-auto-gc --no-auto-maintenance [--depth N] \
    <url> +refs/heads/X:refs/ahto/remote/<remote_id>/heads/X ...
```

- The refs as fetched (read back with `for-each-ref`) are the truth. If a ref moved between
  `ls-remote` and `fetch`, the fetched id wins and the run notes it.
- `--commit OID` fetches the id directly (servers that allow fetching any reachable id). If
  the server refuses, ahto fetches all heads and checks that the commit arrived; if not, the
  crawl fails and names the commit.
- After fetch, ahto creates `refs/ahto/keep/<oid>` for every fetched tip with one
  `git update-ref --stdin -z`. Keep refs stop a later `--prune` and Git's garbage collection
  from deleting history that was force-pushed away. Pruning keep refs is Phase 4.
- `refs/pull/*` and other provider refs are not fetched unless named with `--ref`.

### Baseline and branches

- "Current" views (`files`, `code` with no `--at`, `search`) use the baseline ref of the last
  snapshot. `--baseline=none` makes them require `--at`.
- Branches are compared, never merged: `repo show` prints ahead and behind counts of each
  selected branch against the baseline with `git rev-list --left-right --count base...ref`.
- A query over "all branches" is a query over the union of commits that selected refs reach
  (`repo_commits`), with each object once.

### Ref updates and force-pushes

For each crawl, every selected ref is compared with the same ref in the previous snapshot of
the repository:

| Old | New | Kind |
|---|---|---|
| absent | present | `created` |
| present | absent | `deleted` |
| A | B, `git merge-base --is-ancestor A B` true | `fast_forward` |
| A | B, not an ancestor | `forced` |

Unchanged refs are not written. Commits that were pushed and force-pushed away between two
crawls were never fetched, so ahto cannot see them; the docs say so.

### The crawl, step by step

1. Take the lake lock (fail fast with `ErrLocked`, or wait `--lock-timeout`). Run recovery.
2. Normalize the URL and find or create the repository and remote (see
   [Incremental and dedup design](#incremental-and-dedup-design)).
3. `ls-remote --symref`; select refs; compute the snapshot id.
4. If the snapshot id equals the last one for this repository and every selected tip is in
   the manifest's complete tips: write only a `crawl_runs` row with status `unchanged`,
   publish and stop.
   A shallow crawl cannot stop here: its tips are never complete, and another depth brings
   commits with the same refs. It runs steps 5 to 8, and when they give no row, no new id
   and the same repository state it is `unchanged` too (2026-12-23). A scheduled crawl that
   is unchanged publishes nothing, not even the row. Until then a scheduled sync of a
   repository crawled with `--depth` published an empty manifest every time, and a gateway
   builds its indexes anew for each manifest: on one gateway 421 of the 921 manifests of two
   days were such ones, all of golang/go at depth 1.
5. Fetch the selected refs; create keep refs.
6. List new objects (initial crawl: `cat-file --batch-all-objects --unordered`; later crawls:
   `rev-list --objects --no-object-names <new tips> --not <complete tips>`), then drop ids the
   seen index already has.
7. Read the new objects through one `cat-file --batch-command --buffer` stream: `contents` for
   commits, trees and tags; `info` for blobs, and `contents` when the size is at most
   `lake.limits.blob_scan_bytes`.
8. Parse each object and write rows to streaming Parquet writers under `runs/<run_id>/`.
9. Phase 2 on: compute `changes` with `diff-tree --stdin` for the new commits, then
   `file_versions` and language rows.
10. Merge the new ids into new seen index files.
11. Publish (see [Storage layout](#storage-layout-transactions-and-recovery)), release the
    lock.

## History and evolution design

### What is complete history

For the selected refs at `--depth 0`, ahto stores every commit, tree, blob and annotated tag
they reach: the full DAG with all parents of merges (`commit_parents`), every tree and entry,
every blob's metadata, and tags with their targets. Nothing is sampled.

### Modes

| Mode in the brief | Decision | Why |
|---|---|---|
| reachable | dropped as a mode | equals full for a fetched mirror |
| full | the default, `--depth 0` | |
| snapshot | `--depth 1` | one commit per ref, its trees and blobs |
| shallow | `--depth N` | tips of a shallow crawl are not used as complete negatives |

A fetch transfers only objects reachable from the refspecs, and a fresh mirror has nothing
else. So "all objects in the mirror" and "all objects reachable from selected refs" are the
same set, except for objects kept alive by keep refs, which are history the lake already
has. `--depth N` followed by `--depth 0` runs `fetch --unshallow`.

At the shallow boundary, `commit_parents` still lists the parents from the commit object,
and `repo_commits.shallow` marks the boundary commit, so a query can tell "no parent" from
"parent not fetched".

### Objects and their details

- **Merges:** all parents are rows of `commit_parents` with their order (`idx` 0 is the
  first parent).
- **Annotated tags:** rows of `tags`; a tag of a tag is a tag row whose `target_type` is
  `tag`. `refs.peeled_oid` holds the final target from `ls-remote`.
- **Trees and modes:** `tree_entries.mode` is the six-digit octal string Git prints
  (`100644`, `100755`, `120000`, `040000`, `160000`) and `kind` names it (`file`, `exec`,
  `symlink`, `tree`, `gitlink`, `other`). A raw mode that is zero-padded or not in the fsck
  list is kept as written and flagged in `trees.fsck_flags`.
- **Symlinks:** mode `120000`; the target is the blob content and is recorded as
  `file_versions.symlink_target` (Phase 2). ahto never follows a symlink: there is no
  checkout.
- **Gitlinks and submodules:** a `160000` entry holds a commit id of another repository; it is
  recorded, never fetched. `.gitmodules` blobs are parsed into `submodules` as data (Phase 2).
  Submodule commands never run.
- **LFS:** a blob under 1024 bytes that starts with the LFS `version` line is parsed as a
  pointer: `blobs.lfs_oid` and `blobs.lfs_size`. LFS objects are not fetched.
- **SHA-1 and SHA-256:** the mirror is created in the remote's format; ids are lowercase hex
  of 40 or 64 characters; `repositories.object_format` records it. The two formats never mix
  in one repository. They can share a lake: ids of different lengths never collide, and each
  format has its own seen index files. SHA-1 and SHA-256 interop (Git 2.52 on) is not used.
- **Renames and copies:** derived data, not history. `changes` holds exact add, delete and
  modify rows from `--no-renames`. Rename and copy detection is O(N²) per commit and depends
  on a threshold and `diff.renameLimit`, so it goes into `change_renames` (Phase 4) with the
  method and Git version that produced it, and never changes `changes`.
- **Force-pushes and rewritten history:** old objects stay in the lake (they are facts that
  were observed), keep refs keep them in the mirror, `ref_updates` records the `forced`
  update, and the new snapshot shows the refs as they are now.

### Changes

`changes` (Phase 2) is computed for every new commit against its first parent, and for root
commits against the empty tree:

```
git --git-dir=<mirror> diff-tree --stdin -r --root -z --raw --no-renames \
    --no-ext-diff --no-textconv
stdin:  <commit> <first-parent>     for a commit with parents
        <commit>                    for a root commit (--root diffs it against the empty tree)
```

The commit-pair form prints each commit id before its rows, so one stream serves all
commits. Diffs against the other parents of a merge are opt-in (`lake.history.all_parents`).
The exact `-z` framing of the header is pinned by a parser test against Git's output in
Phase 2.

The golang/go measurement (295,968 rows) excludes merges; the 534 first-parent merge diffs
add rows that were not measured.

### Files at a snapshot

There is no table of files per commit. Files at a commit are the recursive walk of its tree:

```sql
CREATE MACRO files_at(root) AS TABLE
WITH RECURSIVE walk(tree_oid, prefix) AS (
  SELECT root, ''
  UNION ALL
  SELECT e.target_oid, w.prefix || e.name || '/'
  FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
  WHERE e.kind = 'tree'
)
SELECT w.prefix || e.name AS path, e.mode, e.kind, e.target_oid AS oid
FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
WHERE e.kind <> 'tree';
```

A materialized `tree_files` table is added only if benchmark B6 shows `files_at` is more than
10 times slower than `git ls-tree -r` on the mirror.

### Symbol lineage (Phase 5)

Lineage is an inference, stored with how it was inferred and how sure it is. For each
`changes` row with status `M` (and each `change_renames` row), the symbols of the old blob
are matched to the symbols of the new blob:

| Method | Rule | Confidence |
|---|---|---|
| `same_name` | same kind and same qualified name (container plus name) in the same path | 0.95 |
| `same_body` | same `body_hash`, different name, same path | 0.85 |
| `moved` | same `body_hash` and name, different path in the same commit | 0.80 |
| `renamed_file` | `same_name` across a `change_renames` pair; confidence times the rename score | score × 0.95 |
| `similar` | token Jaccard similarity at least 0.6 of bodies of the same kind | the similarity × 0.8 |

Confidence values are starting points, calibrated in Phase 5 against hand-labelled pairs
from golang/go (see [Open questions](#open-questions-and-risks)). A symbol matched by an
earlier rule is not matched again. Unmatched old symbols are `deleted`, unmatched new ones
`added`. Every row names `parser_version_id`, so a parser change never mixes with old
lineage.

## Schema specification

### Conventions

- Types are DuckDB logical types as seen through `read_parquet`. Physical Parquet types:
  `VARCHAR` is BYTE_ARRAY with the STRING annotation, `BLOB` is BYTE_ARRAY, `BIGINT` INT64,
  `INTEGER` INT32, `SMALLINT` INT32 with INT(16), `BOOLEAN`, `DOUBLE`, `UUID`
  FIXED_LEN_BYTE_ARRAY(16) with the UUID annotation. If parquet-go's UUID mapping does not
  round-trip through DuckDB (Phase 1 test), UUIDs are `VARCHAR`.
- **Object ids** are lowercase hex `VARCHAR`, 40 or 64 characters. Hex is what users paste and
  what Git prints; after dictionary and zstd compression the size difference against 20-byte
  binary is expected to be small, and benchmark B6 measures joins on both before the choice
  is final for Phase 2.
- **Bytes rule** for text that Git does not require to be UTF-8 (messages, names, paths):
  the `VARCHAR` column holds the value when it is valid UTF-8, else it is NULL and the
  `_raw` `BLOB` column holds the bytes. Exactly one of the two is set.
- **Time:** Git stores seconds and a zone offset. Columns `*_ts BIGINT` (Unix seconds, exact,
  any value Git accepts) and `*_tz SMALLINT` (offset in minutes). Views add `TIMESTAMPTZ`
  columns.
- **Ids:** `repo_id`, `remote_id` and `run_id` are UUID version 7 from the standard library,
  so they sort by creation time. `snapshot_id` and `parser_version_id` are content hashes.
- **Partitioning:** no Hive partitioning in Phases 1 to 3. Object ids are random, so partition
  folders would not prune, and repository folders would make many small files. Each run
  writes one or more files per table; compaction rewrites them sorted by key. Files carry
  `KV_METADATA` keys `ahto.table`, `ahto.schema_version`, `ahto.run_id`.
- **Format:** Parquet, zstd, 122,880 rows per row group at crawl time (DuckDB's default),
  larger after compaction.
- **Dedup:** global object tables get a row only for an id the seen index does not have, so a
  row is written once per lake. Repo-scoped tables get one row per (repo, key).
- **Cardinality** figures for golang/go are measured unless labelled "estimate". Linux
  estimates scale the golang/go per-commit ratios by 1,508,063 / 73,706 = 20.46. That mixes
  Linux's default branch with all golang/go refs, and the 9.996 million objects of Linux 6.8
  suggest fewer objects than the estimate, so Linux figures are upper estimates.

### repositories (repo-scoped, P1)

| Column | Type | Notes |
|---|---|---|
| repo_id | UUID | key |
| identity_key | VARCHAR | host and path, see URL normalization |
| display_name | VARCHAR | `host/path` |
| object_format | VARCHAR | `sha1` or `sha256` |
| created_run | UUID | |
| removed_run | UUID | NULL unless `repo rm` |
| row_seq | BIGINT | manifest sequence of this row |

- Identity: `repo_id`. A change appends a row; the view takes the row with the largest
  `row_seq` per `repo_id`.
- Cardinality: one row per repository plus one per change.
- Access: by `repo_id`, by `identity_key`. Incremental: a row on create and on remove.

### remotes (repo-scoped, P1)

| Column | Type | Notes |
|---|---|---|
| remote_id | UUID | key |
| repo_id | UUID | |
| url | VARCHAR | normalized, never with credentials |
| scheme | VARCHAR | `https`, `ssh`, `git`, `http`, `file` |
| host | VARCHAR | lowercase; empty for `file` |
| path | VARCHAR | |
| first_run | UUID | |

- Unique (`repo_id`, `url`). Cardinality: one to a few per repository.

### crawl_runs (repo-scoped, P1)

| Column | Type | Notes |
|---|---|---|
| run_id | UUID | key, time-ordered |
| repo_id, remote_id | UUID | |
| started_ts, finished_ts | BIGINT | Unix microseconds |
| status | VARCHAR | `published` or `unchanged` |
| snapshot_id | VARCHAR | |
| selection | VARCHAR | the flags as JSON |
| depth | INTEGER | |
| fsck | BOOLEAN | false when `--no-fsck` |
| ahto_version, git_version | VARCHAR | |
| schema_version | INTEGER | |
| manifest_seq | BIGINT | the manifest that published it |
| new_commits, new_trees, new_blobs, new_tags | BIGINT | |

- A failed run publishes nothing, so it has no row; its log stays under `runs/` until
  recovery. Cardinality: one per crawl of a repository.

### snapshots (global, content-addressed, P1)

| Column | Type | Notes |
|---|---|---|
| snapshot_id | VARCHAR | SHA-256 hex of the canonical ref list |
| object_format | VARCHAR | |
| head_state | VARCHAR | `normal`, `detached`, `empty`, `dangling` |
| head_target | VARCHAR | the default branch name, the commit of a detached HEAD, or NULL |
| ref_count | INTEGER | |

- The canonical ref list is the sorted lines `name NUL target NUL peeled NUL selected NUL
  fetched`, plus the HEAD state. Two crawls that saw the same refs share one snapshot, so an
  unchanged recrawl writes only a `crawl_runs` row.
- Cardinality: at most one per crawl; usually far fewer.

### refs (per snapshot, P1)

| Column | Type | Notes |
|---|---|---|
| snapshot_id | VARCHAR | |
| name | VARCHAR | with `name_raw BLOB` by the bytes rule |
| target_oid | VARCHAR | as advertised |
| peeled_oid | VARCHAR | for annotated tags, else NULL |
| selected | BOOLEAN | |
| fetched_oid | VARCHAR | what fetch got; NULL when not selected |
| target_type | VARCHAR | `commit`, `tag`, `tree`, `blob`; NULL when not fetched |

- Key (`snapshot_id`, `name`). HEAD is in `snapshots`, not here.
- Cardinality: golang/go 65 + 502 = 567 per snapshot; Linux 1 + 955 = 956 per snapshot.
  Written only with a new snapshot.

### ref_updates (repo-scoped, P1)

| Column | Type | Notes |
|---|---|---|
| run_id | UUID | |
| repo_id | UUID | |
| name | VARCHAR | |
| old_oid, new_oid | VARCHAR | NULL for created or deleted |
| kind | VARCHAR | `created`, `deleted`, `fast_forward`, `forced` |

- Key (`run_id`, `name`). Cardinality: refs that changed between crawls; the first crawl
  writes `created` for every selected ref.

### commits (global, P1)

| Column | Type | Notes |
|---|---|---|
| commit_oid | VARCHAR | key |
| tree_oid | VARCHAR | |
| parent_count | SMALLINT | |
| author_name, author_email | VARCHAR | decoded to UTF-8 by the commit's `encoding` header, else as ISO-8859-1 (2026-11-27); `author_raw BLOB` keeps the whole ident line when it was decoded or is malformed |
| author_ts, author_tz | BIGINT, SMALLINT | |
| committer_name, committer_email, committer_raw | VARCHAR, VARCHAR, BLOB | as author |
| committer_ts, committer_tz | BIGINT, SMALLINT | |
| message | VARCHAR | with `message_raw BLOB` |
| encoding | VARCHAR | the `encoding` header, else NULL |
| signature | VARCHAR | `none`, `gpg`, `ssh`, `x509`, `unknown` (from `gpgsig` or `gpgsig-sha256`) |
| has_mergetag | BOOLEAN | |
| extra_headers | VARCHAR | names of other headers, comma-separated, else NULL |
| size | INTEGER | object size in bytes |

- Signatures are not stored; the object is in the mirror.
- Sort: `commit_oid`. Cardinality: golang/go 73,706; Linux about 1.51 million (default
  branch, published count).
- Access: by id, joins to parents, time range scans. Incremental: new ids only.

### commit_parents (global, P1)

| Column | Type | Notes |
|---|---|---|
| commit_oid | VARCHAR | |
| idx | SMALLINT | 0 is the first parent |
| parent_oid | VARCHAR | |

- Key (`commit_oid`, `idx`). Cardinality: golang/go 73,706 − 1 root + 534 extra merge
  parents = 74,239 (estimate, assuming two parents per merge); Linux about 1.52 million
  (estimate).

### repo_commits (repo-scoped, P1)

| Column | Type | Notes |
|---|---|---|
| repo_id | UUID | |
| commit_oid | VARCHAR | |
| first_run | UUID | the crawl that first reached it |
| shallow | BOOLEAN | a shallow boundary in this repository |

- Which commits each repository reached. It is what makes global object tables scoped.
- Key (`repo_id`, `commit_oid`). Cardinality: golang/go 73,706; a fork adds one row per
  commit it shares.
- There is no per-ref membership table (refs × commits, up to 567 × 73,706 = 41.8 million
  rows for golang/go, estimate); "which branches contain X" is a recursive query or
  `git branch --contains` on the mirror.

### tags (global, P1)

| Column | Type | Notes |
|---|---|---|
| tag_oid | VARCHAR | key |
| target_oid | VARCHAR | |
| target_type | VARCHAR | |
| name | VARCHAR | with `name_raw` |
| tagger_name, tagger_email, tagger_raw, tagger_ts, tagger_tz | | NULL when there is no tagger |
| message | VARCHAR | with `message_raw` |
| signature | VARCHAR | as commits |

- Not in the brief's list; needed for annotated tags. Cardinality: golang/go 0; Linux at
  most 955 (estimate).

### trees (global, P1)

| Column | Type | Notes |
|---|---|---|
| tree_oid | VARCHAR | key |
| entry_count | INTEGER | |
| size | INTEGER | raw bytes |
| fsck_flags | VARCHAR | e.g. `hasDotgit,zeroPaddedFilemode`, else NULL |

- Cardinality: golang/go 398,291; Linux about 8.15 million (estimate, 398,291 × 20.46).

### tree_entries (global, P1)

| Column | Type | Notes |
|---|---|---|
| tree_oid | VARCHAR | |
| name | VARCHAR | with `name_raw BLOB` |
| mode | VARCHAR | six-digit octal |
| kind | VARCHAR | `file`, `exec`, `symlink`, `tree`, `gitlink`, `other` |
| target_oid | VARCHAR | |

- Key (`tree_oid`, `name`). Written once per new tree.
- Sort: `tree_oid`, then Git's entry order. The largest table.
- Cardinality: golang/go 23,052,692; Linux about 472 million (estimate, 23,052,692 × 20.46).
- Access: `files_at`, "which trees contain blob X" (scan on `target_oid`).

### blobs (global, P1)

| Column | Type | Notes |
|---|---|---|
| blob_oid | VARCHAR | key |
| size | BIGINT | |
| scanned | BOOLEAN | false when larger than `blob_scan_bytes` |
| is_binary | BOOLEAN | go-enry `IsBinary` on the content; NULL when not scanned |
| utf8_valid | BOOLEAN | NULL when not scanned |
| line_count | BIGINT | newline count, plus one for a last line without a newline; NULL for binary |
| lfs_oid | VARCHAR | the pointer's sha256, else NULL |
| lfs_size | BIGINT | else NULL |

- In Phase 1 `is_binary` uses Git's rule (a NUL in the first 8,000 bytes), the same rule
  go-enry uses (not verified line by line); go-enry arrives in Phase 2.
- Cardinality: golang/go 258,669; Linux about 5.29 million (estimate).

### blob_contents (global, P2, optional)

| Column | Type | Notes |
|---|---|---|
| blob_oid | VARCHAR | key |
| text | VARCHAR | the content; only valid UTF-8, not binary, at most `lake.content.max_bytes` |

- `lake.content.scope`: `baseline` (default; blobs of the baseline tree), `all`, `none`.
  golang/go `baseline` is at most 16,513 rows.

### file_versions (global, P2)

| Column | Type | Notes |
|---|---|---|
| path | VARCHAR | with `path_raw` |
| blob_oid | VARCHAR | |
| mode | VARCHAR | |
| language | VARCHAR | go-enry; NULL when unknown |
| is_vendor, is_generated, is_test, is_documentation | BOOLEAN | go-enry |
| symlink_target | VARCHAR | for `120000`, else NULL |
| role | VARCHAR | `src/filerole`; NULL in a lake crawled before 2026-11-24, `file_role()` gives it |

- Key (`path`, `blob_oid`, `mode`). Built from the new side of `changes` rows and from the
  whole tree of root commits.
- Cardinality: golang/go 266,398 (measured distinct path and blob in changes); Linux about
  5.45 million (estimate).

### changes (global, P2)

| Column | Type | Notes |
|---|---|---|
| commit_oid | VARCHAR | |
| parent_idx | SMALLINT | 0 first parent; NULL for a root commit |
| status | VARCHAR | `A`, `D`, `M`, `T` |
| path | VARCHAR | with `path_raw` |
| old_mode, new_mode | VARCHAR | |
| old_oid, new_oid | VARCHAR | NULL on the absent side |

- Key (`commit_oid`, `parent_idx`, `path`). Global because a diff is a function of two trees.
- Cardinality: golang/go 295,968 for non-merge commits; Linux about 6.06 million (estimate).

### change_renames (global, P4)

`commit_oid`, `parent_idx`, `status` (`R` or `C`), `old_path`, `new_path`, `score SMALLINT`,
`method VARCHAR` (for example `diff-tree -M50% -C renameLimit=1000`), `git_version`. Key
(`commit_oid`, `parent_idx`, `new_path`, `method`).

### submodules (global, P2)

`gitmodules_blob_oid`, `name`, `path`, `url` (normalized, credentials stripped), `branch`.
Key (`gitmodules_blob_oid`, `name`).

### languages (dimension, P2)

`language VARCHAR` key, `type VARCHAR` (programming, markup, data, prose), `grp VARCHAR`,
`linguist_version VARCHAR`. Written from go-enry's data once per ahto build; a few hundred
rows (count not verified).

### lines

Not a table. One row per line would be about 77.6 million rows for golang/go history
(estimate: 258,669 blobs × an assumed 300 lines per blob; the 300 is an assumption) and about
1.6 billion for Linux (estimate, same assumption), while the bytes are already in the mirror.
Line counts are `blobs.line_count`; line text comes from `blob_contents` or the mirror;
search uses `git grep` on the mirror or `blob_contents`.

### Analysis tables (P3)

Built for Go on 2026-11-23 with other columns; the column changes are listed in
[Built (Phase 3 for Go)](#built-phase-3-for-go-2026-11-23), and `ahto query tables` lists
the columns as built.

All analysis rows are keyed by `blob_oid` and `parser_version_id`: a blob is analyzed once
per parser version, whichever path or commit holds it. Spans are byte offsets plus 1-based
lines.

`comments`:

| Column | Type | Notes |
|---|---|---|
| blob_oid, parser_version_id | VARCHAR | |
| idx | INTEGER | order in the file |
| kind | VARCHAR | `line`, `block`, `doc` |
| start_byte, end_byte, start_line, end_line | INTEGER | |
| text | VARCHAR | at most 4 KiB |
| truncated | BOOLEAN | |
| symbol_idx | INTEGER | the symbol a doc comment belongs to, else NULL |

`symbols`:

| Column | Type | Notes |
|---|---|---|
| blob_oid, parser_version_id | VARCHAR | |
| idx | INTEGER | |
| kind | VARCHAR | from `@definition.<kind>`: function, method, class, interface, type, constant, variable, module, ... |
| name | VARCHAR | |
| container | VARCHAR | enclosing symbol names joined with `.`, else NULL |
| start_byte, end_byte, start_line, end_line | INTEGER | |
| name_start_byte | INTEGER | |
| name_line | INTEGER | the line of `name_start_byte`: the declaration's own line, after its doc comment and any attribute, annotation or decorator (`#[track_caller]`, `@Override`, `@property`). NULL in rows parsed before it was added (2026-12-03); queries then fall back to the line after the doc comment |
| body_hash | VARCHAR | FNV-1a 64 (`hash/fnv`) of the body with whitespace runs collapsed, hex |
| doc | VARCHAR | `@doc` text, at most 4 KiB |

`imports`: `blob_oid`, `parser_version_id`, `idx`, `kind` (`import`, `include`, `require`,
`use`), `path VARCHAR` (as written), `alias VARCHAR`, `start_line INTEGER`.

`references`:

| Column | Type | Notes |
|---|---|---|
| blob_oid, parser_version_id | VARCHAR | |
| idx | INTEGER | |
| kind | VARCHAR | from `@reference.<kind>`: call, type, class, implementation, ... |
| name | VARCHAR | |
| start_byte, end_byte, start_line | INTEGER | |
| resolution | VARCHAR | `none`, `local` (locals.scm, same scope), `same_file` (a symbol of the same blob by name), `import_name` (matches an import alias) |
| target_symbol_idx | INTEGER | for `local` and `same_file`, else NULL |
| confidence | DOUBLE | `local` 0.9, `same_file` 0.6, `import_name` 0.5, `none` 0 |

`call_candidates` is a view: `references` where `kind = 'call'`. There is no verified call
graph. A verified one needs a type checker per language (for Go, `go/types` over a whole
module at one commit), which is outside this plan.

`analysis_runs` (the cache):

| Column | Type | Notes |
|---|---|---|
| blob_oid | VARCHAR | |
| language | VARCHAR | |
| parser_version_id | VARCHAR | |
| config_hash | VARCHAR | hash of the analysis settings that change output |
| status | VARCHAR | `ok`, `parse_errors`, `error`, `timeout`, `skipped_binary`, `skipped_size`, `skipped_vendor`, `skipped_generated` |
| error_nodes | INTEGER | tree-sitter ERROR and MISSING nodes |
| error | VARCHAR | |
| duration_us | BIGINT | |
| run_id | UUID | |

Key and cache key: (`blob_oid`, `language`, `parser_version_id`, `config_hash`). A blob with a
row for the current key is not analyzed again.

`parser_versions`:

| Column | Type | Notes |
|---|---|---|
| parser_version_id | VARCHAR | SHA-256 hex of the other columns |
| language | VARCHAR | |
| backend | VARCHAR | `go-tree-sitter` today; the registry allows another |
| backend_version | VARCHAR | Go module version |
| abi_version | INTEGER | |
| grammar_name, grammar_version | VARCHAR | |
| query_hash | VARCHAR | SHA-256 of the tags, locals and comment query files |
| analysis_version | INTEGER | ahto's own extraction code version, bumped on output changes |

Analysis cardinality is analyzed blobs times rows per blob. For golang/go at most 258,669
blobs are analyzed; with an assumed 20 symbols per blob that is at most 5.2 million symbol rows
(estimate; benchmark B8 measures the real average). Measured 2026-11-23: 177,491 Go blobs
parsed, 14.8 million symbols (83 per blob), 62.4 million symbol_refs, 59.1 million calls,
39.5 million comments, 1.09 million imports and 1.04 billion syntax nodes.

`symbol_lineage` (P5): `commit_oid`, `parent_idx`, `old_blob_oid`, `old_symbol_idx`,
`new_blob_oid`, `new_symbol_idx`, `outcome` (`matched`, `added`, `deleted`), `method`,
`confidence DOUBLE`, `parser_version_id`.

### Size of a per-commit file list, for the record

golang/go: 567,332,465 rows (measured), 24.6 times `tree_entries`. Linux: at least
1,508,063 commits × 7,697 files per commit (the golang/go average) = 11.6 billion rows
(estimate, a lower bound since Linux trees are larger). This is why the plan has none.

## Incremental and dedup design

### URL normalization and identity

`NormalizeURL` returns the fetch URL (credentials stripped) and the identity key:

1. Trim spaces; reject control characters and NUL.
2. A path with no scheme and no scp-like colon (or `file://`) is local: made absolute and
   cleaned. Identity key `file:` plus the path.
3. scp-like syntax (`[user@]host:path` with no slash before the first colon) becomes
   `ssh://[user@]host/path`, as Git reads it.
4. `transport::address` (remote helpers, including `ext::`) is rejected.
5. Parse as a URL: lowercase scheme and host, drop the default port (https 443, http 80,
   ssh 22, git 9418), resolve dot segments, uppercase percent escapes, decode escapes of
   unreserved characters (the rules of Git's `url_normalize`).
6. Userinfo is removed from the fetch URL and handed to the credential path (see
   [Security](#security)). It is never stored.
7. The identity key is host plus path with a trailing `/` and then a trailing `.git` removed.
   The scheme is not part of it, so `https://github.com/golang/go` and
   `git@github.com:golang/go.git` are one repository with two remotes. Path case is kept.
8. `insteadOf` is not applied (global config is off). `--as` overrides identity when the rule
   is wrong for a host.

### Dedup across repositories and branches

- Global object tables hold each id once per lake. The seen index answers "do we have it".
- Each repository has its own mirror, so a fork is fetched in full by Git, but its objects
  that the lake already has are dropped before parsing. Mirrors sharing objects through
  alternates is an open question (Phase 4).
- `repo_commits` records membership; refs record tips.

### The seen index

One file per object kind and hash length, `index/<kind>-<sha1|sha256>-<seq>.seen`:

| Offset | Field |
|---|---|
| 0 | magic `AHTOSEEN` (8 bytes) |
| 8 | version, uint16, 1 |
| 10 | hash length, uint8 (20 or 32) |
| 11 | kind, uint8 (commit, tree, blob, tag) |
| 12 | count, uint64 |
| 20 | fanout, 256 × uint64: number of ids whose first byte is at most i |
| 2068 | sorted binary ids, count × hash length |

- Lookup: fanout bucket, then binary search. The file is memory-mapped on unix
  (`syscall.Mmap`) and read with `ReadAt` elsewhere.
- At publish the old file and the sorted new ids are merged into a new file in one streaming
  pass; the manifest names it; the old one is deleted by recovery later.
- Size: golang/go trees 398,291 × 20 bytes = 7.97 MB; Linux trees about 163 MB (estimate).
  Rewriting it every crawl is linear in the lake; B3 measures it, and a base plus deltas
  layout replaces it only if B3 shows the rewrite dominates.
- `storage verify` checks that each seen file equals the set of ids in its table.

### Listing new objects

- **Initial crawl** of a repository whose fresh mirror holds only selected refs:
  `git cat-file --batch-all-objects --batch-check='%(objectname) %(objecttype) %(objectsize)'
  --unordered`. Unordered is pack order, which reads faster.
- **Later crawls:** `git rev-list --objects --no-object-names <new tips> --not <complete
  tips>`. Complete tips are the published, non-shallow tips of this repository, listed in the
  manifest. `rev-list` may list objects the lake already has (it stops at commits, not at
  every shared tree), so the seen index filters its output.
- **Reading:** one `git cat-file --batch-command --buffer` process. ahto writes `info <oid>`
  or `contents <oid>` lines and a `flush` every 1,000 commands, then reads the answers in
  order. This bounds the pipe buffers on both sides.

### Idempotency

- A crawl with no ref change writes one `crawl_runs` row and nothing else (snapshot ids are
  content hashes).
- A crawl repeated after a crash redoes the same work: the mirror may be ahead of the lake,
  but the negatives come from the manifest, and rows already published are filtered by the
  seen index.
- Property test: for a generated history, crawling it in k steps gives the same rows as one
  crawl of the end state (`TestIncrementalEqualsFull`), ignoring `run_id` and `first_run`.

### Concurrent crawls

One writer per lake. `crawl -j N` fetches N repositories in parallel (fetch is the slow part)
and publishes them one at a time inside the process. Two `ahto` processes on one lake: the
second fails at once with `ErrLocked` (exit 75) or waits `--lock-timeout`. Readers take no
lock. Publishing from several processes with an optimistic manifest check is Phase 4.

### Rewritten history and garbage collection

- Rewritten history: see [force-pushes](#ref-updates-and-force-pushes). Old objects stay;
  `repo_commits` keeps their membership; a view `reachable_now(repo)` walks from the current
  snapshot's tips.
- Mirror maintenance: `gc.auto=0`, so Git never collects during a crawl. `storage gc` runs
  `git gc` on each mirror under the lake lock; keep refs make it safe.
- Lake garbage collection (Phase 2): files that no retained manifest names are deleted.
  Deleting objects that no repository reaches (after `repo rm` or keep-ref pruning) is
  Phase 4, by a reachability pass over `repo_commits`, refs and keep refs.

### Analysis cache key

(`blob_oid`, `language`, `parser_version_id`, `config_hash`), where `parser_version_id` hashes
the backend, its version, the ABI version, the grammar and its version, the query file hash
and ahto's analysis version. A new grammar version re-analyzes only that language.

## Storage layout, transactions and recovery

### Layout

```
<lake>/
  LAKE                      marker: {"lake_id": "<uuid>", "format": 1}
  lock                      flock target
  manifest/current          one line: the current manifest file name
  manifest/m-00000042.json  numbered manifests
  git/<repo_id>.git/        bare mirrors
  data/<table>/<seq>-<run_id>-<i>.parquet   immutable data files
  index/<kind>-<format>-<seq>.seen          seen index files
  runs/<run_id>/            staging of a run in progress, and its log
  tmp/                      scratch (query engines spill under the system temporary folder, see "Query engine spill folder")
```

`lake.dir` defaults to `$XDG_DATA_HOME/ahto/lake`, else `$HOME/.local/share/ahto/lake`. The
whole lake is opened through `os.Root`, so no name from a repository can leave it; paths from
repositories are never used as file names at all.

### Manifest

```json
{
  "format": 1,
  "schema_version": 1,
  "lake_id": "…",
  "seq": 42,
  "parent_seq": 41,
  "created_ts": 1795440000000000,
  "run_ids": ["…"],
  "tables": {
    "commits": [{"path": "data/commits/00000042-….parquet", "rows": 73706, "bytes": 0}]
  },
  "seen": {"commit-sha1": "index/commit-sha1-00000042.seen"},
  "repos": {
    "<repo_id>": {"last_snapshot": "…", "complete_tips": ["…"], "removed": false}
  },
  "checksum": "sha256 of the document with this field empty"
}
```

(The `…` and `0` values above stand for real values written by the crawl.)

### Publish, in order

1. Close every writer (the footer is written), fsync each staged file.
2. Rename each staged file into `data/<table>/` and each seen file into `index/`
   (`os.Root.Rename`, same file system).
3. Write `manifest/m-<seq>.json.tmp`, fsync, rename to `m-<seq>.json`, fsync `manifest/`.
4. Write `manifest/current.tmp`, fsync, rename over `current`, fsync `manifest/`. This rename
   is the commit point.
5. Delete `runs/<run_id>/`.

### Recovery

Run under the lock at the start of every writing command:

1. Read `current`. If it is missing or its manifest fails the checksum, use the highest
   numbered manifest that passes, and rewrite `current`.
2. Delete `runs/*` and `tmp/*` (a run in progress cannot exist: we hold the lock).
3. Delete files in `data/` and `index/` that neither of the last 2 manifests names and that
   are older than 1 hour. The grace period protects readers in other processes that opened an
   older manifest.
4. Delete manifests older than the last 2 and older than 1 hour.

Mirrors need no recovery: a fetch that died leaves Git's own state, and the next crawl
fetches again.

### Writers and memory

Rows stream into one `parquet.Writer[T]` per table per run. Memory is bounded by the row group
(122,880 rows) and the page buffers (256 KiB per column, parquet-go's default); for
`tree_entries` at about 100 bytes per row that is about 12 MiB per writer (estimate). A run
rolls to a new file at `lake.parquet.max_file_rows`. Nothing holds a whole table in memory.

### Schema versioning

- `SchemaVersion` (Go constant, starting at 1) is in every file's `KV_METADATA` and in the
  manifest.
- Adding a nullable column is a minor change: old files lack it, and views read with
  `union_by_name=true`, which fills NULL.
- Renaming, removing or retyping a column bumps the major version; `storage migrate`
  rewrites the files through DuckDB in one new manifest. ahto refuses to write to a lake with
  a newer schema version than it knows.

### Compaction

`storage compact [table]` rewrites a table's files into sorted files of about
512 MB with `COPY (SELECT * FROM read_parquet([...]) ORDER BY <key>) TO ...`, then publishes a
manifest that replaces the old file list. Phase 2 compacts when a table has more than 64
files; the policy is tuned in Phase 4. Since 2026-11-28 every sync also compacts the
tables of many small files itself (see "Sync compacts small files" below).

### Own manifest versus DuckLake

DuckLake solves the same problem with a catalog database. (Correction, 2026-11-23: DuckDB 2.0.0,
released on 2026-10-21, pairs with DuckLake 1.1, not 1.0; see study 0005.) With DuckDB linked into `ahto`,
cgo is no longer a reason against it, so the comparison is on merit:

- For DuckLake: snapshots, time travel and multiple writers come with it, and other DuckDB
  clients can read the lake by attaching the catalog.
- Against it, for now: DuckLake is a DuckDB extension. Whether it can be linked into the
  binary rather than installed at run time is not verified, and an install at run time
  breaks the packaging constraint (Architecture). It adds a second catalog next to the
  object model this RFC needs anyway (global objects, repo membership, seen index). Its
  writes go through DuckDB, so the crawl would lose the bounded streaming writer or write
  Parquet first and register the files afterwards.
- The own manifest is a few hundred lines of Go with one commit point (the `current`
  rename), and its recovery is specified above.

Decision: keep the own manifest. A Phase 2 spike registers one Phase 1 lake's files in a
DuckLake catalog (`ducklake_add_data_files`, not verified for 1.0) and records whether the
extension can be linked statically. DuckLake is adopted in Phase 5 only if the spike shows
both, and only if multi-writer lakes or object storage are wanted.

Spike result (2026-11-23, [study 0005](../studies/0005-phase-2-benchmarks-and-ducklake-spike.md)):
DuckLake is not adopted. The reasons:

- ducklake is not in the libraries ahto links: it is a 43 MB download at run time, or a build of
  DuckDB and ducklake from source for every target.
- It gains nothing on ahto's queries: registered files were 0.4 to 2 ms slower per query.
- The only catalog that needs no further extension, a DuckDB file, lets one writer block every
  reader.
- `ducklake_add_data_files` takes ownership of ahto's files, so DuckLake maintenance could delete
  files that the manifest still names.
- ahto already keeps every manifest (`manifest/m-*.json`), so snapshots by sequence exist
  without DuckLake.

Revisit in Phase 5 only if a static ducklake build works for every release target and
multi-writer lakes or object storage are required; then use a SQLite or PostgreSQL catalog with
DuckLake 1.1 on DuckDB 2.0.

## Parsing architecture (Phase 3)

### Options

cgo is available in every build (owner, 2026-11-23), so the options are compared on merit.

| Option | cgo | Status (2026-11-23) | Decision |
|---|---|---|---|
| `tree-sitter/go-tree-sitter` v0.24.0 | yes | official; reference C runtime; upstream grammars and `tags.scm`; last tag 2024-10-14; core is v0.27.2 with ABI 15 | default backend |
| smacker/go-tree-sitter | yes | stale since 2024-08-27 | no |
| gotreesitter v0.58.0 | no | single-author port; 206 grammars, 34 "ccore"; correctness on smoke samples | not chosen; the registry keeps it possible |
| Wasm grammars on wazero v1.12.0 | no | malivvan binding unmaintained | no |

On merit:

| Criterion | official go-tree-sitter | gotreesitter |
|---|---|---|
| Correctness | the reference parser; the grammars' own test corpora apply | a reimplementation; agreement with C shown only on smoke samples |
| Grammar coverage | every upstream grammar that ships Go bindings, each a separate module | 206 bundled grammars |
| Upkeep | tree-sitter organisation; the Go binding's last tag is 2024-10-14, 25 months old | one author, frequent releases |
| Memory safety | C code in process; every object needs `Close()` | Go memory safety |
| Speed | not measured (B8); cgo call overhead per node visited | not measured (B8) |
| Build | needs a C compiler per target, which the release build has anyway | none |

The official binding wins on correctness and on its grammars being the ones upstream tests,
which decide whether ahto's symbols can be trusted. Its two costs are handled: C code on
untrusted input runs in a child process (Security), and `Close()` is enforced by one
wrapper in `src/analysis` that owns every tree, query and cursor and has a leak test.

Whether go-tree-sitter v0.24.0 loads ABI 15 grammars is not verified. Phase 3 pins grammar
versions the binding loads; if a needed grammar requires a newer binding, decision 2 applies:
an issue or pull request upstream and a pinned older grammar until a release has the fix.

### Registry

```go
// Package analysis.
type Parser interface {
    Language() string
    Version() ParserVersion
    Parse(ctx context.Context, src []byte) (Result, error)
}

type Result struct {
    Comments   []Comment
    Symbols    []Symbol
    Imports    []Import
    References []Reference
    ErrorNodes int
}

func Register(p Parser)                          // panics on a duplicate language, like adapters.Register
func For(language string) (Parser, bool)
```

A grammar is registered only after `TestExtraction/<language>` passes: on a corpus per
language (the grammar repository's own test corpus, plus golang/go files for Go), the
extracted comments, symbols, imports and references equal checked-in golden files, and the
grammar's corpus parses to its expected trees. Phase 3 starts with Go, Python, JavaScript,
TypeScript, Rust, Java, C and C++, and only those that pass ship.

### Extraction

- Language: go-enry `GetLanguage(path, content)` on `file_versions`; vendored and generated
  files are skipped by default (`analysis_runs.status` says so).
- Binary blobs are skipped. Invalid UTF-8 is parsed anyway (tree-sitter works on bytes); text
  columns follow the bytes rule.
- Blobs above `lake.analysis.max_bytes` (default 1 MiB) are skipped; a parse longer than
  `lake.analysis.timeout` (default 5 s) is cancelled and recorded as `timeout`.
- Comments come from each grammar's comment node types; symbols and references from
  `tags.scm` captures; scopes from `locals.scm`; imports from a small query file per language
  kept in ahto (`src/analysis/queries/<language>/imports.scm`).
- Every tree, query and cursor is closed after use (both backends need it).
- Work is parallel over blobs with `errgroup`, `GOMAXPROCS` workers, one parser per worker.

### Parser versioning

`parser_version_id` changes when any part of the parser changes, so old rows stay valid for
their version and new rows are written next to them. Views pick the newest version per
language by default; `--parser-version` picks another.

## Query engine (`query sql` and `query tables` in Phase 1, the rest in Phase 2)

### Commands

| Command | Does |
|---|---|
| `query sql "<SQL>"` | runs SQL, prints with `-o` |
| `query file <path.sql>` | runs every statement of a file, prints the last result |
| `query explain "<SQL>"` | `EXPLAIN ANALYZE` through the existing `duckdb.Profile` |
| `query tables` | each view with its file count and row count from the manifest |
| `query schema [table]` | columns, types and the one-line description of each column |
| `query export --format json\|csv\|parquet --out <path> "<SQL>"` | through DuckDB `COPY`; Parquet uses the canonical codec list |

### Views

At start the engine reads `manifest/current` once and creates, in an in-memory DuckDB:

```sql
CREATE VIEW commits AS
  SELECT * FROM read_parquet(['<lake>/data/commits/…', ...], union_by_name = true);
```

for every table, plus macros `files_at(tree)`, `commits_of(repo_id)`,
`head_files(repo_id)`, `reachable_now(repo_id)`, and `ts(col)` / `tz(col)` helpers. File
lists come from the manifest, never from a glob, so a half-written run is never read. That
DuckDB views over `read_parquet` with explicit file lists behave as needed is a Phase 2 test;
the research did not verify it live.

### Scoping

`--repo R`, `--snapshot S` and `--at REF|OID` create temporary views with the same names that
filter the global tables through `repo_commits` and the chosen snapshot, so the user's SQL
does not change. The scope values are bound as literals by ahto after validation (UUID or
hex), never pasted from free text.

### Safety

The query engine runs the user's own SQL on the user's own machine. For the MCP tools of
Phase 5 the engine opens with external access off, the allowed directories limited to the
lake, and the configuration locked. The exact DuckDB settings (`enable_external_access`,
`allowed_directories`, `lock_configuration`) are not verified and are pinned by a test then.

### MCP and serve

`serve` stays the one server and keeps serving `/mcp`. `mcp tools` prints the same list as
`mcp-tools` does today. Lake tools are a `SourceService` proto (list repositories, files at a
ref, history of a path, symbols, read-only SQL with a row limit) served as a `protocol.Local`
backend in Phase 5, so they show up on MCP, JSON-RPC, REST and gRPC alike,
as every tool in ahto does. A separate stdio MCP server is not planned.

## Security

### Threat model

Repositories are untrusted: their refs, object contents, paths, `.gitmodules`, LFS pointers
and sizes may be hostile. The user's environment and config may contain Git settings that
change behavior (hooks, helpers, `insteadOf`, proxies). Credentials must never reach the
lake, logs, process lists or the mirror config.

ahto never checks out a working tree and never runs Git inside a repository it did not
create: every command uses `--git-dir=<lake mirror>` or a URL.

### Paths in a manifest

A lake manifest is a plain JSON document guarded only by its own SHA-256 checksum. The
checksum proves the manifest was not corrupted in transit; it does **not** prove who wrote
it. A hostile lake handed to the gateway can set any file names it likes and recompute a
matching checksum, so the manifest is integrity-checked, not authenticated.

Every name a manifest lists (each table file's `path`, each `seen` value) is later read by
the query engine: `absPaths` joins the name onto the lake directory and `read_parquet` opens
it. The manifest file itself is read through an `os.Root` sandboxed to the lake, but the data
files `read_parquet` opens are not. So a name of `../../../etc/x.parquet` or `/etc/x.parquet`
would escape the lake and read any file the ahto user can read — the more so now that the
gateway reads and joins across several lakes at once ("Reading several lakes", below).

`decodeManifest` therefore rejects any name that is not local — absolute, or climbing out with
`..` — with `filepath.IsLocal`, before the manifest is used. A non-local name fails the whole
decode. See study 0037 and ADR 0025; tested in `src/lake/lake_test.go`
(`TestManifestRejectsNonLocalPaths`, fail-before / pass-after).

### Minimum Git version

2.42.0. `ahto doctor` runs `git version` and:

| Found | Result |
|---|---|
| below 2.42.0 | error: "Git 2.42.0 or newer is needed (found X)" |
| 2.56.1 or newer, or a version in the known patched list | ok |
| 2.42.0 or newer, not known patched | warning: may lack the fix for CVE-2026-111760; upgrade to 2.56.1 |

The patched list starts with 2.50.2, 2.55.1 and 2.56.1; the backport versions between them
are copied from the Git security advisory in Phase 1 into `src/git/version.go`, with the
advisory URL and the date it was read. Local Git on 2026-11-23 was 2.55.0, which gets the
warning. `crawl` refuses to run below 2.42.0.

### Environment of every git process

Built from scratch, not inherited. Every variable starting with `GIT_` is dropped (including
`GIT_DIR`, `GIT_WORK_TREE`, `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, `GIT_EXEC_PATH`,
`GIT_ALTERNATE_OBJECT_DIRECTORIES`, `GIT_SSH`, `GIT_ASKPASS`, `GIT_TRACE*`).

Kept from the parent: `PATH`, `HOME`, `SSH_AUTH_SOCK`, `TMPDIR`, and the proxy variables
(`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`, `ALL_PROXY`, in both cases), which are redacted in
logs.
The agent package builds its CLI environments with the same allow-list builder,
`src/internal/childenv` (2026-11-30).

Set:

| Variable | Value | Why |
|---|---|---|
| `LC_ALL` | `C` | stable messages to parse |
| `GIT_CONFIG_NOSYSTEM` | `1` | no system config |
| `GIT_CONFIG_SYSTEM` | `/dev/null` | same, for Git 2.32 and newer |
| `GIT_CONFIG_GLOBAL` | `/dev/null` | no user config: no hooks path, helpers, `insteadOf` |
| `GIT_TERMINAL_PROMPT` | `0` | never wait for a password |
| `GIT_PROTOCOL_FROM_USER` | `0` | blocks protocols set to `user` |
| `GIT_ALLOW_PROTOCOL` | `https:ssh:git`, plus `file` for a local path, plus `http` with `lake.git.allow_http` | allowlist; per git(1) it overrides `protocol.allow` |
| `GIT_NO_LAZY_FETCH` | `1` | never fetch missing objects behind ahto's back |
| `GIT_SSH_COMMAND` | `ssh -o BatchMode=yes`, or `lake.git.ssh_command` | no prompt; unknown host keys fail |
| `GIT_ASKPASS` | the ahto binary | credentials, see below; only when a credential is configured |

### Config on every call (`-c`)

| Setting | Value |
|---|---|
| `core.hooksPath` | `/dev/null` |
| `protocol.allow` | `never` |
| `protocol.https.allow`, `protocol.ssh.allow`, `protocol.git.allow` | `always` |
| `protocol.file.allow` | `always` for a local crawl target, else not set |
| `protocol.http.allow` | `always` only with `allow_http` |
| `protocol.ext.allow` | `never` |
| `transfer.fsckObjects`, `fetch.fsckObjects` | `true` (`false` with `--no-fsck`) |
| `core.fsmonitor` | `false` |
| `safe.bareRepository` | `explicit` |
| `gc.auto` | `0` |
| `maintenance.auto` | `false` |
| `fetch.recurseSubmodules`, `submodule.recurse` | `false` |
| `credential.helper` | empty (clears every helper) |
| `diff.renameLimit` | `lake.history.rename_limit` (Phase 4) |

`core.fsmonitor` and `safe.bareRepository` were not verified line by line in the docs; a Phase
1 test checks that a hostile repository-local setting has no effect. With fsck on, some old
public repositories may fail to fetch (zero-padded modes are a known case); how common that
is was not verified, so `--no-fsck` exists and is recorded in `crawl_runs.fsck`.

### Local paths

A local path is untrusted like a URL: ahto reads it only with `ls-remote` and `fetch` (which
run `upload-pack` in it) under the same environment, and never runs other commands inside it.
Whether `upload-pack` honours risky settings from that repository's own config is not
verified; the Phase 1 hostile-repository tests include a local target with such settings.

### Credentials

- Userinfo in a URL is stripped before any Git call; the password is used for that run only
  and a warning says to use config instead.
- `lake.git.credentials` is a list of `{host, username, password}` where `password` is the
  existing `adapters.Secret` (`env` or `file`). Nothing secret is stored in the config file.
- Replaced on 2026-11-24 by an inline credential helper, see
  [Logins for private remotes](#logins-for-private-remotes-built-2026-11-24). The first plan was:
  Git gets credentials through `GIT_ASKPASS` set to the ahto binary itself, with
  `AHTO_ASKPASS_MODE=1` and the values in `AHTO_ASKPASS_USERNAME` and
  `AHTO_ASKPASS_PASSWORD` in the child environment only. `entrypoint/main.go` checks
  `AHTO_ASKPASS_MODE` before `cli.Run`, prints the username for a `Username` prompt and the
  password for a `Password` prompt, and exits. The secret is never on a command line (not in
  `ps`), never in the mirror config, never in a table and never in a log. Git's exact prompt
  text is not re-verified; the Phase 1 HTTP test proves the round trip.
- Every URL in a log line or in Git's stderr goes through `Redact` (userinfo replaced by
  `***`, query strings dropped).

### Limits

| Setting | Default | On breach |
|---|---|---|
| `lake.limits.blob_scan_bytes` | 16 MiB | blob recorded with `scanned=false` |
| `lake.limits.max_refs` | 100,000 | crawl fails |
| `lake.limits.max_path_bytes` | 4,096 | entry recorded, flagged `largePathname` |
| `lake.limits.max_tree_entries` | 1,000,000 | crawl fails |
| `lake.limits.query_memory` | 50% of RAM | DuckDB spills to disk where the step allows it, else the step fails; added 2026-11-24 after a derive of the Linux kernel ran a 16 GB server out of memory (study 0007) |
| `lake.limits.spill_max` | lesser of 32GB and a quarter of free disk | a spill past it fails the step with Out of Memory (a compaction range is then cut in two, ADR 0067); added 2026-12-09, #1335 |
| `lake.git.timeout` | 1 h per git command | command killed, crawl fails |

Each git process runs in its own process group; on context cancellation ahto sends SIGTERM to
the group, waits 10 s (`exec.Cmd.WaitDelay`), then SIGKILL, so `ssh` and helpers die too.

### Client SQL (guard extended and emails hashed 2026-12-01)

SQL a client sends (`query sql`, `source_run_query`, a stored function's query, the Arrow
stream) runs only after `readOnly` in `src/query/workbench.go` has read DuckDB's own parse
of it (`json_serialize_sql`): exactly one SELECT, no recursive CTE, and none of the refused
functions. The engine runs with external access off, its configuration locked, and
`lake.limits.query_memory` (50% of RAM by default) as its memory limit; each query has a
time limit (10 s by default, 60 s at most) and a row limit.

Found 2026-12-01: SQL held in a string is not parsed by `json_serialize_sql`, so `query('…')`
and `query_table('…')` could run a recursive query or `files_at` that the check never saw.
`readOnly` now refuses the functions that run SQL from a string (`query`, `query_table`,
`json_execute_serialized_sql`) beside `files_at`. DuckDB writes function names in lower
case in its parse, so `QUERY(...)` and `"query"(...)` are refused too. `TestSelectReadOnly`
holds each form; all five failed before the change. The decision is ADR 0026.

Temporary files and the head's file list (2026-12-23, atlas/studies/0154):

Diagram: art-8043f02ce07068b837f2 (artifacts/diagrams/one-client-query-its-process-and-its-limits-beside-index-bui.json)

- A client query that runs in a process of its own may write at most `lake.limits.query_spill`
  (2GB) of temporary files. The limit only lowers `spill_max`, never raises it; `"0"` removes
  it. A query past it is refused and its process is not used again. Index builds and ahto's own
  questions keep `spill_max`. At most `query_running` queries run at once, so together they
  write at most that many times the limit (4 x 2 GB by default).
- `head_files` answers from `tree_files`, which the derive step writes. A head tree that is not
  listed there yet is walked before the statement runs, once per engine and only for the
  repositories the statement names (every waiting one when it names none as a literal), so an
  answer is never short.

Each client query runs in its own process (built 2026-12-02, issue 289). A gateway started
by `ahto` re-executes its own binary as `ahto __query-worker` for a client SELECT: the
parent writes the request (settings, email salt, SQL, row and chunk limits, timeout, caps) as
gob on the child's stdin, and the child answers with gob frames on stdout, each a marshalled
`StreamQueryResponse` or `google.rpc.Status`, so the rows reach the client over the path
they used before and no second cell conversion exists (`src/source/isolate.go`,
`isolate_unix.go`). The worker opens the lake read-only with the same views and lockdown,
and its DuckDB memory limit is the `lake.limits.query_memory` share (in public mode divided
by `query_running`). It runs under three caps:

- wall time: the parent kills the worker's process group with SIGKILL when the query's
  deadline (the same `query_time` or timeout as before) passes;
- CPU time: `RLIMIT_CPU` of the timeout times the core count plus 5 s, a backstop for a
  query the wall kill would reach late;
- memory: `RLIMIT_AS` on Linux, at 1.5 times the share plus 4 GiB (the headroom is what the
  Go runtime and DuckDB reserve as address space; a 3 GiB cap still ran a small query on
  Linux in test). The DuckDB `memory_limit` of a worker is `query_memory` divided by the
  worker slots, so all workers together stay within `query_memory`. macOS does not enforce
  `RLIMIT_AS`, so there the worker's own check ends it when its peak resident memory passes
  1.5 times the share plus 1 GiB (see the backstop below);
- backstop on every unix: the worker reads `getrusage` every 100 ms and ends with the
  CPU-cap answer when it passes the CPU limit, so the cap holds where `RLIMIT_CPU` does not
  (a race-built worker on macOS), and with the memory-cap answer when its peak resident
  memory (`Maxrss`; bytes on macOS, KiB on Linux) passes the memory limit, which is the
  memory cap on macOS (2026-12-03);
- parent death: the worker gets `Pdeathsig` SIGKILL on Linux and polls `getppid` on every
  unix, so it ends if the gateway is killed.

A worker that dies with no answer gives the client `RESOURCE_EXHAUSTED` with the cause (CPU
cap, kill for memory, other signal); the server and every other query go on. The stderr tail
goes to the log, the SQL never does.

Choices where the issue left room, each the nearest to existing code: the worker is the same
binary re-executed with a hidden argument, like the askpass helper, and uses `procgroup`,
`childenv` and `sysmem`; it lives in `src/source` beside the one place that runs client SQL;
admission (`admitQuery`, places, `query_wait`, the timeout) stays in the parent; it is opt-in
per process (`RunQueryWorker` in `entrypoint/main.go`), so a library user or a test binary
stays in process unless it opts in (`src/source/main_test.go` does, so the whole package
suite runs through workers). Every path a client can reach runs in a worker: the query calls, the Arrow route (the
worker writes Arrow IPC frames over the same pipe), stored function SQL, and queries of the
run views (the parent reads the rows after admission and hands them to the worker). At most
`query_running` workers run at once in every mode, with the same `takePlace` wait as the
public places. Only the internal built-ins stay in process, and so does a program that did
not call `RunQueryWorker`. In public mode with no worker the query is refused with
`UNAVAILABLE`. Other operating systems than unix have no worker, so public mode refuses
there too.

Email addresses (2026-12-01): client SQL runs over a shadow of `commits`, `tags`,
`path_changes` and `author_logins`, in which each email column is the first 16 hex
characters of a salted SHA-256 of the address (`src/query/shadow.go`; the salt is
`private/email-salt` in the data folder). Hiding addresses only in the answer let
`reverse()`, `hex()` or `string_agg()` carry them out. On the server's locked engine, client
SQL reads only the lake's views and a short list of table functions; files, qualified
names, `SUMMARIZE`, `DESCRIBE` and `current_query()` are refused. The decision is ADR 0028;
the finding is Study 0039.

### Paths from repositories

Tree entry names are data. ahto never writes them to disk, so `..`, `.git` and absolute names
cannot escape; they are stored and flagged (`hasDot`, `hasDotdot`, `hasDotgit`) as fsck names
them.

### Native code and the build

Since 2026-11-23 `ahto` is a cgo binary (owner decision). Two consequences for security:

- **C code handles untrusted input.** DuckDB reads only files ahto wrote, and in Phase 1 to 4
  only the user's own SQL; since 2026-12-02 a client's SQL query runs in a worker
  process under an OS cap (Client SQL). Tree-sitter parses hostile blobs, so from
  Phase 3 parsing runs in child processes of the same binary (re-executed with a hidden
  subcommand, as the askpass helper is), with the blob on stdin and the result on stdout,
  under `lake.limits.blob_scan_bytes`, a per-blob timeout and a memory limit set by the
  parent (`RLIMIT_AS` on Linux; the macOS mechanism is not verified). A crash or timeout
  marks that blob `analysis_runs.status = 'error'`, and the parent starts a new worker. A
  memory bug in a grammar then costs one blob, not the crawl or the lake. The Phase 5 MCP
  tools run DuckDB on SQL from a client, so the lockdown settings under Query engine apply
  there.
- **The C toolchain joins the supply chain.** The C compiler and the C sources that
  duckdb-go and the grammar modules bring are part of what a release is built from. Both are
  pinned through `go.mod` and `go.sum` like any module; the compiler version is recorded in
  `ahto version` and in the release notes. `govulncheck` does not see C code, so DuckDB and
  tree-sitter security advisories are watched by hand, and their upgrades follow decision 2.

Building: a native build needs only the host C compiler. A cross build needs a C cross
compiler (`CC`, and `CXX` for DuckDB's C++) per target, for example `zig cc` or a target
toolchain; which ones work with duckdb-go is not verified. The iohr CLI release pattern
(SDK ADR 0010) builds each target natively on its own runner, which avoids cross compilers;
that is the expected route. A static Linux binary needs musl; whether DuckDB builds and runs
correctly against musl is not verified. Native code planned later (eBPF) follows the same
rules: its own child process where it touches untrusted input, pinned sources, native builds
per target.

## Performance and benchmarks

No target numbers are set before measurement. Each benchmark records the machine (CPU, cores,
RAM, disk, OS), Git version, ahto commit, Go and C compiler versions. End-to-end benchmarks run 5 times and
report the median; Go micro benchmarks use `b.Loop` and are compared with `benchstat`.

| Id | What | Measures |
|---|---|---|
| B1 | full crawl of golang/go pinned at `4f55df07` | wall time, peak RSS, lake bytes per table, mirror bytes |
| B2 | crawl again with no change | wall time (expected to be dominated by `ls-remote`) |
| B3 | incremental crawl: golang/go at an older commit, then at `4f55df07` | wall time, seen index rewrite time |
| B4 | seen index lookups | ns per lookup, hit and miss, 1M and 10M ids |
| B5 | `cat-file --batch-command --buffer` against `--batch-all-objects` on the same objects | objects per second |
| B6 | query latency: commits by author, `files_at` at HEAD, history of one path; hex against binary ids | median latency; `files_at` against `git ls-tree -r` (the `tree_files` trigger) |
| B7 | full crawl of torvalds/linux pinned at `b6a9fa34` (Phase 4) | wall time, peak RSS, lake bytes against pack bytes |
| B8 | parsing throughput per language (Phase 3) | bytes per second, symbols per blob, error node rate; Go measured 2026-11-23: 6.90 GB in 48 to 58 s on 14 cores (about 101.8 MB/s per core for go/parser alone), 83 symbols per blob, 4,560 of 177,491 blobs with syntax errors |

Reference measurements already taken (2026-11-23, not targets): blobless clone of golang/go
10 s; `diff-tree --stdin` over all commits 10.6 s; a Python object scan 75 s.

Results (2026-11-23, golang/go at `4f55df07`, ahto at `ce50aef`; full numbers, machine and
method in [study 0005](../studies/0005-phase-2-benchmarks-and-ducklake-spike.md)): B1 243 s and
683 MB of lake; B2 0.64 s. B6: `files --at HEAD` 16.3 s against `git ls-tree -r` 0.021 s for
16,513 files, about 780 times slower, so the `tree_files` trigger (10 times) has fired;
`history src/runtime/proc.go` 0.195 s against `git log` 0.929 s (778 commits); commits by
author 0.365 s; one `tree_entries` lookup 0.078 s.

Results go into this RFC under a dated section; `mise run bench` gains the Go micro
benchmarks.

## Roadmap

### Phase 1: Git core lake

Scope: `src/git`, `src/lake`, `src/crawl`, a small `src/query`; `crawl`, `repo list|show|rm`,
`storage status`, `query sql`, `query tables`, `doctor`, `version`, `completion`,
`mcp tools`; tables repositories, remotes, crawl_runs,
snapshots, refs, ref_updates, commits, commit_parents, repo_commits, tags, trees,
tree_entries, blobs; seen index; manifest and recovery; security; streaming Parquet writer;
codec fold. Minimum Git 2.42.0.

Acceptance:

- Crawling a local fixture and golang/go produces row counts equal to Git as the oracle
  (`git rev-list --objects --all | git cat-file --batch-check` counts per type; `ls-tree`
  per tree for a sample of 1,000 trees; `git log --format` for every commit header).
- A second crawl with no change writes only a `crawl_runs` row.
- Incremental equals full (property test); a force-push is recorded as `forced` and the old
  commits stay.
- A crash at each publish step (test hook) leaves a lake that recovers to the previous or the
  new manifest, never a mix.
- Hostile repository tests pass (below); the credential test finds no secret in any lake
  file or log.
- `doctor` errors below 2.42.0 and warns without the CVE fix.
- The release build (`CGO_ENABLED=1`, one binary) builds on the host; every Parquet file is
  read back by DuckDB in a test, and `query tables` row counts equal the manifest's.
- `doctor` reports the Git found and the linked DuckDB version.
- `mise run check` passes. B1 and B2 are recorded.

### Phase 2: query engine and history views

Scope: the rest of `src/query`; `query file|explain|schema|export`, `files`, `inspect`, `history`, `storage
compact|gc|verify`; tables changes, file_versions, languages, blob_contents, submodules;
go-enry; export; the DuckLake spike (Storage).

Acceptance (status 2026-11-23 in Phase 2, slice B: met on golang/example, which has 76
first-parent commits, not 100; B3 to B5 not recorded): `files --at` equals `git ls-tree -r` for 100 commits; `history <path>` equals
`git log --no-renames --format=%H -- <path>` along first parents for 20 paths; every table is
listed by `query tables` with manifest row counts; export round-trips JSON, CSV and Parquet;
`storage verify` passes on B1's lake; compaction keeps row counts and checksums of sorted
content; B3 to B6 recorded.

### Phase 3: parsing

Scope: `src/analysis`, registry, the official go-tree-sitter backend, parse worker child
processes, golden extraction tests, comments, symbols, imports, references, analysis_runs,
parser_versions; `index`, `code`, `search`.

Acceptance: `TestExtraction` passes for every shipped language; a worker killed mid-blob
marks only that blob as an error and the run completes; a leak test shows no tree-sitter
object left open after 10,000 parses; Go symbols at golang/go HEAD match
`go doc`-visible top-level declarations of 20 packages; a second `index` run analyzes zero
blobs; changing a query file re-analyzes only that language; B8 recorded.

Built for Go on 2026-11-23 with go/parser in `src/parse` (no registry, no child processes);
see [Built (Phase 3 for Go)](#built-phase-3-for-go-2026-11-23).

### Phase 4: scale and rewrites

Scope: keep-ref pruning, unreachable object GC, publish from several processes, change_renames,
B7 on Linux, compaction policy, hosted SHA-256 repository test (GitLab with the flag on, if
reachable), mirror alternates for forks.

Acceptance: B7 completes with peak RSS recorded; GC after `repo rm` leaves no object only
that repository reached; renames match `git log -M --name-status` for 100 commits; two
processes publishing at once both succeed or one gets `ErrLocked`, never a lost update.

### Phase 5: lineage, calls, MCP

Scope: symbol_lineage, call_candidates view and `code calls`, `history --graph`, the
`SourceService` proto as a `protocol.Local` backend, DuckDB lockdown for tools, DuckLake
evaluation.

Acceptance: lineage precision and recall measured on at least 200 hand-labelled golang/go
symbol pairs and written here; the MCP tools list includes the source tools; a tool call
cannot read a file outside the lake (test).

## Phase 1 task breakdown

Work happens on `main` in place; each chunk ends with a group of targeted tests.

### 1. Git version, environment and doctor

Files: `src/git/doc.go`, `src/git/runner.go`, `src/git/env.go`, `src/git/version.go`,
`src/git/redact.go`, `cli/doctor.go`, `cli/version.go`.

```go
type Settings struct {
    Binary      string        `yaml:"binary"`       // default "git"
    Fsck        bool          `yaml:"fsck"`         // default true
    AllowHTTP   bool          `yaml:"allow_http"`
    AllowLocal  bool          `yaml:"allow_local"`  // default true
    Timeout     time.Duration `yaml:"timeout"`      // default 1h
    SSHCommand  string        `yaml:"ssh_command"`
    Credentials []Credential  `yaml:"credentials,omitempty"`
}

type Runner struct { /* binary, env, config pairs, timeout */ }
func NewRunner(s Settings, target Target) (*Runner, error)       // Target: remote kind (https, ssh, git, http, file)
func (r *Runner) Command(ctx context.Context, gitDir string, args ...string) *exec.Cmd
func (r *Runner) Run(ctx context.Context, gitDir string, stdin io.Reader, args ...string) ([]byte, error)

type Version struct{ Major, Minor, Patch int }
var MinVersion = Version{2, 42, 0}
func ParseVersion(out string) (Version, error)    // "git version 2.55.0" and vendor suffixes
func (r *Runner) Version(ctx context.Context) (Version, error)
func CVEFixed(v Version) (fixed, known bool)

func Redact(s string) string
```

Tests: `TestParseVersion` (Apple and distribution suffixes), `TestEnvDropsGit` (a parent
`GIT_DIR`, `GIT_CONFIG_PARAMETERS` and `GIT_ASKPASS` never reach the child: a fake git script
prints its environment), `TestConfigArgs`, `TestRedact`, `TestDoctor` with a fake git script
printing 2.41.0 (error), 2.55.0 (warning), 2.56.1 (ok).

Done: `doctor` and `version` work in the release build; the tests above pass.

### 2. Object ids, ls-remote and selection

Files: `src/git/oid.go`, `src/git/lsremote.go`, `src/git/url.go`, `src/crawl/select.go`.

```go
type Format uint8 // SHA1, SHA256
type OID string
func ParseOID(s string) (OID, Format, error)

type HeadState uint8 // Normal, Detached, Empty, Dangling
type Advertisement struct {
    Format     Format
    Head       HeadState
    HeadTarget string
    HeadOID    OID
    Refs       []AdvertisedRef // Name, OID, Peeled
}
func ParseLsRemote(r io.Reader) (Advertisement, error)
func (r *Runner) LsRemote(ctx context.Context, url string, patterns []string) (Advertisement, error)

type Normalized struct{ FetchURL, IdentityKey, Scheme, Host, Path string; User *url.Userinfo }
func NormalizeURL(raw string) (Normalized, error)

type Selection struct{ Branches, Tags, Refs []string; Commits []git.OID; AllBranches bool; Baseline string }
type Selected struct{ Refs []git.AdvertisedRef; Commits []git.OID; Baseline string }
func selectRefs(a git.Advertisement, s Selection) (Selected, error)
```

Tests: `TestParseLsRemote` over the four HEAD states and SHA-256 output (fixtures made with
`git init --object-format=sha256`), `TestLsRemotePatterns` against a local fixture,
`TestSelectRefs` (table test of every flag combination and error), `TestNormalizeURL`
(scp-like, default ports, `.git` and `/`, `ext::` rejected, userinfo stripped).

Done: `crawl --dry-run` prints the selection for a local fixture and for golang/go.

### 3. Streaming Parquet writer and codec fold

Files: `src/adapters/parquet/writer.go`, `src/adapters/parquet/parquet.go` (Write rebuilt),
later `src/adapters/duckdb/bulk.go` (use the shared list).

```go
type Writer[T any] struct { /* *os.File in the Root, *parquet.GenericWriter[T], tmp name */ }
func Create[T any](s *Store, name string) (*Writer[T], error) // writes name+".tmp"
func (w *Writer[T]) Write(rows ...T) (int, error)
func (w *Writer[T]) Close() error  // flush, footer, fsync, rename to name
func (w *Writer[T]) Abort() error  // close and remove the temporary file

var Codecs = []string{"none", "snappy", "gzip", "zstd", "lz4_raw", "brotli"} // "uncompressed" and "lz4" accepted as aliases
```

The codec fold waits until the DuckDB work in progress has landed in `src/adapters/duckdb`;
DuckDB's meaning of `lz4` is not verified and is checked then.

Tests: `TestWriterStreams` (1,000,000 rows in batches, `Read` returns them), `TestWriterAbort`
(no file left), `TestWriteUnchanged` (the existing `Write` tests pass unchanged),
`TestCodecs` (each name writes and reads back).

Done: existing parquet tests pass; the new ones pass.

### 4. Lake layout, lock, manifest, recovery

Files: `src/lake/settings.go`, `src/lake/layout.go`, `src/lake/lock_unix.go`
(`//go:build unix`), `src/lake/lock_other.go` (`//go:build !unix`, returns an error),
`src/lake/manifest.go`, `src/lake/recover.go`, `src/lake/run.go`, `cli/settings.go` (field
`Lake lake.Settings \`yaml:"lake"\``, defaults, validation).

```go
var ErrLocked = errors.New("lake: another ahto process is writing this lake")

type Lake struct { /* root *os.Root, lock file, current Manifest */ }
func Open(ctx context.Context, s Settings, mode Mode) (*Lake, error) // Mode: Read or Write
func (l *Lake) Current() Manifest
func (l *Lake) Begin(ctx context.Context) (*Run, error)              // runs/<uuid v7>/
func (r *Run) Table(name string) string                              // staging path for a table file
func (r *Run) Publish(ctx context.Context, m ManifestChange) error
func (r *Run) Abort() error

type Manifest struct { Format, SchemaVersion int; LakeID string; Seq, ParentSeq int64; Tables map[string][]File; Seen map[string]string; Repos map[string]RepoState; Checksum string }
func recoverLake(root *os.Root, now time.Time) error
```

Tests: `TestLockExclusive` (a second `Open` in write mode gets `ErrLocked`; `--lock-timeout`
waits), `TestPublishCrash` (a hook fails after each publish step; reopening gives the old or
the new manifest), `TestRecoverDeletesOrphans`, `TestManifestChecksum`, `TestLakeSettings`
(defaults, `AHTO_LAKE_DIR`, validation).

Done: the tests above pass under `-race`.

### 5. Seen index

Files: `src/lake/seen.go`, `src/lake/seen_unix.go`.

```go
type Seen struct { /* mmap or file, fanout, count, hashLen */ }
func OpenSeen(root *os.Root, name string) (*Seen, error)
func (s *Seen) Has(id []byte) bool
func MergeSeen(root *os.Root, old *Seen, added [][]byte, out string) error // added is sorted, unique
```

Tests: `TestSeenRoundTrip`, `TestSeenMerge` (property: merge equals the sorted union),
`BenchmarkSeenHas` (B4).

### 6. Mirror, fetch and keep refs

Files: `src/git/mirror.go`.

```go
func (r *Runner) InitMirror(ctx context.Context, dir string, f Format) error
func (r *Runner) Fetch(ctx context.Context, gitDir, url string, refspecs []string, depth int) error
func (r *Runner) ForEachRef(ctx context.Context, gitDir, prefix string) ([]LocalRef, error)
func (r *Runner) UpdateRefs(ctx context.Context, gitDir string, updates []RefUpdate) error // update-ref --stdin -z
func (r *Runner) IsAncestor(ctx context.Context, gitDir string, a, b OID) (bool, error)
```

Tests: `TestFetchFixture` (a local fixture with branches, annotated tags, a merge, a symlink
and a gitlink), `TestKeepRefsSurviveForcePush`, `TestFetchCommitFallback`.

### 7. Object stream and parsers

Files: `src/git/catfile.go`, `src/git/revlist.go`, `src/git/objects.go`, `src/git/lfs.go`.

```go
type ObjectInfo struct{ OID OID; Type string; Size int64 }
type Stream struct { /* cmd, stdin writer, stdout reader, pending queue */ }
func (r *Runner) OpenStream(ctx context.Context, gitDir string) (*Stream, error) // cat-file --batch-command --buffer
func (s *Stream) Each(ctx context.Context, ids iter.Seq[OID], want func(ObjectInfo) bool, fn func(ObjectInfo, []byte) error) error
func (s *Stream) Close() error
func (r *Runner) AllObjects(ctx context.Context, gitDir string, fn func(ObjectInfo) error) error
func (r *Runner) RevListObjects(ctx context.Context, gitDir string, include, exclude []OID, fn func(OID) error) error

type Commit struct { Tree OID; Parents []OID; Author, Committer Ident; Encoding string; Signature string; MergeTag bool; Extra []string; Message []byte }
func ParseCommit(b []byte, f Format) (Commit, error)
type TreeEntry struct{ Mode string; Name []byte; OID OID }
func ParseTree(b []byte, f Format) iter.Seq2[TreeEntry, error]
func ParseTag(b []byte, f Format) (Tag, error)
func ParseLFSPointer(b []byte) (oid string, size int64, ok bool)
```

Tests: `FuzzParseTree` and `FuzzParseCommit` (the first fuzz tests in the repository; seeds
from the fixture and from malformed inputs), `TestParseAgainstGit` (every commit of the
fixture against `git log --format`), `TestStreamFlush` (more than 1,000 commands),
`TestParseLFSPointer`.

### 8. Ingest and the crawl command

Files: `src/crawl/crawl.go`, `src/crawl/ingest.go`, `src/crawl/identity.go`,
`src/lake/schema.go`, `cli/crawl.go`, `cli/repo.go`, `cli/storage.go` (status only),
`cli/cli.go` (append the commands, `EnableShellCompletion`, the `mcp` group with
`mcp-tools` as a hidden alias), `entrypoint/main.go` (askpass check before `cli.Run`),
`src/git/askpass.go`, `src/query/query.go` and `cli/query.go` (`query sql`, `query tables`:
an in-memory database opened with `duckdb.Open`, one view per manifest table, no new DuckDB
helpers).

```go
const SchemaVersion = 1
type CommitRow struct { CommitOID string `parquet:"commit_oid"`; /* one field per column */ }
// ... one row struct per Phase 1 table

type Options struct { Selection Selection; Depth int; Fsck bool; As string; LockTimeout time.Duration; DryRun bool; Parallel int }
type Result struct { RepoID, SnapshotID string; Status string; NewCommits, NewTrees, NewBlobs, NewTags int64 }
func Crawl(ctx context.Context, l *lake.Lake, r *git.Runner, url string, o Options) (Result, error)
```

Tests: `TestCrawlFixture` (Git as the oracle for every table), `TestCrawlIdempotent`,
`TestIncrementalEqualsFull`, `TestForcePush`, `TestEmptyRepository`, `TestDetachedHead`,
`TestDanglingHead`, `TestSHA256Fixture`, `TestHostileRepository` (a repository-local hook,
`core.fsmonitor`, `core.sshCommand` and an `ext::` URL in `.gitmodules` never run: each would
create a marker file; a parent `GIT_DIR` is ignored), `TestCredentialsNeverStored` (an
`httptest` server running `git http-backend` through `net/http/cgi` with basic auth;
compression `none` for the test lake; every file under the lake and the captured log is
searched for the password), `TestParquetReadByDuckDB` (every table of the fixture lake read
through `src/query`, with row counts equal to the manifest's), `TestQueryTables`,
`TestMCPAlias`. Tests that need Git skip with a message when Git is older than 2.42.0 or
missing. The release build is checked once on the host for a dynamic dependency on a DuckDB
shared library (`otool -L` on macOS, `ldd` on Linux); none is expected, which is not verified.

Done: Phase 1 acceptance above; B1 and B2 written into this RFC.

## Open questions and risks

| Item | Kind | Note |
|---|---|---|
| Official go-tree-sitter binding is old | risk | last tag 2024-10-14 against core v0.27.2; ABI 15 support not verified; pinned grammars, upstream first (decision 2) |
| A grammar's C code crashes or leaks on hostile input | risk | parse workers are child processes with limits; B8 records the crash rate |
| Seen index rewrite cost at Linux scale | risk | B3 and B7 decide whether a base plus deltas layout is needed |
| `tree_entries` at about 472 million rows for Linux (estimate) | risk | `files_at` speed; B6 decides `tree_files` |
| Hex ids against binary | open | B6, before Phase 2 freezes the type |
| Identity key ignores the scheme | risk | wrong for hosts where ssh and https paths differ; `--as` overrides |
| Path case on GitHub | open | GitHub paths look case-insensitive; not verified; path case is kept |
| fsck failures on old public repositories | risk | not measured; `--no-fsck` is recorded |
| `upload-pack` and repository-local config of a local target | open | not verified; tested in Phase 1 |
| CVE-2026-111760 details and backport versions | closed 2026-12-24 | copied from the advisory, see the section of that date |
| SHA-256 hosting (GitHub, kernel.org) | open | not verified; local SHA-256 fixtures in Phase 1 |
| Mirrors per fork duplicate packs | open | alternates in Phase 4, with their own safety review |
| DuckDB lockdown settings for MCP | open | not verified; Phase 5 |
| Lineage confidence values | open | calibrated in Phase 5 on labelled pairs |
| Packfile against zstd for source bytes | open | no published benchmark; B7 compares lake and pack bytes |
| A cgo build per target | risk | cross builds need a C (and C++) cross compiler per target; native builds per runner as in the iohr CLI release pattern avoid it; musl for a static Linux binary not verified with DuckDB |
| DuckDB linked statically into the binary | open | not verified per target; Phase 1 checks the host binary |

## What was built

### Phase 1, slice A (tasks 1 and 2), 2026-11-23

- `src/git`: the Git runner. It starts the real `git` binary (owner decision of 2026-11-23, not
  go-git) with an environment built from nothing but `PATH`, `HOME`, `SSH_AUTH_SOCK`, `TMPDIR`,
  the proxy variables and `SYSTEMROOT`, plus `LC_ALL=C`, no system or global config, no
  terminal prompt, `GIT_ALLOW_PROTOCOL` per target, `GIT_NO_LAZY_FETCH=1` and a batch-mode
  `GIT_SSH_COMMAND`. Every call gets the `-c` settings of the Git hardening table (hooks off,
  `protocol.allow=never` with an allowlist, `ext` never, fsck on, `safe.bareRepository=explicit`,
  no gc, no maintenance, no submodule recursion, no credential helper). Each process runs in
  its own process group from `/`; cancelling sends SIGTERM to the group and kills it 10 s later.
  Errors carry the redacted arguments and at most 64 KiB of redacted stderr.
- `src/git`: `ParseVersion` (Apple, Windows and other vendor suffixes), `CheckVersion` and
  `RequireVersion`: below 2.42.0 is an error; 2.56.1 and the patched lines 2.50.2 and 2.55.1
  are ok; anything else is a warning about CVE-2026-111760.
- `src/git`: `Redact` (userinfo to `***`, query strings dropped), `NormalizeURL` (URL, scp-like
  and local forms; default ports dropped; `.`, `..`, escapes and case normalized; remote
  helpers such as `ext::` refused; the password and token kept out of `FetchURL`; the ssh
  user name kept), object ids and formats, and `ls-remote --symref` parsing into the four
  HEAD states (normal, detached, empty, dangling) with peeled tags and SHA-256.
- `src/git/gittest`: fixtures built with the real git and a fixed environment, a fake git
  script helper, and the `AHTO_TEST_NETWORK=1` gate (`gittest.Network`). No such gate
  existed before; it follows `adapterstest.Live`.
- `src/crawl`: `Selection` and the pure `selectRefs` with the selection rules of this RFC
  (globs per flag with `path.Match`, a glob matching nothing is an error, the implicit
  baseline per HEAD state, `--baseline` by full or short name, commit ids checked against
  the remote's format), and `Discover`, which normalizes, checks Git, runs `ls-remote`
  (with extra patterns for refs outside heads and tags), applies `lake.limits.max_refs` and
  selects. It writes nothing.
- `src/lake`: `lake.Settings` (`dir`, `git`, `limits`) with defaults (`$XDG_DATA_HOME/ahto/lake`,
  16 MiB blob scan, 100000 refs, 4096-byte paths, 1000000 tree entries) and
  `SchemaVersion = 1`, added to the CLI settings as `lake:`; the global `--lake` flag and
  `AHTO_LAKE_DIR` set `lake.dir`.
- `cli`: `ahto doctor` (git, lake directory, linked DuckDB; exits 1 on an error, not on a
  warning), `ahto version` (ahto, Go, Git, DuckDB, lake schema, platform, cgo) and
  `ahto crawl --dry-run` with `--branch`, `--tag`, `--ref`, `--commit`, `--all-branches` and
  `--baseline`. `cli/output.go` gives every record command `-o text|json|jsonl|csv`.
  `ahto crawl` without `--dry-run` refuses until task 7.
- Tests: 19 new test functions in `src/git`, `src/crawl` and `cli`, hermetic on local
  `git init` fixtures, plus one network test behind `AHTO_TEST_NETWORK=1`.

### Phase 1, slice B (tasks 3 to 6), 2026-11-23

- `src/adapters/parquet`: a streaming `Writer[T]` (`Create`, `Write`, `Rows`, `Close`,
  `Abort`) that flushes a row group every `RowGroupRows` rows, writes to `<name>.tmp`, and on
  `Close` writes the footer, fsyncs and renames. Options `KeyValue` (footer metadata) and
  `RowsPerGroup`. The existing one-shot `parquet.Write` now runs on this writer, so the
  package has one atomic write path, not two. `Store.Root` and `Store.Stat` (row count from
  the footer, size) were added for the lake.
- `src/lake`: the lake layout (`LAKE` marker with a UUIDv7 lake id and format 1, `lock`,
  `manifest/`, `git/`, `data/`, `index/`, `runs/`, `tmp/`), all access through one `os.Root`.
  `Open(ctx, settings, Read|Write)`: write mode takes an exclusive `flock` on `lock`, polling
  every 100 ms up to `lake.lock_timeout` (default 0: fail at once with `ErrLocked`), creates
  the directories and runs recovery; read mode takes no lock and fails with `ErrNoLake` for a
  missing lake. A lake whose `data/` has files but no marker is refused. A manifest with a
  newer `schema_version` is refused.
- `src/lake`: manifests `manifest/m-%08d.json` with format, schema version, lake id, seq,
  parent seq, run ids, tables (path, rows, bytes per file), seen index files and per-repository
  state (last snapshot, complete tips, removed), checked by a `sha256:` checksum over the JSON
  and decoded with unknown fields refused. `manifest/current` names the live manifest.
- `src/lake`: `Begin` opens a run under `runs/<run_id>/`; `Run.Table` and `Run.Seen` give the
  staging paths; `Publish` moves data files to `data/<table>/%08d-<run_id>-<n>.parquet` and
  seen files to `index/<key>-<seq>.seen`, fsyncs the directories, writes the manifest, then
  `current` (the commit point), then removes the run directory. Zero-row files are dropped.
  A test hook fails any of the five steps.
- `src/lake`: recovery on every write open: `current` is rebuilt from the highest valid
  manifest when missing or bad; manifests above `current` and `*.tmp` files are deleted;
  `runs/` and `tmp/` are emptied; data and index files that neither `current` nor its parent
  names, and manifests below the parent, are deleted once older than 1 hour, so a reader that
  opened the previous manifest keeps its files.
- `src/lake`: the seen index (`AHTOSEEN`, version 1, hash length 20 or 32, kind
  commit/tree/blob/tag, count, a 256-entry cumulative fanout, then sorted unique ids).
  `OpenSeen` maps it read-only (mmap on unix, a read elsewhere) and checks magic, version,
  hash length, kind, count against size and a monotonic fanout. `Has` is a fanout range and a
  binary search. `MergeSeen` streams the old index and the sorted new ids into a new file,
  writing the header last, then fsyncs and renames.
- `src/lake/settings.go`: `lake.parquet` (`compression` zstd, `row_group_rows` 122880,
  `max_file_rows` 10000000) and `lake.lock_timeout`; validation messages name the full key
  (`lake.limits.max_refs`, `lake.parquet.max_file_rows`).
- `src/git/mirror.go`: `InitMirror` (`init --bare --object-format=<fmt> --template=`, or a check
  that an existing mirror is bare and of that format), `Fetch` with the RFC's flags and explicit
  refspecs, `FetchCommit` (the id directly into a ref; if the server refuses, all heads, then
  the commit must be present, else an error naming it), `HasCommit`, `ForEachRef` (with the
  peeled id of annotated tags), `UpdateRefs` (one `update-ref --stdin -z` transaction with
  optional old values), `Keep` and `KeepRef` (`refs/ahto/keep/<oid>`) and `IsAncestor`.
- Crawl argument check (owner report of 2026-11-23: `ahto crawl --log-level warn crawl
  --dry-run <url>` ran `ls-remote` on the stray word `crawl` and printed Git's raw multi-line
  error). `crawl.ResolveInputs` now normalizes every positional with the existing
  `git.NormalizeURL` before any git call and reports all bad ones at once, exit 1:
  `crawl: "crawl" is not a URL and no directory by that name exists`; a regular file and a
  directory that is not a repository get their own one-line message. A local path that exists
  but that `ls-remote` cannot read gets one line naming the argument and Git's exit code;
  Git's stderr goes to the debug log. Messages echo the argument as typed, never the absolute
  path it resolved to. Errors keep ahto's usual `ahto: ` prefix from `entrypoint/main.go`.
- Deviations from the task signatures above: `recoverLake` takes the lake id (to check
  manifests); `Run.Table` returns an error (bad table names); `MergeSeen` takes the kind and
  hash length (an empty first index has no old file to read them from); `FetchCommit`,
  `HasCommit` and `Keep` are additions.
- Tests: 13 new test functions and 1 benchmark: `TestWriterStreams`, `TestWriterAbort`,
  `TestLakeSettings`, `TestLockExclusive`, `TestPublishCrash`, `TestRecoverDeletesOrphans`,
  `TestManifestChecksum`, `TestSeenRoundTrip`, `TestSeenMerge`, `BenchmarkSeenHas`,
  `TestFetchFixture`, `TestKeepRefsSurviveForcePush`, `TestFetchCommitFallback` and
  `TestCrawlBadArgs`. The `fileRunner` helper of `src/git` tests was extended to take a git
  binary, not copied.

### Phase 1, slice C (tasks 7 and 8), 2026-11-23

- `src/git/catfile.go`: `OpenStream` runs one `cat-file --batch-command --buffer` per
  crawl; `Stream.Each` sends `info` for a batch of ids, then `contents` for those `want`
  accepts, with an explicit `flush` per batch, so the command never waits on a full pipe.
  `AllObjects` (`cat-file --batch-all-objects --batch-check`, used by the first complete
  crawl of a mirror) and `RevListObjects` (`rev-list --objects --stdin` with `^` excludes,
  used by later crawls) stream ids through one `lines` helper. There is no separate
  `revlist.go`.
- `src/git/objects.go`: `ParseCommit` (tree, parents, author and committer with time zone,
  encoding, gpgsig and its kind, mergetag, other headers kept in order, message),
  `ParseTree` (an iterator of mode, raw name and id; an error ends it), `ParseTag` and
  `ParseIdent`. `src/git/lfs.go`: `ParseLFSPointer` (spec version line, `oid sha256:`, size,
  under 1024 bytes).
- `src/git/mirror.go`: `Fetch` adds `--unshallow` when the mirror is shallow and no depth is
  asked; `IsShallow` and `ShallowCommits` read the mirror's `shallow` file.
- `src/lake/schema.go`: one row struct per Phase 1 table (13 tables, `lake.Tables`), helpers
  `Text` (a UTF-8 string or the raw bytes) and `ReadTable[T]`, which reads every file the
  current manifest names for a table. `MirrorDir` accepts the UUIDv7 repository ids.
- `src/crawl/crawl.go`, `ingest.go`, `identity.go`: `Crawl(ctx, lake, input, options)` runs
  the crawl steps of this RFC in one lake run: plan (the existing `Discover`), mirror init,
  fetch of the selected refs into `refs/ahto/...` with keep refs for replaced tips, snapshot
  and ref rows with `ref_updates` against the last snapshot, object listing, one cat-file
  stream that skips ids in the seen index, rows for commits, commit parents, trees, tree
  entries, blobs (binary flag, line count, LFS pointer) and tags, `repo_commits` with the
  shallow flag, the seen index merge, and one `Publish`. An unchanged snapshot publishes only
  its `crawl_runs` row with status `unchanged`. `LoadCatalog`, `Find` and `resolve` map an
  identity key or `--as` name to a repository; `Remove` writes a `removed_run` row, marks the
  repository removed in the manifest and deletes its mirror after the publish.
- `cli/crawl.go`: the real `ahto crawl <url|path>...` with `--depth`, `--object-format`,
  `--no-fsck`, `--as` (one input only) and `--lock-timeout`; it prints REPOSITORY, STATUS,
  REFS, COMMITS, TREES, BLOBS, TAGS, SNAPSHOT and RUN in every `-o` format. An error names the
  input once.
- `cli/repo.go`: `repo list [--all]`, `repo show <repo>` (remotes, refs of the last snapshot,
  the last 5 runs) and `repo rm <repo>`. `cli/storage.go`: `storage status` (lake id, schema,
  manifest seq and time, repository count, files, rows and bytes per table, seen index and
  mirror bytes).
- `src/query/query.go` and `cli/query.go`: `query sql "<SQL>"` and `query tables`. `Open`
  starts an in-memory DuckDB through `duckdb.Open` and creates one view per table with files,
  `read_parquet([...the manifest's files...], union_by_name = true)`; views of the 5 tables
  with a `repo_id` hide removed repositories. `src/adapters/duckdb` exports its existing
  quote helpers as `QuoteName` and `QuoteText` instead of a second copy.
- `entrypoint/main.go`: exit 75 when the error is `lake.ErrLocked`.
- Duplicates folded: four copies of the per-file table read loop (catalog repositories and
  remotes, snapshot dedupe, `repo_commits` dedupe) and the test helper became
  `lake.ReadTable`.
- Tests: 18 new test functions, 2 of them fuzz targets: `TestParseAgainstGit`,
  `TestStreamFlush`, `TestRevListObjects`, `TestParseIdent`, `TestParseCommitHeaders`,
  `TestParseTagSignature`, `TestParseTreeMalformed`, `TestParseLFSPointer`, `FuzzParseTree`,
  `FuzzParseCommit`, `TestCrawlFixture`, `TestCrawlIdempotent`, `TestIncrementalEqualsFull`,
  `TestForcePush`, `TestEmptyRepository`, `TestShallowThenFull`, `TestViewsMatchManifest`
  (DuckDB reads every file; each view's count equals the manifest's rows) and
  `TestCrawlRepoQuery` (crawl, unchanged re-crawl, repo list/show/rm, query, storage status).

### Phase 2, slice A, 2026-11-23

Asked: the crawl writes `changes`, `file_versions` (language, vendor, generated, test and
documentation flags, symlink target), `submodules` (`.gitmodules` read as data, credentials
stripped) and the `languages` dimension, and a re-crawl adds nothing; the query views show
the latest row per key, a table with no files gets an empty view, and the macros
`files_at`, `commits_of` and `head_files` exist; two commands, `ahto files [--repo R]
[--at REF|OID] [path-prefix]` and `ahto history [--repo R] <path>`; acceptance tests and a
check by hand on github.com/golang/example. Not asked: `query file|explain|schema|export`,
`inspect`, `storage compact|gc|verify`, `blob_contents`, the DuckLake spike, benchmarks,
askpass, completions, the `mcp` alias and `-j`.

Found while building:

- `git config --blob <oid> --list` follows `include.path` in the blob. A `.gitmodules` that
  names `/etc/passwd` or any other file on the machine made git read it. `Gitmodules` now
  passes `--no-includes`; `TestGitmodules` checks that an included file is not read.
- go-enry v2.9.6 (the latest on 2026-11-23) reads at most 16 MiB of content for its
  heuristics, the same as the default `lake.limits.blob_scan_bytes`.
- `diff-tree --stdin -z --raw` prints a commit line and then one record and one path per
  change; the absent side is mode `000000` with a zero id, and a commit with an empty diff
  prints nothing at all.

Decided, and why:

- Which commits are diffed: the commits of this run that are not shallow and not in the
  `diffed` seen index. A commit already seen is read again for its parents only. A shallow
  boundary commit has no parent in the mirror, so its diff against the empty tree would be
  wrong; it is skipped and diffed by the next full crawl. A commit with an empty diff is
  still marked diffed, so a re-crawl adds nothing. Lakes crawled by Phase 1 get no backfill
  of their old commits; a new lake does.
- Diffs are against the first parent only, with no rename detection, and a root commit
  against the empty tree (`parent_idx` NULL). This matches `git log --no-renames
  --first-parent`, which the tests compare against.
- Each blob is read once, in the second cat-file pass, for both its `blobs` row and its
  `file_versions` rows. A blob above the scan limit gets its language from the path alone.
- `old_mode`, `old_oid`, `new_mode` and `new_oid` are NULL on the absent side instead of
  `000000` and a zero id, so a join on them never matches a non-existent object. The RFC did
  not say.
- A `.gitmodules` that git cannot parse gives no rows and does not fail the crawl: it is
  data the remote wrote. Submodule rows repeated across runs are removed by the view's
  latest row per key.
- Views: every table has a view. A table with files reads them with `read_parquet(...,
  filename = true, file_row_number = true)` and keeps the latest row per key with `QUALIFY
  row_number() = 1`; a table with no files is an empty view (`CAST(NULL AS T) ... WHERE
  false`) whose columns come from `lake.Columns`, which reflects over the row struct.
- CLI forms: the brief's `files [--repo R] [--at REF|OID] [path-prefix]` and `history
  [--repo R] <path>` replace the CLI section's `files <repo>` and `history <repo> [path]`.
  Without `--repo`, the command uses the one repository that is not removed and fails when
  there are more.
- `--at` takes a ref of the last snapshot (the exact name, then `refs/heads/<name>`, then
  `refs/tags/<name>`; an annotated tag is peeled) or a full commit, tag or tree id. With no
  `--at`, the snapshot's HEAD target is used. Abbreviated ids are not accepted, and an id is
  not checked to belong to the repository.
- `history` needs a path and walks the first-parent chain in Go from `commit_parents`
  (`idx = 0`) of the repository's commits; a directory path matches every change under it.
- go-enry v2.9.6 is new; duckdb-go moved to v2.20001.0 (bindings and libduckdb v0.20001.0,
  released 2026-11-23) under the latest-modules rule.

Built:

- `src/git/difftree.go`: `DiffTree(ctx, mirror, pairs, fn)` runs one `diff-tree --stdin -z
  --raw --no-renames -r` per crawl and streams `Change` values through `diffParser`.
  `src/git/gitmodules.go`: `Gitmodules` (`config --blob --no-includes --list -z`) and
  `ParseGitmodules`, with URLs through `SubmoduleURL` and `NormalizeURL`, which strip
  credentials. `src/git/catfile.go`: the stream accepts any id list for the blob pass.
- `src/lake/schema.go`: row structs for `changes`, `file_versions`, `submodules` and
  `languages`, `lake.Columns`. `src/lake/seen.go`: the `diffed` and `fileversion` kinds.
- `src/crawl/changes.go`, `crawl.go`, `ingest.go`: the diff pass, the pending file
  versions, the second blob pass that writes blobs, file versions and submodules, and the
  languages rows, written once per linguist commit.
- `src/query/query.go`: the latest-row views, the empty views, the macros `files_at(tree)`,
  `commits_of(repo)` and `head_files(repo)`, and `SQL` with arguments.
- `cli/files.go`: `ahto files` (PATH, MODE, KIND, OID, LANGUAGE) and `ahto history`
  (COMMIT, DATE in RFC 3339 UTC, AUTHOR, SUBJECT) in every `-o` format.
- Tests: `TestDiffParser`, `TestDiffTree`, `TestGitmodules`, `TestChangesAndFileVersions`,
  `TestShallowThenFullChanges`, `TestEmptyViewsLatestRowsMacros` and
  `TestFilesHistoryMatchGit` (a fixture with a subdirectory, a delete, a symlink, an
  executable, a merge, a mode change, a type change, a gitlink and a name with a space and a
  non-ASCII letter; `files --at` against `git ls-tree -r` for branches, tags, a commit, a
  tree and a tag id and 6 path prefixes; `history` against `git log --no-renames
  --first-parent` for every path and 6 directories).

### Phase 2, slice B, 2026-11-23

Asked: the query commands `query file`, `explain`, `schema [table]` and `export --format
json|csv|parquet --out <path>`; `inspect <object id or ref>`; `storage compact [table]`, `gc`
and `verify`; the global table `blob_contents(blob_oid, text)` with `lake.content.scope` and
`lake.content.max_bytes`; the Phase 2 acceptance on github.com/golang/example; and, from
[study 0005](../studies/0005-phase-2-benchmarks-and-ducklake-spike.md), five bugs, the
DuckLake decision and the B6 result.

Found:

- golang/example has 76 first-parent commits on 2026-11-23, so the acceptance "100 commits"
  is checked on all 76.
- Bugs 1 to 3 of study 0005 had one cause: a lake crawled with `--commit <oid>` records every
  advertised ref in its snapshot, but crawls only the named commit, so the readers that
  started at the snapshot's HEAD target found a commit that is not in the lake. `history`
  then printed only its header, `files` failed with "object ... is not in the lake", and
  `files --at HEAD` was refused.
- `lake.parquet.max_file_rows` was validated but unused.
- DuckDB's `autoinstall_known_extensions` was on, so a `query sql` naming a known extension
  downloaded it at run time.
- B6 (study 0005): `files_at` is about 780 times slower than `git ls-tree -r` on golang/go.

Decided:

- The snapshot keeps recording every advertised ref: the snapshot id hashes the whole
  advertisement and `refs.selected` marks the crawled ones. Readers default to the crawled
  tip: when HEAD's target was not crawled and exactly one crawled tip exists, `files`,
  `history` and `inspect HEAD` use it; naming an uncrawled ref fails with "was not crawled".
- The crawl's Parquet writers roll to a new file after `max_file_rows` rows.
- The query engine sets `autoinstall_known_extensions` and `autoload_known_extensions` to
  false unless the duckdb options set them.
- `blob_contents` holds text only: valid UTF-8, no NUL byte in the first 8,000 bytes, at most
  `lake.content.max_bytes` (default 1 MiB). `lake.content.scope` is `baseline` (default: the
  blobs of the baseline commit's tree), `all` or `none`. A blob is copied by the crawl that
  first reads it; a later change of scope does not fill in blobs already in the lake.
- `inspect` takes a full object id, `HEAD` or a ref of the last snapshot. Objects are global,
  so a full id needs no repository; a ref is not peeled, so a tag shows the tag object. Paths
  and abbreviated ids are not accepted.
- `storage compact` with no table compacts the tables with more than 64 files
  (`--min-files`); it writes sorted files of about 512 MB through DuckDB's COPY and publishes
  one manifest. `storage gc` takes out what `repo rm` left that no other repository reaches.
  `storage verify` checks each file's footer rows and bytes against the manifest and each
  seen index against its table.
- DuckLake is not adopted (Storage, Own manifest versus DuckLake). `tree_files` is the next
  piece of work (Not built).

Built:

- `cli/query.go`: `query file`, `explain`, `schema`, `export`. `cli/inspect.go`: `inspect`.
  `cli/storage.go` and `src/query/storage.go`: `compact`, `gc` and `verify`;
  `src/lake/verify.go`: the file and seen index checks. `src/lake/settings.go`:
  `lake.content`. `src/crawl/ingest.go`: the `blob_contents` rows. `cli/files.go`: the
  crawled-tip default and HEAD in `--at`. `src/lake/run.go` and
  `src/adapters/parquet/writer.go`: the file roll. `src/adapters/duckdb/duckdb.go`: the
  extension settings.
- Duplicates folded: one atomic write (`src/adapters/atomic.go`, since 2026-11-30 `src/internal/atomicfile`) for the lake, the Parquet
  writer and the seen index; one codec list (`src/adapters/codecs.go`) for the Parquet
  writer, DuckDB and `export`; the seen kinds and the file version id moved into `src/lake`,
  shared by the crawl and `storage gc`; `MergeSeen` split so that `WriteSeen` serves gc;
  `migrate status` prints through `writeTable`; the CLI tests share `ahtoOn` and `filesOf`.
- Tests: `TestQueryFileExplainSchemaExport`, `TestInspect`, `TestStorageCompactGCVerify`,
  `TestBlobContents`, `TestViewsMatchManifest` (also with `max_file_rows` 2 and the extension
  settings), `TestFilesHistoryMatchGit` (extended with the commit lake of the bugs) and
  `TestFilesHistoryMatchGitNetwork` (with `AHTO_TEST_NETWORK=1`).

### Built (Phase 3 for Go, 2026-11-23)

Asked (owner, 2026-11-23): parse Go into the planned parsing tables, once per distinct
blob, inside `ahto crawl` after the object tables and alone as `ahto parse [--repo]`,
incremental through the seen index, parallel and crash safe through the manifest publish;
serve the full syntax tree of one file through a `GetSyntax` rpc on SourceService, cached by
blob; `ahto inspect --ast <ref>:<path>` if cheap; measure on a copy of the golang/go lake of
B6. Parse Go with go/parser instead of tree-sitter. Then, after the sample below, the owner
asked to store the raw syntax tree too, on by default: "I would actually like to store it all
really that's fine, if someone wants to crawl golang needs to take under decision that it
costs space".

Found:

- A sample, measured 2026-11-23 (a throwaway sampler, not in the repository): 3,000 random
  distinct Go file versions of golang/go, 144.8 MB. go/parser ran at 101.8 MB/s on one core
  with 0 parse failures. The files had 143 syntax nodes per KB of source, 20.27 million nodes
  in the sample, so about 1.1 billion for all 191,272 Go file versions (7.91 GB). A raw node
  table took 139.0 MB in the sample in a naive layout (about 7.6 GB for everything), 52.8 MB
  in a delta layout (about 2.9 GB) and 33.4 MB in the delta layout without names (about
  1.8 GB). The sample had 673,002 declaration-like nodes, 17,717 imports, 1,013,221 calls and
  219,955 comments.
- go/parser is exact for Go (it is the parser of the Go toolchain), needs no cgo and has no
  grammar ABI to pin. `SkipObjectResolution` turns off its deprecated object resolution, so
  ahto resolves names with a scope pass of its own (`src/parse/scope.go`).
- parquet-go v0.32.1 encodings matter more than the layout. syntax_nodes was 4.8 GB with
  delta encoding on its integer columns and 3.12 GB with dictionary encoding on every column.
  The other tables went the other way: with dictionary encoding everywhere `calls` was
  973 MB, with delta encoding on the offset and index columns (which grow inside a blob) it
  is 401 MB.
- DuckDB refuses a Parquet file with a VARCHAR value that is not valid UTF-8. Go source can
  hold such bytes in a comment, a string literal, an import path (`"\xff"` is a valid
  import path literal) and, in a file with syntax errors, a name.
- go/parser starts the root `File` node at the `package` keyword. Its `FileStart` and
  `FileEnd` give the whole blob.
- The `head_files(repo)` macro takes the repository id, not its name; with a name it returns
  no rows, without an error. (Since 2026-12-24 it takes a name too, study 0154.)
- `lake.MirrorDir` returns a relative path when `lake.dir` is relative, and git then runs
  from `/`, so the measurement tool used an absolute lake directory.

Decided:

- Decision 9 changes for Go: Go is parsed with go/parser, in process, with
  `ParseComments|SkipObjectResolution`. The reason: go/parser is exact for Go, adds no cgo
  and has no grammar ABI to pin. The tree-sitter plan stays for the other languages.
- The owner chose full storage: syntax_nodes is stored by default
  (`lake.parse.syntax_nodes: true`), and its space is the user's choice. `--no-syntax-nodes`
  on `ahto crawl` and `ahto parse` leaves it out for one run; a blob parsed without nodes
  stays parsed, and `GetSyntax` parses it again on demand.
- Every parsing table is keyed by `blob_oid` and filled once per distinct blob, whatever path,
  commit or repository holds it. The seen index `parsed` (kind 7) holds the blobs that have a
  parse_status row, skipped ones included, so a second run reads nothing.
- Column changes against [Analysis tables](#analysis-tables-p3):
  - `parser_version_id` and `confidence` are dropped. `parse_status` replaces `analysis_runs`
    and `parser_versions`: one row per blob with `language`, `parser` (such as
    `go/parser go1.27.4 v1`: the parser and ahto's extraction version), `status` (`ok`,
    `syntax_error`, `skipped_size`, `skipped_generated`; `skipped_language` is reserved),
    `errors`, `error`, `bytes`, `nodes`, `duration_us` and `run_id`. The seen index does not
    hold the version; since 2026-11-23 the next `ahto parse` or crawl parses again every
    blob an older extraction version parsed and drops its old rows (see
    [Built: parse switches, reparse and rebuild](#built-parse-switches-reparse-and-rebuild-2026-11-23)).
  - `references` is split in two: `symbol_refs` (named so because `references` is an SQL
    keyword) holds uses of names that are not calls, with `kind` `type` or `value`,
    `qualifier`, `import_path` and `symbol_idx` (the declaration it is inside); `calls` holds
    every call expression, conversions included, with `callee`, `qualifier`, `import_path`,
    `caller_idx`, `args`, the span and `receiver_type` (Swift only, RFC 0069). `resolution` is `same_file`, `import`, `local`, `value` (study 0146),
    `predeclared` (calls only) or `none`. Callers and references take an `import_path` to
    name the directory that is that path, ends in `/` and it, is `src/` and it (GOROOT), or
    ends in `/src/` and it (ADR 0049). Local variables, fields, predeclared names and
    names that a call already holds are not in `symbol_refs`.
  - `imports` gains `name` (the name the file uses: the alias, else the last path element
    without a `/vN` suffix, a `.vN` suffix, a `go-` prefix or a `-go` suffix), `end_byte` and
    `start_byte`, and drops `kind`. `path` is unquoted; it stays as written when unquoting
    fails or gives bytes that are not UTF-8.
  - `comments` gains `directive` (a `//go:`, `//line`, `//export`, `//extern` or `// +build`
    line) and `text_raw` (the bytes, when not valid UTF-8). `text` is not truncated and
    `truncated` is dropped. `kind` is `line` or `block`; a doc comment is one with a
    `symbol_idx`.
  - `symbols` gains `exported` and `signature` (the parameters and results as written,
    whitespace collapsed). `kind` is `function`, `method`, `type`, `struct`, `interface`,
    `constant`, `variable`, `field` or `interface_method`; `container` is the receiver type of
    a method and the type of a field or interface method. `doc` is not truncated.
  - `syntax_nodes` is new, in the delta layout of the sample: `blob_oid`, `parent_delta`
    (rows back to the parent, 0 for the root), `start_delta` (start byte minus the previous
    node's start byte; 0 for the root, negative after a doc comment), `len`, `depth`, `kind`
    (the go/ast type name), `name` (the full Ident name, the full BasicLit value as written, or
    the operator or keyword of BinaryExpr, UnaryExpr, AssignStmt, IncDecStmt, BranchStmt and
    GenDecl) and `name_raw` (the bytes, when not valid UTF-8). There is no `node_idx` column.
- Row order: a blob's nodes are written together, in preorder, into one file, and nothing
  reorders rows inside a file. Compaction sorts syntax_nodes by `blob_oid`, then file name,
  then row number in the file, so a blob's rows keep their order. The `syntax_tree` view
  gives the absolute form back with window functions over `PARTITION BY blob_oid ORDER BY
  filename, file_row_number`: `node_idx = row_number() - 1`, `parent_idx = node_idx -
  parent_delta` (NULL for the root), `start_byte = sum(start_delta)` over the rows up to this
  one and `end_byte = start_byte + len`.
- Parquet encodings: dictionary for syntax_nodes, strings and small integers; delta for `idx`,
  the byte offsets and the lines of the other tables; plain for parse_status except `status`.
- Every VARCHAR is valid UTF-8: comments and syntax node names keep bad bytes in `_raw` BLOB
  columns; other names in a file that is not valid UTF-8 get U+FFFD for each bad run.
- The root `File` node spans the blob, from 0 to its size.
- Candidates are the blobs of `file_versions` with `language = 'Go'` and a regular file mode.
  Blobs larger than `lake.parse.max_bytes` (default 4 MiB, at most 1 GiB so every offset fits int32) are `skipped_size`; blobs go-enry
  marks generated are `skipped_generated` unless `lake.parse.skip_generated` is false. A blob
  is generated only when every path that holds it is (ADR 0048): one held at a vendor path and
  at the package's own path is parsed. A blob skipped as generated is parsed again once a path
  that is not generated holds it.
- `GetSyntax` reads syntax_tree when parse_status says the blob was parsed with nodes,
  and parses the blob on demand otherwise; the answer says which (`stored`).

Built:

- `src/parse/golang.go`: `Go(src, Options)` parses one file and returns the rows of every
  table and the node list. `src/parse/scope.go`: the scope pass (package-level names, imports,
  function scopes with parameters, results, receivers and type parameters, block scopes,
  type switch variables). `src/parse/nodes.go`: the delta layout both ways.
- `src/parse/run.go`: `Run`, the derive stage. It lists the candidates with one query, drops
  those in the seen index, reads the bytes of the rest through the existing `src/git`
  `cat-file` stream, one repository after another, and hands them to one worker per core.
  Each worker writes its own files of every table; a blob's rows of one table go into one
  row group. The run publishes the tables and the new seen index in one manifest, so a crash
  leaves the lake as it was.
- `src/parse/syntax.go`: `Load`, the stored tree or a parse on demand.
- `src/lake/parse.go`: the table names, statuses and row types; `src/lake/settings.go`:
  `lake.parse` (`syntax_nodes`, `max_bytes`, `skip_generated`); `src/lake/seen.go`: kind 7;
  `src/lake/run.go`: `Table` and `AddFile` are safe from several goroutines;
  `src/lake/writer.go`: `TableWriter[T]`, a table's Parquet files in one run, rolled at
  `lake.parquet.max_file_rows`.
- `src/query/parse.go`: sort keys, GC and seen index checks of the parsing tables, and the
  `syntax_tree` view.
- `ahto crawl` runs the stage after the derive stage; `ahto parse [--repo name]...
  [--no-syntax-nodes]` runs it alone. `ahto storage status` lists the size of every table,
  syntax_nodes included.
- `GetSyntax` on `ahto.source.v1.SourceService` (`GET /v1/source/syntax`): repository,
  full commit id and path in (a path that is not `.go` is `FailedPrecondition`); the blob, language, parser, status, first error, `stored`, and the
  nodes (kind, parent, depth, start, end, name) out, cached by blob in the source service's
  LRU. `ahto inspect --ast <ref>:<path>` prints it.
- Duplicates folded: the crawl's own generic Parquet table writer (`src/crawl/ingest.go`)
  became `lake.TableWriter`, which the crawl and the parse stage share.
- Tests: `TestGoTables` (every table on one file), `TestGoSyntaxError`, `TestNodeRowsUTF8`,
  `TestTablesUTF8`, `TestImportName`, and `TestRun` (a gittest repository: each table, a
  syntax error file, a size skip, the same blob at two paths parsed once, a second run that
  parses nothing, a run without nodes, the stored tree node for node, the tree on demand,
  `storage verify`); `TestGetSyntax` (the tree at two commits, on demand before a parse
  run and stored after it, a file with a syntax error, REST with an ETag);
  `TestParseAndInspectAST` (ahto parse after a crawl parses nothing, `inspect --ast` from
  syntax_nodes and, after `crawl --no-syntax-nodes`, on demand, `storage status`).

Measured 2026-11-23 on a copy of the B6 lake (golang/go, 191,272 distinct Go blobs; Apple M4
Pro, 14 cores, 48 GB; Go 1.27.4; DuckDB v2.0.0). 177,491 blobs parsed (6.90 GB), 4,560 of
them with syntax errors (test data of the Go compiler), 13,781 skipped (generated or larger
than 4 MiB). 112 files of syntax_nodes, 14 of each other table.

| Table | Rows | Parquet | Sample estimate |
|---|---|---|---|
| syntax_nodes | 1,037,619,993 | 3.12 GB | 1.1 billion rows, 2.9 GB |
| symbol_refs | 62,395,607 | 366 MB | |
| calls | 59,149,392 | 401 MB | 55.3 million rows |
| comments | 39,540,739 | 585 MB | 12.0 million rows |
| symbols | 14,774,613 | 353 MB | 36.8 million declaration-like nodes |
| imports | 1,089,588 | 10.6 MB | 0.97 million rows |
| parse_status | 191,272 | 8.6 MB | |
| all | | 4.84 GB | |

The lake before parsing was 1.19 GB, the bare mirror included. The comments estimate counted
comment groups, and the declaration estimate counted every spec, field and parameter list;
the tables hold single comments and named declarations.

Wall time of `parse.Run` on the whole lake: 48 to 58 s with syntax_nodes, 29.7 s without, so
the nodes cost about 18 s more. CPU time was about 468 s, peak RSS 4.69 GB. The derive stage
of RFC 0005 (`tree_files`) took 17.1 s before it on the same lake.

Example queries, times in DuckDB through `query.Engine` on the same lake:

| Query | Time | Result |
|---|---|---|
| Definitions of the function `gopark` across history: `SELECT count(*), count(DISTINCT body_hash) FROM symbols WHERE name = 'gopark' AND kind = 'function'` | 0.066 s | 802 blobs, 13 distinct bodies |
| Who calls `gopark` at HEAD: `SELECT f.path, c.start_line FROM head_files(<repo id>) f JOIN calls c ON c.blob_oid = f.oid WHERE c.callee = 'gopark'` | 1.54 s | 19 calls in 10 files of `src/runtime` |
| Most imported packages across history: `SELECT path, count(*) FROM imports GROUP BY 1 ORDER BY 2 DESC LIMIT 10` | 0.005 s | fmt 75,981 file versions, strings 59,812, os 49,837 |
| Most imported packages at HEAD (the same, joined to `head_files`) | 1.43 s | fmt 2,237 files, testing 1,763, strings 1,442 |
| The syntax tree of one blob: `SELECT * FROM syntax_tree WHERE blob_oid = ?` | 0.062 s | 25,195 nodes |

Not built: other languages (tree-sitter, decision 9); symbol lineage (Phase 5); a check that
symbols at HEAD match `go doc` for 20 packages; the `index`, `code` and `search` commands of
the Phase 3 plan (the tables answer through `query sql`); a type checker, so calls and
references stay syntax-based candidates.

### Built (parse switches, reparse and rebuild, 2026-11-23)

Asked (2026-11-23, the decisions under [Not built](#not-built), then the owner the same day):
a `--no-parse` flag on `ahto crawl` and a setting `lake.parse.enabled` (default true); an
automatic reparse when `parse.Version` changes; and, from the owner, "keep the automatic
reparse on a parse.Version change, AND add a manual `ahto parse --rebuild`", which parses
every Go blob again whatever its version, after a crash, on a suspect lake or on purpose,
through the same run and supersede path, and respects `--repo`, `--no-syntax-nodes` and
`--lock-timeout`.

Found:

- `parse_status.parser` already holds the extraction version as its last word (` vN`), so no
  new column is needed. The Go toolchain version in the same string is not a reason to
  parse again: the same source gives the same rows.
- The seen index `parsed` holds a blob once it has any `parse_status` row, so a version
  check has to read `parse_status`, not the index.
- Parsing a blob again without dropping its old rows would leave two rows per key in every
  parsing table; a read-time "latest row per key" view would cost a window over
  syntax_nodes (1.04 billion rows on golang/go) on every read.
- `maintenance.rewrite` (`src/query/storage.go`, used by `storage gc` and `compact`) already
  rewrites a table's files keeping the rows that match a condition, sorted by the table's
  key; it only needed to run inside a run its caller owns.

Decided:

- `lake.parse.enabled: false` and `crawl --no-parse` leave out the crawl's parse stage only;
  `ahto parse` still parses when run by hand. Parsing stays on by default.
- The supersede is physical and atomic. The parse run writes the new rows, then
  `query.Supersede` (`src/query/parse.go`) rewrites, in the same run, the files of each
  parsing table that holds rows of a parsed-again blob, without those rows, and the run
  publishes with `Replace` on those tables. Either the new rows and the rewritten files are
  published together or nothing is, so a blob is never counted twice, even after a crash.
  A table with no row to drop is not rewritten. This is the one path for both the automatic
  reparse and `--rebuild`: `onRun` was split out of `begin` so Supersede reuses
  `maintenance.rewrite`; there is no second rewrite path.
- A candidate blob is stale when the highest ` vN` of its `parse_status` rows is below
  `parse.Version` (a parser string without the suffix counts as v0). The next `ahto parse`
  or crawl parses a stale blob again by itself; `--rebuild` (`RunOptions.Rebuild`) treats
  every candidate as stale. Both report `reparsed`, the blobs whose old rows were dropped.
- `--rebuild` also applies a changed `lake.parse.max_bytes` or `skip_generated`, since it
  parses every blob again under the current settings. With `--repo` it rebuilds only the
  Go blobs in the named mirrors; a blob no mirror has keeps its old rows, since there is
  nothing to parse it from.

Built: `RunOptions.Rebuild`, `Stats.Reparsed` and the stale check in `src/parse/run.go`;
`query.Supersede` and `onRun`; `--rebuild` in `cli/parse.go`; `--no-parse` and
`Parse.Enabled` in `cli/crawl.go` and `src/lake/settings.go`; the README.

Tests (one group, `go test ./src/parse/ ./cli/`):

- `TestReparse` (`src/parse/run_test.go`): a run under an older parser string, then a run
  under the current one, parses all 3 blobs again (`reparsed` 3) and the tables then hold
  exactly that run's rows, one `parse_status` row per blob, no duplicate key in `symbols`,
  `calls` or `syntax_tree`, and every row on the current parser; the next run reads
  nothing. `Rebuild` gives the same tables; `Rebuild` with `NoSyntaxNodes` leaves
  syntax_nodes empty and the next `Rebuild` fills it again. A `Rebuild` limited to a second
  repository that shares one blob parses 2 blobs, drops the old rows of the shared one and
  leaves the other repository's blob on its old run: the partial rewrite path.
- `TestCrawlNoParseAndRebuild` (`cli/parse_test.go`): `crawl --no-parse` leaves
  parse_status empty and `ahto parse` then parses with `reparsed` 0; `parse --rebuild`
  reparses every blob with the same row counts; `parse --rebuild --no-syntax-nodes --repo
  <id> --lock-timeout 5s` keeps parse_status and empties syntax_nodes; a crawl with
  `lake.parse.enabled: false` parses nothing.

### Built (Phase 3 for other languages, 2026-11-26)

**Asked (owner, 2026-11-26).** The site's "Stored per language" table said "Not yet" for
Rust, C/C++, PHP and JavaScript. The owner wants full parsing for them, not a placeholder.
The first batch: Rust, C, C++, PHP, JavaScript, TypeScript, TSX, Python and Java.

**Found (Go proxy and module source, 2026-11-26).**

- `github.com/tree-sitter/go-tree-sitter` is at v0.25.0. That answers the open question of
  decision 9: it loads the current grammars (ABI 14 and 15), and every grammar of the batch
  publishes a Go binding under `bindings/go` in its own module. The versions taken are c
  v0.24.2, cpp v0.23.4, java v0.23.5, javascript v0.25.0, php v0.25.2, python v0.25.0,
  rust v0.24.2 and typescript v0.23.2, each the newest on the proxy.
- The binding is cgo only. ahto's release binary is already cgo (DuckDB), but
  `CGO_ENABLED=0 go build ./entrypoint` must keep working.
- The grammars ship `tags.scm` queries. They cover definitions and calls, but not imports,
  signatures, doc comments or refs in the shape of the existing tables.
- The parsing tables and the parse run assumed Go in three places: the candidates query
  (`language = 'Go'`, `.go` paths), the parser string, and `parse.Load` for the code view.

**Decided.**

- **Go node rules instead of `tags.scm`.** One extractor walks the tree and fills the same
  six tables as Go: symbols, imports, calls, refs, comments and syntax nodes. Each language
  adds a visit function of node rules (`src/parse/treesitter_lang.go`). This is a deviation
  from decision 9, which named `tags.scm`. The queries give no imports, signatures or doc
  ownership, and a second extraction path would duplicate the Go one.
- **In-process, behind a build tag.** `treesitter.go` is `//go:build cgo`, and
  `treesitter_off.go` is the stub. A build without cgo parses Go only and says so through
  `Languages()`. No parse worker child process yet, which is also a deviation from the
  Phase 3 plan. Each grammar keeps a pool of parsers, and every parse is bounded by the
  existing `max_bytes` setting.
- **One dispatch.** `Parse(lang, src, o)`, `ParserOf`, `LanguageOf`, `Parses`, `Languages()`
  and `Extensions()` in `src/parse/languages.go` are the only entry points. `run.go`,
  `cli/parse.go`, `source/syntax.go` (GetSyntax) and `parse.Load` call them. There is no
  per-language branch outside `src/parse`.
- **Language names are go-enry's** (`file_versions.language`). A blob go-enry did not label
  but whose `tree_files` path has a known extension is a candidate too, by extension.
- **The parser string names the grammar and its version** from the build info, for example
  `tree-sitter v0.25.0 tree-sitter-rust v0.24.2 v1`. The trailing extraction version stays
  `parse.Version`, so a grammar upgrade alone does not reparse; bumping `Version` does.
- **syntax_nodes.kind** holds the grammar's node kind for these languages (such as
  `function_item`), and `name` holds identifiers and literals. Error and missing nodes count
  in `parse_status.errors`, and the status is `syntax_error` when there is at least one.

**Built.**

- `src/parse/languages.go`, `treesitter.go` (grammar loading, the parser pool, the tree
  copy, the extractor helpers and doc comment ownership), `treesitter_lang.go` (the visits
  for Rust, C and C++, PHP, JavaScript, TypeScript and TSX, Python and Java) and
  `treesitter_off.go`.
- `run.go` builds the candidates query from `Languages()` and `Extensions()`, and carries
  each blob's language to the worker. The `parse_status` row gets the blob's language and
  `ParserOf(lang)`.
- `cli/parse.go` and `src/source/syntax.go` take any parsed language. The GetSyntax cache
  key includes the language.
- Fixed while testing: a line comment's trailing newline counted as the gap to the next
  declaration, so a Rust `///` doc before `#[derive]` was lost; CommonJS
  `const x = require('y')` gave both an import and a constant symbol, and now gives only
  the import.

**Proof (2026-11-26).**

- `TestTreeSitterLanguages` (`src/parse/treesitter_test.go`, cgo only): one sample per
  language. For each sample it checks that the language parses, that the status is ok, that
  the root node spans the file, that there are no errors, and that symbols, imports and
  calls are not empty. The rows match a golden file in `testdata/treesitter/`, which
  `AHTO_TS_UPDATE=1` rewrites. A broken source per language gives `syntax_error` with an
  error text. It also checks `ParserOf` and `LanguageOf`.
- `mise run ci` exit 0 (fmt, lint, vet, tests and the build, with and without cgo).

**Not built.**

- Known gaps in the rows: JavaScript `extends Base` and PHP base clauses give no ref. A PHP
  parameter type ref is owned by the class, not the method. Python gives no refs.
- No parse worker child process, and no grammar crash isolation. A C crash in a grammar
  takes the parse run down.
- The `index`, `code` and `search` commands; symbol lineage (Phase 5).

### Built (blockchain languages, 2026-11-26)

**Asked (owner, 2026-11-26).** "once the first batch of languages is finished, please continue
with adding more languages inside. One of the language is solidity that I would love to add.
We need major blockchain languages as well to be supported".

**Found (2026-11-26).**

- The smart contract languages in wide use, and their grammars:

  | Language | Chain | Grammar | Version | Licence | How it is linked |
  |---|---|---|---|---|---|
  | Solidity | Ethereum and every EVM chain | JoranHonig/tree-sitter-solidity | v1.2.14-0.20260211092514-048fe686cb1f | MIT | vendored C |
  | Cairo | Starknet | starkware-libs/tree-sitter-cairo | v0.0.0-20260723073934-638b096f2761 | Apache-2.0 | vendored C |
  | FunC | TON | tree-sitter-grammars/tree-sitter-func | v1.0.1-0.20240427153908-f780ca55e65e | MIT | vendored C |
  | Tact | TON | tact-lang/tree-sitter-tact | v1.6.0 | MIT | Go module |
  | Move | Aptos and Sui | aptos-labs/tree-sitter-move-on-aptos | v0.0.0-20261123223516-1a2ad5fcdb97 | Apache-2.0 | Go module |
  | Noir | Aztec and other zero knowledge chains | hhamud/tree-sitter-noir | v0.0.0-20260325141652-89cc4dbbfbc4 | GPL-3.0 | vendored C |
  | Circom | zero knowledge circuits | Decurity/tree-sitter-circom | v0.0.0-20261018084425-75f447fd955e | MIT | vendored C |
  | Sway | Fuel | fuellabs/tree-sitter-sway | v1.0.1-0.20250902062214-9b7845ce06ec | Apache-2.0 | vendored C |

- Six of the eight have no Go binding that builds with go-tree-sitter v0.25.0. Their bindings
  are missing, are for the old smacker API, or need generated files that are not in the
  repository. Tact and Move have one, so they are plain Go modules.
- Vyper, Clarity (Stacks) and Aiken (Cardano) have no grammar that parses their current
  syntax. Rust programs (Solana, Near, Polkadot ink!) are already covered by the Rust parser.
- go-enry knows no FunC, so `file_versions.language` is NULL for `.fc` and `.func` files, and
  `parse` never picked them.
- Circom's grammar puts the space before a name inside the name node, so `Multiplier` was
  stored as ` Multiplier` and a call to it did not resolve.
- Noir's grammar is GPL-3.0. Linking it into a binary that is given to others puts the whole
  binary under GPL-3.0. (ahto had no LICENSE file then; it is Apache-2.0 since 2026-11-26,
  ADR 0006.)

**Decided.**

- Vendor the six grammars without a usable binding as C sources in
  `third_party/treesitter/<name>` (src, a small `binding.go` and the LICENSE). They are
  about 10 MB. `scripts/grammars.sh` (`mise run grammars [name]`) refreshes them from upstream.
- Reuse the existing visitors where the syntax is close. Cairo and Sway call `rustVisit` for
  everything they share with Rust and handle only their own nodes.
- When go-enry gives no language, `parse` falls back to the file extension.
- Trim names in the shared `text` helper, not only in Circom.
- A reference with a qualified name (`a.b.c`) that does not resolve falls back to its last
  part, as the Rust path already did. This now applies to every language.
- Noir (updated 2026-11-26, ADR 0006): ahto is Apache-2.0, and Noir compiles only with
  `-tags noir` (`src/parse/treesitter_noir.go`). No release build sets the tag, and
  `mise run test:noir` and `lint:noir` keep the tagged build tested.

**Built.**

- `src/parse/treesitter_chain.go`: one visitor per language (`solidityVisit`, `cairoVisit`,
  `funcVisit`, `tactVisit`, `moveVisit`, `circomVisit`, `swayVisit`; `noirVisit` is in
  `treesitter_noir.go` since ADR 0006). Two shared
  helpers were added to the tree walker: `nameOf` (the first child of one of the given kinds)
  and `kidsOf` (all children of a kind).
- `src/parse/languages.go`: `.sol`, `.cairo`, `.fc`, `.func`, `.tact`, `.move`, `.nr`,
  `.circom` and `.sw`.
- `src/parse/run.go`: `candidatesQuery` uses the extension when the language is NULL.
- `src/parse/treesitter.go`: `text` trims spaces; the qualified-name fallback in `finish`.
- `mise.toml`: the `grammars` task. `.claude/skills/ahto-ci` names the vendored grammars.
- Each language gives symbols (contracts, modules, structs, enums, events, functions,
  constants and storage), imports, calls and type refs, with the doc comment and visibility
  where the language has them.

**Proof (2026-11-26).**

- `TestTreeSitterLanguages` covers the eight new samples. The golden files are in
  `src/parse/testdata/treesitter/`. The batch 1 goldens did not change when the fallback and
  the trim went in.
- `TestRunBlockchainLanguages` (`src/parse/run_chain_test.go`) crawls a repository with a
  FunC file and a Solidity file. It checks that the FunC row has no language, that both blobs
  are parsed, and that the symbols are `Token`, `helper` and `supply`.
- golangci-lint and gitleaks pass on `third_party/`, so nothing excludes the vendored code.
- `mise run ci` exit 0.

**Not built.**

- Vyper, Clarity and Aiken (no usable grammar).
- A Move type ref in a function signature is owned by the module, not the function.
- Noir in the default build: it waits for a permissive Noir grammar (ADR 0006).

### Built (live crawl progress, 2026-11-24)

**Asked (owner, 2026-11-24).** A crawl of a large repository with `--all-branches` printed
the config line and then nothing for minutes. The owner wants the crawl to show what it
crawls, which stage it is in and how far that stage has got.

**Found.**

- The crawl had no progress hook. The fetch ran git with `--quiet`, and the stages after it
  (list, read, diff, blobs, write, publish, then derive and parse in `syncer.Refresh`)
  logged nothing until the end.
- `syncer.RefreshOptions` had a `Stage func(string)` used only by the sync jobs to set
  `SyncJob.stage` (waiting, crawling, deriving, parsing).
- git prints its counters on stderr with `--progress`, ending a moving line with `\r` and a
  finished step with `, done.` and `\n`.

**Decided.**

- One hook for the whole run: `crawl.Options.Progress func(crawl.Progress)`, where
  `Progress` is `{Input, Stage, Done, Total, Detail}`. The input is redacted. The stages are
  constants in `src/crawl/progress.go`, in order: discover, fetch, keep, list, read, diff,
  blobs, write, publish, derive, parse.
- `syncer.RefreshOptions.Progress` replaces `Stage` and takes the same type, so the CLI and
  the sync jobs use one function. `src/syncer/jobs.go` maps derive to "deriving", parse to
  "parsing" and every other stage to "crawling". The job stage values the UI reads are
  unchanged.
- git's progress travels in the context (`git.WithProgress`), so no runner signature
  changed. Under it, `Fetch` swaps `--quiet` for `--progress`. A writer splits stderr at
  `\r` and `\n`: progress lines go to the hook, every other line stays in the error text
  (`src/git/progress.go`).
- A stage reports at most every 100 ms; its start and its last count are always sent.
- The CLI's stderr is a `statusWriter` (`cli/progress.go`) that holds one live line at the
  bottom of a terminal. A log line clears it, prints and draws it again, so logs and the live
  line never mix. A redraw every second keeps the elapsed time moving while git is silent.
  When a stage ends, its line stays with the time it took and its last counts. Off a
  terminal, each stage's start and end is one info log line. stdout is untouched, so
  `--output` stays clean.
- The logger's colour check unwraps the writer (`logger.Terminal`), so colours still work
  through `statusWriter`.
- `golang.org/x/term` v0.48.0 (the latest on the Go proxy, 2026-11-24) gives the terminal
  width, so the live line never wraps.

**Built.**

- `src/git/progress.go`; `Run` in `src/git/runner.go` and `Fetch` in `src/git/mirror.go`
  use it.
- `src/crawl/progress.go` (stages, `Progress`, the throttled reporter, `gitCounts`,
  `refList`), with reports from `crawl.go`, `ingest.go` and `changes.go`.
- `src/parse/run.go`: `RunOptions.Progress func(done, total int64)` counts the files sent to
  the workers.
- `src/syncer/syncer.go` and `jobs.go` as above.
- `cli/progress.go` (`statusWriter`, `crawlView`), wired in `cli/cli.go` and `cli/crawl.go`.

What a terminal shows for `ahto crawl https://github.com/google/uuid --all-branches` (one
line per finished stage; the current stage redraws in place):

```
crawling https://github.com/google/uuid
  discover    0.4s  4/4 100%  4 selected: refs/heads/borman, refs/heads/master, ...
  fetch       0.8s  Resolving deltas: 100% (362/362), done.
  keep        0.0s  4 tips
  list        0.0s  604/604 100%  604 objects
  read        0.0s  604/604 100%  168 commits, 168 trees, 0 tags
  diff        0.0s  168/168 100%  389 changes
  blobs       0.0s  268/268 100%  268 blobs, 286 file versions
  write       0.0s  snapshot, ref updates and run
  publish     0.2s  manifest 1
  derive      0.1s  read models
  parse       0.3s  224/224 100%  Go files
```

**Tests (2026-11-24).**

- `src/git/progress_test.go`: the stderr split, written in 7-byte pieces; the `--quiet` swap;
  a real fetch under `WithProgress` that reports git's "Receiving objects: 100%" line.
- `src/crawl/progress_test.go`: a crawl of the fixture reports the nine crawl stages in
  order, each report with its input, read complete at its end and blobs at 5 of 5; git
  count parsing; the ref list.
- `cli/progress_test.go`: the status line is cleared and drawn again around a log line;
  counts and durations; no live line off a terminal.
- `mise run lint` 0 issues; `mise run test` passes. A real crawl of github.com/google/uuid
  under `script` (a pseudo-terminal) and with stderr piped, both shown above.

**Not built.**

- Progress for `ahto parse` and `ahto storage derive` run on their own.
- A detail field on `SyncJob`, so the UI could show the counts too. Built later the same
  day as `SyncJob.step` (RFC 0005, "Built: sync job steps").
- Per-object progress inside derive (it reports its start and end only).

## Proof (2026-11-23)

Slice A, measured on darwin/arm64 with Git 2.55.0, Go 1.27.4 and DuckDB v2.0.0:

- `go test ./src/git/... ./src/crawl/... ./cli/...` passes, and `mise run ci` exits 0.
  `AHTO_TEST_NETWORK=1 go test -run Network ./cli/` passes against github.com/golang/example.
- The HEAD-state fixtures ran against real repositories: a bare mirror with `main`, `dev`, an
  annotated tag (peeled id checked) and a lightweight tag; the same mirror with a detached
  HEAD (`update-ref --no-deref`) and with HEAD at a missing branch (`symbolic-ref`), which
  `ls-remote` reports with no HEAD id, so it is dangling; an empty bare repository; and a
  `--object-format=sha256` repository. This also verifies `ls-remote` pattern filtering
  locally: `refs/notes/*` lists the notes ref and an unrequested `refs/pull/1/head` stays out.
- `TestEnvDropsGit` sets `GIT_DIR`, `GIT_CONFIG_PARAMETERS`, `GIT_ASKPASS`, `GIT_SSH` and a
  secret-looking variable in the parent and checks none reaches a fake git that prints its
  environment. `TestRunTimeoutKillsGroup` checks a 200 ms timeout ends a fake git and the
  child it started.
- `ahto doctor` on this machine: git warn (2.55.0 may lack the CVE-2026-111760 fix), lake ok
  (not created yet), duckdb ok. It exits 0.
- `ahto crawl --dry-run https://github.com/golang/example`: 1 ref advertised, HEAD normal at
  `refs/heads/master`, baseline `refs/heads/master`.
  `ahto crawl --dry-run --tag 'go1.23.*' https://github.com/golang/go`: 567 refs advertised,
  14 selected (master and 13 lightweight tags, checked with plain `git ls-remote`).
- A URL with `user:secret@` and `?token=` printed no secret in any output format.

Slice B, on the same machine with Git 2.56.1:

- `go test -race ./src/lake/ ./src/git/ ./src/crawl/ ./src/adapters/parquet/ ./cli/` passes
  and `mise run ci` exits 0 (lint 0 issues, with and without the `duckdb_arrow` tag).
- `TestWriterStreams` writes 1000000 rows in 9 row groups through one writer.
- `TestPublishCrash` fails publish at each of the 5 steps and reopens: steps 1 to 4 leave the
  previous manifest (3 rows) with every named file present, step 5 (after `current`) the new
  one (8 rows); `runs/` is empty after each reopen and the next publish succeeds.
- `TestRecoverDeletesOrphans`: with `current` deleted, recovery rebuilds it at the right seq;
  an orphan data file 2 hours old and a manifest below the parent go; an orphan less than
  1 hour old, a file `current` names and the live manifest stay.
- `TestSeenMerge` checks the merged file equals the sorted union for 20 seeded inputs with
  overlap. `BenchmarkSeenHas`: 68 ns per lookup in an index of 1000000 SHA-1 ids, half hits.
- `TestFetchFixture` fetches branches, a merge, an annotated tag (peeled id checked), a
  lightweight tag, a symlink and a gitlink; the mirror holds only ahto's 4 refs and no template
  hooks. `TestKeepRefsSurviveForcePush` force-pushes main, deletes a branch, fetches with
  `--prune` and runs `gc --prune=now`: the old tip survives through its keep ref.
  `TestFetchCommitFallback` uses a fake git that refuses id refspecs, as a server without
  `uploadpack.allowAnySHA1InWant` does, and the commit arrives through the heads.
- The owner's repro on a built binary: `ahto crawl --log-level warn crawl --dry-run
  https://github.com/golang/example` prints `ahto: crawl: "crawl" is not a URL and no
  directory by that name exists` and exits 1 with no git run; a plain directory and a file
  give their one-line messages; `ahto --log-level warn crawl --dry-run
  https://github.com/golang/example` still plans 1 ref and exits 0.

Slice C, on the same machine with Git 2.56.1, Go 1.27.4 and DuckDB v2.0.0:

- `go test ./src/query ./src/crawl ./src/lake ./src/git/... ./cli` passes, and `mise run ci`
  exits 0.
- `ahto crawl https://github.com/golang/example` into an empty lake: published, 1 ref,
  76 commits, 225 trees, 220 blobs, 0 tags, in 2.3 s wall time. The same command again:
  `unchanged`, 0 new rows, the same snapshot id `480ac9e41e15...`.
- Incremental against full, into a second empty lake: `--depth 1` gave 1 commit, 32 trees and
  68 blobs; the full crawl after it fetched with `--unshallow` and added 75 commits,
  193 trees and 152 blobs. The sums (76, 225, 220) equal the single full crawl. A third crawl
  was `unchanged`. `query sql "SELECT count(*) FROM commits"` gives 76; `repo_commits` has
  77 rows for 76 commits, the tip once shallow and once not (raw history, see Not built).
- `query tables` after the three crawls: 20 files, 117969 bytes; `storage status`: manifest 3,
  1 repository, seen index 16624 bytes, mirror 412787 bytes.
- Two crawls started 0.5 s apart on one new lake: the second printed
  `ahto: lake: another ahto process is writing this lake` and exited 75; the first exited 0.
- golang/example advertises 1 branch, no tags and 84 pull requests (`git ls-remote`), so
  `--tag '*'` fails with `--tag "*" matches no advertised ref`, as designed.

Phase 2, slice A, on the same machine with Go 1.27.4 and duckdb-go v2.20001.0:

- `mise run ci </dev/null` exits 0 (test step 15.62 s, lint 0 issues).
- `ahto crawl https://github.com/golang/example` into an empty lake: 76 commits, 225 trees,
  220 blobs, 0 tags, 0 merges, HEAD `7f05d217867b2af52b0a28c6d1c91df97e1b5b39`; rows
  written: `changes` 230, `file_versions` 225, `submodules` 0, `languages` 804; 2.37 s
  wall time. The same crawl again: `unchanged`, the same counts.
- `ahto files` at HEAD: 71 lines, identical to `git ls-tree -r HEAD`. `ahto files --at` the
  40th first-parent commit: 40 lines, identical to `git ls-tree -r` of it.
- `ahto history` for 81 paths (every path `git log --name-only` names, plus the
  directories `hello`, `gotypes`, `outyet`, `slog-handler-guide` and `stringutil`):
  0 mismatches against `git log --no-renames --first-parent --format=%H -- <path>`.
  `ahto history README.md` takes 0.07 s wall time.

Phase 2, slice B, on the same machine with Go 1.27.4 and DuckDB v2.0.0:

- `mise run ci </dev/null` exits 0: lint 0 issues, test step 25.31 s (cli 18.1 s, crawl
  15.2 s, git 12.1 s, query 10.8 s).
- `AHTO_TEST_NETWORK=1 go test -run TestFilesHistoryMatchGitNetwork ./cli/` passes in 5.65 s:
  `files --at` equals `git ls-tree -r` for all 76 first-parent commits of
  github.com/golang/example, and `history` equals `git log --no-renames --first-parent
  --format=%H -- <path>` for 20 of its 76 paths (the directories `hello`, `gotypes` and
  `slog-handler-guide` and 17 files spread over the sorted list).
- A real lake from `scripts/build.sh`'s binary and `ahto crawl https://github.com/golang/example`:
  76 commits, 225 trees, 220 blobs, 1421 `tree_entries`, 225 `file_versions`, and 67
  `blob_contents` rows (359,340 bytes of text) under the default scope.
- `storage verify` on it: 17 files, 3426 rows, 5 seen indexes with 822 ids, no problem, 0.08 s.
  `storage compact --min-files 1`: `crawl_runs` went from 2 files (10,922 bytes) to 1 (3,537
  bytes), 2 rows before and after. `storage gc`: no removed repository, nothing to collect.
  `storage verify` again: 16 files, 3426 rows, no problem.
- After also crawling this repository (`--all-branches`) into the same lake: `storage verify`
  reports 31 files, 6905 rows and 1943 seen ids with no problem; `blob_contents` has 345 rows.
  `ahto inspect --repo github.com/golang/example HEAD` prints the tip commit and its parent.
- golang/go: a local mirror of github.com/golang/go (master at `235bacda`, not B1's pin
  `4f55df07`) crawled into a new lake in 64.7 s wall time with 951 MB peak RSS: 69,006
  commits, 376,744 trees, 251,482 blobs. `storage verify` on that lake: 18 files,
  22,784,051 rows, 5 seen indexes with 1,027,301 ids, no problem, 0.42 s.
- Every direct module in `go.mod` was already at its latest version on proxy.golang.org on
  2026-11-23 (`go list -m -u`), so `go.mod` did not change.

Planning, before the build:

- Read `cli/cli.go`, `cli/settings.go`, `src/config/source.go`, `src/adapters/adapters.go`,
  `src/adapters/secret.go`, `src/adapters/parquet/parquet.go`,
  `src/adapters/duckdb/duckdb.go`, `src/adapters/duckdb/bulk.go`, `scripts/build.sh`,
  `mise.toml`, `entrypoint/main.go` and RFC 0003, to mark existing items and find the
  duplicates.
- Counted Test functions at HEAD (58) and in the working tree (71); compared `go.mod` at HEAD
  and in the working tree.
- `go doc os.Root` (Go 1.27.4): `Rename` and `Link` exist. Read urfave/cli v3.14.0 source for
  `EnableShellCompletion`.
- golang/go measurements as listed in [What was found](#measured-on-githubcomgolanggo-2026-11-23),
  on a blobless bare clone, local Git 2.55.0.
- Checked both `diff-tree --stdin` input forms on that clone.
- The `ls-remote` HEAD states were tested by the research agent with Git 2.55.0. A local check
  of `ls-remote` pattern filtering was blocked by a local hook and is not verified.
- Outside facts come from the research of 2026-11-23 with the sources named in
  [What was found](#outside-facts-research-of-2026-11-23).

## Not built

- Phase 3 after Go (2026-11-23): other languages (tree-sitter, decision 9; the first batch
  of nine was built on 2026-11-26, see
  [Built: Phase 3 for other languages](#built-phase-3-for-other-languages-2026-11-26)); the `index`,
  `code` and `search` commands; the check against `go doc`; symbol lineage (Phase 5). The
  parse stage of golang/go peaks at 4.7 GB RSS. `lake.MirrorDir` gives a relative path for
  a relative `lake.dir`. `head_files` takes a repository id; a name returns no rows without
  an error (since 2026-12-24 a name works, study 0154). Built on 2026-11-23 from the two decisions of that day (the owner wants a fast
  prototype with no questions, so the session decided them, and the owner chose both kinds
  of reparse): `crawl --no-parse` and `lake.parse.enabled`, the automatic reparse on a
  `parse.Version` change and `ahto parse --rebuild`, see
  [Built: parse switches, reparse and rebuild](#built-parse-switches-reparse-and-rebuild-2026-11-23).
  Still open: a reparse rewrites every file of a parsing table that holds a parsed-again
  blob, so a version change on golang/go rewrites the whole 3 GB syntax_nodes table once
  (not measured); a blob that is in no mirror any more keeps the rows of its old version.
- `tree_files` (RFC 0005, chunks 2 and 3, 2026-11-23) holds the root tree of every ref tip a
  crawl selected and of each repository's head, once per root tree, written only by
  `query.Derive` with `git ls-tree -r`, so B6's trigger (16.3 s against 0.021 s for
  `git ls-tree -r` on golang/go; study 0005) is answered at every crawled tip: `FindFiles`
  reads it in 8 to 11 ms. Still open: a commit that is no crawled tip walks `tree_entries`
  (15 s on golang/go), and the `files_at` macro in plain SQL scans `tree_entries` for its
  walk even when `tree_files` has the root (2.1 s at head against 0.1 s for `tree_files`
  alone).
- The rest of Phase 2 after slice B: benchmarks B3 to B5. `storage verify` passed on a
  golang/go lake at master `235bacda`, not on B1's lake at the pin `4f55df07`. Phase 3 beyond Go, Phases 4 and 5.
- Phase 2, slice B limits: `inspect` takes no path (`HEAD:dir/file`) and no abbreviated id;
  `blob_contents` is not filled in after `lake.content.scope` changes, so blobs already in the
  lake keep the scope of the crawl that first read them; the `head_files(repo)` macro
  (`src/query/query.go`) still joins on the snapshot's `head_target`, so it returns nothing
  for a lake whose default branch was not crawled, where `ahto files` falls back to the one
  crawled tip; `storage compact` leaves the old files until the next recovery deletes them.
- Phase 2, slice A limits: abbreviated ids in `--at` are not accepted and a full id is not
  checked to belong to the repository; a tree name that is not valid UTF-8 has a NULL path in
  `files_at`; a shallow boundary commit is not diffed until a full crawl, so `history` lacks
  it where `git log` on a shallow clone shows it; the pending file versions and the
  diff-tree input are held in memory for one crawl; lakes written before this slice get no
  `changes` for their old commits.
- The duckdb adapter's `goTypes` map (`src/adapters/duckdb/functions.go`, Go type to
  driver type) overlaps `lake.Columns` (Go type to SQL type name). Not folded: duckdb-go
  keeps its type name table unexported, so a name table is needed either way.
- Slice C, not built from task 8: the askpass helper (`src/git/askpass.go`, the check in
  `entrypoint/main.go`) and `lake.git.credentials` at run time, so private HTTPS remotes
  need Git's own credential setup; `EnableShellCompletion`; the `mcp` group with
  `mcp-tools` as a hidden alias (`TestMCPAlias`); `-j`; `TestDetachedHead`,
  `TestDanglingHead`, `TestSHA256Fixture`, `TestHostileRepository` and
  `TestCredentialsNeverStored`; writing B1 and B2 into this RFC; the `otool -L` check of the
  release build.
- Slice C deviations: `Crawl` takes a resolved `crawl.Input` (its runner and redacted
  argument) instead of a runner and a URL; fsck and the lock timeout are settings
  (`lake.git.fsck`, `lake.lock_timeout`) set by the flags, not `Options` fields; there is no
  `DryRun` or `Parallel` in `Options`. `Result` also carries the input, repository name, run
  id, selected ref count and a warning.
- Slice C limits: the listed object ids are held in memory for one crawl; `repo_commits` is
  read whole for its dedupe; the first complete crawl lists every object in the mirror,
  unreachable ones included; UUIDs are
  stored as VARCHAR; the commits a selection names directly are outside the snapshot hash;
  the refspec list is passed on the command line, with no check of the argument length.
  Object sizes and counts in INT32 and INT16 columns (commit and tree `size`, `entry_count`,
  `parent_count`, `ref_count`, `depth`) saturate at the column maximum instead of failing.
- Slice C tree checks: a long path name is flagged per entry, not per full path;
  duplicate entries and unsorted trees are not flagged; the `.git` name check has no HFS+ or
  NTFS variants.
- Slice C query: the other `query` commands of the CLI section are not built. (The raw row
  history and the missing views of tables with no files were fixed in Phase 2, slice A: the
  views show the latest row per key, so `repo_commits` has one row per commit after a
  shallow and a full crawl, checked in `TestEmptyViewsLatestRowsMacros`, and every table
  has a view.)
- Not verified: why Git 2.56.1 leaves 2 unreachable commits after the merge in the `src/git`
  test fixture; that parquet-go writes NULL for every nil optional field (checked only for the
  columns the tests read back).
- Slice B skipped, as the brief allowed: the hostile-repository fsck suite of task 6. (The
  two codec lists it also skipped were folded into `src/adapters/codecs.go` in Phase 2,
  slice B.)
- The atomic write that existed three times (the lake's `writeFileSync`, the Parquet
  `Writer.Close` and `MergeSeen`) was folded into `src/adapters/atomic.go` in Phase 2 (since 2026-11-30 `src/internal/atomicfile`, RFC 0014),
  slice B.
- The lock and mmap fallbacks for systems without `flock` and `mmap` (`lock_other.go`, `seen_other.go`) are
  not verified.
- Slice A left for slice C the askpass helper and `lake.git.credentials` at run time, which
  slice C did not build either (see above), and `-j`.
- The CVE-2026-111760 check knows the patched lines 2.50.2, 2.55.1 and 2.56.1 only; other
  distribution backports were not copied from the advisory, so such a Git gets a warning.
- `ahto version` does not print the C compiler DuckDB was built with.
- The process group handling on Windows (`proc_other.go`) is not verified.
- `cli/migrate.go` printed its tables with its own tabwriter; Phase 2, slice B moved it onto
  `writeTable`.
- Out of scope: checkouts and working trees, push, blame, LFS object download, cross-repository
  name resolution, a verified call graph, a web UI, Windows, object storage for the lake.
- The allow and deny validation duplicated in `src/protocol` is left for a separate change.
- The duckdb `keys` helper cleanup is left to the owner of that package.
- The packaged release, following the iohr CLI release pattern (SDK ADR 0010), is a late
  step before production and is not planned here; the design keeps one binary with
  completions, no undeclared runtime dependency (`git` is declared) and `doctor` checks.

## Critical review, revised plan and implementation order

### What is weak in the plan above

1. **Phase 1 needs a way to look at the data.** With DuckDB linked into the one binary
   (2026-11-23), Phase 1 ships `query sql` and `query tables` on a small `src/query`, and
   `TestParquetReadByDuckDB` proves every file readable. `repo show` also prints per-table
   row counts from the manifest. The rest of `query` stays in Phase 2.
2. **Global object tables make `repo rm` incomplete.** Objects shared with other repositories
   cannot be deleted per repository. Revision: Phase 1 `repo rm` marks the repository removed
   in the manifest and in `repositories`, deletes its mirror, and views hide it; physical
   deletion waits for the Phase 4 reachability GC. The docs say disk space is not freed until
   then.
3. **Many small files.** Incremental crawls write tiny files per table, and opening many
   files slows every query. Revision: compaction with a file-count trigger (64) moves to Phase
   2, not Phase 4.
4. **The seen index is rewritten every publish.** At Linux scale that is hundreds of MB per
   crawl (estimate). Kept for Phase 1 because it is simple and correct; B3 and B7 decide.
5. **Confidence numbers for references and lineage look precise but are guesses.** Revision:
   they are documented as ordinal (higher is more likely), and Phase 5 replaces them with
   measured precision.
6. **The identity key can merge two repositories wrongly.** Kept, because merging ssh and
   https remotes of one repository is the common case; `--as` is the escape hatch and
   `repo show` lists every remote of a repository so a wrong merge is visible.
7. **The official tree-sitter binding is 25 months past its last tag and runs C on hostile
   input.** Revision: parse workers are child processes with limits; grammar versions are
   pinned to what the binding loads; a binding gap goes upstream first (decision 2). The
   registry keeps a pure-Go backend possible if the binding stalls, chosen then on B8 and
   the golden tests, not now.
8. **Changes skip merges in the measured figure.** First-parent diffs of merges can be large
   (a merge of a long branch). Revision: B1 reports merge change rows separately.
9. **The seen index may be redundant now that DuckDB is in process.** An anti-join of the
   new object ids against the `*_oid` columns of the lake could replace it. Kept for Phase 1
   because it needs no query per crawl and its cost is bounded; B3 compares both, and the
   seen index is dropped if the anti-join is within 2 times its time.

### Implementation order

1. Git version, environment, doctor and version command (task 1).
2. Object ids, ls-remote, URL normalization, selection, `crawl --dry-run` (task 2).
3. Streaming Parquet writer (task 3, without the codec fold).
4. Lake settings, layout, lock, manifest, recovery (task 4).
5. Seen index (task 5).
6. Mirror, fetch, keep refs (task 6).
7. Object stream and parsers with fuzz tests (task 7).
8. Ingest, `crawl`, `repo`, `storage status`, `query sql|tables`, the `mcp` group,
   completion, askpass (task 8).
9. Hostile repository and credential tests; Phase 1 acceptance; B1 and B2 into this RFC.
10. The codec fold, once the DuckDB work in progress has landed.
11. Record in RFC 0003 that decision 8 is replaced by the owner's cgo decision of 2026-11-23,
    if the build change has not already done so.
12. Phase 2, then 3, 4 and 5, each starting with a dated section in this RFC.

## Logins for private remotes (built 2026-11-24)

### Asked

The owner (2026-11-24), after a crawl of a private GitHub repository over https failed:
"we need to make sure that users can somehow get permissions for this from github or gitlab
or any other place like enterprise customers that have their own git itself", then "give
developers ways to do the login properly. This will be open sourced so please get real".

### Found

- The cause: ahto runs `git` with `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`,
  `GIT_TERMINAL_PROMPT=0` and `-c credential.helper=` (see Isolation above). That shuts out
  every way git normally finds an https login: the user's credential helpers, the keychain,
  `gh auth setup-git` and the prompt. ssh still worked, because `SSH_AUTH_SOCK` is kept; the
  same repository crawled over ssh (snapshot `ed1277af739e`, 187 commits).
- The askpass plan above was never built (no `src/git/askpass.go`, no check in
  `entrypoint/main.go`), and `lake.git.credentials` had no field to hold a login.
- Every major host takes a token as the https password: GitHub and GitHub Enterprise (any
  user name; `x-access-token` for app tokens), GitLab and self-managed GitLab (`oauth2`, or
  `gitlab-ci-token` for `CI_JOB_TOKEN`), Gitea, Forgejo and Azure DevOps (any user name),
  Bitbucket (`x-token-auth` for access tokens, or the account name with an API token). The
  token variables are the ones `gh`, `glab` and the CI systems set: `GH_TOKEN`,
  `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN` with `GH_HOST`,
  `GITLAB_TOKEN` with `GITLAB_HOST`, `CI_JOB_TOKEN` with `CI_SERVER_HOST`. From the gh and glab
  manuals and the hosts' token documentation as planned on 2026-11-24; only GitHub was
  checked live.
- `git credential fill` reads the user's helpers without a prompt when
  `GIT_TERMINAL_PROMPT=0`, `GCM_INTERACTIVE=never` and `credential.interactive=false` are set;
  `git config --get-urlmatch credential.helper <url>` says first whether any helper is set.

### Decided

1. **Look for a login only when a remote asks.** A public remote never touches a helper, a
   keychain or `gh`. The runner tries an https or http call without a login, and only when
   git's stderr says a login is needed (401, 403, "Authentication failed", "could not read
   Username", or "repository not found", which GitHub answers for a private repository)
   does it search. The login that works is kept on the runner for the rest of the crawl.
2. **The order:** the URL's userinfo; `lake.git.credentials` (longest matching path first);
   then, unless `lake.git.local_logins: false`, the token variables, the user's git
   credential helpers, `gh auth token --hostname H`, `glab config get token --host H`. Config
   comes before the machine so a server's own setting wins; the URL comes first because it
   is the most specific thing the user typed. A login the remote refuses is skipped and the
   next one is tried; a refused login is never sent again on that runner.
3. **An inline credential helper instead of askpass.** `-c credential.helper=<shell
   function>` with the login in `AHTO_GIT_HOST`, `AHTO_GIT_USERNAME` and `AHTO_GIT_PASSWORD`
   in the child's environment. Why: askpass answers any prompt, so a redirect to another host
   would get the token; the helper answers only `get`, and only when git asks for the
   remote's own host. It needs no re-entry into the ahto binary, and the token is still
   never on a command line.
4. **ahto never writes to a helper by itself** and never calls `git credential reject`: a
   refused token stays where the user keeps it. Only `ahto login --with-token` writes, with
   `git credential approve`, and only when a helper is set up; without one it says which to
   set up (osxkeychain, manager, libsecret, store).
5. **Errors say what was tried and how to fix it.** `*LoginError` lists each source with
   what it gave ("none set", "not installed", "not signed in to H", "refused by the
   remote"), then the ways to sign in: `gh auth login` or `glab auth login` for those hosts,
   `ahto login --with-token`, a `lake.git.credentials` entry, and the ssh address. It wraps
   git's error, so the exit code is kept. An ssh failure gets a hint for publickey, host key
   and not-found errors.
6. **Secrets from a command.** `adapters.Secret` gained `command` (the first line of its
   output, 30 s timeout, its output never in an error), for vaults and password managers.
   One of `env`, `file`, `command` is allowed.

### Built

- `src/git/login.go`: `Login` (its `String` and `GoString` leave the password out), the
  sources, `Settings.Logins` (an iterator of what each source gave), `StoreLogin`,
  `NeedsLogin`, `LoginError`, `LoginAdvice`, `sshHint`.
- `src/git/runner.go`: `Run` searches on a login failure, under a lock so concurrent calls
  share one search; `Command` adds the helper and the login's environment; `LoginSource`.
- `src/git/settings.go`: `local_logins` (default true) and `credentials` entries of `{host,
  path, username, password}`, validated. `src/git/env.go`: `Target` carries scheme, host,
  path and URL user; `src/crawl/plan.go` passes them.
- `cli/login.go`: `ahto login <host or URL>` prints a source and result table (never a
  token); with a repository URL it also runs `ls-remote` and says which source the remote
  took; `--with-token` keeps a token from stdin; `--username`.
- README: a "Private repositories" section, the config keys, and a corrected Security note.

### Proof (2026-11-24)

- `src/git/login_test.go` serves a bare repository through git-http-backend behind basic
  auth, with HOME, the global git config and PATH replaced so no login on the test machine
  is read. Cases: no login (the error lists the sources), a config entry matched by host and
  path, a refused config login followed by the `store` helper (the refused token is sent
  once only), URL userinfo, a fake `gh`, every source refused (no token in the error), local
  logins off, `StoreLogin` with and without a helper, a call that needs no login finds none;
  plus the token variables per host, `NeedsLogin` and `Login` printing. `go test
  ./src/git/... ./src/adapters/... ./src/crawl/... ./cli/...` and `mise run lint` pass.
- On a Mac with Git 2.56.1: `ahto login https://github.com/examplecorp/ledgerd` reported that the
  private repository takes the login from the git credential helper, and `ahto crawl
  --all-branches https://github.com/examplecorp/ledgerd` reached the same snapshot
  (`ed1277af739e`, 7 refs) as the ssh crawl.

### Not built

- OAuth device flow sign-in (`ahto login` opening a browser). `gh auth login` and
  `glab auth login` already do this and ahto reads their tokens.
- Client certificates (mTLS) and custom CA bundles for self-managed hosts; `http.sslCAInfo`
  is not passed through yet.
- Not verified against real GitLab, Bitbucket, Gitea or Azure DevOps servers; their user
  names come from their documentation.
- On Windows the inline helper needs the shell that Git for Windows ships; not tested there.

## File roles at crawl time (built 2026-11-24)

### Asked

The owner, 2026-11-24, on the City view: the tagging is wrong; `devops/Dockerfile` lit
up next to the `cmd` district chip. "We should properly tag the files when crawling";
a Dockerfile is not code.

### Found

- Two separate problems. The City view (ahto-ui's code) puts each district's chip at the
  front ground corner of the district, which falls in the street beside the next plot.
  It also sorts files into code, docs, tests and config with path regexes in the browser,
  and a Dockerfile fell into config.
- The crawl wrote go-enry v2.9.6's language and four flags (`is_vendor`, `is_generated`,
  `is_test`, `is_documentation`) and nothing that says what part a file plays.
- go-enry's `IsVendor` also matches `.github/`, `testdata/`, `Jenkinsfile` and dotfiles
  such as `.gitignore`. Taken alone, it would call CI and test files vendored.
- `read_parquet(..., union_by_name = true)` makes a column missing from some files NULL.
  A column missing from every file is absent from the view. A new column would therefore
  break queries on every lake crawled before it.

### Decided

- One rule in Go, `filerole.Of(path, language, generated)`. The first case that holds
  wins:
  1. vendor directory;
  2. generated;
  3. ci;
  4. test;
  5. other go-enry vendor matches (not dotfiles or `.github/`);
  6. build (Dockerfile, Containerfile, compose, Makefile, `*.mk`, Justfile, mise, Bazel,
     CMake, Gradle and the like);
  7. deploy (Terraform, Helm, Kubernetes, and `deploy/`, `devops/`, `infra/`, `ops/`
     folders);
  8. manifests (`go.mod`, `package.json`, lockfiles), counted as config;
  9. docs;
  10. asset;
  11. config languages and dotfiles;
  12. data;
  13. code;
  14. other.
- The crawl writes it into `file_versions.role`.
- The query engine registers the same rule as the SQL function
  `file_role(path, language, generated)`. Code, SQL from `RunQuery` and the stats query
  can all read a role from an older lake without a recrawl.
- Every view now unions an empty, typed select of the full schema (`UNION ALL BY NAME`).
  Every column of the schema is therefore always in the view, NULL where the files lack
  it. This also covers the next added column.
- The API carries the role: `FileStat.role = 10` (ListFileStats and the Arrow stats route)
  and `TreeEntry.role = 18` (browse, computed from the entry's path, language and
  generated flag). It is empty for a tree or a gitlink.
- The UI reads the role and drops its regexes. The chip placement stays ahto-ui's fix.

### Built

- `src/filerole` (rule and table test).
- `src/lake/schema.go` (`FileVersionRow.Role`).
- `src/crawl/changes.go` (write it).
- `src/query/query.go` (`file_role`, typed union in `view`).
- `src/query/workbench.go` (`role` as the last stats column).
- `src/query/browse.go` (`Entry.Role`).
- `src/source` (both fields) and `proto/ahto/source/v1/source.proto`.
- `path_changes` is unchanged: browse computes the role in Go from the facts it already
  reads.

### Proof

- `TestOf`: 39 paths, including:
  - `devops/Dockerfile` build;
  - `devops/prometheus.yml` deploy;
  - `.github/workflows/ci.yml` ci;
  - `testdata/genesis.json` test;
  - `go.mod` config;
  - `cmd/ledgerd/main.go` code.
- `TestChangesAndFileVersions`: a crawl stores build, docs, code and config for its paths.
- `TestViewAddsMissingColumnsFileRole`: a parquet file without the column gives NULL, and
  `file_role()` gives build.
- `TestWorkbenchMatchGit`: every ListFileStats row and the Arrow stats route carry the
  role.
- `go test ./src/... ./cli/...` passes and `mise run lint` reports 0 issues
  (2026-11-24).

### Debug and deps ask filerole for vendored paths (2026-12-03, issue 522)

- Asked: `src/debug/code.go` (`thirdParty`) and `src/deps/deps.go` (`skipped`) each kept
  their own vendor list next to the one in `src/filerole`.
- Found: the two lists named `vendor`, `third_party`, `node_modules` (debug) and
  `node_modules`, `vendor`, `bower_components` (deps). filerole already covers all of them,
  plus `Pods`, `Carthage`, `.yarn`, `jspm_packages` and go-enry's minified copies.
- Decided: `filerole.VendorDir(path)` exports the narrow directory rule (vendor,
  third_party, node_modules, bower_components, Pods, Carthage, .yarn, jspm_packages);
  `Of` uses it too, so there is one list. Both callers use `VendorDir`, not
  `Of(...) == Vendor`: `Of` also applies go-enry's linguist patterns (`dist/`, `cache/`,
  `deps/`, `external/`, `debian/`, `*.min.js`), which would drop a project's own manifests
  in deps and call `/app/dist/` frames third-party in debug. What filerole does not know
  stays local, with a comment: debug keeps the Go module cache (`pkg/mod`) and
  `module@version` folders; deps keeps `testdata`, fixtures, `site-packages`, `.venv`, `.git`.
- Built: `thirdParty` and `deps.Skip` call `VendorDir`. Tests: `TestVendorDir`,
  `TestSkipVendored`, `TestThirdPartyVendorDir`, with explicit true and false cases.
- Behaviour change: both now also treat `Pods/`, `Carthage/`, `.yarn/` and
  `jspm_packages/` as vendored; deps now skips `third_party/` manifests.
- Duplicate left for later: `src/debug/rewrite/toolexec/toolexec.go` checks `/vendor/` and
  `/pkg/mod/` on its own.

## Lake locations (built 2026-11-24)

### Asked

The owner, 2026-11-24: crawl the Linux kernel onto a second 2 TB disk to measure it, and
make that a setting. Crawls should go to a directory set per repository and per
organization, with the default lake otherwise. It belongs in the config, and a `--` flag
overrides it.

### Found

- A lake is one directory opened as an `os.Root`. It holds the marker, the lock, the
  manifest, the mirrors (`git/<repo_id>.git`) and the tables. Manifest paths are relative
  (`data/<table>/<file>.parquet`).
- Table files are per run, not per repository. Compaction and the "latest row" views
  (ordered by `filename DESC, file_row_number DESC`) assume every file sits under one
  directory. Splitting one lake's data files across disks would break both.
- `git.Normalized.IdentityKey` already names a repository the same way across URL forms:
  the host in lower case, then the path, with no scheme, no user and no trailing `/` or
  `.git` (`github.com/torvalds/linux`). A local path gives `file:/abs/path`.

### Decided

- Each location is a whole lake of its own (`lake.locations[]`: `dir`, `repos`, `orgs`).
  Nothing inside a lake changes.
- Precedence:
  1. a location that names the repository;
  2. the location with the longest organization prefix that holds it;
  3. `lake.dir`.
- `--lake` given on the command line beats every location and sends the whole crawl to
  one lake. `AHTO_LAKE_DIR` and the config's `lake.dir` set only the default.
- Entries are read the way `crawl` reads its argument. Host and path with no scheme are
  read as https, so `github.com/x/y`, `https://github.com/x/y.git` and
  `git@github.com:x/y` match the same repository. A local directory works as an
  organization.
- Validation errors:
  - a location with no `dir`;
  - a location that names nothing;
  - an entry that does not parse;
  - a repository entry that names only a host;
  - the same repository or organization in two locations.

### Built

- `src/lake/locations.go`: `Location`, `Settings.DirFor` (gives a `Placement`: dir, by,
  match) and `validateLocations`.
- `src/lake/settings.go`: `Settings.Locations`, checked in `Validate`.
- `cli/crawl.go` (`placeInputs`):
  - groups the inputs by lake and runs one crawl per lake, joining the errors;
  - logs `lake for this repository` with the lake, why it was chosen and what matched,
    on dry runs too.

### Proof (2026-11-24)

- `TestDirFor`:
  - a named repository beats an organization;
  - the longest organization wins;
  - host case and the URL, ssh and host-path forms match;
  - `rust-lang-nursery` does not match `rust-lang`.
- `TestValidateLocations`: each error above, and a repository with its own organization in
  one location is fine.
- `TestCrawlLocations`:
  - two local repositories land in their locations' lakes, by repository and by parent
    directory, and `lake.dir` is never created;
  - `--lake` takes both;
  - a host-only repository entry fails the config.

### Not built

- Reading several lakes at once: built 2026-12-01, see [Reading several lakes](#reading-several-lakes-built-2026-12-01).
- `sync` and the server's scheduled syncs write the lake they serve. They do not move a
  repository to its location.

## Reading several lakes (built 2026-12-01)

### Asked

Questions that span repositories must work when those repositories live in different
lakes: a join across repositories should not care which disk holds each one. Before this,
`serve`, `query`, `repo` and the rest opened one lake (`lake.dir` or `--lake`), so a
repository crawled into a location was only readable with `--lake <its dir>`, and a join
between it and a repository of `lake.dir` was impossible.

### Found (2026-12-01, in the code)

- Each lake mints its own repository ids (UUIDv7, `crawl/identity.go`). The same
  repository crawled into two lakes (a location added after a first crawl, or moved) has
  two ids. Merging catalogs by id alone shows it twice, and its name becomes ambiguous
  ("2 repositories are named ...").
- Git objects are content addressed, so two lakes that crawled the same commit hold the
  same rows for it. A plain union would count them twice.
- The "latest row" views order by file and row number, which only works inside one lake.
- The query package must not import crawl, and crawl does not import query, so a rule both
  use belongs in `lake`.

### Decided

- Read paths open every lake: `lake.dir` first, then each location in settings order
  (`lake.OpenAll`). A location with no lake yet is skipped, and a directory named twice is
  opened once. `--lake` replaces `lake.dir` only. Write paths (`crawl`, `parse`,
  `repo rm`, `bench`, storage upkeep) still write one lake.
- One ownership rule, `lake.OwnersOf`, used by both the catalog (`crawl.LoadCatalog`) and
  the engine (`query.OpenLakes`): a repository is owned by the first lake where it is not
  removed. A later lake's repository whose identity key an earlier lake owns is owned by
  none and hidden, so the same repository under two ids shows once. Two live repositories
  of one lake with the same key (`--as new`) both stay. One removed in every lake is
  hidden, as one lake hides it.
- The engine reads every table from every lake:
  - repository tables (repositories, remotes, crawl_runs, ref_updates, repo_commits,
    author_logins) keep only the rows of the repositories each lake owns
    (`repo_id NOT IN` the others);
  - git object tables keep a row from the first lake that has its key (`NOT EXISTS` on the
    key against the earlier lakes' files); the parse tables are keyed by blob against
    `parse_status`, so all of one blob's parse comes from one lake;
  - the advisory and package feeds come from the first lake that has their files;
  - snapshots, refs and the derived `fn_` tables are the rows of every lake; the latest
    views are the union, then one row a key.
- A repository's mirror is read from the lake that owns it (`Engine.MirrorDir`).
- The server's state names every lake's id and manifest seq; it reloads when any changes.
- Each lake stays its own directory: a manifest may name only paths local to its lake
  (`filepath.IsLocal`, rejected at decode), so one lake cannot read another's or the host's
  files through `read_parquet` (Security, "Paths in a manifest"; study 0037, ADR 0025).
  Its seq is the sum of the lakes' seqs, so it only grows.
- The front binary's file-list cache reads one lake; when the settings file names
  `locations:` the front skips the cache and hands the call to the full binary. The cache's
  stamp over several lakes joins every lake's id and seq, so it never matches a stamp of
  `lake.dir` alone.

### Built

- `src/lake/locations.go`: `OpenAll`, `Owners`, `OwnersOf`, `LatestRepos`.
- `src/query/lakes.go`: `OpenLakes`, `partViews`, `unionOf`, `Engine.MirrorDir`,
  `Engine.Derived`; `query.Tables` sums the lakes' manifests.
- `src/crawl/identity.go`: `LoadCatalog(ls ...)` takes rows from the owning lake, and
  `Catalog.Lake` says which.
- `src/source/source.go`: the server opens every lake and reloads on any change.
- `cli`: `query`, `repo ls`, `repo show`, `files`, `deps`, `function` and the rest of the
  read commands open every lake (`readLakes`, `withEngine`).
- `entrypoint/main.go`: `namesLocations`.

### Proof (2026-12-01)

- `TestOpenLakesJoinsAcrossLakes`: two lakes, one repository in each and one in both under
  two ids. The catalog finds each by name and places it; `repositories` has 3 rows; a join
  of `repo_commits`, `commits` and `tree_entries` finds the same file in repositories of
  both lakes; no commit, blob or (repository, commit) row is duplicated; the shared
  repository has its 2 commits once; `syntax_tree` reads; each mirror is in its owner's
  lake; `Tables` is the sum of the lakes.
- `TestOpenLakesRemovedInOneLake`: removed in the first lake, the repository is read from
  the second; removed in both, it is hidden.
- `TestOpenAllSkipsMissingAndRepeats`, `TestOwnersOf`, `TestNamesLocations`.

### Measured (2026-12-01)

What reading two lakes as one costs, on a 48-core Linux server with prometheus and etcd
(44,855 commits, 3,010,373 tree entries, 121,162 blobs). Three setups: `both`, one lake
holding the two; `shared`, prometheus in the first lake and etcd plus a second full copy
of prometheus in the second (every prometheus row is shadowed by the anti-join); and
`disjoint`, prometheus in the first lake and etcd in the second. Each figure is the median
of three runs of `ahto query sql`, about 150 ms of it process start.

| Query | both | shared | disjoint |
|---|---|---|---|
| count repositories | 155 ms | 161 ms | 160 ms |
| count commits | 157 ms | 171 ms | 176 ms |
| count tree_entries | 155 ms | 253 ms | 203 ms |
| count blobs | 159 ms | 196 ms | 194 ms |
| repositories with a go.mod (join of repo_commits, commits, tree_entries) | 203 ms | 293 ms | 232 ms |
| distinct authors | 149 ms | 177 ms | 173 ms |
| commits per repository | 180 ms | 195 ms | 180 ms |

Every setup gave the same answers: 2 repositories, 44,855 commits, 3,010,373 tree entries,
121,162 blobs, 2 repositories with a go.mod, 2,755 distinct authors, etcd 25,473 and
prometheus 19,382 commits. The extra time over one lake is at most 0.10 s with a full
shadowed copy and at most 0.05 s with disjoint lakes. The anti-join stays as built: it is
cheap, and it is needed, since different repositories share blobs and forks share commits.

### Limits

- Derived `fn_` tables are the rows of every lake. A repository crawled into two lakes may
  have its derived rows twice until one lake drops it.
- The `NOT EXISTS` filters read the earlier lakes' key columns for each later lake: the
  cost grows with the number of lakes, and is zero with one (one lake is `Open`, unchanged).
  Measured above: at most 0.10 s for two lakes over 3 million tree entries.
- The front binary ignores a `lake.dir` set in `settings.yaml` when it decides whether its
  cache applies (it was so before this change).

## Query engine spill folder (fixed 2026-11-24)

What broke: on the demo server (2026-11-24, after the d7aba7f roll) the time-lapse stream
for golang/go at bucket month failed with `io error: Failed to create directory ".tmp":
Read-only file system`. The query engine of the gateway (`query.Open`) and of derive was
opened with no spill folder, so DuckDB used its own default, `.tmp` in the working
directory. The service runs under systemd with `ProtectSystem=strict`, so the working
directory `/` is read-only and any query too big for memory failed instead of spilling.
The layout above names `tmp/` in the lake for spills, but nothing set it.

Decided: an engine opened with no spill folder makes its own under the system temporary
folder (`os.MkdirTemp("", "ahto-spill-")`) and removes it on Close. Not the lake's `tmp/`:
lake recovery empties `tmp/` whenever a writer opens the lake, which would delete the
spill files of a gateway query running at the same time. Storage gc still spills into its
run folder, as before. Under systemd `PrivateTmp=true` gives the service its own writable
`/tmp`.

Proof: `TestEmptyViewsLatestRowsMacros` (src/query/query_test.go) checks that DuckDB's
`temp_directory` is the engine's own folder under the system temporary folder, that two
engines get different folders, and that Close removes it.

## Cat-file writer handoff (fixed 2026-11-26)

What broke: CI on main failed on every run from 2026-11-25 on one golangci-lint 2.15.0
finding, errcheck at `src/git/catfile.go` on a bare `<-done`, where `done` was a
`chan error` that carried the writer's error. The local `mise run ci` passed because an
older golangci-lint (2.14.0) earlier on PATH shadowed the pinned one. Writing `_ = <-done`
fails staticcheck S1005 instead.

Decided: `round` keeps the writer goroutine, but `done` is now a `chan struct{}` that the
writer closes after setting `werr`. On a read error the reader closes the stream, waits on
`done` and reports the read error; otherwise it waits on `done` and reports `werr`. The
behaviour is unchanged.

Proof: the pinned golangci-lint 2.15.0 reports 0 issues; `go test -race -count=2 ./src/git/...`
passes.

## Cat-file stream timeout per round (fixed 2026-11-26)

What broke: on 2026-11-26 the server parse after the batch 1 languages died at exactly one
hour. Every cat-file process got SIGTERM. `OpenStream` ran git under
`r.Command(ctx, ...)`, where the runner's timeout (`DefaultTimeout = time.Hour`,
`src/git/settings.go`) bounds the whole command. A stream is read at the pace of its
consumer. Parsing a large repository keeps one stream open for hours, so the timeout cut a
healthy stream mid-parse.

Decided: the runner's timeout bounds each round (up to 1,000 objects, `flushEvery`) and the
wait between rounds, not the stream's whole life. A stream that does nothing for that long
is still stopped, so a stuck git or a consumer that never comes back cannot hold a process
forever. One timeout setting serves both. A second setting was rejected: nobody needs a
different value today.

Built (490445f):
- `OpenStream` uses `context.WithCancel` and a `time.AfterFunc(r.timeout)` timer that marks
  the stream timed out and cancels it.
- `round` resets the timer before it sends commands. A reset after the timer fired does not
  bring git back, and the round fails on its first read.
- `Close` stops the timer. On a timeout it reports "a round did not start or finish within
  <timeout>", wrapping `context.DeadlineExceeded`. `fail` keeps git's stderr and the timeout
  together, so the reason is not lost behind "signal: terminated".

Proof:
- `TestStreamTimeoutPerRound` (`src/git/objects_test.go`), with Timeout = 1 s:
  - a stream read every 250 ms for 2 s succeeds;
  - a stream idle for 1.5 s fails with `context.DeadlineExceeded` and "within 1s".
- `go test -race -count=1 -shuffle=on ./src/git/... ./src/parse/... ./src/crawl/... ./src/source/...`
  passes. golangci-lint on `src/git` reports 0 issues.
- Deployed to the demo server at 490445f on 2026-11-26. The server parse was restarted there.

## Author names and GitHub logins (built 2026-11-27)

### Asked

On 2026-11-27 the ahto-ui session reported that the authors list (ListAuthors) of the
demo had blank names: 4 in torvalds/linux and 1 in php/php-src. It also showed a separate
person for every email an author ever used, and a GitHub login only for noreply addresses
(so the login of Niko Matsakis in rust-lang/rust was missing). The ask:

1. Decode author lines that are not UTF-8 instead of dropping them, and backfill the lake.
2. Support `.mailmap`, and give a name to an author line that has none.
3. Resolve GitHub logins for authors whose email is not a noreply address, and mark the
   authors GitHub links to no account.
4. Bring the blank rows to 0 on all 5 demo repositories.

### Found

- The crawl kept an ident line that was not valid UTF-8 only as `author_raw` bytes, with
  `author_name` and `author_email` NULL (`src/crawl/ingest.go`). Linux and php-src have
  old commits in ISO-8859-1 with no `encoding` header.
- Some commits really have a blank name: ` <dee@example.com>`, ` <>` (php-src's
  `changelog@` commits, raw kernel imports). git shortlog shows these as blank too.
- Nothing read `.mailmap`; people were grouped by the raw name and email.
- GitHub's GraphQL API answers `object(oid:) { ... on Commit { author { user { login } } } }`
  for up to 100 aliased commits in one query, and needs a token. The REST commit search
  cannot do that in bulk. The login of an email is the same in every commit, so one sample
  commit per distinct email is enough.

### Decided

- Decode with the commit's `encoding` header, else ISO-8859-1, which maps every byte to a
  rune, so nothing is lost. `author_raw` stays, so the decoding can be redone.
- `ahto storage repair` rewrites the commit and tag rows an older crawl kept raw. It is a
  one-off backfill, not part of every crawl.
- The `.mailmap` at the snapshot's head commit is applied when people are grouped, the way
  git shortlog applies it; a later line overrides an earlier one.
- A name that is still empty falls back, in order, to: the first `Signed-off-by` name; the
  local part of the email for role or bot addresses only (`changelog@`, `noreply@`, then it
  is a bot); "committed by <committer>"; "unknown author". `Owner.name_source` says which.
  A name is never guessed from an ordinary email's local part.
- Logins go in a new lake table, `author_logins` (repo_id, author_email, login,
  commit_oid, resolved_at), not in `commits`: they are forge facts with a date, they change,
  and a repository without a token must not differ in its base tables. login NULL means
  GitHub was asked and links no account. Every email is asked once; a later crawl asks only
  new emails.
- Opt in by token only: the sync step and `ahto storage logins` run only when GH_TOKEN or
  GITHUB_TOKEN is set. Without one nothing changes. It sends commit ids and the repository
  name to GitHub, never an email, and keeps only the login.
- The noreply login stays first; the GraphQL login fills in only when there is none.
  `profileOf` (`src/source/profile.go`) is the one place every author the gateway sends
  goes through: commits, trees, files, history, blame, owners, authors and search.
- `Profile.unlinked` is set when GitHub was asked and links no account, so the UI can say
  "This author's email is not linked to a GitHub account" instead of showing nothing.

### Built

- `src/git/encoding.go`, `src/crawl/ingest.go`: decoding by header or ISO-8859-1.
- `src/query/repair.go`, `ahto storage repair` (`cli/storage.go`).
- `src/git/mailmap.go` (ParseMailmap, Map, SignedOffBy); `src/query/people.go` (the name
  fallbacks, role addresses, the mailmap read at the snapshot head) and `owners` in
  `src/query/graph.go`.
- `proto/ahto/source/v1/source.proto`: `Owner.name_source` (`NameSource` enum) and
  `Profile.unlinked`.
- `src/forge/graphql.go`: `Client.CommitLogins` (100 commits per query, `slices.Chunk`,
  RATE_LIMITED is ErrRateLimited, a repository GitHub lacks is ErrNotFound, no token is
  ErrNoToken, a non-GitHub name answers nothing) and `Client.HasToken`.
- `src/lake/schema.go`: `author_logins`; `src/query/logins.go`: `ResolveLogins`
  (the latest commit per trimmed lowercase email, noreply and already-asked emails left
  out; answers kept when a later batch fails), `Repo.Logins` (read once per Repo) and
  `Account`. `owners` and `SearchPeople` fold the account of every email of a person.
- `ahto storage logins` and the step after Derive in `syncer.Refresh`, which logs a failure
  and does not fail the crawl.

### Proof

- `TestIdentOfDecodesNonUTF8` (`src/crawl/encoding_test.go`), `TestRepairIdents`
  (`src/query/repair_test.go`), `TestMailmap`, `TestSignedOffBy` (`src/git/mailmap_test.go`).
- `TestListAuthorsBlankIdent`, `TestListAuthorsMailmapAndFallbacks`
  (`src/source/workbench_test.go`).
- `TestCommitLogins`, `TestCommitLoginsRateLimited` (`src/forge/graphql_test.go`): a fake
  GraphQL server; a login, no account and an unknown commit told apart; 230 commits in 3
  queries; no token; a missing repository; a rate limit keeps the first batch.
- `TestListAuthorsGitHubLogins` (`src/source/logins_test.go`): a crawl, ResolveLogins
  against a fake GraphQL server, then ListAuthors gives the login of a non-noreply author,
  Unlinked for an author with no account, the noreply login unchanged, and a second run
  asks nothing.
- `TestProfileOf` covers the order of noreply login, account login, unlinked and bots.
- `go test -race -count=1` of src/git, query, source, crawl, forge, syncer and cli passes;
  `mise run ci` passes.

### Not built, and limits

- The author counts in SQL (`authorKey`) still group by the raw name and email; only the
  people lists apply the mailmap. A person with two emails can still count twice in a
  count-only query.
- The UI's own `mergePeople` folds people by name a second time. ahto-ui owns it; with
  the mailmap here it may no longer be needed.
- GitLab and Gerrit logins: GitLab's noreply path works as before; nothing else.

### Deployed

- bc68a62 was deployed to the demo server on 2026-11-27. `ahto storage repair` rewrote 109
  commits and 0 tags, and compacted `commits` from 64 files to 1 and `path_changes` from 65
  to 4. The service holds the lake lock, so it was stopped for the repair, which took about
  a minute, and then started again. The restart cleared the in-memory ListAuthors cache.
- ListAuthors at HEAD, 2026-11-27, blank names: golang/go 0 of 3000, nodejs/node 0 of
  4523 (516 named by the mailmap), php/php-src 0 of 1724 (1 named from a role address:
  `changelog`), rust-lang/rust 0 of 8806 (540 by the mailmap), torvalds/linux 0 of 41132
  (639 by the mailmap, 1 from Signed-off-by).
- Logins are not resolved on the server: the service has no GH_TOKEN, so `author_logins`
  is empty and the login of Niko Matsakis (rust-lang/rust, 4290 commits, named by the
  mailmap) is still empty. Setting a token for the service and running
  `ahto storage logins` is the owner's step.

## Heavy MCP play fixes (2026-11-27)

### Asked

On 2026-11-27 a heavy play against the ahto MCP, a study of what an agent misses, came
in with the request to fix all of it. That covers the eight issues, the
follow-up list of what would make ahto decisive for an agent, and two retests of a running
gateway the same day.

### Found

These come from the study, checked against the code on 2026-11-27:

1. CODE search missed hits on large repositories without saying so. git grep ran out of
   time, and the answer still looked complete.
2. Several answers had no size cap: get_blame, list_authors, get_tree and get_file. One
   blame of proc.go was 178,555 B, and its `next_skip` equal to `skip` looped forever.
   get_file had two paging methods, and its 2,000-line limit was not enforced.
3. Every source tool needed a full commit id. HEAD, a branch and an empty commit were
   refused.
4. The MCP schemas were thin: `required` was set on 8 tools, and the field descriptions and
   enums were missing.
5. The posture grade reason read as a contradiction.
6. `go-tls-insecure-skip-verify` graded `websocket.AcceptOptions{InsecureSkipVerify: true}`
   HIGH. That field turns off an Origin check, not TLS.
7. Smaller issues:
   - DATE columns came back as `"2026-11-26T00:00:00Z"`.
   - `stats: null` appeared in list_repositories.
   - get_file with a line range but no `content` answered no text and gave no reason.
   - list_authors returned emails.
8. tools/list was 62,401 B per session.

The study's follow-up also asked for:

- sync-and-wait in one call;
- composite agent tools;
- a token budget on every answer;
- MCP resources for the schema and for files.

Separately, a scheduled sync of golang/go re-ran derive, link and parse every 300 s even
when the crawl found nothing new.

### Decided

- **One size limit for every tool, not one per tool.**
  - `max_bytes` caps every MCP answer. A cut answer says `_truncated`, with the field, its
    total, how many were returned and `next_skip`. `next_skip` is never equal to `skip`.
  - get_file and get_blame page by lines instead: `start_line` and `next_start_line`. They
    take no `skip`, so each tool has one paging method.
  - This size limit is the token budget the study asked for.
- **Commit is optional on purpose.** An empty commit, `HEAD`, `-` or a branch means that
  ref's head. A branch answer is never cached as immutable.
- **The brief tools/list is the default** (`protocol.mcp.brief`, true when unset).
  `?tools=full` gives the full list, and `describe_tools` gives any one tool in full.
- **No outputSchema.**
  - Answers are one text JSON part that either fits or truncates.
  - A schema per tool would add size to every tools/list.
  - Sending structuredContent as well would put the same JSON in the answer twice.
  - docs/gateway.md says this.
- **TLS rule:** `InsecureSkipVerify` is graded only inside a `tls.Config` literal, as gosec
  does. It is also graded in an elided literal in a file that imports `crypto/tls`.
- **Unchanged syncs skip the Refresh step.** `syncer.Fresh` means the crawl found nothing
  and the read models match the lake.
- **Resources:** `ahto://schema` and `ahto://{repo}/{commit}/{+path}`. Both are listed only
  when the policy lists the tool behind them (source_get_schema and source_get_file). A
  file comes whole, up to get_file's own caps. `_meta` says `total_lines`, plus `truncated`
  and `next_start_line` when the file was cut. A binary file says `binary` and `raw_url`.

### Built

- Search:
  - `SearchRequest.timeout`, at most 10 s.
  - `partial` names the repositories whose grep ran out of time, and the answer does not
    claim a total it does not have.
- The size limit:
  - `src/protocol/mcpsize.go` (`fit`, `sizeOptions`) and `mcppage.go` (line pages for
    get_file and get_blame).
  - get_file has a `content` flag. Asking for a line range implies content.
  - `fileText` keeps the 2,000-line and byte caps.
- Refs on every source tool. A branch answer is never cached (Cache-Control and ETag).
- Schemas: `src/protocol/transcode/schema.go` fills descriptions, enums and `required` from
  the proto, using `google.api.field_behavior` (`proto/google/api/field_behavior.proto`,
  Apache-2.0).
- The brief list: `src/protocol/mcpbrief.go`, which includes `describe_tools`.
- Security fixes:
  - The grade reason is plain, for example "1 graded finding, none above low; 21 dangerous
    calls listed, not graded".
  - The TLS check is `literalType` in `src/secscan/code.go`.
- Query output: DATE is written as `2026-11-26` and TIME as `15:04:05` (`civilColumns`).
- list_repositories fills `stats` only when asked, with `stats: true`.
- list_authors emails: they were checked hidden in public mode, and nothing new was needed.
- Sync and wait: `SyncRequest.wait_seconds` (`waitJob` in `src/source/sync.go`). The
  server takes the new state in before a job reads as done (2026-12-30).
- Composite agent tools, as built-ins (`src/source/agenttools.go`):
  - `explain_symbol`: definition, callers, callees, tests and doc in one answer;
    - The optional `section` param (comma-separated; definition, doc, caller, callee,
      reference, test, history, owner, co_change, security) answers only those sections.
      An unknown name is refused with the valid names; empty answers all. A section left
      out is not built: no history table for the four history sections, no callers or
      references table when no section reads them (ADR 0050). A test row says its calls
      apart from references, so `section=caller,test` counts call sites.
  - `impact`;
  - `similar_code`, matched by body hash;
  - `symbol_history`.
- MCP resources: `src/protocol/resources.go`, added in `buildMCP` on both the brief and the
  full server.
- `syncer.Fresh` (`src/syncer/syncer.go`).

### Proof

- tools/list sizes:
  - brief, now the default: 25,540 B;
  - full: 62,401 B.
- Cold timings on the demo lake:
  - commits_of went from 2.7 s to 31 ms;
  - the first get_file went from 2.7 to 4.2 s down to 0.36 to 0.65 s.
- Tests:
  - DATE and TIME output: `src/query/workbench_test.go`.
  - `syncer.Fresh`: `TestJobs` in `src/syncer/syncer_test.go`. A sync with nothing new
    runs neither derive nor parse.
  - The agent tools: `TestAgentTools`. Each section of explain_symbol, impact,
    similar_code and symbol_history is checked against a fixture module with a known
    history.
  - Sync and wait: `TestSyncRoutes` in `src/source/sync_test.go`. `wait_seconds` answers
    the finished job, and the new commit can be read at once.
  - Line pages: `TestMCPLinePages`. Every page fits max_bytes, and the pages read the whole
    file and every blame hunk once.
  - Resources: the end of `TestMCPLinePages`.
    - It lists one resource and one template on the brief and the full server.
    - It reads the schema, and a file at HEAD, `-` and a tag.
    - It checks that a missing path and a missing repository give errors.
- Without `-tags=duckdb_arrow`:
  - the /arrow routes answer 501;
  - the built-ins answer Unimplemented;
  - the untagged tests expect that (`TestAgentTools`, `TestFindActivityMatchGit`,
    `TestWorkbenchMatchGit`).
- `mise run ci` passes. Every direct Go module was current on the proxy on 2026-11-27.

### Not built

- **A view of the working tree**, meaning answers about uncommitted files. Sync-and-wait
  covers a committed checkout.
- **outputSchema**, for the reasons under Decided.
- The 9090 gateway in the study is another session's dev gateway on an older build. It was
  not restarted, so a retest there shows the old answers until it is.

## Clean shutdown (2026-11-27)

### Asked

The owner pasted the log of a Ctrl-C of `mise run dev:all` and said: "app shutdown is not
great".

### Found

- **pnpm noise.** `scripts/dev-all.sh` started the UI with `pnpm dev`. When `stop()` sent
  TERM, pnpm printed "ELIFECYCLE Command failed with signal SIGTERM".
- **Warnings for normal endings.** Every open call logged a `WRN call code=canceled` line:
  WatchSnapshots, WatchSyncJobs and four Resolve calls. A canceled call is how a closed tab
  ends a watch, and how Ctrl-C ends all of them. `Stream.Close` (`src/protocol/invoke.go`)
  and `serveBinary` (`src/protocol/binary.go`) each had their own copy of the level rule,
  and both logged anything but OK as a warning.
- **Misleading advice.** A scheduled sync was in its Refresh step when the gateway stopped.
  The canceled ctx failed derive (DuckDB's "interrupt error: Interrupted!") and then parse
  ("context canceled"). `syncer.Refresh` logged both as failures and told the reader to run
  `ahto storage derive` and `ahto parse`. Nothing had failed.
- The derive on a sync with status `unchanged` came from a gateway built before
  `syncer.Fresh` existed (see Heavy MCP play fixes). The current code skips Refresh there.

### Decided

- A canceled call is logged at info, like an answered one. Any other code stays a warning.
  The rule lives in one helper, `callEvent`, which both call log lines use.
- When ctx has ended, a Refresh step logs one info line, "crawl: stopped while <step>; <what
  catches up>", and the steps after it do not start. A failure with ctx still alive keeps
  its warning and its advice.
- dev-all runs vite itself instead of `pnpm dev`. `mise run ui:dev` keeps `pnpm dev`.

### Built

- `callEvent` in `src/protocol/invoke.go`, used by `Stream.Close` and `serveBinary`.
- `stopped` inside `syncer.Refresh` (`src/syncer/syncer.go`), covering derive, logins and
  parse.
- `scripts/dev-all.sh` starts `ui/app/node_modules/.bin/vite` under `exec`, so the TERM from
  `stop()` goes straight to vite.

### Proof

- `TestRefreshStopped` (`src/syncer/syncer_test.go`) runs Refresh with a canceled ctx on a
  lake with one Go repository. It fails when the output has a warning or lacks the stopped
  line. Before the change it failed with `crawl: parsing the Go files failed; run ahto parse`
  at warn. After the change it passes, with the tag and without it.
- `TestCallEventLevel` (`src/protocol/invoke_test.go`): OK and Canceled give info; NotFound,
  Internal and DeadlineExceeded give warn.
- `bash -n scripts/dev-all.sh` and `mise run ci` pass. Every direct Go module was current on
  the proxy on 2026-11-27.

## The rest of the retest 3 MCP list (2026-11-27)

The third MCP retest of 2026-11-27 left three MCP items open. They are fixed here.

- **get_file with lines but no `content` answered the entry alone** (no text, no reason).
  - Decided: a range of lines asks for the text, so `start_line` or `end_line` above 0
    implies `content`. The proto comment already describes the range, so nothing is
    regenerated.
  - Built: `GetFile` in `src/source/service.go`; a check in `TestTreeHistoryMatchGit`
    (`src/source/source_test.go`) that lines 1 to 1 without `content` carry the text.
  - Proof: `go test -run TestTreeHistoryMatchGit ./src/source` passes with and without
    `-tags=duckdb_arrow`.
- **list_authors answers emails.** Not a bug. On loopback the owner sees their own lake, so
  emails are shown. In public mode `owners()`, `hidden()`, `email()` and `signature()` hide
  them, and `TestPrivacy` (`src/source/privacy_test.go`) covers the authors and upkeep routes.
- **No outputSchema on any tool.** Decided against under "Heavy MCP play fixes" (the "No outputSchema" item), so
  it is not built.
- **The same two items in the sixth play retest (2026-11-29)** got the same answer. Its
  other items, the `fn_` tables in GetSchema among them, are in atlas/rfc/0007 ("Play retest
  6 fixes").

## Sync compacts small files (2026-11-28)

### Asked

The web app's code card sends point lookups such as
`select ... from symbols where blob_oid = <oid>` (also on `symbol_refs` and `calls`) to
POST /v1/source/query. The first one took 5.6 to 11 s, sometimes ending in a 504. The ask was
a gateway or lake fix that keeps these lookups well under the timeout while syncs run, with
no change in the UI. Two questions came with it: is a crawl running, and does a query that
answered 504 keep running inside DuckDB.

### Found

- The gateway ran at 450 to 690% CPU with crawl_runs Parquet files open. No full crawl was
  running. The per-repository scheduled syncs published an "unchanged" manifest about every
  6 s, and each one added a crawl_runs file of one row.
- The dev lake had 16,320 crawl_runs files of about 5.5 KB, 90 MB in all (manifest
  m-00016757, 2026-11-28). On each new manifest the gateway reads them all again: `LastRuns`
  reads the whole table in Go, and the new DuckDB engine binds crawl_runs for `head_tree`.
  The point lookups waited behind that work.
- Other tables grow the same way, more slowly. refs and snapshots had 226 files each,
  ref_updates 176, repo_commits 172, and commits, changes, commit_parents, path_changes,
  tree_files, trees, blobs and file_versions about 160 each. They all average under 1 MB a
  file. The big tables (syntax_nodes, tree_entries, calls, symbols, comments, symbol_refs)
  average 1 MB or more a file.
- A 504 does not leave a query running. duckdb-go v2.20001.0 calls `duckdb_interrupt` when
  the context of a query ends (`runWithCtxInterrupt` in its statement.go), and the engine's
  `SQL`, `Each`, `Select` and `SelectEach` run under `QueryContext`. A query past its
  deadline stops at DuckDB's next task boundary, so timed-out queries do not pile up.
- Measured on an APFS clone of the dev lake (16,368 crawl_runs files by then): reading
  crawl_runs (`select count(*) from crawl_runs`) took 6.33 s before the compaction and
  0.17 s after. Compacting it took 6.4 s, once: 16,368 files became 1, and 90 MB became
  0.47 MB.

### Decided

- After each crawl, `syncer.Run` (the syncs of `ahto serve`) and `ahto crawl` compact every table with more than
  `query.CompactMinFiles` (64) files that average under 1 MB a file. It does this before the
  "nothing new" check, so an unchanged sync compacts too. Such a table is cheap to rewrite.
  A table of big files is left to `ahto storage compact`, because rewriting gigabytes is not
  something a sync should do on its own.
- The compaction runs inside the job that already holds the lake's write slot, since the
  syncer runs one job at a time. It reuses `query.Compact`, which checks the row counts and
  publishes one manifest that replaces the files. The old files stay until recovery
  removes them, so a reader that is open keeps working.
- A failed compaction is only logged: the rows are unchanged and the next sync tries again.
  When the context was canceled, the line is at debug level, not warn.
- `LastRuns` stays correct after a compaction because it picks the run with the highest
  `manifest_seq`, which is a column, not a file order.
- The UI is unchanged. The card's lookups were never the slow part.

### Built

- `CompactSmall` and `smallFile` in `src/syncer/syncer.go`, called from `Run` and from
  `ahto crawl` (`cli/crawl.go`). Each table it
  compacts logs one line, `crawl: compacted the small files`, with the file counts before
  and after. Since 2026-12-30 `took` on that line is the table's own time, and one more line has the time of
  the whole. Before, each table's line had the time of the whole: 21 lines of 86 s for one compaction of 86 s.
- `TestSyncCompactsSmallFiles` in `src/syncer/compact_test.go`.
- docs/lake.md says that syncs compact the small tables themselves.

### Only the small files count (2026-12-29)

Diagram: art-a9229acba75489e8bdc0 (artifacts/diagrams/only-the-small-files-of-a-table-are-put-together.json)

**Found.** The rule above looked at the average of all files of a table. On a laptop's lake `calls` had
668 files: 23 over 8 MB, and 635 under 1 MB, one for each parse. The big ones lifted the average to
1.7 MB, so the small ones were never put together, and every question about a call opened all 668. The same
held for `comments` (707 files), `symbols` (498), `symbol_refs` (441) and `blob_contents` (1,130).

On a small lake, 16 to 41 more files in each table made a whole `explain_symbol` answer 40 ms slower
(125 ms against 83, middle of 5 names, three rounds).

**Decided.** The files under 1 MiB are counted, and those are put together (`query.CompactSmall`); the
larger files of a table are neither read nor written. It is due once a table has more than 64 of them, or
one of the six tables that questions about a symbol open (`headTables`) more than 16. Every table with more
than 16 then goes into the same manifest, because kept answers do not outlive a merge (ADR 0096). Those six
get a file for a parse, not for a sync, so this is rare. The work stays small on
a big table, and "a table of big files is left to `ahto storage compact`" above now holds for its big files only.
The new file takes the place of the small ones in one manifest (`ManifestChange.Drop`), after the row
counts were compared, as before.

**Measured.** On a copy of a lake with seven repositories, `syntax_nodes` (1.29 billion rows, 4 GB) went
from 276 files to 198 in 1.1 s; a second run found nothing to do.

`TestCompactSmallLeavesBigFiles` holds that the big file stays the same file and that no row is lost.

### Proof

- `TestSyncCompactsSmallFiles` runs 65 unchanged syncs of a test repository. It checks that
  crawl_runs ends with at most 2 files, has all 66 rows, and that `LastRuns` returns the last
  sync's run. With the call removed, it fails: "crawl_runs has 66 files after 65 syncs".
- `go test -tags=duckdb_arrow` passes on src/syncer, src/query, src/source and cli.
  `golangci-lint run --build-tags duckdb_arrow ./src/syncer/...` reports no issues.
- The UI session's retest, 2026-11-28 at about 16:40Z: a build of this change ran on a spare
  port over an APFS clone of the dev lake. Its first sync compacted crawl_runs from 16,417
  files to 1 in 9.5 s, and file_versions, tree_files and path_changes (about 160 files each)
  to 1 each. The code card's lookup on symbols by blob_oid took 0.11 s first, then 0.03,
  0.07 and 0.08 s after 15, 30 and 60 s idle. On the unfixed gateway the same lookup took
  5.9 to 6.9 s, and once answered 504 at 12.9 s.

### Not built

- Compacting the big tables on a schedule. `ahto storage compact` stays the way to do that.
- A manifest that does not reopen the engine when only crawl_runs changed. With one
  crawl_runs file the reopen is cheap, so it is not needed now.

## Parse in less memory (2026-11-29)

### Asked

- ahto-ui, 2026-11-29: the demo's parse_status holds Go rows only, so the C, JavaScript,
  PHP and Rust repositories show no symbols and no calls. Parse the demo lake again and
  report the counts; no workaround in the UI.
- The owner, the same day: the parse must be as light as possible, on a Mac and for every
  user. Bring a cache, on disk or otherwise, only if there is no other way.

### Found

- The binary has the tree-sitter languages (`scripts/build.sh` builds with `CGO_ENABLED=1`).
  The full parse of 2026-11-26 was killed for memory at about 8.6 GB before it published,
  so only earlier Go rows were in the lake (atlas/studies/0007, 2026-11-26).
- `Supersede`, which drops the old rows of the blobs a run parses again, rewrote each whole
  parsing table with `ORDER BY key, filename, file_row_number`. On a large lake the sort of
  symbol_refs filled DuckDB's memory limit and then its spill on disk.
- Each worker had its own writer for each of the 7 parsing tables. A parquet writer keeps a
  page buffer and a dictionary per column, which came to about 300 MB at 14 workers on this
  repository's lake.
- A worker held the source, the copied syntax tree, the `Node` list and the rows of one file
  at a time, some 50 times the file's size. With 14 workers on C files of up to 4 MiB that is
  several GB. `copyTree` allocated each node on its own and grew each list of children by
  append: a 3 MB C file has about two million nodes, and its copy held some 200 MB.

### Decided

- Fix the size of each step, not add a cache or a memory setting. Every fix keeps the rows
  and their order exactly as before, so the views and the tests do not change.
- `Supersede` works one file at a time: a file with none of the parsed-again blobs stays, a
  file with only them is dropped, and a file with some is written again without them, in its
  own row order. Nothing sorts or reads a whole table at once.
- One writer per table for the run, shared by the workers under a lock held only to hand
  over one blob's rows (`WriteGroup`), so a blob's rows stay together and in order.
- A budget of source bytes in flight, equal to `lake.parse.max_bytes` (4 MiB by default): a
  file takes its size from the budget before it is read and gives it back once its rows are
  written. Small files keep every worker busy; a large file is parsed nearly alone. A file
  larger than the budget weighs the whole budget, so it runs alone and cannot deadlock.
- `copyTree` cuts nodes and child lists from slabs of 4,096, each child list at its exact
  length, so a tree is a few large allocations.
- Not done: a disk cache, `GOMEMLIMIT`, or streaming the rows of one file. The numbers below
  did not need them.

### Built

- `Supersede` and `lostRows` in `src/query/parse.go`; `stage`, split out of `export`, in
  `src/query/storage.go`; `ManifestChange.Drop` in `src/lake/run.go`, which drops the files
  `Supersede` names when the run publishes.
- In `src/parse/run.go`: `tables` and `locked`, the shared writers; `budget`, on
  `golang.org/x/sync/semaphore` (v0.25.0, the newest on the Go proxy on 2026-11-29), taken
  in `feed` and released by the worker after it writes, or when the run stops.
- The slabs in `copyTree`, `src/parse/treesitter.go`.
- `ahto parse` shows its progress on stderr, the same line a crawl's parse stage shows
  (`cli/parse.go`).

### Proof

`ahto parse --rebuild` on this repository's lake (2,127 files, 39.6 MB of source),
measured with `time -l` and `GODEBUG=gctrace=1`:

| Build | Time | CPU | Maximum resident | Peak footprint | Live heap |
|---|---|---|---|---|---|
| Before | 7.1 s | 37 s | 1.44 to 1.49 GB | 1.12 to 1.21 GB | 456 MB |
| Shared writers | 3.3 s | 9.3 s | 1.14 GB | 800 MB | 322 MB |
| Shared writers, budget and slabs | 2.9 to 4.2 s | 8.1 to 8.3 s | 0.67 to 0.70 GB | 445 to 468 MB | 89 to 96 MB |

- At the peak of the last build, the heap profile shows 170 MB in use: the copied tree
  63 MB, the `Node` list 42 MB and the parquet writers about 35 MB.
- On a copy of an 11 GB development lake: `ahto parse --rebuild` got through 248,659 of 276,433 files in 4 min 23 s, and free disk stayed near 21 GiB. I stopped it there on 2026-11-29 to give the Mac its disk back, so the run has no final memory figure and no supersede timing yet.
- `TestReparse` (`src/parse/run_test.go`) checks that a rebuild leaves the syntax nodes of
  the blobs it keeps unchanged. `TestBudget` (`src/parse/budget_test.go`) checks that small
  files share the budget, that a file larger than it waits until the others finish, that a
  cancelled wait returns, and that the whole budget is free again at the end.
- `go test -tags=duckdb_arrow -count=1` passes on src/parse, src/query, src/lake,
  src/syncer and cli; with `-race` on TestBudget, TestReparse, TestRun and the tree-sitter
  tests. `golangci-lint` reports no issues.

### Not built

- A row stream per file, for single files far larger than 4 MiB. `lake.parse.max_bytes`
  skips them today.
- The parse of the demo lake itself. The owner deploys and runs it; its counts go in
  atlas/studies/0007.

## Parse the files at HEAD first (2026-11-29)

### Asked

The UI session, 2026-11-29 20:31 UTC: the demo server's parse of rust-lang/rust had 1,060,139
of its 4,703,240 blobs done at about 265 a second (it started at 19:23:46 UTC), and the files
at HEAD would only show their symbols when the whole history was done. Linux waited behind
all of it. The ask: parse the blobs at each repository's HEAD and its crawled ref tips first,
then the history, still one parse at a time within the memory budget.

### Found

- `candidatesQuery` lists every parseable blob of `file_versions` (all of history), ordered by
  `blob_oid`, and `Run` parsed them all in one lake run. Nothing is published till that run
  ends, so ordering the blobs inside it alone would not have made HEAD visible sooner.
- `tree_files` holds the files of the root tree of every ref tip a crawl selected and of
  each repository's head (`query.Derive`). The syncer runs `Derive` before it parses, so the
  tip blobs are known when `Run` starts. A lake that `ahto parse` runs on alone has the
  `tree_files` of its earlier crawls.

### Decided

- `candidatesQuery` gains a `tip` column: true when any `tree_files` row names the blob.
- `Run` parses in two lake runs: the tip blobs first, then the rest. Each run publishes its
  tables and the seen index on its own, so the files at HEAD of every queued repository are
  queryable after the first, and a crash in the history pass keeps them.
- Each pass merges into the seen index as it is published at that moment, so the history
  pass keeps what the tip pass added. Which blobs were parsed before (for
  `query.Supersede` and the `reparsed` count) is still read from the indexes as the parse
  began. Progress counts both passes as one total.
- Workers, the byte budget and one parse at a time are unchanged.

### Built

- `src/parse/run.go`: the `tip` column; `Run` splits the work and calls `runOnce` per pass;
  `openSeen` opens a seen index, used by both.
- `src/parse/run_test.go` `TestRunTipsFirst`: a file in two versions. The head version is in
  `parse_status` from an earlier run (UUIDv7 run ids sort by time) than the old version,
  progress ends at 2 of 2, and a second `Run` has nothing to do.

### Proof

`go test -tags=duckdb_arrow` on `src/parse`, `cli`, `src/crawl`, `src/query` and
`src/syncer`: ok. `golangci-lint` on `src/parse`: 0 issues.

### Not built

- Order within a pass. The history pass still reads blobs a repository at a time in pack
  order. A newest-first order inside the history would need commit dates per blob.
- The parse that runs on the demo server now. It keeps its one run; the change applies to
  the next parse after a deploy.

## Compact function_call answers on MCP (2026-12-01)

### Asked

A built-in function sends an agent 2 to 6.5 times fewer request bytes than the hand-written
SQL it replaces, but on 2026-12-01 its MCP answer was 2 to 4.6 times larger than the
`source_run_query` answer with the same rows. The ask: on MCP only, make `function_call`
answer rows the way `source_run_query` does. Integers should be JSON numbers up to 2^53 and
nulls should be null. The run record should shrink to what an agent needs to follow up.
`max_bytes` and `skip` must keep cutting by whole rows.

### Found

- `function_call` and `function_test` answer a `Batch`: one object per column with a typed
  value list. protojson writes int64 as JSON strings (`"ints":["393","930"]`), and every
  column repeats its `type`.
- Each answer also carries the whole `FunctionRun` (function, version, status, rows in and
  out, cached, started_at, duration_ms, repository), about 210 bytes, though
  `function_get_run` gives the same record by id.
- `source_run_query` already answers `{"columns":[...],"rows":[[...]]}`. Its values come
  from `src/source/workbench.go` `jsonValue`, which held the rule of a number up to 2^53
  and a decimal string beyond it (`maxExact`, `integer`, `float`).
- `prune` and `fit` (`src/protocol/mcpsize.go`) work on any top-level list. `fit` cuts the
  largest list by whole items, so a `rows` list of row lists is cut by whole rows with no
  change.
- Nothing reads the full run from an MCP `function_call` answer apart from one check in
  `src/source/function_test.go`. `bench/history` does not parse answers. The ahto-mcp
  skill and `docs/gateway.md` did not describe the shape.

### Decided

- `Gateway.Call` on `SurfaceMCP` writes an answer that has a singular `rows` field of type
  `ahto.function.v1.Batch` through `mcpJSON`. `rows` becomes `columns` plus `rows`, in
  the `source_run_query` shape. `run` becomes `{"id"}`, with `status` added only when it is
  not `ok`; the answer's `error` already says why. A run with neither field is left out.
  Every other field keeps its ToJSON form and order. REST, gRPC and every other answer are
  unchanged.
- The 2^53 rule is folded into one package, `src/internal/jsonval`, used by both
  `run_query` and `function_call`. It writes NaN and ±Inf as strings, as before.
- Values: varchar becomes a string, int32 and int64 follow the 2^53 rule, float64 becomes
  a number, a boolean stays a boolean, and a blob becomes standard base64. A null, or a
  value a column lacks, becomes null.
- The `Call` rpc comment (which becomes the tool description), the ahto-mcp skill and
  `docs/gateway.md` describe the shape. Only the full tool list carries the added text; the
  brief list keeps the first sentence.

### Built

- `src/internal/jsonval/jsonval.go`: `Int`, `Uint`, `Float` and `MaxExact`.
  `src/source/workbench.go` uses them in place of its own copy.
- `src/protocol/mcprows.go`: `mcpJSON`, `batchRows`, `cell` and `shortRun`, called from
  `src/protocol/catalog.go` for the MCP surface.
- `proto/ahto/function/v1/service.proto`: the `Call` comment, regenerated with
  `mise run proto`.
- Tests in `src/protocol/mcprows_test.go`:
  - `TestMCPRowsNumbers`: ±2^53 are numbers and ±(2^53+1) are strings.
  - `TestMCPRowsNulls`: column nulls, missing values, booleans, blobs and `<` unescaped.
  - `TestMCPRowsRun`: an ok run keeps only its id, a failed one keeps its status, a test
    run with no id is dropped, and REST and `function_get_run` keep the whole run.
  - `TestMCPRowsFit`: 200 rows at `max_bytes` 2048 are paged with `skip` in whole rows,
    with `_truncated` counts, until every row is read.
- `TestBuiltinArgTypes` now reads the MCP rows and a run with only the id.

### Proof

The measurement used a gateway built from the branch and one built from main, run in turn
on 127.0.0.1 over the same lake, which held one small public Go repository.
Bytes are those of the MCP tool text.

| call | main | branch | ratio |
| --- | ---: | ---: | ---: |
| function_call hot_files (limit 10) | 1,194 | 576 | 2.07 |
| function_call activity (bucket year) | 2,070 | 1,491 | 1.39 |
| function_call releases | 1,305 | 933 | 1.40 |
| function_call explain_symbol (name Parse) | 7,381 | 6,149 | 1.20 |
| source_run_query, the same 10 rows as hot_files | 562 | 562 | 1.00 |

The `source_run_query` SQL counted path changes over `fp_chain` and gave the same ten rows
and values as hot_files. hot_files is now 14 bytes over it: `"run":{"id":"3"}` in place of
`"truncated":false`. The answers with long text cells (explain_symbol) gain the least,
because the text itself dominates them.

A live `max_bytes` 1024 on hot_files limit 40 answered 17 of 33 rows with
`next_skip` 17; `skip` 12 answered rows 13 to 27.

Checks:
- `go test -race` on `src/protocol/...`, `src/internal/jsonval`, `src/function/...` and
  `src/source` (with `duckdb_arrow`): ok.
- `go vet`, `gofmt -l` and `golangci-lint` (0 issues) on the touched packages.

### Not built

- The `Batch` layout carried a uint64 column as int64, so a value above 2^63 wrapped before
  it reached MCP (`src/function/columns.go`). Fixed on 2026-12-01; see the note below.

### Note (2026-12-01): uint64 columns arrive exact

- **Bug.** A function column of DuckDB type UBIGINT (such as `hash()`) was put into the
  `Batch` as int64 under a `nolint`, so 9223372036854775808 came back as
  -9223372036854775808 and 18446744073709551615 as -1 on REST, gRPC and MCP alike.
- **Fix.** `Batch` has an unsigned column: `COLUMN_TYPE_UINT64 = 7` with its values in
  `Column.uints` (field 9; no field was renumbered). MCP rows write each value through
  `jsonval.Uint`: a JSON number up to 2^53, a decimal string beyond. REST and gRPC write it as
  proto3 JSON writes a uint64, a decimal string. The function ABI side (old wasm modules,
  Parquet, the guest helper) is in RFC 0007, "uint64 columns in the Batch".
- **Proof.** `TestUint64Surfaces` (`src/function/uint64_test.go`) calls a built-in that
  answers 2^63, 2^64-1, 2^53, 2^53+1 and a null through a served gateway. Before the fix REST
  and gRPC answered `COLUMN_TYPE_INT64` with `"-9223372036854775808"` and `"-1"`, and MCP
  `[["-9223372036854775808"],[-1],[9007199254740992],["9007199254740993"],[null]]`. After it
  MCP answers `[["9223372036854775808"],["18446744073709551615"],[9007199254740992],["9007199254740993"],[null]]`,
  and REST and gRPC answer the same digits as strings in `uints`. `TestMCPRowsNumbers` covers
  the MCP cell at 2^53, 2^53+1, 2^63 and 2^64-1.

### Note (2026-12-02): max_bytes reaches a list one object down, and the lists beside it

- **Bug (issue 301).** `task_export` answered about 46 KB at any `max_bytes` and set no
  `_truncated`: its ops sit under `export.ops`, and `fit` (`src/protocol/mcpsize.go`) looked
  only at top-level lists. `function_list` kept its `functions` cut, but its `facets` list
  (about 4.7 KB) stayed whole, so `max_bytes:1024` still answered 5.8 KB. `task_export` lists
  no parameters of its own because `ExportRequest` has no fields; `max_bytes` and `skip` are in
  its full schema like every tool's and are left out of the brief list by design.
- **Decision.** Teach the one cap (`fit`) a list one object down, rather than add a pager to
  the task store: `skip` and `next_skip` then work the same on every tool, and no proto
  changes. The other top-level lists are cut from the end only when together they exceed half
  the cap, and `_truncated.also` says which. The rpc-level `page_size` and `page_token` of
  other task tools were not reused, since the export is one op log for Import to read back.
- **Built.** `fit` finds the largest list or string at the top or inside a top-level object,
  `_truncated.field` is `export.ops` there, and `trimOthers` shrinks the beside-lists.
  `TestMCPTaskExportFit` and `TestMCPFunctionListFit` (`src/protocol/mcpsize_test.go`) failed
  before and walk every op and function by `next_skip` after.
- **Live proof, first round (2026-12-02; superseded by the Revision of the same date below, whose numbers and rules hold).** 64 tasks, own gateway on a free loopback port, fresh data dir.
  `task_export` before: 38215 bytes at `{}`, 1024 and 2000, no `_truncated`. After: 837 bytes
  at 1024 (1 of 64 ops, `next_skip` 1) and 1429 bytes at 2000 (2 of 64). `function_list`
  before: 5795 bytes at both caps. After: 2165 bytes at 1024 and 2635 at 2000, with
  `_truncated.also` naming `facets` (94 total, 10 and 21 returned). The cap is a target for
  the cut list; the fixed overhead of the other fields and the note can exceed a very small
  cap, as before.

#### Revision (2026-12-02): review of #301

- **Side lists are sent on the first page only.** A list beside the cut one (`also`, for
  example the facets of `function_list`) has no `skip`, so repeating its trimmed prefix on
  every page lost data silently and wasted bytes. `fit` now sends a side list that had to be
  cut on the first page only (later pages carry it empty), and `_truncated.hint` says so and
  says how to read the rest: call again with narrower filters. A side list that fits whole is
  kept on every page, since rows need it (the `columns` of `function_call` rows).
- **Lists beside the cut list one object down.** `trimOthers` now also takes the lists inside
  the same inner object as the cut list (named like `export.tags` in `also`), not only
  top-level members.
- **One item larger than the cap is still returned whole.** A cut never splits an item, so
  `next_skip` still advances by one and the walk ends. Pinned by `TestMCPFitItemOverCap`;
  stated in `docs/gateway.md`.
- **Affected tools.** Survey of every tool answer shape for a nested list larger than the top
  level ones: `task_export` (`export.ops`) is the only one whose largest field is nested.
  `function_list` was affected through its side list `facets`. `function_call` and
  `function_test` rows are reshaped into top-level `columns` and `rows` by `mcpJSON`, so they
  were never affected. The behaviour changes only for an answer over the cap; the name of the
  issue is #301 in the PR and here.
- **Proof.** On the code of origin/main the new tests fail (`TestMCPTaskExportFit`,
  `TestMCPFitItemOverCap`, `TestMCPFitInnerSideList`, `TestMCPFunctionListFit`) and pass with
  the change. Live run on an own loopback port and data dir (64 tasks, 30 functions):
  `task_export` full 48626 bytes (43 of 64 ops, `next_skip` 43, at the default cap), 1369
  bytes at 1024 and at 2000 (1 op, one op is larger than 1 KB); `function_list` 2319 bytes at
  1024 and 2789 at 2000 with `also` naming `facets` (94 total, 10 and 21 returned) and the
  hint. Paging `task_export` to the end returned all 64 ops once, in the order of the full
  export, at cap 2000 (64 pages) and 4000 (22 pages), no page over the cap; `function_list`
  paged to 30 unique names with no facets after the first page.
- **Follow-up.** The three paging mechanisms (gateway `skip`, rpc `page_token`, `pageLines`)
  stay separate layers for now; unifying them is its own issue.

#### Second review (2026-12-02): hint, columns, proof on main

- **The hint was not honest.** After the first page the rest of a cut side list cannot be
  fetched, and narrower filters on `function_list` compute the facets again: a different,
  smaller set, not the remainder. `alsoHint` and `docs/gateway.md` now say the rest is not
  pageable and that narrower filters give a different set, and that `_truncated.also` is the
  only sign a side list was cut (a client that ignores `_truncated` sees `[]`).
- **`columns` is never cut.** In a `columns` and `rows` answer a wide `columns` list could pass
  half the cap and be cut, leaving rows without columns. `trimOthers` now exempts the top-level
  `columns`; `TestMCPFitWideColumns` (60 columns, 50 rows, cap 2048) fails without the
  exemption (40 columns on page one) and passes with it.
- **Behavioural proof on main.** On the code of origin/main, `TestMCPTaskExportFit` (which uses
  only fields that exist there) compiles and fails: "skip 0: 30131 bytes over the cap of
  2048". With the change it passes.

## ahto query sql through the gateway (2026-12-02)

### Asked

Issue 295: `ahto query sql` read the local lake files only, so it could not see the run
views the gateway serves (`runs`, `run_events`, `decisions`, `run_changes`).

### Found

- `cli/query.go` opened the local lakes for every query command.
- `withGateway` in `cli/agent.go` already dials the gateway (`--gateway`, else
  `protocol.listen`), sends the loopback write token and signs in with the node key. `agent`
  and `decide` use it. The source service already has `RunQuery` (one SELECT, a row limit
  and a timeout) and the same authorization as the other calls.
- A JSON number from the gateway is a float64, and the local printer shows a whole float64
  such as 1200000 as `1.2e+06`.
- A first version guessed: a whole float64 below 1e15 printed as an integer. That is wrong
  for a DOUBLE 1e15 and for a BIGINT above 1e15, because the answer did not say the column
  type. The review of 2026-12-02 asked for the type to travel with the answer.

### Decided

- `query sql` and `query file` take `--gateway host:port` or `--remote` (the gateway at
  `protocol.listen`) and call `RunQuery` through `withGateway`. No new RPC, no second client.
  The local read stays the default.
- The gateway authorizes the call, so the CLI adds no check of its own: a caller sees what
  its role allows and a refusal is the gateway's error.
- Both paths print through one function, `printResult`, so the formats match.
- `RunQueryResponse.types` (field 4) and the first `StreamQueryResponse` message (field 6)
  carry the DuckDB type name per column, the names `GetSchema` uses. It is filled where
  `columns` is filled. The CLI prints each value by its column type, as a local read does:
  BIGINT 1234567890123456 prints whole, DOUBLE 1e15 prints `1e+15`. An integer beyond 2^53
  arrives as a decimal string and is parsed back. A gateway that sends no types keeps the
  old guess, and the docs say so.
- A negative `--limit` or `--timeout` is refused.
- Known differences from a local read: a BLOB prints as base64 and the gateway hides email
  addresses. `docs/querying.md` says so.
- `--limit` and `--timeout` map to the request and are refused without a gateway. A cut
  answer is reported on stderr. `query explain`, `schema`, `export` and `tables` stay local.
- `StreamQuery` is not used: the CLI prints one table, which `RunQuery` fills up to the
  100000-row limit.

### Built

`gatewayQueryFlags`, `viaGatewayQuery`, `gatewayRow`, `printResult` and the remote branch of
`runSQL` in `cli/query.go`; `Types` in `query.Result` (`src/query/query.go`) filled in
`RunQuery` and `StreamQuery` (`src/source/workbench.go`); the proto field, regenerated with
`mise run proto` and `mise run ui:proto` (the committed UI gen was stale, so unrelated
generated lines moved); the section "Query a running gateway" in `docs/querying.md`; the row in
`docs/commands.md`.

### Proof

`TestQuerySQLGateway` in `cli/query_test.go`: against a gateway that refuses a caller
without the admin write token, an admin reads rows in text, JSON and CSV, the request
carries the SQL, limit and timeout, a caller without rights gets the gateway's error, and
`--limit` without a gateway is refused, a negative `--limit` or `--timeout` is refused, and
BIGINT 1234567890123456 and DOUBLE 1e15 print as a local read prints them. Before the types
change it fails with `csv:` printing `r3,big,1.234567890123456e+15,1e+15`. The server test in
`src/source/workbench_test.go` checks `types` is filled and fails with `types: []` without
it. A live run on a scratch gateway printed `1234567890123456,1e+15` both locally and over
the gateway, in CSV and JSON.

### Not built

Running `query explain`, `schema`, `export` and `tables` on a gateway: `--gateway` does not
cover them today.

### Gateway client fold (2026-12-02)

`callGateway` in `cli/agent.go` is the one gRPC gateway client (dial, then optional write
token and sign-in). `withGateway` and the task fallback `viaGateway` (`cli/task.go`) both call
it; the task commands keep their no-sign-in behaviour and their own error wording. `postProto`
and `callProto` (`cli/ui.go`) stay: they are REST with `http.DefaultClient`, a session cookie
and the `gatewayError` status type, and their error text ("ui: is `ahto serve` running?")
is user visible.

## Rust module paths and macro bodies (2026-12-03, ADR 0051)

A Rust path `crate::a::b::f()` or `<crate>::a::b::f()` names the module `a::b`: the
directory `src/a/b` (with `mod.rs`) or the file `src/a/b.rs`. The callers and references
joins take the module the path names, then the definition's file when the module declares
it or re-exports it with `pub use` (followed up to any depth). The head is `crate` or the
crate's name, which is its directory name with `_` read as `-`.

Macro invocations are not code to tree-sitter: their arguments are a flat token tree. The
parser scans it for the same call and `use` shapes it reads in code, so `tokio::join!(f())`,
`select! { ... }` and `cfg_rt! { pub use a::f; }` give calls and imports. A call at item
level inside a macro has no enclosing function.

## History oldest first (2026-12-03, ADR 0053)

`ListHistoryRequest.oldest_first` (field 9) pages a path's history from its first commit
forward. `query.History` takes `oldest`: it keeps the same touching-commit query and orders
the outer select by `pos DESC` (the chain's `pos` grows from the head towards the root), so
`page_size 1` with `oldest_first` is the commit that added the path. The page token still
carries the last `pos`; oldest first reads the rows below it. The streaming, repository
and CLI callers keep newest first.

## A commit-graph for blame (2026-12-03, ADR 0054)

The crawl writes the mirror's commit-graph with changed-path filters, and the first
`source_get_blame` of a mirror that has none writes it (seconds on a large history, once).
Answers do not change; a cold blame of a 4500-line file on golang/go takes 0.5 s, not 1.8 s.

## Rust visibility (2026-12-03, ADR 0055)

`symbols.exported` for a Rust, Cairo or Noir item is true only when its visibility is
exactly `pub`. `pub(crate)`, `pub(super)`, `pub(self)` and `pub(in path)` are crate
internal and false. `exported_api` on tokio's `Notify` answers its 7 public methods.
`TreeSitterVersion` is 6. Nothing inside a module that is not plain pub is exported, and the items of an `impl Trait for X` are (ADR 0055, follow-up #593).

## A file read names its repository first (2026-12-03, ADR 0056)

`GetFile` resolves the repository once, before any read: a request with a commit and no
repository takes the repository that holds the commit (`repoAt`), and the tree, text,
manifest and gate steps all read it. A request with neither (or with `HEAD`) takes the one
repository whose default branch head has the path (`HoldersOfPath`, one query per part of
the path over every head, the heads resolved in one batch, kept per path while no head
moves); when several have it,
the read answers `InvalidArgument` and names them.

## A ranged file read is lean (2026-12-03, ADR 0057)

`source_get_file` with `start_line` or `end_line` answers the lines, the entry and the
commit, without `owners` and `co_changes`; the whole-file read keeps them. The ranged read
skips the commit walk that finds them, and its cached answer is kept apart from the whole
read's, under `GetFileEntry`.

## An unchanged scheduled sync publishes no manifest (2026-12-03, ADR 0058)

A sync the schedule queued that finds nothing new aborts its run: no `crawl_runs` row, no
manifest, so a gateway does not open the lake again for it. The syncer keeps the time it
checked, the schedule counts from it, and the repository answer shows it as the last sync.
A sync a person or a push asked for still records its run.

## The MCP lists core tools by default (2026-12-03, ADR 0059)

A bare `/mcp` and stdio list the 9 core tools and `describe_tools`, about 6 KB where every
tool was about 65 KB. `?tools=all`, or `protocol.mcp.default_tools: all`, lists every tool,
and every tool the allow and deny settings keep is callable by name from any list.

## A detached HEAD's target is its commit (2026-12-04, issue 731)

Asked: after a local repository's HEAD is detached and crawled again, reads with no commit failed.
Found: the crawl wrote a NULL `head_target` for a detached HEAD, though the column is documented
as the commit of a detached HEAD, so `DefaultBranch` was empty and `Head` fell through to
"not crawled". Decided: the crawl writes `Advertisement.HeadValue()` (the commit when detached,
else the default branch); `DefaultBranch` ignores a detached snapshot; `Head` peels the detached
commit when there is no branch. Built: `TestDetachedHeadResolvesAfterRecrawl` (red before, green
after). Note: a lake whose snapshot already holds a NULL target keeps it until HEAD moves, because
the snapshot id is unchanged. The `head_tree` macro still joins refs on `head_target`, so it
returns nothing for a detached HEAD (follow-up).

### head_tree and old detached snapshots (2026-12-04, issues 757 and 758)

Asked: `head_tree` returned nothing for a detached HEAD (757), and a lake crawled before 731 kept a
NULL target for it (758).
Found: the macro joined `refs` on `head_target`, which for a detached snapshot is a commit, so the
join matched no ref. The batched head resolution in `browse.go` (`resolveHeads`) held a second copy
of the `DefaultBranch` query and cached the commit as the branch name; that copy now ignores a
detached snapshot as `DefaultBranch` does. For 758, the snapshot id hashes the HEAD state, not the
column, so the old row has the same id and is never rewritten; the detached commit is not stored
elsewhere in the lake, so a read cannot repair it.
Decided: the macro takes the commit from `head_target` when `head_state` is `detached`, else the ref
as before. The repair runs on the next crawl, not in a migration: the lake has no migration
pattern for row values, it has `ManifestChange.Replace` (as `RepairIdents` uses), and the crawl is
the only place that knows the detached commit. `writeSnapshot` fills a NULL target of the same
snapshot and replaces the (small) snapshots table in that publish. An unchanged crawl does this
too and `SkipUnchanged` does not skip it; once repaired, an unchanged crawl writes nothing again.
Limit: a snapshot whose repository never gets crawled again stays NULL, and `head_tree` is NULL for it.
Built: `TestHeadTreeOfDetachedHead` (src/source), `TestDetachedTargetRepairedOnRecrawl` (src/crawl).

### A hint for a detached snapshot with no target (2026-12-04, issue 801)

Asked: a detached snapshot that is never crawled again keeps a NULL `head_target`, and reads said
nothing about why.
Found: the query layer has no warnings channel on `Result` (a SQL macro cannot add one, so `head_tree`
stays NULL). The places that already carry read-time words are the error of `Repo.head` (a
`notFound` that names the repository), the `warnings` of the VEX summary (security only), and the
`warning` of a crawl result. Only the first is on the path that fails for this snapshot: with one
tip `Head` answers from it, with several it gave up with "was not crawled and the lake has N crawled
tips". Repo status (`Repository`) has no notice field. No duplicate mechanism was added.
Decided: `Repo.head` appends one sentence to that error when the snapshot is detached with a NULL
target: it names the repository and says to crawl it again. The check is one small query on the
failing path only, so a read that resolves pays nothing. A snapshot with the target set, or any
non-detached snapshot, gets the old message. The hint reaches the CLI, MCP tools and the web UI
through the error they already show. A field on `Repository` for status was left out: it would be
a new proto field and a per-repo query on every list call.
Built: `TestDetachedNoTargetHint` (src/source) covers NULL (hint) and set (no error).
Flaky test, fixed (2026-12-04, CI run 47424223204): `TestDetachedNoTargetHint` failed with a nil head
error, about 1 run in 10 under load (reproduced with 8 test binaries in parallel; not alone, 20 runs
with `-race` passed). Cause is in the test, not the hint: it rewrote `head_target` to NULL in place
under a server that was already up. The server warms each repository's head in the background, and
`Repo.KeepFrom` (#644) hands that cache to a new manifest of the same snapshot id, so a head warmed
before the rewrite was answered from the cache and the NULL was never read. A real lake never changes
a snapshot row in place (a crawl writes a new snapshot id). Fix: the test now builds and rewrites the
lake first and starts the server afterwards. The assertion is unchanged. The helper
`nullHeadTargets` repeated `nullDetachedTargets` (src/crawl); folding them is issue 848.

One helper for the NULL head target (2026-12-04, issue 848): asked to fold the two copies. Found: no test-support
package for the lake existed (`src/git/gittest` is git only). Decided: `laketest.NullHeadTargets` in the new
`src/lake/laketest`, imported only by tests, so it stays out of the binary. It keeps the one-minute lock wait of
the source copy, which is harmless for the crawl test. Built: both tests call it; what they check is unchanged.

One helper to open a lake for writing in tests (2026-12-05, issue 864): asked to fold `openWrite` (src/source) and
the hand-written opens in the crawl tests. Found: `openWrite` waited one minute for the writer lock; five other
`lake.Open(..., lake.Write)` copies sat in src/crawl (`crawlOnce`, `forgetDiffs`) and src/source (logins, schema,
search tests). Decided: `laketest.OpenWrite(t, s)` in the existing `src/lake/laketest`, with the one-minute lock
wait and a `t.Cleanup` close (an earlier Close is safe, the lake clears its lock and store). `NullHeadTargets`
uses it. Test-only, so no bench or MCP smoke. Built: both packages call it, and `openWrite` is gone. What the
tests check is unchanged. Left alone: about 30 more identical opens in src/query, src/parse, src/bundle,
src/depwatch, src/function/derive and src/advisory tests (outside the issue; src/query is also being edited for
issue 822). They are a follow-up.

The rest of the write opens folded into `laketest.OpenWrite` (2026-12-05, issue 868): asked to finish what issue 864
left. Found: 29 hand-written `lake.Open(..., lake.Write)` plus `t.Fatal` copies in src/query, src/parse, src/bundle,
src/depwatch, src/function/derive and src/advisory tests. Decided: replace each with `laketest.OpenWrite`; keep a
`defer Close` only where the lake must be released before the test ends (the helpers `crawlInto` in bundle and query,
`viewsMatchManifest`, and closures that reopen). Left alone: src/queryservice `metadata_test.go` (checks the Close
error). `shadow_test.go` closes its writer early before a read open, which OpenWrite allows. Test-only, so no bench or
MCP smoke. Built: 19 files, what each test checks is unchanged.

One temp lake helper in `laketest` (2026-12-05, issue 879): asked after the review of #875 found `testLake` copied in
src/advisory and src/depwatch, and the same steps by hand in four query tests. Found: `testLake` byte-identical in
`advisory_test.go` and `depwatch_test.go` (a third use in `advisory/real_test.go`); `shadow_test.go`,
`shadow_views_test.go`, `workbench_test.go` and `rustwarm_test.go` each did SetDefaults, temp dir, `OpenWrite`, then
closed the writer and reopened with `lake.Open(..., lake.Read)`. Decided: `laketest.TempLake(t)` (defaults, a `lake`
dir under `t.TempDir()`, opened through `OpenWrite`, so no second open path) and `laketest.ReopenRead(t, w)` (closes the
writer, reopens read-only, closes at test end). The settings come back from `l.Settings()`. Left alone: the same
SetDefaults plus temp dir plus `OpenWrite` steps in about 60 other test sites (src/source, src/parse, src/bundle,
src/function/derive, other src/query files) that also set fields on the settings before the open; they are a follow-up.
`queryservice/metadata_test.go` still checks the Close error and opens by hand. Test-only, so no bench or MCP smoke.
Built: 8 files, what each test checks is unchanged.

## The parse stage lists only the blobs it may have to parse (2026-12-07)

Asked: a crawl of one new repository into a demo lake of eight repositories (golang/go among them) fetched, published
and derived, then the parse stage failed with `parse: list the blobs to parse: out of memory error` at
`lake.limits.query_memory` 2500MB and again at 1500MB, within about three seconds either way. A long-running gateway
runs the same stage on each sync that finds new commits, so it can feed restarts for memory.

Found: `candidates` in `src/parse/run.go` ran one SQL statement that grouped every blob of `file_versions` (and the
`tree_files` blobs no file version has), joined `blobs` and a grouped copy of all of `parse_status`, and sorted the
result. It returned every blob of the lake as rows, and Go dropped the parsed ones afterwards with the seen index. The
cost followed the size of the lake, not of the crawl. The gateway's sync takes the same path (`syncer.Run`,
`syncer.Refresh`, `parse.Run`, no `Repos`), as does `ahto parse`. Reproduced on 2026-12-07 on a copy of a local lake of
ten repositories (420,510 blobs, 6.4 million `tree_files` rows, golang/go and tokio among them) with a repository added:
`query_memory` 256MB failed on main with the same message ("could not allocate block of size 256.0 KiB (243.9 MiB/244.1
MiB used)"), 512MB and above passed.

Decided: do the filtering in the query and do not hold the lake in it.

- A blob leaves the query only when it may need parsing: it has no `parse_status` row, one older than the extraction
  version of its language, or one skipped as generated while a path is not. That test reads one row at a time and is a
  superset of the exact test in `HAVING`, so the result is the same blobs, in the same order, as before; Go still checks
  the seen index. `ahto parse --rebuild` skips the filter.
- The query runs once per range of blob ids (`query.BucketCount`: as few ranges as keep a range within the engine's
  `memory_limit` at 5000 bytes per row, for the larger of the lake's `blobs` and `tree_files` rows, a power of two from 1
  to 16; `Engine.EngineMemory` reads `current_setting('memory_limit')`; `query.BlobBuckets` and `BlobRange.SQL` are in
  `src/query/buckets.go`, written so the derive stage can use them), and each result is read a row at a time
  (`Engine.Each`), so the tables DuckDB builds hold a part of the lake. The ranges in order give the blobs in order.
  History of the sizing: a first version always used 16 ranges, which a review found 3 to 9 times slower than one query
  where one fits, while one query alone failed 1 run in 4 at 256MB on a 420k-blob lake. A second sized by 2500 bytes per
  blob, which had no margin: on a lake of 930,000 blobs with kubernetes and node the branch still ran out of memory at
  256MB (10 of 10, at the 16-range cap) and at 512MB (2 of 11), and the cost follows the `tree_files` rows too; a patch
  at 5000 bytes passed 512MB 8 of 8. So 5000 per row, and the larger of the two counts.
- Not done: scoping by repository. `blobs`, `file_versions` and `parse_status` are content-addressed and have no
  repository column; a blob seen in two repositories is parsed once, so "the blobs not parsed yet" is the right scope.

Built: `candidatesQuery(bucket, rebuild)` and `candidates(ctx, l, rebuild)` in `src/parse/run.go`;
`TestCandidatesOnlyNewBlobs` in `src/parse/candidates_test.go` (a second repository crawled after the first was parsed
lists only its own new blobs; it listed all four before the change; a rebuild lists all four, in blob order, the same
in 16 ranges as in one); `TestBucketCount` (the larger of blobs and tree_files rows, against memory) and `TestBlobBuckets` in `src/query/buckets_test.go`. A stale extraction
version and a generated-only skip stay covered by `TestReparse` and `TestRunSharedGeneratedBlob`.

Proof, a Linux host with 48 cores (2026-12-07; golang/go, tokio and kubernetes crawled in: 829,319 blobs, 49,645
`tree_files` rows, 597,036 parsed; then golang/tools added, 46,757 blobs). Seconds, three runs each, the value is the
same in all three unless a range is shown.

| | main, 256MB | branch, 256MB | main, 512MB | branch, 512MB | main, 2GB | branch, 2GB |
| --- | --- | --- | --- | --- | --- | --- |
| list step, parsed lake (whole `ahto parse` run) | out of memory | 3.1 | 1.46 | 1.50 | 1.27 | 0.63 |
| time to parse start, new repository | not run | not run | 2.6 to 3.05 | 3.1 to 3.35 | 2.4 | 2.0 |

At 2GB the branch reads 2 ranges and is faster than main; at
512MB it reads 8 and costs about 0.5 s more; at 256MB it reads 16 and main fails. Peak RSS at the parse start, 512MB:
main 550 to 590 MB, branch 450 MB; 2GB: main 1.0 GB, branch 0.7 GB.

The measured floor: on this lake of about 830k blobs main needed 512MB and the branch 256MB. On the lake of 930,000
blobs with kubernetes and node a review ran, main needed 1GB and the branch 512MB or more, a lake of that size needing
512MB or more. Earlier on a local lake of 420,510 blobs and 6.4 million `tree_files` rows, with the 2500-byte sizing,
main failed at 256MB and the branch got through; that margin did not hold on the larger lake, hence 5000.
A scratch gateway (`ahto serve --stdio`, its own data directory) answered `explain_symbol` for a function of a newly
parsed repository.

Same pattern, not changed here: `candidatesQuery` in `src/function/derive/derive.go` also lists every file blob of the
lake and groups it (it only runs when a function is installed). RFC 0007 already noted the two queries as alike and
left them apart; the range helpers in `src/query/buckets.go` are the part they can share (issue 1100).

## The derive stage lists file blobs in ranges, with the code the parse stage uses (2026-12-07, issue 1100)

Asked: `candidatesQuery` and `candidates` in `src/function/derive/derive.go` listed every file blob of the lake and
grouped and sorted them in one query, as the parse stage did until the section above. Installing a function (or any
derive run with an `on_blob` function present) on a large lake could run `lake.limits.query_memory` out. The section
above left this as a follow-up.

Found: the two stages held the same CTE twice in two spellings (the file blobs of `file_versions`, plus the
`tree_files` blobs no file version has, mode `100644` or `100755`), and only the parse stage read in ranges. A grep of
`src/` for `file_versions` next to `tree_files` finds no other copy.

Decided: one implementation, in `src/query/buckets.go`.

- `FileBlobsSQL(range)` is the CTE body both stages use: `blob_oid`, `path`, `language`, `is_generated`, each table
  limited to the range. Derive reads `blob_oid`, `path` and `language`; the parse stage adds its extension fallback and
  language filter on top, which selects the same rows as its two separate filters did, because every extension it knows
  maps to a language it parses.
- `Engine.BlobRanges` counts the blobs and `tree_files` rows, reads the memory limit and returns the ranges
  (`BucketCount`, `BlobBuckets`); `Engine.EachBlobRange` and `Engine.EachInRanges` run one query per range and hand
  each row to a callback. Both stages call them. A lake that fits is one query, as before.
- Derive's result is unchanged: the same candidates in the same order (each range is ordered by blob id and the ranges
  are in order). Only the memory a query holds changes.

Built: `candidatesQuery(range, allPaths)`, `candidates` and `listCandidates` in `src/function/derive/derive.go`;
`TestCandidatesInRanges` in `src/function/derive/candidates_test.go` (a fixture lake with a full crawl and a shallow one,
so both halves of the CTE are read, compared row by row with a copy of the old single query, in 8 ranges and through
`candidates`).

Query shape: a first version of `FileBlobsSQL` emitted every file row of both tables and the parse stage filtered on top,
so the anti-join and `regexp_extract` ran over all `tree_files` rows and the parse listing was slower than main's.
`FileBlobsSQL(range, onVersions, onTrees)` now takes an optional condition for each half, applied inside the half before
the anti-join: the parse stage passes its language and extension filters, derive passes none. One CTE stays shared and
the rows selected are the same.

Proof (2026-12-07, one machine, `lake.limits.query_memory` set per run, a lake of 300,000 blobs in one commit, all
parsed; three runs each, seconds and peak RSS from `time -l`). Derive is run for a function that matches by path (every
path of every blob in a list), the larger query. At 64MiB the old derive listing ran out of memory and the ranged one
passed (0.39 s, 288 MB). At 128MiB: old 0.28 s and 415 to 450 MB, ranged 0.37 to 0.42 s and 270 to 290 MB. At 2GiB: old
0.17 s and 485 to 495 MB, ranged 0.17 s and 436 to 443 MB. The parse listing is the same as main's: 0.34 to 0.37 s at
128MiB and 0.08 s at 2GiB on both, peak RSS 230 to 255 MB. A smaller lake (10,845 blobs) fits in one range and pays
about 60 ms for the count and the memory read; skipping that count when the memory limit alone says one range is enough
is left for later. A lake of several hundred thousand blobs with deep history, as the parse section used, was not
rebuilt for derive.

## A sync parses its own repository's blobs, in slices (2026-12-07, issue 1110)

Asked: on the public demo a scheduled sync of one small repository (about 2,000 files) entered the parse stage with
4,400,411 source files, the unparsed backlog of every repository in the lake, and held the lake's write lock for hours.
Four later sync jobs and a push webhook stayed queued. The backlog had built up while the listing ran out of memory
(section "The parse stage lists only the blobs it may have to parse", above).

Found: `parse.candidates` listed the unparsed blobs of the whole lake; `RunOptions.Repos` only chose which mirrors to
read. `syncer.Refresh` and `ahto crawl` ran the parse with no `Repos`. One run published once per pass (tips, then the
rest), so nothing was committed until the whole list was parsed. The earlier section of this RFC said scoping by
repository was not done because `blobs`, `file_versions` and `parse_status` have no repository column. That is still
true, but the repository's blobs can be named through `repo_commits`: the `new_oid` of the `changes` of its commits and
the `tree_files` of the root trees of its commits.

Decided:

- `candidatesQuery(bucket, repos, rebuild)` and `candidates(ctx, l, repos, rebuild)`: with repos, a CTE `own` holds those
  blobs, and `p`, `f` and the blobs join read only them, so the backlog of the other repositories costs nothing. A blob
  shared with another repository is parsed once, as before. No repos is the lake-wide listing: `ahto parse` with no
  `--repo` is the explicit run for a backlog.
- `syncer.RefreshOptions.Repos` is passed to `parse.RunOptions.Repos`. `syncer.Run` sets it to the crawled repository;
  `ahto crawl` sets it to the repositories it crawled. The job's parse total (`Step.Total`) is therefore the count of its
  own repositories' files.
- `parse.RunOptions.Slice` (default `DefaultSlice`, 50,000 blobs): a run parses and publishes one slice at a time, so an
  interrupted run keeps what it published and the next run lists only the rest (the seen index and `parse_status`).
  `RunOptions.Between` is called after each published slice while blobs remain; it may close the lake and open it again.
  `ahto parse` does: it closes the lake, waits 100 ms (a waiting writer polls every 1 to 20 ms), and opens it again with
  the run's lock timeout (a minute when none is set), so a writer that waits gets the gap and the parse waits its turn.
  A first version reopened at once with a lock timeout of 0: a concurrent `ahto crawl --lock-timeout 120s` got none of 4
  gaps, and a waiter that had won one would have made the parse fail.
- `lake.LocateBlobs` and `lake.ReadBlobs` split `EachBlob` in two: the mirrors' objects are listed once for the run and
  each slice reads its blobs from where they were found. `EachBlob` is the two together (derive still uses it). Listing
  the objects of every mirror again for each slice cost some 10 s a slice (+32% on a 75k-blob lake-wide parse in the
  first version).
- `own` approximates the garbage collector's recursive tree walk (`gcSets` in `src/query/storage.go`): the `new_oid` of
  the changes of the repository's commits plus the files of their root trees. A review checked it equal to the lake-wide
  set on a 1.38M-blob lake, a blob shared by two repositories parsed once.
- A crawl with no repository id (none is published) leaves `Repos` empty, and the parse then reads the whole lake.
- Not done: the syncer's sync job does not give the write lock back between slices. The syncer runs one job at a time
  from one queue, so releasing the lock would not let a queued job start; that needs the job to requeue itself. With the
  parse limited to the synced repositories the job is short; the lake-wide backlog is `ahto parse`, which releases the
  lock between slices. Follow-up filed with this change.

Built: `TestRunReposParsesOwnBlobsOnly` and `TestRunSlicesReleaseTheLock` in `src/parse/candidates_test.go`,
`TestRunParsesOnlyItsOwnRepository` in `src/syncer/syncer_test.go` (it parsed 2 blobs of 1, total 2, without the change).

Proof, a Linux host with 48 cores (2026-12-07): a lake of golang/go, tokio, kubernetes, node and others (about 830,000
blobs, query memory 2GB) plus prometheus crawled with `--no-parse` as the backlog; then `ahto crawl` of ripgrep. main:
parse total 39,465 files, 29.8 s of parse, 65 s wall, peak RSS 2.76 GB. Branch: total 2,607, 3.4 s of parse, 9.2 s wall,
peak RSS 1.52 GB. A lake-wide `ahto parse` of the same backlog on the branch (36,858 blobs) took 29.5 s and published 21
manifests in slices. A scratch gateway (`ahto serve --stdio`, own data directories, GOMEMLIMIT 2500MiB, query 2GB,
search 512MiB, answer 128MiB) on the synced lake answered initialize, tools/list and `source_list_repositories`.

Proof of the second round (2026-12-07, same host; lake of about 830k blobs plus prometheus, etcd and cargo crawled with
`--no-parse`: a backlog of 119,007 blobs; a fresh copy for each run). Lake-wide `ahto parse`, three runs each: main 55.2,
43.5, 41.7 s (27 manifests); branch 42.8, 41.5, 41.6 s (29 manifests); peak RSS 3.1 to 3.3 GB on both. Hand-off: a lake-wide
parse of the branch (63.4 s) and, 12 s in, `ahto crawl --lock-timeout 300s` of ripgrep: the crawl got the lock in a gap
and finished at 26.4 s, the parse at 63.4 s with all 119,007 blobs. `-race` on src/parse, src/syncer, src/lake and cli
passes.

## A long sync job gives the lake back between parse slices (2026-12-07, issue 1111)

Asked: the syncer runs one job at a time from one queue, so closing the lake inside a job (what `ahto parse` does
between slices) does not let a queued sync or a push webhook start. A long parse should hand the slot back.

Found: `Syncer.run` is one loop that takes a job id from `queue` and returns when the job is done; the write slot
(`Syncer.write`) is only contended by `Remove` and `OpenWrite` callers. So the gap has to be at the queue: the job must
leave the loop and come back behind the others.

Decided:

- `parse.ErrYield`: a `Between` returns it to end the run cleanly after a published slice. `Run` returns the stats and
  the error; the slices published stay, and the next run over the same repositories lists only what the seen index does
  not hold. `syncer.RefreshOptions` gains `Slice`, `Yield` (asked after each slice while blobs remain), `ParseOnly` (a
  continuation skips the read models and functions) and `ParseBase` (added to the step's done and total). `Refresh`
  returns true when it yielded; `Run` returns `ErrYielded` with the crawl's result.
- `Syncer.othersWait` is the yield test: another job in the queue, or a caller of `OpenWrite` waiting for the write
  slot (`Remove`, an advisory sync). With nothing waiting the parse keeps the lake and its slices, as before; the cost
  of a gap is one reopen and one candidate listing.
- The yielding job is not a new job. It goes back to `queued` (stage "waiting"), keeps its id, its `Started` time and its
  parse step, with `resume`, the crawl's result and the blobs done so far, and its id is put at the back of the queue.
  The repository still has one visible job (`ActiveJob`, `sync`, `Sync` return it). When it runs again it opens the lake,
  parses the rest from the seen index and finishes as done with the first pass's result. Step counts continue from the
  blobs done, over the whole job's total.
- A push or change that arrives while the continuation is queued (`follow`) sets `recrawl`: the job then crawls first,
  then parses what is left, so the new commits are not missed and no second job appears. If that crawl is unchanged
  (`Fresh` skips the steps after it), the job still runs the parse with `ParseOnly`, and keeps the first pass's result;
  the gate found 155 of 162 blobs parsed without this. The step counts continue from `ParseBase` on this path too.
- An add job has no repository until its crawl publishes; on a yield it takes `Repo` and `RepoName` from the crawl's
  result, so `follow` and `ActiveJob` find the queued continuation and a push does not make a second job.
- `parse.Run` locates the blobs in the mirrors once per run (`LocateBlobs`) and every slice of the run reads through the
  same homes; a continuation after a yield is a new `Run` and locates once more for the blobs left.
- `Options.ParseSlice` sets the slice (default `parse.DefaultSlice`, 50,000 blobs).

Built: `TestParseYieldsToQueuedJob` in `src/syncer/syncer_test.go`: a long job (6 Go blobs, slice 1) and a queued second
job; the second starts before the first finishes, the repository has one job, the counts only rise, 7 blobs are parsed
in the end. With `othersWait` forced to false the second job starts after the first finished and the test fails.

Not done: jobs live in memory, so a queued continuation is forgotten when the gateway restarts, and the next sync of
an unchanged repository does not parse the rest (the schedule's `Fresh` skip); `ahto parse` catches it up. A job that yields on every slice behind a steady stream of webhooks parses slowly; the slice is the knob.

## A parse that fails fails the sync job, and a parse checks free space first (2026-12-07, issue 1115)

Asked: on the public demo a scheduled sync parsed a 4.4 million file backlog for about two hours, then failed with
`no space left on device` while writing its run files. The log had `crawl: parsing the source files failed; run ahto
parse`, but the job was listed `done` with status `published`, and the next sync parsed the same backlog from zero.

Found: `syncer.Refresh` logged a parse error and returned nothing, so `syncer.Run` and the job loop saw a clean crawl.
`ahto crawl` ignored it too. The slices of the section above already publish one by one, so what a failed run had
published was kept; the repeat from zero was the backlog not being scoped (#1110) and one publish per pass, both done.
`src/internal/diskfree` already asks the system for free space (nodestats and `ahto bundle fetch` use it).

Decided:

- `Refresh` returns `(yielded bool, err error)`. A parse failure is logged as before and returned as `parsing the source
  files failed: ...`. `Run` returns it with the crawl's result, so the job takes the existing `failed` state with the
  error text; the crawl stays published. A stop for a gateway shutdown is returned too (the job is failed, not done).
  `ahto crawl` adds it to the command's errors after printing its table. The derive steps still only log: their tables
  fall back to the base tables and the next sync catches them up.
- `parse.Run` calls `checkSpace` before every slice: the slice's source bytes times 4 with syntax_nodes (1 without,
  golang/go measured about 16 KB of syntax_nodes per Go blob) plus `lake.parse.min_free_bytes` (default 1 GiB) against the
  bytes free on the disk of the lake's data folder. Short of it, the run returns `parse.ErrNoSpace` with the folder, the
  bytes needed, the part kept free and the bytes free, and says the published slices are kept. When the system does not say
  how much is free the run goes on. The factor is an estimate, not a bound; the reserve covers the rest.
- `diskfree.Free(dir)` is the one `func(dir) (free, ok)` and `bundle` uses it instead of its own wrapper.
  `parse.RunOptions.Free` is the test hook.

Built: `TestRunStopsEarlyWhenTheDiskIsFull` (`src/parse`: no room writes nothing; room for one slice keeps that slice;
the run after it parses the 3 left) and `TestParseFailureFailsTheJob` (`src/syncer`: the job is `failed` with the error).

Not done: an ENOSPC that comes from the writer in the middle of a slice is still the error of that slice (it aborts the
slice, the earlier ones stay), and is now returned as a failed job; there is no injectable writer. Guidance for
`lake.parse.syntax_nodes` on very large lakes (point 3 of the issue) is not written. Belongs to the continuation issue: a
continuation queued in memory is lost on restart, and an unchanged sync does not finish a partial parse.

Follow-up (2026-12-07, refs 1115, 1116): the merge gate of the check above found two faults. The factor 4 overestimated
by about 10 times (the gate measured, per source byte, 0.85 with syntax_nodes and 0.25 without on a 75,000 blob lake; the
first check measured 0.93 and 0.23 on ahto's own history), and
`min_free_bytes: 0` still left the estimate in force. Now the estimate is the slice's source bytes times the ratio of the
lake's own published parse files (manifest bytes over the source bytes in `parse_status`) with 25 percent headroom; without
history it is 1 with syntax_nodes and 0.5 without (measured on a 6,373 file lake: 0.93 and 0.23). `min_free_bytes` stays
the one rule: positive is the reserve, 0 is no reserve, negative turns the check off. Tests: `TestCheckSpaceEstimate`.
The gate also measured the cost of the listing on a Linux-sized lake: a listing with a partial parse took 4.3 s with a 1.63 GB
peak, and already-parsed repositories took 0.6 to 1.4 s each, once per restart.

## An unchanged sync finishes a partial parse, and a shutdown does not fail the job (2026-12-07, issue 1114)

Asked: sync jobs live in memory, so a queued parse continuation is lost when the gateway restarts, and a parse that
failed (a full disk, section above) is not resumed either. The next sync of that repository finds nothing new, `Fresh`
skips the steps after the crawl, and the rest of the backlog stays unparsed until `ahto parse` or a sync with new
commits. Also: a gateway stop in the middle of a parse left the job `failed` and delayed its next scheduled run by up to
`retryAfter` (10 minutes).

Found: the parse stage already lists a repository's own unparsed blobs (`parse.candidates` with `Repos`, the seen index
and `parse_status`), and returns at once when the list is empty. There is no second check to write.

Decided:

- `syncer.Run`: when the sync is `Fresh`, it still runs `Refresh` with `ParseOnly` (no read models, no functions) for the
  repository. The check is the parse stage's own listing; there is no second check to write.
- Review found the listing costs real time under the write lock on a big lake, on every unchanged sync. `ParseMarks`
  (in memory, `syncer.go`) remembers the snapshot id of each repository whose parse ran to its end in this process
  (not yielded, not failed, not cut short, parsing on). An unchanged sync whose snapshot is marked skips the listing.
  A restart empties the marks, so the first unchanged sync of each repository lists once, which is what finishes a parse
  the restart cut short. The extraction version cannot move inside a process, so the snapshot is the whole key. Blobs no
  mirror has are listed again by every parse run; a run that ended without error counts them as done, so they cost
  nothing more until the snapshot changes. The marks were chosen over a marker in the manifest or `parse_status` because
  those would need a schema change and be written on every crawl.
- Jobs stay in memory. The unchanged-sync resume covers the restart case.
- A job whose error comes with a cancelled syncer context and wraps `context.Canceled` (gateway shutdown) ends as
  `failed` with the error `stopped: the gateway shut down` (`ErrStopped`) and sets no `retryAfter`. The job states have
  no cancelled or stopped state, and `queued` would leave a job nothing runs, which `wait` and `follow` would take for
  live. A parse cut by the cancel reports it as a git process error, so `Refresh` wraps it with `context.Canceled`,
  unless it is the out-of-space error, which stays a plain failure.

Built: `TestUnchangedSyncFinishesAPartialParse`, `TestUnchangedSyncWithNothingLeftSkipsTheParse`,
`TestUnchangedSyncCostWithAParsedSnapshot`, `TestShutdownDoesNotFailTheJob`, `TestShutdownInsideAParseSlice`,
`TestParseErrorOfAScheduledSyncStaysFailed` in `src/syncer/syncer_test.go`. Cost, unchanged sync of a 3,000 file
repository, best of 5: 60 ms with the listing, 25 ms with the mark. The listing grows with the lake's blob tables (the
repository's own part is scoped by `own`, but the seen index and `parse_status` are read lake-wide), so on a lake of
millions of blobs it is seconds a sync under the write lock; the mark removes it for every unchanged sync after the first.

## Compaction sorts a big table in ranges (2026-12-07, issue 1165)

### Asked

On a demo-sized lake (27 GB of parse tables, 1.1 GB of path_changes) the compaction of
path_changes ran out of memory at the full and at the half memory share, logged a warning
and left the table in thousands of small files (#1165, measured in #1145's review on
2026-12-07). Find what needs more than the share and make it fit, without raising the share.
Keep the rows and their order.

### Found

- `maintenance.rewrite` (compaction, gc) and `derivePathChanges` (rebuild) both sorted the
  whole table in one `COPY (SELECT ... ORDER BY key)`, and `maintenance.export` then checked
  the staged files with two `row_number()` windows over every row. The sort reads every file
  at once and holds a sort run per DuckDB thread, so the memory it needs grows with the
  table's rows, not with its files. Other tables compact the same way; none had a ranged
  path. The only ranged code in the lake is `BlobRange`/`BucketCount` (buckets.go), cut by
  hex digit for the blob tables, which does not fit path_changes: its first sort column is
  the path.
- Reproduced on a Linux host in a 10 GB scope with 8 CPUs, `GOMEMLIMIT=4GiB`, 4,000 to 5,500
  files, a synthetic path_changes (`TestCompactPathChangesMemory`: 70-character subjects, 5%
  raw paths, repeated keys). 7.3 M rows, 1.1 GB, 5,408 files: `Out of Memory Error: failed to
  pin block of size 256.0 KiB (953.6 MiB/953.6 MiB used)` at `query_memory` 1000MB and 700MB,
  success at 1500MB and 3GB. 22 M rows, 3.1 GB, 5,500 files: the same error at 1500MB (1.3
  GiB used, the figure #1145 saw), success at 3GB.
- The check windows and the sort both scale with the rows of the table, so a table twice the
  size fails at twice the memory; the failure is early (8 to 26 s), in the sort.

### Decided

- Cut the sort into ranges of the table's first sort column: sample the column (100,000
  rows), take quantiles as cuts, and sort, write and check each range alone. The ranges in
  order are in key order, a value never spans two ranges and the last range holds the NULLs
  (they sort last), so the output equals the one-sort output row for row.
- The number of ranges comes from the engine's memory limit and the table's compressed bytes
  per row at `SortBytesPerRow` (10; 4 was tried, see "Follow-up" below): rows per range = memory / (bytes per row x 10), at
  least 250,000, at most 64 ranges. A table that fits stays one sort, as before, with one
  extra `current_setting('memory_limit')` query. The size is not raised and no setting is
  added; #1145's engine settings are untouched.
- One implementation (`exportSorted`) serves compaction, gc and the path_changes rebuild.
  Its first sort column must be text; otherwise it sorts in one go.
- Cost: a range is a pass over the table's files, and each range writes its own last file,
  so a ranged table ends as a few more files (4 to 24 here) than one sort would write (2).

### Built

- `exportSorted`, `sortCuts` and `sortedSource` in `src/query/storage.go`; `rewrite` and
  `derivePathChanges` call it. `docs/lake.md` says so.
- `TestCompactPathChangesRowForRow`: 9,000 rows in 90 files, with repeated keys, NULL paths
  and ties, compacted in at least five ranges; the table equals the input stable-sorted by
  (path, path_raw, commit_oid), row for row. `TestCompactPathChangesMemory` (skipped unless
  `AHTO_COMPACT_ROWS` is set) builds and compacts the large table for the measurement.
- Peak anonymous memory of the scope (sampled every 100 ms) and wall time, main against the
  fix, same lakes:

| Lake | query_memory | main | fix |
|---|---|---|---|
| 7.3 M rows, 1.1 GB | 1000MB | out of memory (1.54 GiB anon) | done, 1.24 GiB, 12 files |
| 7.3 M rows, 1.1 GB | 1500MB | done, 2.09 GiB, 47 s | done, 1.64 GiB, 35 s |
| 7.3 M rows, 1.1 GB | 3GB | done, 3.41 GiB, 33 s | done, 2.74 GiB, 20 s |
| 22 M rows, 3.1 GB | 1500MB | out of memory (2.36 GiB anon) | done, 1.69 GiB |
| 22 M rows, 3.1 GB | 3GB | done, 3.68 GiB, 169 s | done, 2.80 GiB, 65 s |

### Follow-up: file count against memory safety (2026-12-08)

The gate of #1169 found reads of a ranged table slower: history_path +5 to +6% (12.4 to
13.1 ms) with 8 files against 2 on 7.3 M rows at 1500MB. Each range ends in its own file, so
the number of files follows the number of ranges.

- Tried: writing the sorted ranges again as one stream (no sort) to get 2 files back. It
  broke the order: DuckDB's parallel COPY with a file size limit does not keep the order of
  a read of several files, and an ORDER BY would bring the big sort back. Dropped.
- Tried: `SortBytesPerRow` 4 instead of 10 (ranges 2.5 times larger, files fewer). It passed
  1000MB and 1500MB, but the re-gate found it fails at `query_memory` 512MB on the 22 M row
  table ("Out of Memory Error", 488 MiB of 488 MiB), where 10 passes. Back to 10.
- The earlier read-cost figure does not hold on the real read paths. `Repo.touching`
  (history_path, history_dir) and `changesQuery` join the commits' first-parent chain
  (fp_chain), which takes about 140 ms a call and dominates; 5 files against 10 measured
  -0.1%, -0.1% and 0.0%. The +5 to +6% was from synthetic path lookups that skip the join.
  So the file count does not show in read cost, and it is not worth trading memory safety
  for.
- With 10, on the 22 M row, 3.1 GB table (8 CPUs, 10 GB scope, GOMEMLIMIT 4GiB, busy host):
  512MB passes, 0.51 GiB anonymous peak, 64 files, 890 s; 1000MB passes, 0.76 GiB, 64 files,
  635 s. Earlier on the same table at 1500MB: 10 files, 1.92 GiB; at 3GB: 5 files, 3.36 GiB.
- `TestCompactPathChangesLowDistinct` (from the gate): two, three and five distinct paths,
  NULL paths and ranges of 500 rows; path, path_raw, commit_oid and new_oid exact, in file
  order (the compaction contract; no ORDER BY on read).

### Symbols compaction ran out of memory, and a failing one repeated (2026-12-09, issue 1330)

Asked: on a local gateway (container 4500m, `query_memory` 1500 MB) every crawl logged
`could not compact the small files: query: rewriting symbols: Out of Memory Error ...
(715.2 MiB/715.2 MiB used)`, once a minute, so the small files piled up; and at 01:35:52Z
the gateway process stopped with exit 0 and the next start logged "the last run ended with
no clean stop".

Found (the container's logs and `docker inspect`, 2026-12-09, read only):

- The cap is `stageMemory`: the maintenance engine opens with half of `query_memory`
  (1500 MB / 2 = 732421 KiB = 715.2 MiB), with its spill folder in the run's directory.
  Spill is on; the COPY to parquet and the sort still need non-spillable blocks (row group
  buffers, 256 KiB pins), so a range that is too big fails with "Out of Memory" despite it.
- #1165 already cuts a table in ranges, but it picks the number of ranges from the table's
  compressed bytes per row times `SortBytesPerRow` (10). Symbols rows compress far better
  than path_changes rows (dictionary strings, delta ints), so the estimate said one sort
  and the one sort did not fit. A fixed multiplier cannot be right for every table.
- Exit 0 with no clean stop: no code path of the gateway exits 0 other than a clean return
  from `serve`, which records a clean stop. `os.Exit(0)` exists only in the query worker
  (a child process, when idle); there is no `log.Fatal`, and the only `recover()` of the
  gateway code is in the function guest. The previous container's log ends at 01:35:46 with
  no shutdown line, and Docker's event history for that minute was not kept, so the cause
  stays unproven. It is not the compaction: an error there is returned and logged.

Decided and built:

- `exportSorted` keeps the estimate as the first guess and no longer trusts it: a range
  whose COPY fails with an out of memory error is cut in two at the middle of a sample of
  its own values and each half is sorted alone (up to 10 cuts deep), instead of failing the
  run. The check step is not retried, as its files are already in the run. The same code
  serves compaction, gc and the rebuilds, so every table gets it. The test
  (`TestCompactSymbolsBiggerThanShare`) compacts 300,000 symbols under an 80 MB query
  memory with the estimate off; without the cut it fails with the error of the issue.
- `syncer.CompactSmall` holds a lake back after a failure: 1 minute, doubling to 1 hour,
  reset by a success, so a table that cannot be compacted costs one log line per try and
  not one rewrite per crawl. A panic in it is logged as an error and not raised. Test:
  `TestCompactSmallFailureLogsOnceAndBacksOff`.
- No memory limit was raised. A cap on the spill size (`max_temp_directory_size`) was first
  left out because a compaction of a demo-sized lake may need many GB of spill; #1335 (2026-12-09)
  added it as `lake.limits.spill_max`, default the lesser of 4GB (32GB since #1410) and a quarter of the free disk.

Not proven live: the exit 0 at 01:35:52Z. Follow-up in the issue.

## A sync notices when an open pull request stops merging cleanly (2026-12-17, design only)

Asked (owner, 2026-12-17): know at once when an open pull request stops merging cleanly,
with no agent polling and no model tokens, as an ahto default for every crawled repository.
This section owns the fetch side, so it is added here; the task comment side extends RFC 0046
(the task-to-forge link) and is cross-referenced, not edited, because another open change is
already amending that file. Nothing is built.

### What exists (read on origin/main at 15dc33af, 2026-12-17)

| Need | Found | Where |
|---|---|---|
| Where a crawled repository is fetched | `crawler.fetch` runs `git fetch` of the selected refs into the bare mirror, through `Runner.Fetch`. A scheduled sync that finds the same refs aborts before fetching (`SkipUnchanged`). | `src/crawl/crawl.go:304-335`, `:138-157`; `src/git/mirror.go:93` |
| Which refs are fetched | Branches and tags by glob, plus `Refs`. Pull request heads (`refs/pull/N/head`, forks included) are not selected, so a fork's PR head is not in the mirror. No code names `refs/pull`. | `src/crawl/select.go:90-91`; grep of `src` for `refs/pull` finds only a comment in `src/check/check.go:175` |
| What triggers a fetch | The syncer: `tick` queues a scheduled sync per repository when its interval is due; a push (`Pushed`), `Sync` and `Add` queue the others. Every job ends in `Syncer.run`, which knows the repository and the result, changed or unchanged. | `src/syncer/jobs.go:802-826`, `:352`, `:450-523` |
| How open PRs are learned | Nothing lists them. `src/forge` reads a merged PR for a commit (`findPull`), one review (`Review`), and, since RFC 0046 chunk 1, an issue and its linked PR. One request builder, rate limit error `ErrRateLimited`. No list-pulls call, no ETag. | `src/forge/github.go:74,157`; `src/forge/forge.go:36,145` |
| The event or notice bus | No general bus. Three real channels: `Syncer.Changed()` (a channel the job watchers wake on), the stream `WatchSyncJobs`, and the phone relay `PhoneHub.Publish`, whose item `kind` is opaque and the app's, with `notice` named as an example. The Term app's hook inbox for an agent is not in this repository; it was not read. | `src/syncer/jobs.go:421-427`; `proto/ahto/source/v1/source.proto:324`; `src/p2p/phonelink.go:455`; `proto/ahto/p2p/v1/phonelink.proto:399-406` |
| How a task links a PR | `Task.pr` (one string, field 16), set by the issue sync from the linked open pull request; `Task.issue` is the typed link. `AddComment` writes a comment op; `WithActor` names the writer (`forge-sync`). `ListTasks` has no filter by pr. | `proto/ahto/task/v1/task.proto:320`; `src/task/forge_sync.go:152`; `src/task/write.go:371-392`; `src/task/issue.go:28`; filter list at `task.proto:446-460` |
| Git version | The floor is 2.42.0; `merge-tree --write-tree` and `--name-only` arrived in 2.38.0. `ahto doctor` already errors below the floor. | `src/git/version.go:15`; this RFC, decision 2 |
| Node-local state | `task_issue_sync` is the pattern: a node-local table that is not part of the replicated data. Migration 00020 is the latest on main. | `migrations/duckdb/00014_task_issue.sql`; `migrations/duckdb` listing |

Duplicates found: none to fold. Two things not to add: a second ticker (the syncer's `tick`
already schedules every fetch) and a second GitHub request builder (`forge` has the one).
The notice delivery is the one place a new channel is needed; the design below reuses the
phone relay for the phone and the task store for tasks, and adds one stream for the Term app.

### Proven by a run (2026-12-17, git 2.56.1)

`git merge-tree --write-tree --name-only --no-messages <base> <head>` in a scratch repository:
two branches editing the same line of `f` print the tree id, then `f`, and exit 1; two branches
that touch different files print the tree id only and exit 0. No work tree was needed. Any
other exit status (128) is an error, never a conflict. The command writes the merged tree and
the conflict blobs into the object store as unreferenced loose objects.

### Decision

1. **Trigger: each sync job, nothing else.** After `Syncer.run` ends a job for a repository
   (done, changed or unchanged, any trigger), one pass checks that repository's open PRs. There
   is no timer and no polling of git. The hook is in the syncer, not in `crawler.fetch`,
   because an unchanged scheduled crawl aborts before `fetch` (`crawl.go:151`) and a PR head
   can move while the base stays. A failed or stopped job runs no pass.
2. **The list of open PRs** comes from the forge: one `GET /repos/{o}/{r}/pulls?state=open`
   per pass, with `If-None-Match` so an unchanged list answers 304 and costs no rate limit.
   It returns number, base ref, head sha and whether the head is a fork. Gerrit has no list
   call and is skipped (link-only, as in RFC 0046 D6). A repository that is not on a
   supported forge, or whose list the forge refuses, ends the pass with one logged line.
3. **Cost bound.** Per pass: one list request; at most `sync.pr_conflicts.max_prs` PRs
   (default 50, newest first by update time, the rest counted and logged once) are looked at;
   per PR one `merge-tree` only when the pair `(base tip, head sha)` differs from the state
   kept for that PR. A pass where no base and no head moved runs no git at all. The base tip is
   read from the mirror ref the crawl already keeps (`refs/ahto/remote/<id>/refs/heads/<base>`,
   `crawl.go:291`); a PR whose base branch is not selected is recorded `unchecked`. The runs
   go through the `Runner` and its fetch slot limit, one at a time, and stop when the job's
   context ends. `merge-tree` is CPU and reads objects; it is not a hot path of the crawl,
   parse or query, and adds no lock to them.
4. **Heads that were never fetched.** A head sha not in the mirror (a fork, or a branch that is
   not selected) is fetched by ref: `+refs/pull/N/head:refs/ahto/pr/<remote>/N` through
   `Runner.Fetch`, only for the PRs that need a run, so the cost is the PR's own objects and
   the mirror stays what the crawl selected. A shallow mirror cannot merge (no merge base):
   those repositories record `unchecked` with the reason, and a deeper fetch is not forced.
   A refused or missing `refs/pull` ref (a closed PR, a forge that does not serve it) records
   `unchecked` and is retried at the next sync only if the head moved. The refs under
   `refs/ahto/pr/` are deleted when the PR is no longer open.
5. **State kept.** A node-local table `pr_merge_state` (migration, next free number after
   00020 when built; same pattern as `task_issue_sync`): `repo_id`, `pr`, `base_ref`,
   `base_sha`, `head_sha`, `state` (`clean`, `conflict`, `unchecked`), `files` (JSON array,
   capped at 50 names), `checked_at`, `notified_state`. One row per open PR; a row is deleted
   when the PR leaves the list. It is not replicated: each node that crawls checks for itself,
   and two nodes sending the same event once each is accepted (the event carries its `id`, the
   hash of repo, PR, base sha, head sha and state, so a receiver can drop a repeat).
6. **Event shape.** One event when `state` changes between `clean` and `conflict` in either
   direction, and none for `unchecked`, nor for the first sight of a PR that is clean:
   `{id, kind: "pr.conflict" | "pr.clean", repo (host/path), pr, url, title, base_ref,
   base_sha, head_sha, head_fork, files[], at}`. A first sight that is already in conflict
   sends `pr.conflict` once. Branch names and titles are clipped and masked as the phone item
   already requires (one masked line, 1 KiB).
7. **Delivery**, three outputs of the one event, each with its own failure that never fails the
   sync job:
   - the Term app: a new server stream `WatchNotices` on `source.v1`, beside `WatchSyncJobs`,
     that replays the node's last 100 events from the table and then streams new ones, so the
     Term app can show it and hand it to the agent that owns the PR through its own hook
     inbox. The mapping from a PR to an owning agent is Term's and is not designed here.
   - the phone: a `PhoneItem` of kind `notice` through `PhoneHub.Publish`, level `look`, id
     = the event id, one masked line ("studio/api #42 now conflicts in 2 files"), cleared by
     the `pr.clean` event for the same PR.
   - the task: when a task has `Task.pr` equal to the PR's URL, `Store.AddComment` writes the
     event as a comment, under `task.WithActor(ctx, "merge-watch")`. Until `ListTasks` has a
     filter by pr, the store lookup is one indexed query on `tasks.pr` (a new `pr` filter field
     on `ListTasksRequest`, added with the chunk). The state of the task is not changed.
8. **Git version and fallback.** `merge-tree --write-tree` needs 2.38.0 and the floor is
   2.42.0, so nothing extra is required and no fallback runs. Should the floor ever move
   down, the pass checks `git.CheckVersion` once and records `unchecked` for every PR, with
   the reason in the log; it never falls back to a checkout or `git merge`.
9. **Security.** No PR code runs. `merge-tree` reads and writes objects only and runs no
   hook: it takes no work tree and no index, and hooks run from `.git/hooks` of a work tree
   operation that this command is not. The one open point is a merge driver or filter named by
   a `.gitattributes` in a PR's tree: git only runs a driver that a config entry defines, and
   the mirror has none, but chunk 1 must prove it, not assume it. The test puts `merge=`,
   `filter=` and `diff=` attributes in a PR head and a driver config that would create a
   marker file in a scratch repository, and the marker must not appear. If it does, the pass
   sets `-c core.attributesFile=/dev/null -c merge.<name>.driver=` for the call or gives up on
   attributes. File names in the event come from the PR's tree and are untrusted text:
   clipped, control characters removed, never put in a command line. The extra objects are
   unreferenced; the crawl runs `--no-auto-gc` (`FetchArgs`), so the existing `ahto gc`
   removes them, and the pass logs how many it wrote.
10. **Default and switch.** On for every crawled repository on a supported forge,
    `sync.pr_conflicts.enabled` (true) turns it off; the cap is `sync.pr_conflicts.max_prs`.
    Both go into `.env.example`. The list call uses the token the forge client already
    resolves (RFC 0046 token sources); with none, a public repository still works at the
    unauthenticated limit, thanks to the ETag, and a private one is `unchecked`.
11. **Fork heads stay out of the index.** Fork heads fetched to `refs/ahto/pr/*` are never
    indexed, searched or served. Crawl, parse and query ignore that namespace.
12. **Notices are filtered by read right.** `WatchNotices` and the phone item are filtered per
    event by the caller's read right on that repository (scoped grants). A `never_share`
    repository (RFC 0062) never leaves the node through them.
13. **A disk cap for fork-head fetches.** A fork whose fetch passes a size bound is skipped and
    logged once.

### Tests

- `git` package: `MergeTree` against real scratch repositories: clean, conflict with the file
  list, add/delete and rename conflicts, an unrelated-history head (error, not conflict), a
  missing object (error), exit status mapping 0/1/other, and the hook and attribute-driver
  proof of decision 9 (a marker file is not created).
- `forge`: `ListOpenPulls` against an `httptest` server: paging, the cap, `If-None-Match` 304,
  a fork head, a refused list, `ErrRateLimited`.
- `syncer`: a table test over `(previous state, base moved, head moved)` for which runs happen
  and which events come; a pass after an unchanged crawl; a stopped job runs nothing; the
  100-PR repository stays at the cap with one `merge-tree` per changed pair.
- Fork heads: a repository with a fork head fetched to `refs/ahto/pr/*` gives no file, symbol,
  search hit or served page from that namespace (crawl, parse and query each ignore it).
- Read right: a caller without read right on the repository gets no event from `WatchNotices`
  and no phone item for it; a `never_share` repository emits neither; a caller with scoped
  grants gets only the events of repositories they may read.
- Disk cap: a fork whose fetch passes the size bound is skipped and logged once, and the pass
  goes on with the other pulls.
- Delivery: one event is one `PhoneItem`, one stream message and one task comment (with the
  actor), each failing alone; a repeat of the same `id` is dropped; `pr.clean` clears the item.
- Cost: the existing sync benchmarks before and after with the pass on and PRs zero (no cost
  when there is nothing to check), and a pass over 50 PRs with no movement (one list call,
  no git) in the table test.

### Build chunks, in order

1. `git.Runner.MergeTree` and its tests (decision 9 proof included). No user-visible change.
2. `forge.ListOpenPulls` with the ETag and the cap, and its tests.
3. The `pr_merge_state` table and the pass in `src/syncer` (`prconflict.go`), with the head
   fetch by ref; settings and `.env.example`. Events are logged only.
4. `WatchNotices` (proto, `mise run proto`, `proto:sdk`, `proto:check`) and the phone item.
5. The task comment and the `pr` filter on `ListTasks`.
6. A live proof on a scratch gateway with its own data directory and a scratch GitHub
   repository: make two PRs conflict by merging one, see one event within one sync; then
   resolve it and see `pr.clean`.

### Not decided here

How Term maps a PR to its owning agent and its hook inbox (outside this repository), a
webhook-driven trigger (a fetch is already the trigger for every crawled repository), and
GitLab or Gitea lists.

### Not proven live

No sync, forge call or delivery was run. Proven only: the `merge-tree` exit codes and output
shape on a scratch repository with git 2.56.1. Not checked: that `merge-tree` runs no attribute
driver (chunk 1 test), the Term hook inbox (not in this repository), and the GitHub list call.

### The image carries a git with the fix for CVE-2026-111760 (2026-12-24)

Diagram: none (one base image and one list, no part changed)

Asked: ahto in the container warned at every crawl that its git may lack the fix.

Found:

- Git's advisory GHSA-vp2w-7xxj-jvxr (2026-11-10): a crafted tree makes a checkout overwrite `.git`. A plain checkout is
  enough, submodules are not needed. Fixed in 2.50.2, 2.51.3, 2.52.1, 2.53.1, 2.54.1, 2.55.1 and 2.56.1.
- The image used Alpine 3.22 with git 2.49.1. Alpine's security list for 3.22 has no entry for this fix; 3.24 has 2.54.1.
- A crawl does not check anything out: it fetches into a bare mirror. The checkouts are those of `src/workspace`, a
  folder for an agent, where any program that runs git afterwards would read what such a tree plants. This is by
  reading, no crafted tree was tried.
- Ubuntu put the fix into 2.34.1, 2.43.0 and 2.53.0 without a new upstream number.

Decided: the runtime image moves to Alpine 3.24, and `patched` in `src/git/version.go` lists all seven versions. A
version of a distribution that carries the fix under its old number still gets the warning, which says "may lack",
because `git version` does not tell. The clean-machine test of the release keeps Alpine 3.22, so that the binaries
stay tried on the older system too.

### One list of settings for every git that works in a folder (2026-12-24)

Diagram: art-d658ad55497caf3d488b (artifacts/diagrams/one-list-of-git-settings-for-a-folder.json)

Asked: three places start git in a folder, each with its own settings: the shared runner in `src/git`, `src/check` and
the dependency updates in `src/depwatch`.

Decided: `git.QuietArgs` is the one list. No hook, file monitor or signature check named in the folder's own `.git/config`
runs. `src/check` starts git through one helper, `gitCmd`, which also takes secrets out of its
environment for the history walk of `Mtime`. The dependency updates ask no credential helper either.

The list also says `diff.submodule=short`: a folder that asks for submodule changes as text would start a second git
inside a nested repository, with that repository's programs. The dependency updates also set `git.NoLazyFetch`, as
the shared runner did before, and `NoFetch` on the `check.Repo` of their export: git asks no remote for a missing
object there, since the export is complete.

Two things are not in the list, because git has no `-c` setting for them. A diff that prints text carries
`--no-ext-diff` and `--no-textconv` itself: `ahto check affected`, the diff of an update train, `src/git` and
`workspace.Patch`. A text converter would also give `check affected` the line numbers of the converted text. And
`git ls-remote` of an update train reads no `.git/config` at all (`GIT_DIR` names no repository), since a tool or a
check that ran in the export before may have written one.

What it costs: `ahto check` does not use a file monitor a person has set up, so its `git status` reads every file's
time in a very large repository. Not measured.

`ahto check` runs the checks a folder brings, so use it only in a folder you trust.

What it does not cover: filters (`filter.<name>.clean` and `smudge`). Git has no switch for them, so a checkout or a
`git status` runs the ones the folder's config and attributes name, without ahto's secrets. `workspace.Patch` says what
has to hold before it reads a folder an agent worked in; nothing calls it on one today.

Tests: `TestGitRunsNothingOfTheFolder` plants all five, `TestApplyRunsNothingOfTheFolder` plants a converter, an
`ssh` command and a nested repository from an update's own tool, `TestChangeRunsNothingOfANestedRepository` does
the last for `check affected`, `TestChangeInAPartialClone` covers the missing objects.

## Search in a path, and either of several words (2026-12-29)

Diagram: art-dec3d0aa360a9f33e9d2 (artifacts/diagrams/search-in-a-path-and-either-of-several-words.json)

### Asked

`source_search` should be at least as fast as `git grep`, and better, so an agent has no reason to leave it.
Three gaps: no way to search one file or folder, no way to ask for either of two words, and a call with a
wrong argument name failed.

### Decided

- `path` (field 7) is one file or folder, relative to the repository. It is that file or everything below that
  folder, never a pattern. A trailing slash is fine. It limits files, symbols and code, at the head and at another
  commit. Commits and people have no path: with `path` and no `kinds` the answer holds only the three kinds, and
  asking for one of the other two with a path is `InvalidArgument`. A path that does not exist at the commit is
  `NotFound`, so no lines never means a mistyped path. With several repositories, those without the path are
  left out, and `NotFound` comes only when none has it.
- `a|b` means either, by one written rule: a `|` with a letter, digit or `_` on both sides means "or", and grep's
  `a\|b` is read the same way. Every other `|` is ordinary text, so `||`, `a || b`, a lone `|` and `|x|` still
  search for themselves. Words separated by spaces must all match a line; each may now be alternatives. The answer
  says how the text was read in `read_as` ("foo or bar"), only when an "or" was read.
- The MCP tools take `query` and `pattern` for `text` in `source_search`, and `symbol` for `name`. The real name
  wins when both are given. One table holds these names.

### Built

- One reading of the words (`query.SearchWords`), used by the matcher, the code index, `git grep`, the search
  index and the SQL path. The last two are compared by a test, with alternatives and with paths.
- The code index skips the files outside the path before it reads them. A file passes its trigram filter for
  alternatives when one of them can be in it.
- `git grep` gets the path as `:(literal)` after `--`, and each word as a fixed string after `-e`.
- `--path` on the command line's search.

### Measured

Against `git grep -n -i -F -I <words> HEAD` on a snapshot of ahto itself (3226 files, 48 MB, packed), code kind,
limit 100, at the same moment, 30 warm runs in turns. "Cold" is the first search after the server starts; the
operating system's file cache was not emptied. The machine was shared and busy (load about 14).

| case | cold ahto | cold git grep | warm ahto, median / p90 | warm git grep, median / p90 | lines |
|---|---|---|---|---|---|
| plain `context` | 22.8 ms | 54.3 ms | 6.27 / 6.50 ms | 45.6 / 48.2 ms | git 11463; ahto counts to 1000 and returns 100 |
| rare name | 41.7 ms | 45.5 ms | 0.33 / 0.37 ms | 41.5 / 46.5 ms | 4, 4 |
| `singleflight\|errgroup` | 46.0 ms | 45.5 ms | 4.12 / 4.32 ms | 45.9 / 53.9 ms | 21, 21 |
| `context` in `src/source` | 22.8 ms | 16.5 ms | 1.56 / 1.83 ms | 17.4 / 29.0 ms | 692, 692 |
| two words `func ctx` | 29.3 ms | 60.2 ms | 4.11 / 4.28 ms | 48.0 / 54.4 ms | git 3719; ahto counts to 1000 |

ahto is slower in one place: the first search with a path after a start, by 6 ms (5 ms in an earlier run). The
slow-call log puts it all in the code part (22.7 of 22.8 ms). That search most likely runs `git grep` while the
code index is still being built; the two were not measured apart.

Plain searches against the code before this change (`go test -bench`, 400 iterations, 5 rounds in turns, median,
load 13 to 20, so differences in time under a tenth or two say little):

| benchmark | before: ns, B, allocs | after: ns, B, allocs |
|---|---|---|
| code at the head, plain | 7391, 4535, 75 | 7430, 4644, 75 |
| code at the head, with `path` | none | 6165, 4559, 77 |
| code at the head, `a\|b` | none | 12246, 6787, 127 |
| code, cached answer | 604, 321, 8 | 719, 338, 8 |
| code at another commit (`git grep`) | 11.1 ms, 126849, 271 | 11.9 ms, 127097, 270 |
| all kinds at the head | 40462, 10601, 177 | 29951, 11738, 197 |
| all kinds at another commit | 20.3 ms, 309815, 893 | 23.0 ms, 310717, 906 |
| code index alone | 1713, 920, 7 | 1608, 919, 7 |

The number of allocations of a plain search did not change (the runs of "all kinds" fall between 173 and 197 both
before and after). It allocates about 110 bytes more per uncached answer and 17 more per cached one: the two new
message fields and the alternatives the matcher now keeps. The arguments `git grep` gets for plain words are the
same as before.

## Addition (2026-12-30): the files to parse are listed in one range first

Diagram: art-5539ad06e3bdc60f4fa1 (artifacts/diagrams/parse-candidates-in-one-range-first.json)

Asked (owner): find where a gateway loses time. On a working gateway (four processors, 11 repositories) a sync with 2 to 4 new source files
waited 18 s, the median of 59 in 4.6 hours, before the parse of under a second.

Found: `candidates` in `src/parse/run.go` reads the lake in the ranges of `query.BucketCount`, which goes by the rows of the whole lake. With
14 million `tree_files` rows it is 16 ranges, also for a run over one repository, and each range reads the tables again. A wait for the
lake's write lock is not in the 18 s: the lock is held before `parse.Run` starts.

Decided:
- A run over some of the repositories lists their blobs in one range first. When that fails, what came is dropped and the ranges
  of the lake follow, as before. That holds for any error, not only for a lack of memory: one range may have to spill where the ranges do not,
  so a spill folder that cannot be written would fail a run that worked before. A real fault comes back from the ranges. A cancel ends the run.
- A run over every repository, and one that names none, uses the ranges at once: there the try is a sure loss.
- Not a count of the repository's own rows: it needs one more figure of bytes per row, which would be wrong for some lake. The limit is the test.
- The try is in `src/parse`. The other caller of `BlobRanges`, `src/function/derive`, has no filter on repositories. `Engine.EachBlobRange`
  had no caller left and is gone.
- `parse: the parts of the run` is one debug line per run with the time of each part.

Measured (2026-12-30, the built code on a copy of the seven tables of a working lake: 14.3 million `tree_files` rows, 12 repositories; macOS,
GOMAXPROCS=4, load 12 to 18, one process per run). Peak is the resident memory of the process.

| Repository | Stage memory | 16 ranges | One range first | Peak, 16 ranges | Peak, one range first |
|---|---|---|---|---|---|
| 69,347 commits, 3 rounds | 732 MB | 12.4 to 12.9 s | 1.1 to 1.2 s | 414 to 428 MB | 668 to 703 MB |
| 355 commits, 3 rounds | 732 MB | 7.8 to 8.1 s | 0.60 to 0.76 s | 373 to 409 MB | 371 to 387 MB |
| 69,347 commits, 3 rounds | 256 MB | 22.9 to 23.6 s | 2.3 to 2.5 s | 322 to 342 MB | 434 to 579 MB |
| 69,347 commits, once | 128 MB | 23.9 s | 4.6 s | 336 MB | 368 MB |
| the same, no room to spill, once | 256 MB | 23.2 s | 24.6 s, the try failed after 0.84 s | 343 MB | 453 MB |
| the same, no room to spill, once | 128 MB | 24.7 s | 24.3 s, the try failed after 0.06 s | 331 MB | 363 MB |

The rows and their order were the same in every pair. One range takes more memory, about 270 MB for the largest repository at
732 MB: the engine stays within its `memory_limit`, which 16 ranges did not fill. In these runs it failed only when it could not spill
either (`lake.limits.spill_max` of 1 MB); a spill let it pass at 128 MB. The runs with 16 ranges use the listing of main 08655558a, unchanged.

Not known: the rest of the 18 s. The next log of a working gateway at debug level says it.

**Tests** in `src/parse/candidates_test.go`: `TestCandidatesOneRangeFirst` (300,000 files: the same candidates in the same order from one range,
from the ranges and after a try that ran out of memory; the whole lake is not tried first; the stage engine answers after the failure, the
engine of the queries during it) and `TestOneRangeFirstFailure` (nothing of a failed try stays; the ranges follow any error but a cancel, and
their own error ends the run).

**Hot path**: the parse after each sync with new commits.

## Addition (2026-12-30): limits for one file of a repository

Diagram: art-fdfd61cd0aae06bbe102 (artifacts/diagrams/limits-for-one-file-of-a-repository.json)

The parser of source files and the readers of lock, project and policy files have limits for what one file may cost. A file over a limit is
listed with the reason, and the next one is read.

Decided:

| Reader | Limit | Over it |
|---|---|---|
| Tree-sitter (every language but Go) | by the size of the file: work, as before; what tree-sitter holds, 80 MB + 128 bytes a byte (`parseHeld`). 130,000 levels | `syntax_error`, with the reason, no rows |
| Go | 100,000 levels, of Go's own parser | `syntax_error` |
| All the work on one source, every language (`parseTimely`) | one clock of 20 s, 5 s for a source of up to 64 KB and none for one of up to 4 KB, from the moment it has its turn to its last row: the parse, the copy of the tree, the walks and the rows (`extractor.tick`). The work itself ends, not only the wait of the others | `syntax_error`, with the reason, no rows, also none of those already made. The status is kept, so the next run does not parse it again |
| The rows of one source | 2,000 and one for every 4 bytes (`mostRows`); the text they keep 1 MB and 4 bytes a byte (`mostText`). For every size of file | the same |
| A row group of a table in work | as before by its rows, and by 24 MB of text that its rows hold (`mostGroupText`); its file ends with it | the group goes to disk, the run goes on |
| The open files of all tables of a run | 48 MB of text together (`mostRunText`) | the files that hold 1 MB or more are ended (`tables.trim`), those in use by another worker aside |
| Lock files, project files, pins, policy, VEX | the size, asked from git before the content is read (`deps.MaxBytes`) | "not read", with both sizes |
| TOML and YAML of a repository | the comparisons of keys, counted before the file is decoded (`deps.ReadTOML`, `deps.ReadYAML`); a key of 1,000 parts; 200,000 keys and lists held at one time and 1,500,000 marks in TOML; YAML 10,000 levels and, for one file, 750,000 marks and 50,000 visits behind references | the error of that file |
| Values in a `Cargo.toml` or an audit list | 1,000 levels | taken for one that ahto cannot read |
| All manifests of one commit, and all its files of pins and policy | 64 MB; 1,000,000 packages | each that is left out is named, by the order of the paths |
| Commits read for callers at one time | a few, for the manifests and for the code scan each, in every mode (`Server.place`). A kept or shared answer takes no place; the warm-up, one at a time already, and a dependency sync take none | after 30 s "try again in a moment" |
| A syntax tree for one caller (`GetSyntax`) | files up to `lake.parse.max_bytes`, as in `ahto parse`; at most 300,000 nodes in an answer (`maxSyntaxNodes`: more never fit into the 4 MiB that the gateway carries, but were read and built first), known from `parse_status` before a stored tree is read. A tree that is parsed for the call is given up as soon as it shows (`Options.MaxNodes`): tree-sitter may hold 96 MB for it (`treeHeld`; of 152,000 real files none with up to 600,000 nodes, named or not, held more than 59 MB, 2026-12-30), its nodes are counted before they are copied, and Go code is refused by its tokens, at more than four for each node. One tree is read or parsed at a time (`Server.place`), and a call that waited looks for a kept tree first | `FailedPrecondition` with the size and the setting, or the number of nodes; `ResourceExhausted` after 30 s without a turn |
| Sources in the parser at the same time | those over 64 KB are together at most 2 MiB with 4 GiB of memory, and a 2,048th of the memory above that (`sourceTurns`), a larger one goes alone, and a Go file counts at least 24 bytes for each level of its nesting (`goLevels`, an estimate made before the parse; of 32,600 files of Kubernetes, Go and ahto three count more for it, 2026-12-31); each file over 4 KB is parsed on a goroutine of its own, so its stack ends a moment after its turn; for the workers of a run and for a caller together, so the number of workers does not raise it. From 8 GiB on nothing waits but a Go file of very deep nesting: a run holds at most `lake.parse.max_bytes` of source anyway. Parsing alone with 2 MiB, four workers, 2026-12-30: Linux 24.5 to 26.6 s, Node.js 12.0 to 13.0 s, the same rows. The estimate of the levels, Kubernetes, 18,413 files, four workers, five rounds in turns, 2026-12-31: 5.04 to 5.42 s, the same rows | it waits |
| Large files that callers read whole (`wholeFile`) | over 1 MB each takes its size of a budget of 128 MB over all repositories, a larger one goes alone, and one over 1 GB (`mostWhole`, since 2027-01) is refused before it waits: one budget for `GetFile` and `read_blob`, one for `/raw`, where the client sets the pace and has 30 s and a second for every 256 KB. A file over 1 MB is held once, not twice (`Stream.Blob`) | `RESOURCE_EXHAUSTED`, "try again": `GetFile` and `read_blob` after 30 s, `/raw` at once. Over 1 GB: `FailedPrecondition` with the size (400 in `/raw`); the entry, its size and its history are answered as before (Diagram: art-f69801dee88ce2187ed0, artifacts/diagrams/file-over-a-gigabyte.json) |
| Package counts beside a file's text (`GetFile`) | files up to the limit of their kind (`deps.MaxBytes`); in one of the places for manifests, kept by the blob and by the project files beside it | the text comes at once, without the counts; so too when a project file beside it is over its own limit |
| The code index of a head (`buildCodeIndex`) | one file an eighth of the index's limit, at least 16 MB, never more than the limit: 96 MB with the default `search_memory`. The largest text at the head of linux has 23 MB, of node 12 MB. Of a larger one only the first 8,000 bytes are read (`git.Stream.Head`) | a binary file is left out, as before; a text makes the searches of that commit use `git grep` |
| A line that a code search keeps | 8 KB around the first word (`git.LineText`); an answer shows 400 characters. The characters before a match are counted on from the match before it. The copies that searches make of indexed files over 1 MB share 128 MB | cut, as an answer cuts a line already |
| Searches of code that no index answers (`Server.greps`) | two run `git grep` at a time, each through its repositories one after the other: at most 10 s for all, and with a `timeout` no more than eight at once would take. One that waits holds no state and takes the index when that is there first. A search of an indexed head and the warm-up take no place | the repositories left are named in `partial_repos`. With no place after 30 s (after its `timeout` for a caller that gave one) the code is partial and the other kinds are whole; a search of code alone, with no `timeout`, gets `RESOURCE_EXHAUSTED`: "try again" |
| Versions of files read through the history (`introduced_by`, `GetBlame`) | two calls of each at a time (`Server.pasts`, `Server.blames`), so a blame never waits behind a search through a long history. Matches of a pattern are counted without a list of them. A blame may hold 16 MB, a hunk with its path, so at most 131,072 hunks: more than an answer carries | `RESOURCE_EXHAUSTED`: "try again" after 30 s; for the blame its size |
| `.mailmap`; the settings git reads out of a `.gitmodules` | 4 MB; 16 MB | maps nothing; no submodule rows. The crawl goes on, as with one that git cannot read |
| A commit, tree or tag in a crawl | 128 MB (`largestObject`) | the crawl of that repository ends with the object and its size |
| A stream collected into one answer (MCP, JSON-RPC, GraphQL), and all answers of one request | 32 MB, and `protocol.streams.max_items` as before (`maxCollected`). The calls of a JSON-RPC batch share the 32 MB; the fields of a GraphQL request share 8 MB (`maxGraphQL`), for they are held as Go values | `truncated`, reason `max_bytes`; a call that begins after the size is used up: `RESOURCE_EXHAUSTED` |
| The answer of a GraphQL request | 50 calls (`MaxBatch`), and 16 MB written: 64 bytes a field and its text, an object more under a long query (`maxWritten`, `src/protocol/graphsize.go`). One value can be asked for under many names, and the types of the schema lead to each other; the usual query for the schema takes 3 MB | `RESOURCE_EXHAUSTED`: the call after the 50th, the whole request over the size |
| The name of a Rust test that a macro in another file writes (`macroFilled`) | a template of 256 bytes, and an argument is put in as it is, never filled itself | the name is empty, so the whole file counts, as for a name that cannot be read |
| The text of a GraphQL query | 64 KB (`maxQuery`); its variables count to the body | `INVALID_ARGUMENT` |
| Text of an error in such a file | 400 bytes, 2,000 for the faults of a VEX file | cut at a character, the name in front stays |

- One clock and one count, not a limit for each walk: the rules of every language ask the same clock, and `Parse` gives the source up in one place. The longest time between two looks was 0.03 s for the worst sources of 4 MB we made;
  Go's own parser, which nothing can stop, took 0.12 s at most (2026-12-31).
- Of 171,487 real files in 13 languages the slowest took 0.6 s, and the nearest ones had 49 % of the rows (`test/cmplxdivide1.go` of Go) and 33 %
  of the text (`sqlite3.h`). All of them give the same rows as before, in the same time.
- What is the same for many names of one declaration (the hash of a Go value, `static` in C, the modifiers in Java and PHP) is worked out once.
- A text that many rows share (the type of a field, the globs of a scope, the name an import shows) counts for each of them, for each is read and
  hashed again. The name of a macro's test ends at 4,096 bytes while it is built, and the text of a syntax error is cut at 400.
- A caller waits for its place 30 s at most, and then for the turn of its source as long again, both only while its own request lives
  (`parse.ErrBusy`). A tree that was refused is
  remembered with the answers, so the next caller is told so without another parse.
- The Linux release has mimalloc, which keeps the pages of a freed tree for the thread that made it: 920 MB of a JavaScript file of 4 MB were
  still held while ahto made its own copy. `giveBack` returns them right after the tree is closed, in under 10 ms, when tree-sitter held 32 MB
  or more; also for a tree that was given up. The line "parse: workers" in the log says whether the build has it (`gives_trees_back`).
- A row group stays in memory until it is full, with every different text more than once, so it ends by its text as well. The row groups of linux, node, go, ahto, kubernetes and elasticsearch have
  18.4 MB of text at most, so none of them ends earlier.
- The first and the last text of each finished group stay in memory until the file is closed, so they count too, and a group that its text ended
  ends the file.
- parquet-go writes the smallest and the largest value of a column in full and not compressed: twice each into every page header and once each into
  the footer for each row group. Smaller groups would make a large text take more room on the disk, not less, so no page header has them
  (`parquet.Create`), and the footer has none for a column that can hold a large text (`textColumns`). DuckDB prunes by the footer alone, and the
  files are in the order of the blobs, so the bounds of a name skipped next to nothing: on kubernetes in 34 files of symbols and 161 of calls,
  `explain_symbol` takes 68 ms before and after, a query by name 17 ms. The lakes of kubernetes and elasticsearch have the same size, 84 and 296 MB.
- After each source a worker adds up what all open files hold. There is no counter to give back, so a run that fails leaves nothing behind. With
  six workers kubernetes held 31 MB, linux 29, node 24, and kubernetes, node and elasticsearch in one run (87,505 sources) got the same number of
  files with the limit of 48 MB as without it. Elasticsearch alone, which held 52, gets 36 files instead of 22, in the same time.
- One function reads a blob up to a size for the gateway and for the command line: `(*git.Stream).Blob`. It asks for the size first.
- 130,000 levels (one of 18 forms we made, nested macro calls of Rust, reaches the limit of memory at about 110,000): the deepest file in the history of linux, node, go and ahto has 43,570, one of node's with as many errors; the deepest at
  the heads of six repositories 10,415.
- What tree-sitter holds is counted in the functions it takes its memory from, with the size the C library gives for a block, anew for
  each parse and on its own thread. It is looked at with the work, at every 100 steps. Of 168,000 real files in 18 languages (six large
  repositories, 18 smaller ones for the languages those lack, and 974 files of minified and generated JavaScript) the nearest held 80 MB
  for 719 kB, and the most was 149 MB for 2.8 MB. Of Circom, FunC and Tact we found under 50 files over 20 kB; none is near the limit.
- That limit was 256 bytes a byte first and is 128 since 2026-12-31: 592 MB for a file of 4 MB instead of 1,104, so that a machine with
  4 GB keeps room for the rest of the gateway. 503 real files of 0.4 to 4 MB were parsed with both: minified bundles, compiled
  asm.js, tables of numbers in C and JavaScript, large headers. All have the same rows. The nearest, SQLite compiled to asm.js, held
  325 MB for 2.7 MB, 79 % of the limit (125 bytes a byte); the nearest that a sync reads at all, since it leaves out generated files, 36 %.
  The version of the parser stays: the rows of a file do not change, and a file that was read before keeps them.
- A limit for the number of nodes was tried and left out: real files have up to 1.6 nodes for a byte, too near to 2, the most we made.
- tree-sitter's tree is closed before the Go nodes are made, so the two are not held together.
- Both limits follow the size of the file: who raises `lake.parse.max_bytes` above 4 MB also raises the memory one file may take.
- Once over a limit, a parse stays over it, also when the parser gives memory back while it ends: a file is read whole or not at all.
- Five files made for the test hold 5 to 8 % more on a Mac than on Linux. So a file near this limit may have rows on one system and none on another, unlike
  one near the limit of work. The nearest real file is at 79 % of it.
- The parse of ordinary files takes 1 to 2 % longer with the count on Linux and 3 to 5 % on a Mac (six languages, in turns, 2026-12-30).
- The size limits: the largest seen in 20 public repositories are a `uv.lock` of 3.5 MB, a `pnpm-lock.yaml` of 1.7 MB and, for all
  manifests of one commit, 17.9 MB in 454 files (vercel/examples).
- The count for TOML follows what go-toml 2.4.3 goes over: the keys it holds at each new key, all of them several times when the next element
  of an array table starts, and the name of every array table so far. A test fails when the version of a reader changes, so that the count is
  looked at again. The largest real file, a `uv.lock` of 3.5 MB (apache/airflow), takes 1.5 % of the steps and 1 % of what may be held.
- The YAML reader does its work for a node again at each reference to it, and keeps an error for each value of a wrong kind until the end. So a
  visit behind a reference costs more in the count, and an error names the first five values. On 2026-12-30 a policy file of 1 MB with
  520,000 wrong values took 771 MB and takes 300 MB; one with 450,000 of them and two references took 976 MB and is refused at 115 MB. The 48
  files of these kinds in six large public repositories have no reference.
- A merge (`<<`) makes all the keys inside it again, also those of the merges inside it, so a node costs more for each merge around it.
  20,000 keys took 22 ms through one merge and 1.58 s through 400, and are refused in 10 ms from about 100 on.
- The YAML reader makes the nodes of a whole document before `checkYAML` sees the first, and the TOML parser those of a whole expression
  before `checkTOML` does. So the marks that begin or end a value are counted before either starts. YAML: `,` `:` `?` `[` `{`, a dash
  before a blank and the end of a line; a mark makes at most two nodes, and 750,000 marks are the limit. TOML: `,` `=` `[` `{` `.` and
  the end of a line; three nodes for two marks at most, and 1,500,000 are the limit. The densest real lock files we looked at would have
  282,000 marks in YAML at 4 MB and 979,000 in TOML at 8 MB.
- A value of `dev` in a `package-lock.json` is kept as true or not, whatever it holds, and a file that has to be read a second time (a key
  twice) starts from nothing. A package without a name or a version in a `composer.lock` is dropped where it is read.
- The highest memory of a process that reads one file of the densest forms we know, on a Mac, 2026-12-30: YAML 378 MB, TOML
  442 to 546 over several runs, `package-lock.json` 438, `composer.lock` 448, the other lock files at most 380. It differs from run to
  run, by when the memory is freed.
  16 real lock files give the same packages as before. We found no real `package-lock.json` of version 1; made ones cover it.
- A mapping in YAML with the same key twice is refused at the first one. The YAML reader refuses such a file too.

Measured: the old and the new parser gave the same rows for every source file at the head of linux, rust, node, go, php-src and ahto,
169,843 files, and none is over a limit. Reading a `Cargo.lock` of 700 KB takes 4.75 ms instead of 3.39 ms.

**Tests**: `TestParseTimeOfTheWalks`, `TestParseWait`, `TestParseMade`, `TestParseMadeNames`, `TestTablesTrim`, `TestRunGivenUp`, `TestParseHeld`, `TestParseNestedDeep`, `TestParseStoppedAnywhere`, `TestParseTime` in `src/parse`; `TestKeyLimits`, `TestTOMLCountGrows`, `TestCountedReaders`, `TestMaxBytes`, `TestParseDeepTables`,
`TestLongNames`, `TestReferences`, `TestMerges`, `TestManyMarks`, `TestManyTOMLMarks`, `TestDevMarks`, `TestComposerEmptyPackages`, `TestWrongValues`, `TestPlainYAML` in `src/deps`; `TestTableWriterText` in `src/lake`; `TestStreamBlob` in `src/git`; `TestParsePolicyManyKeys`, `TestPolicyWrongUpdates`, `TestFilesTogether` in `src/depwatch`; `TestLargeManifests`, `TestManifestsTogether`,
`TestPlaces` in `src/source`.

**Hot path**: the parse of each file, and the reading of the manifests after a new commit.

## Addition (2026-12-30): a finished sync job can be read

Diagram: art-37d908306a6c54fda8c8 (artifacts/diagrams/finished-sync-job-can-be-read.json)

**Found** while 0.2.20 was tested, and older than it: a job of `source_add_repository` could say done up to a second before its repository
was in `source_list_repositories`, because the gateway looks for a new state of the lake once a second. A client that waits for the job and
then reads met an empty list. Before the first repository the list was refused with "no lake here yet", which a client takes for a gateway
that does not work. Both fall into the first minute of a new person.

**Decided**

- The gateway takes the new state in before the job reads as done, not when somebody asks for the job. `syncer.Options.Published` is called
  where the schedule is saved for the same reason. So `GetSyncJob`, `ListSyncJobs`, `WatchSyncJobs` and `SyncRepository` with `wait_seconds`
  need nothing of their own, and the refresh that only the last one had is gone. A poll costs what it did.
- No lake is an empty list of repositories. A lake that is there and cannot be read stays an error, and so does every call that needs a
  commit.

**Measured** on a Mac with one folder of one commit, the job asked every 200 ms, 10 starts or folders each:

| Not in the list when the job said done | before | after |
|---|---|---|
| the first folder | 3 of 10, for 0.21 to 0.62 s | 0 of 10 |
| the next folders | 8 of 10, for 0.28 to 0.60 s | 0 of 10 |

The job said done after 0.83 s in both.

**Tests** in `src/source/sync_test.go`: `TestDoneJobIsReadable` (the list without a lake, then the first folder and two more at the moment
their jobs are done) and `TestUnreadableLakeIsNoEmptyList`.

**Hot path**: none. A job opens the new state once, which the next look at the lake did before.

## Addition (2027-01-01): a partial search says so to the reader

Diagram: art-c3745b234a366a4e344d (artifacts/diagrams/a-partial-search-says-so.json)

### Asked

A reader of a search must not take a search that stopped early for one that found nothing.

### Found

`partial` and `partial_repos` of a search group (`src/source/search.go:263-273`) were dropped by the page's search field
(`ui/app/src/views/search.tsx:441`, "Nothing in the lake matches", with a code search limited to 150 ms,
`ui/app/src/source.ts:469`) and by `ahto search` as text (`cli/sourceread.go:250`). Study 0158.

### Decided

Both readers name the repositories, the first three and a count. The page says nothing matches only for a whole answer.
The command writes its line on the error output for every format but `json`. No change to the server or the API.

### Built

`partialNote` in `ui/app/src/search.ts`, shown by `ui/app/src/views/search.tsx`; `partialNote` in `cli/sourceread.go`.

### Tests

`TestSearchTextSaysPartial`, `ui/app/test/search-partial.test.ts`.
