---
kind: rfc
number: 9
title: Security service and function catalogue
status: accepted
date: 2026-11-25
public: false
summary: "A SecurityService that syncs public advisory feeds (OSV, CISA KEV, EPSS) into the lake as Parquet and matches them against the commits, dependencies and code of every repository, plus a searchable catalogue of built-in functions for observability and security."
---

## Problem

Asked (owner, 2026-11-25): "I want to show much more functions on the site, and want to have
proper search ... our security is really really weak. We are not checking online sources
building proper solution to automatically understand when there's a source code issue that
needs to be fixed ... figure out issues in kernel or go or rust or whatever ... go very deep
and do like major enterprises require. And pay attention to the vast speed so ensure that all
of our protocol/transports are created accordingly".

ahto-ui asked the same day for the plan behind the Security posture lens (Upkeep, Folders,
Dependencies, Known vulnerabilities), whose vulnerability panel says "designed, not built".

What existed on 2026-11-25:

- `FunctionService` (src/function, RFC 0008 era): WebAssembly functions uploaded by a person,
  `List` with no filter, `Call` with args, runs and a run stream. No built-in functions, no
  search, no categories.
- `SourceService.GetUpkeep`, `ListFolders`, `ListAuthors`, `FindFiles`, `GetFileSummary`: the
  upkeep half of the lens.
- Nothing read an advisory feed. The lake holds commits, trees, blobs, the parse tables
  (symbols, imports, calls, comments) and a partial `blob_contents`.
- The query engine is locked after it opens (`LockDown` in src/query/browse.go:
  `allowed_directories` is the lake folder, `enable_external_access = false`,
  `lock_configuration = true`). Any new table must live under the lake folder and its view
  must be made when the engine opens.

## Sources checked (2026-11-25)

| Source | What | Size (bulk) |
| --- | --- | --- |
| OSV `osv-vulnerabilities.storage.googleapis.com/<ecosystem>/all.zip` | advisories per ecosystem, OSV schema 1.x | Go 13.1 MB, crates.io 4.0 MB, PyPI 38 MB, Maven 10.6 MB, npm 222 MB, Linux 60 MB, GIT 224 MB, Debian 85 MB |
| OSV `Linux` ecosystem | the kernel CNA's CVEs with `GIT` ranges on the kernel tree (introduced and fixed commit ids) | in the 60 MB above |
| CISA KEV `known_exploited_vulnerabilities.json` | CVEs exploited in the wild | about 1.5 MB, last modified 2026-11-24 |
| FIRST EPSS `epss.empiricalsecurity.com/epss_scores-current.csv.gz` | the chance a CVE is exploited in the next 30 days | about 2 MB |

OSV is the one feed that names both package versions (SEMVER and ECOSYSTEM ranges) and
commits (GIT ranges), which is what "issues in kernel or go or rust" needs: a commit range
can be checked against the lake's own history with no version guessing.

## Proposal

### A. Advisory store (`src/advisory`, built 2026-11-25)

- `ahto security sync [feed...]` and `SyncAdvisories` (a server stream, refused in public
  mode) download the feeds, parse them as a stream and write seven lake tables in ONE lake
  run: `advisories`, `advisory_versions`, `advisory_events` (range events, GIT commits
  included), `advisory_refs` (with the commit a FIX or PATCH link names), `kev`, `epss` and
  `advisory_sources` (feed, URL, status, records, bytes, took, error). The run's manifest
  change replaces exactly these tables (`lake.AdvisoryTables`), so a reader sees the old set
  or the new one, never half, and the source server's syncer copies them like a crawl.
- Each feed keeps its last download, so `--offline` (and a feed that fails) reuses it; one
  failing feed is reported in `advisory_sources` and does not stop the others.
- The query engine has a typed empty view for each table before the first sync. After a sync
  the source server refreshes its engine in place: the next call sees the new tables with no
  restart.
- Nothing calls the network while a page loads: every answer is a DuckDB query over Parquet.
- Feeds: OSV per ecosystem (Go, crates.io, PyPI, npm, Maven, Linux by default; `all` adds the
  rest, GIT included), CISA KEV, FIRST EPSS. `ahto security sync --help` lists them.
- A feed may name a mirror, asked when its own URL fails. KEV has one: CISA publishes the same
  catalog in its GitHub repository `cisagov/kev-data`. Found 2026-11-25: cisa.gov answers 403
  to the hosted server's address while the Mac gets 200, and the GitHub copy answers 200 from
  both. The source row names the URL that answered, and the next sync asks that URL with its
  ETag.
- On a server, run the CLI sync as the service's user (`runuser -u ahto -- ahto security
  sync`). A sync run as root on 2026-11-25 left the new manifest unreadable to the service,
  which kept serving the run before it until the files were given back.

Measured on the development Mac, 2026-11-25, default feeds over the network: 314,438
advisories (257 duplicates across feeds) in 1 min 42 s, of which npm is 233k records, 222 MB
and 72 s; EPSS adds 411,908 scores. Over REST on the local gateway, a filtered search answers
in 27 to 50 ms, an unfiltered first page with facets over all 314k in 103 ms, and a kernel
advisory's detail in 205 ms.

Limits of step A, said to ahto-ui with the plan:

- The Go feed carries almost no severity; those advisories are `unknown` unless an alias
  brings a score.
- CVSS v4 vectors are kept but not scored; the score comes from a v3 vector when one exists.
- npm and PyPI ranges will be matched as semver in step B, which is close but not their own
  version rules.

### B. Matching

- `vulnerable_commit`: an advisory with a `GIT` range applies to a repository when one of its
  event commits is in that repository's `repo_commits`. For the chosen commit, ahto takes the
  set of commits it reaches (`git rev-list`, cached per repository and commit) and reports the
  advisory as affecting it when an introducing commit (or "0") is reachable and no fixing
  commit is. This works for the kernel with no version parsing.
- `vulnerable_dependency`: manifests at the chosen commit (go.mod, Cargo.lock,
  package-lock.json, requirements.txt, poetry.lock) are parsed into dependencies and compared
  against SEMVER and ECOSYSTEM ranges of the matching ecosystem.
- Every finding carries severity (CVSS when given), KEV and EPSS, and the fixed version or
  commit.
- Code signals: `secret` (rules over `blob_contents`, the value always masked), `dangerous_call`
  (from `calls`), `sensitive_file` (paths and modes from `tree_files`).

### C. SecurityService (`proto/ahto/security/v1`)

`GetSources`, `SyncAdvisories` (stream, refused in public mode), `SearchAdvisories`,
`GetAdvisory`, `ListDependencies`, `ListFindings`, `StreamFindings`, `GetPosture`. Answers for
a fixed commit and a fixed advisory generation are cached as immutable, like SourceService.

Built in step A (2026-11-25), served by the source server on its lake and engine
(`src/source/security.go`) and on every surface of the gateway:

| rpc | REST | notes |
| --- | --- | --- |
| `GetSources` | `GET /v1/security/sources` | feeds of the last sync, the manifest seq, the known feed names |
| `SyncAdvisories` | `POST /v1/security/sync` (SSE) | one message per feed step, then `done` with the report |
| `SearchAdvisories` | `GET /v1/security/advisories` | `query`, `ecosystem`, `package`, `severity_min`, `kev_only`, `epss_min`, `include_withdrawn`, `order`; `page_size` 1 to 200 (default 50) and an opaque `page_token`; facets by ecosystem and by severity (every severity key, zero counts included); total and KEV count |
| `GetAdvisory` | `GET /v1/security/advisories/{id}` | by id or alias: ranges, references with their commit, the KEV entry, and the commits of the lake it names |

Errors: an unknown feed, a bad page size or page token is 400; a missing advisory is 404; a
sync in public mode is 403. A sync waits its turn behind a running crawl for the write slot, then
for the lake lock up to the syncer's `LockWait`.

The CLI has `ahto security sync|search|show|sources` over the same query code, with
`-o text|json|jsonl|csv`.

Proof: `src/source/security_test.go` (`TestSecurityRoutes`: a sync over the REST stream from
two fixture feeds, then search, facets, paging, detail by alias, the refusals) and
`cli/security_test.go` (`TestSecurityCommand`), plus `src/advisory` and `src/lake` tests.

Built in step B (2026-11-25), deployed to the demo server the same day:

| rpc | REST | notes |
| --- | --- | --- |
| `ListDependencies` | `GET /v1/security/dependencies` | `repo`, `commit`, `ecosystem`, `query`, `direct_only`, `vulnerable_only`; each dependency with its manifest paths, finding count, worst severity and KEV |
| `ListFindings` | `GET /v1/security/findings` | `vulnerable_dependency` findings: the advisory (CVSS, EPSS, percentile, published, KEV, CWEs), the package and version, `fixed_version` or `fixed_commit`, the rule versions were compared by (`semver`, `pep440` or `generic`); filters `severity_min`, `kev_only`, `fixable_only`, `direct_only`, `ecosystem`, `query`; facets by severity (six fixed keys) and ecosystem |
| `GetPosture` | `GET /v1/security/posture` | a grade (F: any KEV, E: a critical, D: a high, C: a medium, B: any other finding, A: none) with its reason, findings by severity, KEV, fixable, oldest open published, dependencies total, direct and by ecosystem, the manifests read and their errors, and `exposure` |

- What was asked (ahto-ui, 2026-11-25 10:15Z and 10:37Z): a safety level at a glance and the
  counts the Security page charts read, all computed on the server.
- How it works: `src/deps` parses go.mod, go.sum, Cargo.lock, package-lock.json,
  requirements.txt and poetry.lock from the lake's blobs at the commit;
  `src/query/vulnerable.go` compares each dependency against the advisories of its ecosystem
  (SEMVER and ECOSYSTEM ranges, then the explicit version list); `src/query/analysis.go`
  keeps one analysis per repository and commit, so posture, findings and dependencies share it.
- `exposure` answers "what exists for packages you use": per ecosystem the manifests use, the
  number of packages, the advisories that name any of them at any version, those by severity,
  and KEV. It is not a finding; it is the context for one.
- `SearchAdvisories` gained four facets over the same filtered set as the page, so charts never
  count a page sample: `published_by_month` and `kev_by_month` (the last 36 months up to the
  current UTC month, oldest first, every month present with zero when empty; KEV by the
  catalogue's `date_added`), `epss_buckets` (always the four buckets 0-0.01, 0.01-0.1, 0.1-0.5,
  0.5-1, advisories without an EPSS not counted) and `cwes` (top 10, most first).
- CLI: `ahto security posture|deps|findings` over the same code, with the same output formats;
  the MCP surface lists `security_get_posture`, `security_list_dependencies` and
  `security_list_findings`.
- Measured on the demo server (2026-11-25): golang/go posture in 0.25 s (GRADE_B, 10
  findings, x/mod 0.14.0 with a fix in 0.40.0); rust-lang/rust GRADE_E with 75 findings over
  2045 dependencies (484 direct); the Go advisory facets over 9892 advisories.
- Known gap: Go advisories without a CVSS vector (most GO- ids) have severity `unknown`; the
  grade counts them under B.
- Proof: `TestSecurityRoutes` gained the facet checks (36 months, the month of a fixture
  advisory, the KEV month, the four EPSS buckets, the CWE from `database_specific.cwe_ids`);
  `cli/security_test.go` covers the three new commands; the full suite passes.

Built in step C (2026-11-25): `vulnerable_commit` findings.

- What was asked (brief, 2026-11-25): use the GIT ranges of OSV advisories to say
  whether the chosen commit of a repository is affected, for the Linux kernel (the stable tree
  or torvalds/linux), Go (golang/go and Go modules) and Rust (rust-lang/rust and crates); match
  a range to a repository by its normalised URL, reuse the commit graph's reach sets, add the
  kind to `ListFindings` and to the `GetPosture` counts, and keep it fast.
- Source of truth for the range rules: the OSV schema, https://ossf.github.io/osv-schema/,
  checked 2026-11-25. For a GIT range, `introduced` "0" means the start of history; a commit
  is affected when it reaches an introduced commit and reaches no `fixed` commit; a
  `last_affected` commit is affected itself and the commits after it are not; `limit` events
  bound the range to the commits a limit commit reaches.
- What the local feeds hold (2026-11-25): `osv:Linux` has about 42 thousand GIT ranges, all on
  `https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git` (written with and without
  a trailing slash); `osv:PyPI` has a few; `osv:Go` and `osv:crates.io` have none. GIT ranges
  for golang/go and rust-lang/rust come only from the opt-in `osv:GIT` feed (224 MB), so the
  Go and Rust repositories get commit findings only after `ahto security sync osv:GIT`.
- How it works (`src/query/commitvuln.go`, `Repo.MatchCommits`):
  - The repository's keys are its own identity key and the identity key of every remote it was
    fetched from (`git.NormalizeURL`), lower cased. Mirrors fold to one key: the stable tree,
    linux-stable, linux-stable-rc, linux-2.6, torvalds/linux on git.kernel.org,
    kernel.googlesource.com and GitHub, and gregkh/linux on GitHub are all "linux";
    `go.googlesource.com/X` is `github.com/golang/X`. A crawl of torvalds/linux from GitHub so
    matches the kernel CNA's ranges on the stable tree, whose commits it holds.
  - SQL picks the distinct GIT range URLs first (a few hundred strings), Go keeps those whose key
    is the repository's, and only their events are read. Then ONE reach set of the chosen
    commit (`Repo.reach`, the bitset already used by owners and upkeep, at most 8 kept per
    repository) decides every range: an event commit counts only when the lake has it and the
    chosen commit reaches it. A fixed commit the lake does not have is not in this history, so
    it fixes nothing here. A `limit` range walks the limit commit's own reach set, which is rare.
  - One finding per advisory, however many of its ranges hold the commit; advisories of one flaw
    fold by alias as dependency findings do (`foldAliases`), with the KEV, EPSS and severity of
    the best of them.
  - A finding carries `kind` `vulnerable_commit`, the advisory (severity, CVSS, EPSS, KEV),
    `introduced_commit` (the reached introducing commit, or "0"), `fixed_commits` (every fixed
    commit of the matched ranges, those the lake has first, so the first is the way out on
    another branch) and `fixed_commit` (the first of them). `rule` is `git`, `direct` is true,
    `ecosystem` is the range's own (Linux, Go, crates.io) or `GIT` for a bare repository range.
    Its id is `vulnerable_commit:<advisory id>`.
- API (Connect, gRPC, REST, MCP from the same proto):
  - `Finding` gained `introduced_commit` (13) and `fixed_commits` (14).
  - `ListFindingsRequest.kinds` (12, repeated; REST `?kinds=vulnerable_commit`), an unknown kind
    is 400; `ListFindingsResponse.kinds` (11) counts each kind before the kind filter, every
    kind present with zero.
  - `GetPostureResponse.by_kind` (16); `fixable` counts a fixed version or a fixed commit.
  - CLI: `ahto security findings --kind vulnerable_commit` (repeat for more; the table shows
    "since <introduced>" and the first fixed commit), and `ahto security posture` prints the
    kinds row. One check (`query.CheckKinds`) serves the CLI and the server.
- Decided:
  - The grade counts both kinds: a critical kernel CVE open at the commit is a critical finding.
  - Events of a range are taken as sets, not in order: a range that is fixed and then
    introduced again in the same events list is read as fixed when the fix is reached. The OSV
    records seen so far use one introduced and one fixed per range; a re-introduction is a new
    range.
  - The commit finding is not tied to a file or package: kernel ranges name commits only.
- Proof: `src/source/findings_test.go` (`TestCommitFindings`): a fixture repository with a
  main line and a tagged stable branch, five GIT advisories served as an OSV feed and synced
  over the REST stream. At the head: exactly one finding (fixed only on stable and by a commit
  the lake does not have; its `fixed_commits` list the stable fix first), the advisory of
  another repository, the one fixed on main and the one introduced only on stable are not
  findings; at the first commit: three findings, `introduced_commit` "0" for the
  `last_affected` range; the kind facet, the 400 for an unknown kind, and posture grade E with
  `by_kind` and `fixable` 1. `src/query/commitvuln_test.go` checks the URL keys (kernel mirrors,
  GitHub scp form, go.googlesource.com, case). The group `./src/source/ ./src/advisory/
  ./src/query/ ./cli/...` passes (source 155 s, query 12 s, cli 32 s).
- Not measured here: the time on the real Linux lake. On the demo server, after
  `runuser -u ahto -- ahto security sync`, time
  `GET /v1/security/findings?repo=<linux repo id>&kinds=vulnerable_commit` twice (the first
  answer loads the commit graph and one reach set; the second is the cached analysis).

Built in step D (2026-11-25): code findings and `StreamFindings`.

- What was asked (brief, 2026-11-25): three new finding kinds read from the files
  of the chosen commit: `secret` (AWS access key ids, GitHub tokens, private key PEM blocks,
  Slack tokens, Google API keys, generic high-entropy assignments; a curated gitleaks-style
  rule list with sources; never the value, only the rule, path, line and a hashed
  fingerprint), `dangerous_call` (per language: Go, C, Rust, Python, JS/TS, each with a CWE and
  a severity) and `sensitive_file` (.env, id_rsa, *.pem and the like). Files come through the
  git and lake readers; binary, vendored and huge files are skipped; bytes are bounded; the scan
  is cached per repository and commit. Plus `StreamFindings`, a server stream with the
  `ListFindings` filters, SSE on REST, on every surface, and matching CLI flags.
- Sources read (2026-11-25):
  - gitleaks' rule set, https://raw.githubusercontent.com/gitleaks/gitleaks/master/config/gitleaks.toml
    (MIT): the token prefixes and lengths of `aws-access-key-id` (AKIA, ASIA and the other
    four-letter prefixes), `github-pat` (ghp_), `github-oauth` (gho_), `github-app-token`
    (ghu_, ghs_), `github-fine-grained-pat` (github_pat_), the Slack bot, user, app and webhook
    forms, `google-api-key` (AIza and 35 characters), the PEM private key header, and the
    entropy idea behind `generic-secret`. Each rule in `src/secscan/secscan.go` names its source.
  - Dangerous calls and their CWEs: gosec (G103 unsafe, G204 exec with a variable, G401, G501 and
    G505 MD5 and SHA-1, G402 InsecureSkipVerify, G404 math/rand), bandit
    (B102 exec, B301 pickle, B307 eval, B506 yaml.load, B602 subprocess with shell=True),
    flawfinder (strcpy, strcat, sprintf, gets, system, popen), eslint-plugin-security
    (eval, new Function, child_process.exec) and React's `react/no-danger`
    (dangerouslySetInnerHTML), plus innerHTML assignment. Rust: `unsafe` blocks and
    `mem::transmute`.
- Rules (`src/secscan`): 12 secret rules (aws-access-key, a key id with its secret key within 5 lines, github-pat, github-oauth,
  github-app-token, github-fine-grained-pat, private-key, slack-bot-token, slack-user-token,
  slack-app-token, slack-webhook-url, google-api-key, generic-secret in two forms) plus
  npmrc-auth-token in `.npmrc` files, 24 dangerous-call rules (go-exec-variable, go-unsafe,
  go-tls-insecure-skip-verify, go-weak-hash-md5, go-weak-hash-sha1, go-math-rand-secret,
  c-strcpy, c-strcat, c-sprintf, c-gets, c-system, c-popen, rust-unsafe-block,
  rust-transmute, py-eval, py-exec, py-pickle-load, py-subprocess-shell, py-yaml-load, js-eval,
  js-new-function, js-child-process-exec, js-inner-html, js-dangerously-set-inner-html) and
  the sensitive-file names (env-file, ssh-private-key, pem-file, pkcs12-file, java-keystore,
  credentials-json, terraform-state, wp-config and the like). A test helper,
  `src/secscan/secscantest`, builds the fake secrets at run time from parts, so no
  secret-shaped string is in the repository, and `Leaks` checks any text for them.
- Decided, and why:
  - A secret is never returned or stored. A finding holds the rule, path, line, CWE (798 for
    secrets) and `fingerprint` ("sha256:" and 16 hex digits of the rule, path and matched
    text), which follows a secret when its line moves without saying what it is. The site is
    public, so the value must not leave the scanner.
  - `dangerous_call` is listed but not graded: it is a call that is often a flaw, not a flaw
    found, and most large C projects call strcpy somewhere. Secrets and sensitive files are
    graded (a critical secret gives E).
  - Vendored files and assets are skipped and counted in `skipped`, with binary blobs, minified
    files and files above 1 MiB. A finding in a test file (`filerole.Test`) is low: a fixture,
    not a leak. Vendor and test come from `src/filerole`, the same rules the lake's `role`
    column uses.
  - Bounds: 1 MiB per file, 200,000 files, 2 GiB in all, and 50,000 listed findings (2026-12-31); `truncated` says a bound stopped the
    scan. At most 50 hits per file.
  - The scan result is cached per repository and commit beside the analysis, and dropped when
    the lake's manifest changes. A stream of a cached scan replays the kept findings.
  - `ListFindings` and `StreamFindings` scan only when a code kind is asked for (no kind
    filter, or one of `secret`, `dangerous_call`, `sensitive_file`), so a kernel
    `vulnerable_commit` list never reads the kernel's files. `GetPosture` always scans, since
    the grade needs the secrets.
  - Code findings are `direct` (they are in the repository's own code). Their id is
    `kind:rule:path:line` (a file finding drops the line), from `query.Finding.Key`, which the
    API and the CLI share.
- API (Connect, gRPC, REST, MCP from the same proto):
  - `Finding` gained `severity` (15, the finding's own, since a code finding has no
    advisory), `path` (16), `line` (17), `rule_id` (18), `cwe` (19), `title` (20) and
    `fingerprint` (21, secrets only).
  - `CodeScan` (`files`, `skipped`, `bytes`, `truncated`); `GetPostureResponse.code` (17).
  - `StreamFindings`, `GET /v1/security/findings/stream` (SSE), takes the `ListFindings`
    filters. It sends the advisory findings first (phase `advisories`), then each code finding
    as the scan finds it (phase `code`), then a last message (phase `done`) with the repo,
    commit, the `CodeScan` and the number `sent`. An unknown kind is 400. MCP tool:
    `security_stream_findings`.
  - CLI: `ahto security findings --kind secret|dangerous_call|sensitive_file` (repeatable)
    and `--stream` (rows as they are found; with `-o json` or `jsonl` one finding per line,
    then a line with the counts in text). The table gained WHERE (path:line) and VERSION/CWE
    columns; `ahto security posture` prints a `code` row (files read, bytes, skipped, and
    whether a bound stopped it), and its JSON has `code`.
- Proof:
  - `src/source/codescan_test.go` (`TestCodeFindings`): a repository with a GitHub token and a
    generic password in a Go file, a `.env`, a private key in `certs/server.pem`, an AWS key in
    a `_test.go` file, a vendored Google key and an `exec.Command(name)`; over REST the eight
    findings with their ids and severities (the test one low, the vendored one absent and
    counted as skipped), the kind facet, the kind filter, a word in the path, posture grade E
    with `code`, the SSE stream sending the same ids and its `done` message, and a stream of
    advisory kinds that scans nothing. Every body is checked with `secscantest.Leaks`.
  - `src/secscan/secscan_test.go`: every rule fires on its fake, the fingerprint never holds
    the value, the per-file cap, and lines that look alike but are not secrets.
  - `cli/security_test.go`: `findings --kind secret`, `--stream` as text and jsonl, posture
    `code.files`, none printing the secret.
  - The group `./src/source/ ./src/advisory/ ./src/query/ ./src/secscan/ ./cli/...` passes
    (source 149 s, cli 31 s); gofmt and vet are clean.
  - The ahto repository itself (186 commits, crawled into a scratch lake, at 9e0c573,
    2026-11-25): `ahto security posture` in 4.3 s: grade B, 27 findings (2 high, 10 medium,
    15 low; 1 secret, 26 dangerous calls), 537 files read (5,678,574 bytes), 4 skipped;
    `findings --stream` in 5.5 s. The one secret is a generic password in
    `src/git/login_test.go`, low as a test file. Worth a look: `go-tls-insecure-skip-verify`
    (high) in `src/protocol/mqtt.go` and `src/protocol/ws.go`. 10 `go-unsafe` hits are in
    generated `*.pb.go` files.
- Known gaps: generated files are not told apart yet (the files query does not read
  `is_generated`, so `*.pb.go` `unsafe` hits show, as low); test helpers outside `_test` files
  (`gittest.go`, `functiontest.go`) are not downgraded; one rule may report a secret twice on
  one line in rare forms; the first `GetPosture` on a large repository reads all its files
  (bounded at 2 GiB), so it is slow once, then cached. Not measured here: the time on the Linux
  lake; on the demo server, time `GET /v1/security/findings?repo=<linux repo id>&kinds=secret`
  twice.

### D. Function catalogue

- A function has a kind: `wasm` (uploaded, as today) or `builtin` (SQL defined in Go, shipped
  with ahto). A built-in function has a category (observability, security, quality,
  dependencies), tags, typed parameters (repo, commit, path, limit) and its output columns.
- `List` takes `query`, `category`, `kind` and `tag` and answers facets, so the site can search.
- `Call` runs a built-in function with bound parameters (never string formatting) and caches
  the answer when a commit is given.

**Asked (owner, 2026-11-25):** "I want to show much more functions on the site, and want to
have proper search ... functions that are really helpful in terms of observability, security
and what not", then "ok we need to get functions now working".

**Found (code read 2026-11-25):** the function service (`src/function`) only ran uploaded wasm
modules; `List` had no search; the site had one example function (`todo_count`). The lake
already holds what useful functions need: file stats per commit, the history, the parse
tables (functions, imports, comments, errors) and the advisory tables of steps A to C.

**Decided:**

- A built-in is a Go value (`function.Builtin`): name, title, description, category, tags,
  typed parameters (string, int with bounds, path, choice) and output columns, and a `Run`
  that answers an Arrow `RecordReader`. The source service owns them
  (`src/source/builtins.go`) because it owns the lake; the function service only lists,
  checks and runs them. Its arguments are checked against the parameters before `Run`
  (unknown name, bad int, out of bounds, not a choice: `InvalidArgument`), and SQL takes them
  as bound values.
- One name space: `Add` refuses a built-in's name, `Remove` refuses a built-in, and two
  built-ins of one name stop the server from starting.
- `List` searches words in the name, title, description and tags, filters by category, kind
  and tag, and answers facets counted over the words before the other filters, so the site
  shows how many each filter would leave.
- `Call` answers at most 10,000 rows (`MaxBuiltinRows`) and says in its logs when it cut. A
  pure built-in called at a full commit id is cached; at a ref it is not, because a ref moves.
  Every row goes through `Stream` instead: the HTTP route `GET /arrow/fn/v1/<name>?repository=
  ...&commit=...&<param>=...` writes an Arrow IPC stream as the batches come, with no cap, and
  records the run with its row count. This is the fast path for the site and the CLI.
- No built-in answers an author's email, and error text has emails masked (the owner: "NONE
  OF THE PRIVATE STUFF SHOULD BE DISPLAYED ON THE SITE").
- `ahto function list [words] --category --kind --tag` and `ahto function call <name>
  [key=value...] --repo --at -o text|csv|json|jsonl` run the same service in the CLI process,
  opened by the same `backends` helper as the gateway (`cli/settings.go`). A built-in goes
  through `Stream`, so csv and jsonl print row by row; `--repo` may be left out when the lake
  has one repository, as for `ahto files`.

**Built (2026-11-25):** 19 built-ins in five categories. Observability: `hot_files`,
`stale_files`, `lone_maintainer`, `largest_files`, `language_breakdown`, `role_breakdown`,
`directory_churn`. History: `activity`. Security: `binary_files`, `security_fix_commits`,
`known_exploited_fixes`. Quality: `todo_comments`, `parse_errors`, `exported_api`,
`largest_functions`, `duplicate_functions`. Dependencies: `top_imports`, `import_users`,
`submodules`. Proto: `Function` gains kind, category, tags, params and columns; `ListRequest`
gains query, category, kind and tag; `ListResponse` gains facets.

**Bugs found while building (2026-11-25):**

- Arrow strings are views into the record's buffer. The column conversion
  (`src/function/columns.go`) kept them after the record was released, and the CLI's text and
  json output kept rows until the end the same way: the values came out as garbage or NUL
  bytes. Fixed with `strings.Clone` and `bytes.Clone`. The test built-in `words` uses an
  allocator that overwrites freed buffers, so the bug fails the test instead of passing by
  luck; removing the clone in `columns.go` makes `TestBuiltinCall` fail with `"\xee\xee..."`,
  and the first run of `TestFunctionCommand` caught the json case.
- `parse_errors` treated an empty error blob as an error; it now needs a non-empty message.

**Proof (2026-11-25):** `src/function/builtin_test.go` (list filters and facets; call checks,
cache and cut; name guards; the Arrow route streams `MaxBuiltinRows + 3` rows intact and
records one run) and `cli/function_test.go` (list by category and words; `largest_files` as
csv and json on the only repository; clean errors for an unknown function and bad
arguments). On the local lake `ahto function list` shows the 19 built-ins and `todo_count`.

### E. Transports

Every new rpc is on all the gateway's surfaces (Connect, gRPC, REST, MCP). Lists page with
tokens; findings also stream. The CLI gets `ahto security` and `ahto function` commands over
the same rpcs.

### F. Shared runs and warm-up (2026-11-25)

**Asked (owner, 2026-11-25):** the demo's linux security page said "ahto could not grade this
commit: 504"; the owner also found the site slow and wanted live progress for syncs and scans.

**Found (2026-11-25, demo server journal and CLI):**

- The gateway gives every unary call 30 s, since 2027-01-01 all but `RunQuery` (below) (`src/protocol/config.go` `DefaultTimeout`) and maps
  a deadline to HTTP 504 (`src/protocol/problem.go`). The journal showed the posture calls for
  linux ending `deadline_exceeded` at 30000 ms.
- `ahto security posture --repo <linux>` on the server took 21.8 s alone. The security page
  sends three calls at once (posture, findings, dependencies); each ran the same analysis on
  its own, so together they passed 30 s, and a caller that gave up threw its work away.
- Results were kept only in the per-manifest cache, and a new manifest comes every hour (repo
  sync) and every 6 hours (advisories), so the first visitor after each paid the full cost.
- Step D made `GetPosture` always scan the code at the commit, which on linux is the heaviest
  part the first time.

**Decided and built:**

- Shared runs (`src/source/flight.go`): one computation per key; later callers join it and see
  what it found so far, then what it finds next. It runs on the server's context with a
  15-minute bound, not the caller's, so it finishes and is kept even when the visitor leaves.
- A unary caller gives up one second before its deadline with `Unavailable` (HTTP 503):
  "ahto is still reading <repo> at <commit>; the work goes on and is kept, ask again in a
  minute". A client retries or shows that the work is under way; it is not an error page.
- The analysis keeps using the per-manifest cache (it depends on the advisories). The code
  scan depends only on the commit, so it is kept in a server-level cache of 64 entries that
  survives manifest changes.
- Warm-up: under `serve`, every new manifest (and the first one at start) analyses and scans
  each repository's head, one repository at a time, before visitors ask. A newer manifest
  stops the old warm-up. The journal logs `source: security warmed` with the time taken.
- `StreamFindings` follows the shared code scan, so a streaming client sees code findings as
  they are found even when another caller started the scan.

**Live progress:** the streams already exist and are what the UI should use: `WatchSyncJobs`
(each running job's step with done, total and git's own progress line), `WatchSnapshots`,
and `StreamFindings` (SSE at `GET /v1/security/findings/stream`, phases advisories, code,
done). ahto-ui owns wiring them into the pages.

**Proof:** `src/source/flight_test.go` (two callers share one run; a caller with a short
deadline gets `Unavailable`; a follower sees items found before and after it joined; the
result is kept once; a later call starts again), with `-race`; the full suite. Server
measurements are in the status log.

**Not built:** posture timeline as a stream; a progress count inside one analysis (it reports
phases, not percent).

#### A query has its own time (2027-01-01, #2188)

**Found:** `RunQuery` takes a timeout of up to 60 s (`docs/gateway.md`), and the gateway ended the call after 30 s with
`context deadline exceeded`. Seen in `TestQueryWorkerMemoryCap` on a slow machine, then read in the code of 58f07c844.

**Decided:** a service in the program names the unary methods whose calls have a time of their own (`protocol.Local.Times`). The
source service and the light build name `RunQuery` alone, with its 60 s and 5 s for the answer (`selectlimits.CallTimes`). A name
the service does not have, a stream or a time of 0 stops the gateway at its start. The query still ends at the time its caller
asks for, 10 s when they ask for none, and in public mode at `lake.limits.query_time`.

Not chosen: a longer time for the whole service. Its reads of files, trees, blame and history take turns, so a slow caller would
hold a turn twice as long. Nor does the gateway read the timeout out of the request: `RunQuery` already ends by it.

A source service reached by address (`protocol.services`) keeps the timeout of its own setting.

Diagram: art-47b58a0889efeff56306 (artifacts/diagrams/the-time-one-call-may-take-in-the-gateway.json)

### G. Smarter code scan (2026-11-25)

**Asked (owner, 2026-11-25):** the Security page of rust-lang/rust on the demo showed
18,053 findings, grade E: "that we found this many bugs? or are we doing something off?",
then "make this things much smarter".

**Found** (read-only GET of the demo posture, 2026-11-25): 17,952 `dangerous_call`
findings, almost all `rust-unsafe-block` and `rust-transmute`; 26 `secret` findings, all
AWS key ids without a secret key (the key id ships with every use of a key, in CI files and
docs); 75 `vulnerable_dependency` findings, which are real. By severity: 2 critical, 34
high, 1,420 medium, 16,566 low, 31 unknown. Something was off: an `unsafe` block in a
systems language is how the language is written, not a bug, and half of them were in tests.
The scanner also read calls in comments and strings, flagged constant arguments
(`strcpy(b, "hello")`), cut calls at the end of a line, and took `use std::mem::transmute`
for a call.

**Decided, and why:**

- An AWS key id is reported only with its 40-character secret key within 5 lines
  (`aws-access-key`, `pairNear`); the fingerprint covers both. A key id alone grants nothing.
- The generic secret rule drops a name whose last word says it holds something next to a
  secret, not the secret: `_ID`, `Name`, `Path`, `Header`, `Type`, `Url` and the like
  (`notSecretName`). `CACHES_AWS_ACCESS_KEY_ID: <key id>` in a CI file is no finding.
- Audit rules (`go-unsafe`, `rust-unsafe-block`, `rust-transmute`) are counted, not listed:
  they say where to look, not what is wrong. Dangerous calls in tests are counted too: a
  test file (`filerole.Test`, now with `tests.rs` and `tests.py`), a Go `_test.go` file, or
  a Rust test region (`#[cfg(test)]` module, `#[test]` function). Secrets in tests stay
  listed, at low, because a real key in a test is still a leak. (Superseded 2026-12-04: see
  "Findings set aside" below; a secret in a test is now set aside, not graded.)
- Each count says how many are documented (a `// SAFETY:` comment or a `# Safety` doc
  section above, the Rust convention) and how many are in tests.
- Calls are read on masked source (comments and strings blanked, offsets kept, per
  language), across lines (up to 2,000 bytes), and each rule checks its arguments: a
  constant (literal, constant name, format without `%s`) is no finding, as flawfinder and
  gosec rate them. An f-string or a template with `${...}` is not constant. Imports
  (`use ...::transmute`) are not calls.

**Built:**

- `src/secscan/code.go` (new): `mask`, `parseCall`, the constant checks, `statement` for
  assignments, `rustLines` (test regions and SAFETY comments).
- `src/secscan/secscan.go`: `Hit.Audit`, `Hit.Documented`, `Hit.InTest`; the AWS pair rule;
  `notSecretName`; `MaxHitsPerFile` counts listed hits only, so audit hits are counted whole.
- `src/query/codescan.go`: `CodeScan.Counted []CodeCount` (rule, title, CWE, count,
  documented, in tests), largest first; counted hits are not findings.
- `proto/ahto/security/v1/security.proto`: `CodeScan.counted` (field 5) and
  `message CodeCount`; `src/source/posture.go` maps it; `ahto security` prints a `counted`
  row per rule.

**Proof:**

- Tests: `TestDangerousCalls` (comments, strings, constants, f-strings, templates, calls over
  several lines, imports), `TestRustAudit` (documented, test regions, 120 audit hits not
  capped), `TestGoTestFile`, `TestNotSecretName` (with a lone key id in a CI file), the AWS
  pair cases, and `TestCodeFindings` in `src/source` (counted
  `rust-unsafe-block` 2, 1 documented; `go-exec-variable` 1 in tests; the key pair in a test
  file listed at low). `mise run ci` passes.
- Measured on a shallow clone of rust-lang/rust (2026-11-25, 64,681 files, local run of the
  same list and count logic): 23 listed findings, down from 17,978 code findings on the
  demo. The 23: 18 `js-inner-html` in rustdoc's `main.js` (templates with interpolation),
  3 `js-eval` in the rustdoc-js tester, 2 `js-child-process-exec` in the rust-analyzer
  extension. Counted: `rust-unsafe-block` 18,833 (3,517 documented, 8,744 in tests),
  `rust-transmute` 9,715 (153 documented, 6,020 in tests). The demo numbers after deploy are
  in the status log.

**Not built:** a data-flow check (whether outside input reaches the call); the UI for the
counts (ahto-ui owns it, told 2026-11-25).

## Alternatives considered

- Querying OSV's API per package on every page load: a network call per request, rate limits,
  and nothing for GIT ranges at scale. Rejected for the bulk download.
- NVD's JSON feeds directly: OSV already converts them (the GIT ecosystem) and adds the kernel
  CNA's commit ranges. NVD may be added later for CPE matching.
- Writing advisories into DuckDB tables: the engine is opened read only on Parquet and locked;
  Parquet generations keep the lake's model and let a reader keep its generation.

## Trade-offs

- A full OSV sync of the ecosystems listed is about 360 MB of downloads; the default set is
  Go, crates.io, PyPI, Maven, npm, Linux, plus KEV and EPSS. GIT (224 MB) is opt in.
- Version matching for npm and PyPI is approximate where their own version rules differ from
  semver; findings say which rule matched.

## Open questions

- How often the demo syncs (proposed: every 6 hours, on a server timer).
- Whether the demo syncs the opt-in `osv:GIT` feed (224 MB). Step C matches GIT ranges for
  every repository; without that feed only the kernel (and a few PyPI projects) get commit
  findings.

## Decision

Accepted 2026-11-25 by the session building it, under the owner's "just do it" for this
prototype. Built in steps A to D in the order ahto-ui was given.

## Status log

- 2026-11-25: opened; plan sent to ahto-ui.
- 2026-11-25: step A built: lake tables, sync, SecurityService search, detail, sources and
  sync stream, CLI `ahto security`; LIVE on the local gateway for ahto-ui.
- 2026-11-25: step B built and deployed: dependencies, `vulnerable_dependency` findings,
  posture with grade and exposure, and four new advisory facets; ahto-ui told with examples.
  Next: the GetUpkeep fixes and StreamUpkeep ahto-ui asked for, then C and D.
- 2026-11-25: step C built: `vulnerable_commit` findings from OSV GIT ranges, matched by
  repository URL (kernel mirrors folded) against one reach set of the chosen commit; the
  `kinds` filter and facet, `by_kind` in posture, `ahto security findings --kind`.
- 2026-11-25: function catalogue (D) built: 19 built-ins, search with facets, the uncapped
  Arrow route `/arrow/fn/v1/<name>`, and `ahto function list|call`.
- 2026-11-25: step D of the SecurityService built: `secret`, `dangerous_call` and
  `sensitive_file` findings from the files at the commit (no secret value ever returned),
  `StreamFindings` (SSE on REST, MCP `security_stream_findings`), `code` in posture, and
  `ahto security findings --stream`. Not deployed by this session.
- 2026-11-25: F built and deployed (4802b27, demo at 14:01Z): shared runs and warm-up. Warm-up
  took 3.8 s for golang/go, 11.2 s for rust-lang/rust and 45.4 s for torvalds/linux. During
  the linux warm-up three concurrent posture calls got 503 "still reading" at 29 s instead of
  504; after it, the same three calls took 36 to 43 ms on the server, and posture, findings
  and dependencies took 0.41 s, 0.28 s and 0.26 s through `https://demo.ahto.dev/api/v1`
  (an earlier 0.23 s figure was measured on `/v1`, which serves the page, and is wrong). Memory after warm-up 1.4 GB, peak
  1.7 GB, under the 10 GB limit. ahto-ui told to handle the 503 and to use `StreamFindings`
  and `WatchSyncJobs` for live progress.
- 2026-11-25: findings for the UI's Folders panel (ahto-ui, PR #3 chunk 57). Asked: (1) a
  rule on code findings, (2) no `direct` on findings that are not dependencies, (3) a folder
  facet on ListFindings that covers every match, not only the loaded page. Found: (1) code
  findings already carry `rule_id` (field 18, such as `go-exec-variable`). `rule` (12) is
  how versions were compared and stays empty for code, so the UI reads `rule_id`.
  (2) Code and commit findings were built with `direct` true, so that `direct_only` kept
  them. Decided and built: `direct` is now set only for a dependency named by a manifest.
  `direct_only` drops only the dependencies that are not direct; the other kinds stay
  (`FindingFilter.Keep`). (3) `ListFindingsResponse.folders` (field 12) counts findings per
  top folder of their file, with every filter applied and the largest first. A code
  finding uses its path; a dependency uses its first manifest; "." means a file at the root;
  a commit finding is not counted (`topFolder`, `src/source/posture.go`). Proof:
  `TestCodeFindings` in `src/source/codescan_test.go` checks `direct` false, the folders of
  all eight findings and of the `sensitive_file` filter, and `direct_only` keeping the code
  findings; `findings_test.go` checks `direct` false on a commit finding.
- 2026-11-25: section G built: AWS key ids only with their secret key, `_ID` names dropped
  from the generic rule, audit rules and calls in tests counted not listed (`CodeScan.counted`),
  calls read on masked source with constant checks, Rust test regions and SAFETY comments.
  rust-lang/rust: 17,978 code findings on the demo before, 23 listed in the local measurement.
- 2026-11-26: G built and deployed (a3ceb23): the smarter code scan. rust-lang/rust on the
  demo (read-only GET of the posture, commit 42e0b13): 98 findings, down from 18,053: 75
  `vulnerable_dependency`, 23 `dangerous_call`, 0 `secret`. Counted, not listed:
  `rust-unsafe-block` 18,833 (3,517 documented, 8,744 in tests) and `rust-transmute` 9,715
  (153 documented, 6,020 in tests). The grade stays E: it comes from the dependency
  advisories, 2 of them critical, which are real. Same commit: answers kept across manifests
  (study 0015).
- 2026-11-26: built-in Calls on a public gateway; see the section below.
- 2026-12-01: `commit_heatmap` and `repo_summary` built-ins, `exclude` on `FindFiles`; see
  the section below.

## Addition: built-in Calls on a public gateway (2026-11-26)

Asked (ahto-ui, 2026-11-26): a public gateway should run `FunctionService.Call` for a
function of kind `builtin` and keep refusing `wasm` and any other kind.

Found: public mode itself never refused Call. The demo refused it through
`protocol.rpcs.deny` (`function.Call` in `scripts/demo-server.sh`), which drops the rpc
from every surface for every function, so `denied_rpcs` listed it. The deny list matches
rpc names only and cannot look at the function a request names. The Arrow route
`/arrow/fn/v1/<name>` (`Server.Stream`) is not an rpc and already ran built-ins on the demo.

Decided and built:
- `function.Server.SetPublic`, set from `public` beside `source.Server.SetPublic`
  (`cli/settings.go`). In public mode `Call` runs a built-in as before and refuses every
  other kind with `PERMISSION_DENIED` (HTTP 403, the shape of the public-mode refusal of
  `SyncAdvisories`), before the module is touched. A built-in runs only the server's own
  queries and answers no email; a wasm module runs code someone added.
- `function.Call` leaves the demo's deny list, so `denied_rpcs` no longer lists it and
  stays truthful. No new field: a client reads `GetInfo.public` and `FunctionInfo.kind`
  and offers Call on a public gateway for `kind == "builtin"` only. An operator who keeps
  `function.Call` in the deny list still refuses every kind, and `denied_rpcs` says so. The
  proto comments on `public` and on `Call` say this.
- Not changed: `ahto function call` runs in its own process outside public mode.

Proof: `TestPublicCall` (`src/function/builtin_test.go`) adds the `todo_count` wasm example
next to a built-in, turns public mode on and checks that the built-in answers its rows and
the wasm Call is `PERMISSION_DENIED`, then that the wasm Call runs with public mode off. It
failed before the change (the wasm Call answered).

Deploy: the demo's config file still holds `function.Call` until
`scripts/demo-server.sh` runs again or the line is removed there, and the new binary is in.

## The `releases` built-in (2026-11-30)

Asked (ahto.dev, 2026-11-30): the site's release panel asks the demo for the newest release
of ahto with 9 lines of SQL over `repositories`, `crawl_runs`, `refs` and `commits`, and
shows that SQL as its "how we know". A function would be one call that any client can
make and the page can show.

Found: no built-in answers tags or releases. The tag SQL in the lake is `tagRootsQuery`
(`src/query/derive.go`), which reads every tag of the last snapshot for its root tree, and
`Repo.Ref` (`src/query/browse.go`), which resolves one name. Neither sorts versions.

Decided and built:
- `releases` (History) answers the tags of the repository's last snapshot named `prefix`
  (default `v`) then `MAJOR.MINOR.PATCH`, newest version first. Versions are compared as
  numbers, so `v0.10.0` is newer than `v0.9.9`. Pre-release tags (`v1.0.0-rc.1`) and
  shorter versions (`v1.0`) are left out. Its columns are `release`, `commit` (peeled for an
  annotated tag) and `committer_ts` (Unix seconds, as the other built-ins give times).
  `limit` defaults to 20. `prefix=go` reads Go's `go1.21.0` tags, and an empty prefix reads
  bare `1.2.3` tags.
- It is not `Pure`: a new tag on the same head changes the answer, and the cache keys on
  the commit. It reads the last snapshot whatever commit the call names, as
  `security_fix_commits` reads the whole repository.
- The newest release is `ahto function call releases limit=1`, or `FunctionService.Call`
  with `{"name": "releases", "repository": "<id>", "args": {"limit": "1"}}`. A public
  gateway runs it, as every built-in.

Proof: `TestReleases` (`src/source/releases_test.go`) tags a repository with `v0.9.9`,
an annotated `v0.10.0`, `v1.0`, `v0.10.0-rc.1`, `go1.2.3` and `1.0.0`, and checks the
answer against `git rev-parse` and `git log --format=%ct`: `v0.10.0` then `v0.9.9`, the
annotated tag peeled, `limit=1`, `prefix=go` and an empty prefix.

## Built-ins for the SQL agents write by hand (2026-12-01)

Asked (2026-12-01): agents keep answering three kinds of question with hand-written
`source_run_query` SQL, and get it wrong often enough that a built-in or a parameter should
answer them instead.

Found (agent calls to `source_run_query` from 2026-11-25 to 2026-12-01, counted
2026-12-01: 47 calls, 9 of them failed):
- Commits by day of the week and hour on the author's clock: 2 calls, both hit the
  arithmetic. `commits.author_tz` is a 16-bit integer of minutes, so `author_tz * 60`
  overflows past 9 hours, and one query left `author_ts` without a `::BIGINT` cast.
- One line per repository (commits, authors, first and last commit time, the newest
  subject), written as a CTE with `row_number()`: 4 calls.
- The files of a commit's tree whose path matches a pattern, minus an exclude pattern:
  3 calls, one failed on `commits.oid` (the column is `commit_oid`).

What already existed (read on 2026-12-01):
- `FindFiles` (rpc, `/arrow/source/v1/files`, the MCP tool `source_find_files`) already
  lists the files of any commit by a case-insensitive path substring, with a limit. It had
  no exclude. The third family needs no built-in.
- `activity` with `bucket=week` already answers commits per week; left as it is.
- `ListRepositories` already reads, per repository, the head's first-parent commit and
  author counts and the first and last author time (`repoStats`, cached per snapshot and
  month). That is the per-repository SQL above; `repo_summary` reuses it rather than
  adding a second query.
- Visibility: `ListRepositories` answers every repository not removed (`st.live`), with
  no per-caller filter; public mode only hides emails. The source built-ins are each bound
  to one repository.

Decided and built:
- `exclude` on `FindFiles` (proto field 5, the Arrow route's `exclude` query parameter and
  the MCP tool): paths that contain it, in any case, are left out. `FindQuery` takes it
  next to `text`, so `overFiles` built-ins and the agent tool share one query. The SDKs are
  regenerated.
- `commit_heatmap` (History, `Pure`, like `activity`): the commits along the first-parent
  history per `dow` (0 is Sunday, 6 Saturday) and `hour` (0 to 23), with `commits`.
  Parameters: `path`, `since`, `until` (the `activity` window) and `tz`, `author`
  (default, each commit on its author's own offset) or `utc`. All arithmetic is BIGINT:
  `author_ts::BIGINT + author_tz::BIGINT * 60`, floored division, and the day of the week
  from the Unix epoch (a Thursday). Empty slots are left out; at most 168 rows.
- `repo_summary` (History, `OptionalRepository`, not `Pure`: a new snapshot changes it): one row
  per repository `ListRepositories` lists, or only the one named (by id or name, refused
  `NOT_FOUND` when removed, unknown or without a snapshot, as every built-in). Columns
  `repo`, `commits`, `authors`, `first_time`, `last_time` (Unix seconds), `last_commit` (the
  head) and `last_subject`, through the same email mask as every built-in. Counts follow the
  head's first-parent history, as the listing's do; a repository without a snapshot has
  empty counts. A commit is refused: each repository is read at its own head. `limit`
  defaults to 100. It reads exactly the set the listing answers, so a caller sees no
  repository it cannot list; were the listing ever filtered per caller, the same `st.live`
  read would carry it. Reads run on the listing's worker pool (`statsEach`, shared).
- The MCP routing prose names both, so an agent picks them over SQL.

Measured on a gateway built from this branch on a loopback port, over a lake of
`spf13/cobra` and `google/uuid` (2026-12-01). Bytes are the JSON-RPC request body plus the
answer body. The SQL is what an agent would have to write to get it right (BIGINT casts,
a CTE with `row_number()`); the tool calls are one line each:

| family | hand-written SQL: request + answer | tool call: request + answer |
|---|---|---|
| `commit_heatmap` on cobra | 552 + 1,572 = 2,124 | 183 + 3,619 = 3,802 |
| `repo_summary`, both repositories | 828 + 539 = 1,367 | 127 + 1,202 = 1,329 |
| `source_find_files` `.go`, `exclude=_test.go`, cobra | 395 + 553 = 948 | 193 + 2,548 = 2,741 |

The requests shrink by 2 to 6.5 times. The answers grow: `function_call` answers a columnar
batch with int64 values as JSON strings plus the run record (210 bytes), and `FindFiles`
answers each file's kind, mode and object id. What the calls buy is a correct answer the
first time: the first draft of both hand-written SQL queries for this table failed (no
`subject` column on `commits`, no `commit_oid` on `file_versions`), as 9 of the 47 agent
calls did. The SQL also counts every commit, where the built-ins follow the first-parent
history (uuid: 166 commits and 57 authors by SQL, 130 and 54 first-parent), and it answers
the subject unmasked. A row-shaped rendering of `function_call` answers on MCP would close
the answer gap for every built-in; it is not part of this change.

Proof:
- `TestCommitHeatmapZones` (`src/source/find_test.go`) dates five commits at
  `2026-01-01T00:00:00+14:00`, `2026-01-03T23:59:59-12:00`, `09:00:00` and `08:59:59` UTC
  on 2026-01-05 and `09:30:00+05:30`, and checks every slot for `tz=author` and `tz=utc`,
  `since`, and the refusal of `tz=local`.
- `TestRepoSummary` (`src/source/repositories_test.go`) checks a full row against the
  commits written, the subject `fix from bo@example.org` answered as
  `fix from [email hidden]`, narrowing by id, `limit=1`, and after a repository is removed
  that it is left out and refused `NOT_FOUND` by id and by name, as an unknown name is.
- `TestFindActivityMatchGit` checks `FindFiles` with `exclude` against `git ls-tree`,
  alone and with `text`.

## Correction (2026-12-02): a named repository on repo_summary and shared_authors (issue 341)

Asked: `function_call` with `repo_summary` and `repository` was refused "takes no commit",
and with `repositories` refused "reads no repository, so there is nothing to compare",
although the description says a call may name one.

Found: two causes. `Call` resolves a named repository to its head and fills `CommitOid`
before the built-in runs, so the built-in's own `call.Commit != ""` guard (in `repo_summary`
and in `shared_authors`) read that resolved head as a commit the caller sent, and refused
every call that named a repository. Separately, both built-ins used `NoRepository`, the flag
of the agent run table that reads none, so `callAcross` refused `repositories`. The two
meanings (reads none, reads all unless one is named) shared one flag.

Decided: one flag per meaning. `OptionalRepository` is new, for a built-in that reads every
repository unless one is named; `NoRepository` stays for the run built-ins. The commit
refusal moves out of each built-in into one place, `Builtin.refuseCommit`, called by `Call`
and `Stream` with the caller's commit before `resolve`, and applies to both kinds. The
message is unchanged.

Built: `OptionalRepository` in `src/function/builtin.go` (`check` and `callAcross` honour
it), the two source guards removed, both built-ins flagged `OptionalRepository`.
`TestRepoSummary` now also calls through the function service (the route `function_call`
takes): `repository` answers one row, `repositories` answers two with the `repository`
column, neither answers all, and a commit sent to `repo_summary` or `shared_authors` is
still refused `takes no commit`. It failed before the change on the `repository` call.

## Addition (2026-12-03): VEX records in the repository (issue 572)

Asked: a way for a repository to say, with evidence, that a finding does not apply, so the
grade tells the truth without hiding the finding.

Found: no suppress, waiver or VEX concept existed. The grade (`query.Analysis.Grade`) counted
every finding except `KindDangerous`. A precedent for a file committed in the repository and
read at the commit asked about exists in `.ahto/deps.yaml` (`Repo.FilesMatching`), reused here.
Format reference: the CISA VEX status and justification vocabulary.

Decided: `.ahto/security.vex.yaml`, a `records:` list; each record has advisory, status
(`not_affected` or `accepted`), justification, evidence, author, date and an optional package.
A record matches by advisory id, CVE, alias or folded id, case-insensitively. A valid record
takes the finding out of the worst-severity roll-up at the same point as `KindDangerous`; the
finding stays listed and counted. An invalid file is refused whole with `file:line` per fault
(a half-applied waiver file is worse than none). An unmatched record is a warning. Fix policy:
`accepted` lapses once a fix is known and the finding is graded again; `not_affected` does not
lapse, since reachability does not change with a fix.

Built: `src/query/vex.go` (parse, validate, apply), `Finding.VEX`, `Analysis.VEX`, the new
reason text in `Grade`; proto `Finding.vex` and `GetPostureResponse.vex` (regenerated with
`mise run proto`), `findingMsg` and `GetPosture` in `src/source/posture.go`, the `vex` row and
finding marker in `ahto security posture` and `findings`. MCP follows from the proto. The
repository's own `.ahto/security.vex.yaml` records GHSA-mqr9-hjr8-2m9w as not affected, with
the lines of `src/p2p/dht.go` that show it. Tests: `src/query/vex_test.go` and
`TestSecurityVEX` in `src/source/vex_test.go`; the first fails to compile on main.

Review round (2026-12-03): the file is capped at 1 MiB (`MaxVEXBytes`) and 10,000 records
(`MaxVEXRecords`), both refused whole with the limit named; `.ahto/security.vex.yaml` and
`.ahto/security.vex.yml` both present is refused naming both, since choosing one silently could
apply the wrong waivers. A test now proves matching is whole-id (a record for `GHSA-x` does not
match `GHSA-xyz`, `CVE-9` not `CVE-90`). `max_severity` and the package worst severity still
count VEX-excluded findings: only the grade leaves them out. The node-based parse is kept
(instead of `yaml.Load` with known fields) because `file:line` for every fault and unknown-key
detection need the `yaml.Node` lines, and decode errors carry no file name.

## Findings set aside: tests, examples, generator folders (2026-12-04)

Asked: the Findings tab listed false positives as issues. Looked at on the public demo's
API (2026-12-04) for `golang/go` and `kstevica/captain-claw`.

Found:

- `golang/go`, 191 findings, 79 on the default tab (every kind but `dangerous_call`). 76 of the
  79 are not issues: 37 secrets in test data (`testdata` JSON, `_test.go`, `testdata/*.pem`), 29
  `pem-file` hits on `testdata` certificates, and 10 `golang.org/x/mod` advisories (2 advisories
  at 5 versions) pinned only by the generator modules `_asm/go.mod` and `_gen/go.mod`, which the
  toolchain ignores. 3 stay: `src/crypto/x509/platform_root_cert.pem` and
  `platform_root_key.pem` are fixtures that no path rule can tell from a real key.
- `kstevica/captain-claw`, 606 findings: 374 `vulnerable_dependency`, 56 `secret`, 176
  `dangerous_call`. The default tab's 430 is 374 + 56. The 374 are real advisories, but counted
  per advisory per package version (54 package versions, 338 distinct advisories; pillow 56,
  electron 46, pypdf 45). Of the 56 secrets, 52 are in test paths and 4 are `generic-secret`
  noise (a key name such as `"google_oauth:client_secret"`, a prose f-string). So it is not 430
  independent issues.
- Cause: `ScanCode` listed a Test-role secret at low (`src/query/codescan.go`); `counted()` only
  covered dangerous calls and audit rules; dependency findings were kept whatever manifest pinned
  them (`src/query/analysis.go`); and the grade and the default tab counted all of it.

Decided: a finding in a file that is not what the project ships is set aside. It is tagged
`Finding.aside` (`tests`, `examples`, `tooling`, `vendored`), left out of the list, the counts,
the facets and the grade, and listed on request (`ListFindings.aside`, the UI filter "In tests and
examples"); `ListFindingsResponse.aside` and `GetPostureResponse.aside` say how many. The rule is
one function, `filerole.NonProduct`: vendored copies (`filerole.VendorDir`), tests (a `tests/`,
`testdata/`, `__tests__/` or `e2e/` folder, or a test file name), examples (a plural `examples/`
or `samples/` folder anywhere, or a top-level `example/`, `sample/` or `demo/`) and generator
folders (Go's `_asm/` and `_gen/` anywhere, any `_`-prefixed folder at the repository root). A
dependency finding is set aside only when every manifest that pins it is non-product. A real
key in a test is no longer graded: a leaked key in a fixture is far rarer than a fake one, and the
set-aside list keeps it one click away. Dangerous calls in tests stay on the `counted` mechanism:
Rust has thousands of test `unsafe` blocks, which cannot be listed.

Built: `src/filerole/role.go` (`NonProduct`), `Finding.Aside` and `Graded()`, `FindingFilter.Aside`
and `setAside` in `src/query/analysis.go`, the tag in `ScanCode`, the filter and counts in
`src/source/posture.go`, the proto fields, regenerated SDKs, and the Findings tab. Tests:
`TestNonProduct`, `TestSetAside`, `TestAsideIsNotAnIssue` (they do not compile on main) and
`TestCodeFindings` (a test secret is set aside, listed with `aside=true`).

Review, same day: the first cut held back real code. `examples?/` and `demos?/` at any depth set
aside `pkg/example/client.go`, `cmd/demo/main.go` and `src/Demo/main.rs`; a `_`-folder at any depth
set aside pip's `_internal/`, `_pytest/` and Next's `_next/`; and `NonProduct` reused the role's
test rule, whose `spec/` and `fixtures/` folders caught `app/spec/openapi.go` and
`internal/fixtures/db.go`. The rules above are the narrower ones: those eight paths are
negative cases in `TestNonProduct`, and `testdata/`, `_test.go` and the `_asm`/`_gen` modules of
golang/go stay set aside. `spec/` and `fixtures/` count only with a test file name or under a
test folder. `NonProduct` no longer calls `Of` (2.3 us a path against 12.3 before). The
Ecosystems panel's own `ASIDE` regex in `ui/app/src/security-data.ts` is gone: it reads the
file's server role (`test`, `vendor`). `src/bench/history/make.go` skips vendored paths through
`filerole.VendorDir`; `src/debug/code.go` and `src/selfreview/passes.go` already did.

Not done: the `generic-secret` rule still reads key names and prose as secrets (`pem-file` on public certificates was closed 2026-12-07, see the last section); `ScanCode` calls `filerole.Of` with `generated=false` because the
generated flag is a crawl column (`file_versions.is_generated`) that the scan's file query does
not read, so generated files are not set aside; `src/deps/deps.go` keeps its own list of
skipped folders (`testdata`, `fixtures`, `site-packages`, `.venv`), which drops those manifests
before matching rather than setting their findings aside.

Follow-up, 2026-12-10: `ListFindingsRequest.aside_reason` (field 14). With `aside` set it keeps only the
findings whose `Finding.aside` equals the value, so each count of `GetPostureResponse.aside_by_reason`
opens its own list and equals that list's `total` (every kind). It applies only with `aside`; an unknown
value gives an empty list; a gateway built before it ignores it and lists every set-aside finding, so the
web app names a reason over the list only when every row and the total agree with the posture's count.

Follow-up, 2026-12-04: key files that only tests read. After the set-aside change golang/go still
graded E on one critical `secret:private-key:src/crypto/x509/platform_root_key.pem:1`, a fixture
that `crypto/x509`'s platform test loads from the same folder; no path rule tells it from a real key.

Decided: a key or certificate file (`.pem`, `.key`, `.crt`, `.cer`, `.der`, `.p12`, `.pfx`, `.jks`,
`id_rsa`-like names; `filerole.KeyFile`) is a test fixture, set aside as `tests`, when (a) its path
is a test path the role knows (`filerole.KeyFixture`: `testdata/`, `fixtures/`, `spec/`, a test
folder; only for key files, so `internal/fixtures/db.go` is still graded) or (b) a test file in the
same folder (`filerole.TestRole`, the role's own test rule) names it and no other file in that folder
does: its base name appears in the test's text as a whole name (`my-key.pem` does not name
`key.pem`). (b) is `fixtureKeys` in `src/query/codescan.go`, a pass between the file listing and the
scan: only the files of a folder that holds an unresolved key file are read (each once, through the
scan's own blob reader, and not again once every key of the folder is known to be named by that
kind of file), so a repository without keys pays a path check per file (`BenchmarkKeyFile` 31 ns, a
regexp version was 707 ns; `BenchmarkFixtureKeys` 7.7 ms for 100,000 files with 100 key files and
2,000 tests, 7.5 ms before the production check, against `BenchmarkOf` 11 us a file). A key that
shipped code in its folder also names stays graded: any mention in a file that is not a test (`main.go`,
a README) keeps it graded, even when a test names it too; a mention in another folder is not seen.
Both the `private-key` secret and the `pem-file` sensitive-file finding of the fixture are set aside.
End to end, the code scan of traefik/traefik (2,440 files, 42 key files) took 0.50 s on main and
0.44 to 0.56 s on this change, five runs each, and set 26 more findings aside; caddyserver/caddy
(780 files) was 0.15 s on both with no change in findings. Tests: `TestKeyFixture`, `TestKeyFixtures`
(fails on main; its `both/` case, a key that `main.go` and a test both name, failed before the
production check and passes after it).

Not done: a test in another folder that reads the key by a relative path (`../keys/a.pem`) is
not seen unless the key is under a test path; non-key fixtures (a token in a non-test-named file
that tests read) are not covered.

## Aside on the dependency list, and what the feed counts mean (2026-12-08, #1200, #1201)

Asked: (1) the Dependencies tab said N dependencies have a known flaw while the Overview said no
known vulnerable version, because `ListFindings` sets findings aside (`aside=true`) and
`ListDependencies` carried nothing about it. (2) `GET /v1/security/sources` showed 10,124 records
for `osv:Go` and `GET /v1/security/advisories` faceted 9,939 for Go.

Found (code read 2026-12-08, `src/query/analysis.go`, `src/advisory/sync.go`,
`src/query/advisory.go`):

- `Package.Findings` counts every finding of a package version, set aside or not. Both lists
  derive from the same `a.Findings`, tagged once by `setAside` (every manifest that pins the version
  is non-product), so no second classifier was needed.
- `Source.records` is the rows a feed gave in `readFeed`: every OSV record not already given by an
  earlier feed (`seen`), withdrawn ones and ones with no package of the ecosystem included.
- The ecosystem facet counts advisories whose `ecosystems` column holds the value, from any feed,
  with `withdrawn_ts IS NULL`. So the two differ on purpose: withdrawn and no-Go-package records
  raise `records`; Go advisories given by another feed (GHSA, an `osv:npm` record naming a Go module)
  raise the facet; an id given first by another feed lowers `records` (it is a duplicate).
  The exact split of 10,124 against 9,939 is not measured live here.

Decided: the numbers mean different things, so they are documented, not forced to agree
(`Source.records` and `SearchAdvisoriesResponse.ecosystems` in `security.proto`). For the aside
gap the dependency carries the same reason as the finding: `Dependency.aside` (empty when its findings
count) and `ListDependenciesResponse.aside` (how many matching dependencies are set aside; it counts
dependencies, while `ListFindingsResponse.aside` counts findings, so a dependency with two
advisories is 1 and 2). `findings`
still counts them; a client says "set aside" when `aside` is set, or subtracts. The UI should read
`Dependency.aside` per row and `ListDependenciesResponse.aside` for the tab note.

Built: `Package.Aside` in `src/query/analysis.go`, the fields in `src/source/posture.go`, the proto,
regenerated SDKs. Tests in `src/source/security_counts_test.go`: `TestDependencyAside` (a module
pinned only in `_gen/go.mod` is `tooling`, the other empty, one dependency set aside is the findings aside count of its advisories (a second
advisory on the aside module gives 1 dependency and 2 findings);
does not compile on main) and `TestFeedRecordsVersusFacet` (a small fixture: osv:Go gives 4
records, 1 withdrawn and 1 npm-only; osv:npm gives 2 and repeats one id; the Go facet is 4).

## Update 2026-12-04: no feed synced is unknown, not clean (issue 756)

Asked: a fresh install has never synced an advisory feed, yet every repository graded A
(no finding), which reads as "safe". Found: `GetPosture` graded from findings only; the
`advisory_sources` rows that `GetSources` already lists were never consulted
(src/source/posture.go, src/query/advisory.go `AdvisorySources`). The UI already shows
"Not graded" for grade 0 with the grade reason (ui/app/src/security-data.ts `findingsCheck`),
so the fix is on the API side only.
Decided: reuse the existing feed table, no new feed concept. `GetPostureResponse` gains
`feeds` (`FEED_STATE_NEVER_SYNCED` or `FEED_STATE_SYNCED`) and `feeds_synced` (latest feed
check time). While never synced, a would-be grade A becomes `GRADE_UNSPECIFIED` with the reason
"advisory feeds never synced ... run `ahto security sync`", followed by the usual grade reason (so dangerous-call and VEX text is kept; review 2026-12-04). Real findings (secrets, code)
keep their grade. REST and `security_get_posture` carry the same fields.
Built: proto fields, `Security.feedState`, `TestSecurityRoutes` (posture before and after a sync).
Not done: a feed banner, a first sync from `serve` and a quick start line (#777).

## Update 2026-12-04: a stale sync is unknown too (issue 776)

Asked: follow-up of 756. A sync from months ago also says "no match" against old data, so an
old sync should not grade A either. Found: the grade set is A to F plus unspecified; there is
no amber grade, and the UI already shows unspecified as "Not graded" with the reason, so the
fitting answer is unknown, the same as never synced. Reviewer notes on the 756 change:
`feedState` took the store a second time after `analyse` released it (two snapshots could
differ across a refresh), and "synced, no match gives A" had no test.
Decided: one setting, `lake.security.feed_max_age` (duration, default 168h because the default
feeds change daily and a week is a missed sync run; 0 turns the check off; negative is
rejected), documented in docs/configuration.md and docs/security.md. Past it, `feeds` is the
new `FEED_STATE_STALE` (3), `feeds_synced` still gives the last check, and only a would-be
grade A becomes unknown with a reason naming the date; findings still grade since they are
real. No second reader: `feedState` is the one from 756, now taking the held lake state.
Built: `lake.Security`, `FEED_STATE_STALE` in the proto (regenerated), `analyseFeeds` so
`GetPosture` takes the lake once and reads grade and feeds from one snapshot, and
`TestSecurityRoutes` cases for synced with no match (grade A, using the commit before go.mod),
stale with no match (unknown), stale with a finding (F) and the check off.
Not done: the UI wording for `stale` (issue 777, another area).

## Update 2026-12-04: a startup line and the docs name the first sync (issue 777, non-UI part)

Asked: issue 777, follow-up of 756: show a feeds banner, let `serve` run a first sync, add a
quick start line. This change is the part outside `ui/`; the banner stays with the UI session.
Found: `docs/security.md` already said a new install has no feeds (776), but the README quick
start, the Docker section and the `serve` section of docs/getting-started.md did not name
`ahto security sync`. `serve` logged nothing about feeds.
Decided: `serve` logs one warning at startup, naming `ahto security sync`, when `feedState`
(the one from 756, not a second computation) says never synced or stale, through
`Security.FeedNotice`. A lake that does not exist yet counts as never synced; a lake that
fails to open is logged by `Start` and gives no feed line. `serve --stdio` stays silent (its
stderr belongs to the agent client). `serve` does not sync by itself: that is a network call at
startup and a product decision, left as an open question (sync in the background, opt in by a
setting, or only the banner).
Built: `FeedNotice` in src/source/security.go, `logFeedNotice` in the `serve` start path
(cli/settings.go), tests `TestServeLogsFeedNotice` and notice checks in `TestSecurityRoutes`
(before sync, synced, stale), and one sync line each in the README quick start, the Docker
section and the serve section of docs/getting-started.md, and docs/security.md.
Not done: the banner (UI, issue 777 stays open); an automatic first sync.

## Update 2026-12-05: serve runs the first sync (issue 777, Go and docs part)

Asked: issue 777: `ahto serve` runs a first sync of the default feeds when none has ever
synced; the quick start and container docs say so. The banner stays with the UI session, so 777
stays open (`Refs`).
Found (2026-12-05): the sync has two callers, `securitySync` in cli/security.go and
`Security.SyncAdvisories` in src/source/security.go, and both end in `advisory.Sync`. The
server one already waits for the lake write lock (`sync.OpenWrite`) and refreshes the served
state. No setting or env var for offline or no-network exists at serve level (`--offline` is a
flag of the sync command only). The 776 notice already reads the one `feedState`.
Decided: one server-side path. `SyncAdvisories` and the new `Security.FirstSync` both call
`runSync` (lock, `advisory.Sync`, refresh); the CLI keeps its own call because it holds the lake
directly with no server. `FirstSync` runs only when `feedState` says never synced (a stale sync is
left to the notice and the operator), the setting is on, and the server is not public. The
switch is `lake.security.first_sync` (bool, default true; env `AHTO_LAKE_SECURITY_FIRST_SYNC`),
next to `feed_max_age`, because no offline setting exists to reuse; an air-gapped host sets it to
false and gets the notice line instead. It runs in a goroutine from the serve start path, so startup
and health never wait; `serve --stdio` stays silent and does not sync. Only the `serve` command
syncs: `ahto bench` and the other in-process gateways share the start path but must not download
feeds or hold the lake write lock (the first draft synced from the shared path and broke
`TestBenchRun`, which found it). One info line at the start,
one at the end (a warning that names `ahto security sync` on failure). A failed first sync is not
retried until the next start. Default on, because the owner asked for the first-run experience to
need no extra step; the cost is one download of the default feeds (OSV zips, KEV, EPSS) on the
first start of a lake with none.
Built: `FirstSync`, `runSync`, `feedNow` in src/source/security.go; `startFeeds` in
cli/settings.go; `Security.FirstSync` in src/lake/settings.go; `TestFirstSync` (never synced
syncs once, already synced does not, switched off and public do not; local feed server, no
network); `TestStartFeeds` (background start, end line, notice when nothing to do, no sync outside serve); docs: README, getting-started
(quick start and container), security, configuration.
Not done: the UI banner (777 stays open).

2026-12-05 (#756, #777, non-UI): a check of main found the gateway side done (#778, #790 unknown and
feed state, #855 startup line, #915 first sync) but the local `ahto security posture` still printed
grade A on a lake with no feed, because it grades from `query.Analysis` and never reads the feed
state. Decided: the same rule as GetPosture, kept small: when the grade is A and
`AdvisorySources` is empty, the CLI says `unknown` and names `ahto security sync`. Not covered: the
stale case in the CLI (needs `feed_max_age` from settings; follow-up). Built: `securityPosture` in
cli/security.go; `TestSecurityPostureNeverSynced` (fails on main); a line in docs/security.md and in
deploy/helm/ahto/README.md. Still open: the UI banner.

2026-12-05 (#939, non-UI): asked for one feed-state rule for the CLI and the gateway, and the
stale case on the CLI. Found: the rule "a would-be grade A with no synced feed, or one older than
`feed_max_age`, is unknown" lived twice (`securityPosture` in cli/security.go, `GetPosture` in
src/source/posture.go), and the age check (`feedState`) only in the gateway; no other copy of
either (`DefaultFeedMaxAge` is read only by the settings defaults). Decided: both sit in
src/query/feeds.go, which the CLI and the gateway already import: `FeedStateOf` (rows, max age, now
to never, stale or synced plus the last check) and `FeedGrade` (grade, reason, state to the
downgrade with its reason). The gateway maps `FeedState` to the proto enum and keeps its own
wording unchanged; the CLI reads `lake.Settings.Security.FeedMaxAge` from its first lake. Built:
src/query/feeds.go, its use in cli/security.go and `feedState`/`GetPosture`; `TestFeedGrade`
(never, stale, fresh, off, non-A untouched), `TestSecurityPostureStaleFeed` (fails on main: grade A
on a stale feed; env `AHTO_LAKE_SECURITY_FEED_MAX_AGE`); the gateway cases of `TestSecurityRoutes`
still cover never synced and stale through the shared code. Needs the bench vs main and MCP smoke
gate (source change).

## Update 2026-12-05: Rust unsafe and transmute are counted, not listed (issue 955)

Asked: a live crawl of a tokio-shaped repository gave `security_list_findings` total 0 for
`dangerous_call`, with and without `aside=true`. Where are the `rust-unsafe-block` and
`rust-transmute` findings?

Found (code read at main fda3d22a, 2026-12-05): no bug.
- The scan runs on `.rs` during a crawl: `langOf` and the rules use `filerole.RustExts`
  (`src/secscan/code.go:29`, `src/secscan/secscan.go:279`).
- Both rules are on by default and have no setting. They are audit rules (`audit: true`,
  `src/secscan/secscan.go:319-322`), so `counted` in `src/query/codescan.go:54` sends them to
  `CodeScan.Counted`, never to `Findings`.
- They are not written as findings and filtered on read: they are not findings at all. The
  read path is `security_get_posture` (`GetPostureResponse.code.counted`, from `codeMsg` in
  `src/source/posture.go`), with the count, how many carry a SAFETY comment and how many are
  in tests. `aside` lists only findings set aside (tests, examples), so it stays empty here.
  This is the 2026-12-03 decision above ("counted, not listed"), unchanged.

Decided: keep it. A project like tokio has thousands of unsafe blocks; listing them would bury
the secrets. Ask `security_get_posture` for them.

Built: `TestRustAuditCounted` (`src/source/codescan_test.go`) crawls a Rust repository with two
unsafe blocks and one transmute and reads it through REST like the MCP tools: findings total 0
for `dangerous_call` with aside false and true, and `code.counted` holds
`rust-unsafe-block=2` and `rust-transmute=1`. It passes on main, as it must: nothing was
broken. `rust-transmute` had no read-path test before. No parse, index, query or MCP source
changed, so no bench or smoke applies.

## Update 2026-12-07: the UI states for never synced and stale feeds (issues 756 and 777, UI part)

Asked: the security views must not look green or graded when no advisory feed has synced or the
sync is stale; show the reason and the command to fix it.
Found (main 58b34f1d, 2026-12-07): the server already grades unknown and sets `feeds` on the
posture answer. The UI read only the grade, so an ungraded repository showed a bare "Not graded",
and a stale answer with findings could still read "Looks safe". Posture is read in three places:
the Security lens and the code lens summary (both through `Verdict` in
`views/security-overview.tsx`) and Home (`KGrades` and `PPosture` in `views/home-panels.tsx`).
All three already share `findingsCheck` and `postureNumbers` in `security-data.ts`.
Decided: one mapping, `feedNotice` in `security-data.ts`, keyed on the generated `FeedState`:
never synced is grey with "a first sync may be running" and `ahto security sync`; stale is amber
with the date of the last check and the same command; synced and unspecified say nothing.
`underFeeds` is the one cap: a "good" level over never-synced feeds becomes not checked, over
stale feeds needs attention; risk and the other levels pass through. `findingsCheck`, `safety` (the
headline and the lens badge) and the two Known exploited tiles all use it, so nothing reads green
under a notice (a first review found the headline and the tiles still green). `feedsCheck` takes the
posture feeds state as its rule (one row, the server's `feed_max_age`) and keeps the per-feed
failures as extra text; the old 7 and 30 day row limits remain only for a gateway that sends no
state. The never-synced text names `lake.security.first_sync: false` (no automatic first sync).
Home's two feeds tiles read the same state through `feedsState` (one state over the repositories'
cached postures; the row rule only when no posture says). The server's stale rule uses the newest
sync, the old row rule used the oldest feed, so one very old feed next to a fresh one now reads good
when the server says synced.
One `FeedsBanner` in `views/security-charts.tsx` shows it above the verdict and above Home's
posture list; Home's lowest-grade tile adds the title and loses its green.
Built: the above, with unit tests in `ui/app/test/security-data.test.ts`.

## Key files in kernel selftest folders (2026-12-07)

Asked: the public demo listed a critical `private-key` finding (CWE-321) for
`github.com/torvalds/linux` at `tools/testing/selftests/sgx/sign_key.pem`, seen 2026-12-07. It is
a signing key the selftests carry; it is not a leak and should be set aside, not counted.

Found: `filerole.KeyFixture` asks `IsTest(p, true)`, whose folder list is `tests?`, `testdata`,
`fixtures` and the like. `testing/` and `selftests/` are not in it, and no test file in the folder
names the key (the sgx Makefile does), so neither path rule (a) nor the same-folder rule (b) above
held. The findings cache is the in-memory `kept` LRU in `src/source`, keyed by repository and
commit, with no version constant: a gateway restart (every deploy) rescans on first use, so no
bump is needed. Public certificates: no content rule reports `-----BEGIN CERTIFICATE-----` as a secret (the
`private-key` rule needs `PRIVATE KEY`; `TestCertificateIsNotSecret`). The by-name `pem-file` rule,
however, flagged every `.pem` file, certificates included, at medium.

Decided: a key or certificate file under a `selftests?/`, `kselftests?/`, `testing/`,
`testsuites?/`, `unit-?tests?/` or `testcases?/` folder is a fixture. The list is one regexp,
`keyFixtureDir` in `src/filerole/role.go`, read only by `KeyFixture`. It is deliberately not part
of `testPath` or `nonProductTest`: golang/go's `src/testing/` is shipped code and a source file
there stays graded. A key in a product folder (`certs/signing_key.pem`) stays graded.

Built: `keyFixtureDir` and the `KeyFixture` change; tests `TestKeyFixture` (new rows),
`TestKeyFixtureDirNotForSource`, `TestKeyFixtures` (kernel path set aside, `certs/` key graded) and
`TestCertificateIsNotSecret`. Scan benchmarks unchanged (`BenchmarkFixtureKeys` about 7.9 ms
before and after on 100,000 files; `BenchmarkKeyFile` about 30 ns).

Same day, certificates: a `.pem` whose content holds a CERTIFICATE block and no `PRIVATE KEY` block
of any kind (`secscan.PublicCertOnly`) is no longer a `pem-file` finding, in a product or a test
folder: a public certificate in a repository is normal. `ScanCode` holds the by-name `pem-file` hit
until the content it already reads for the secret rules is in hand, then drops it for a
certificate-only file; a file it cannot read (too big, binary, lost blob) keeps the by-name hit as
before, and every other by-name rule is emitted at once. No second read pass. Cost: two substring
searches over a `.pem` file's bytes, about 3.3 us for a 4 KB file (`BenchmarkPublicCertOnly`), paid
only by `.pem` files; `BenchmarkFixtureKeys` unchanged (about 7.8 ms). A `.pem` with a private key
keeps both findings. Tests: `TestPublicCertOnly`, `TestKeyFixtures` (cert-only `certs/ca.pem` and a
selftest copy give no finding; the private keys in `certs/` and `selftests/` behave as before).
Not changed: `.crt`, `.cer`, `.der` are not sensitive-file names, so they never had a by-name hit.

## Version ranges decide when the head's version is known (2026-12-07)

Asked: the public demo graded torvalds/linux at its head D because of three `vulnerable_commit`
findings (CVE-2026-98941, CVE-2026-98938, CVE-2026-68086). Each fix commit is on a stable branch
and has diverged from the head; two commit messages say the fix is not needed in mainline.
Requirement: one rule for every repository; release-branch backports are common in many projects.

Found (records read from the public OSV vulns endpoint, 2026-12-07): each record has one GIT range
(introduced = a mainline commit, fixed = one stable commit) and one ECOSYSTEM range for package
`Kernel` with release numbers (introduced 6.19.0, 6.18.0 and 5.4.0; fixed 7.2.10, 7.2.10 and 7.1.4).
No `last_affected`, no `limit`, no unaffected marker, no mainline fix commit or version.
`MatchCommits` (`src/query/commitvuln.go`, the only GIT range evaluator) followed the OSV rule
"introduced reached, no fixed commit reached". A release branch's backport is never reached from
another branch, and a crawl of the default branch does not hold it (the demo's lake lacks all
three), so the head was reported. Earlier attempts were dropped: "the lake has the backport"
cannot fire on such a crawl, and a repository-specific check broke the one-rule requirement.

Decided: when an advisory that matched by commit range also has version ranges that apply to the
repository, and the head's version is known, those ranges decide: the match stays only if one holds
the version (OSV's [introduced, fixed), compared by `deps.Compare` in the range's ecosystem; the
kernel's -rc-before-release is an ordering rule there, `deps.ParseKernel`). Otherwise the commit
ranges decide as before. The version ranges can clear a commit match but not make one, so the
candidates stay the advisories whose commit ranges name the repository and the introducing commit
still has to be in the history.

Which version (`headVersion`, `src/query/headversion.go`): a version declared by a top-level file
(`versionFiles`: a kernel-style `Makefile`, `VERSION`, `package.json`, `Cargo.toml` `[package]`)
counts only when it is a pre-release (7.4.0-rc6, 2.1.0-dev sort below the release they name, so a
fix in that release is still ahead of the commit) or when a release tag the commit reaches names the
same version. A project often bumps its file right after a release, before that release's fixes are
in. Otherwise the highest release tag the commit reaches counts, a floor. Neither: the commit ranges
decide. The refs table lists every advertised tag with the commit it peels to even when the crawl
took the default branch only, so tags work unselected. The demo's linux head resolves from its
Makefile (VERSION 7, PATCHLEVEL 4, SUBLEVEL 0, EXTRAVERSION -rc6) to 7.4.0-rc6, with or without
tags in the lake.

Which ranges apply: SEMVER ranges, and ECOSYSTEM ranges whose ecosystem is the one the version came
from (Makefile: Linux; package.json: npm; Cargo.toml: crates.io) and, when the file names its
package, whose package is that name. A tag or a `VERSION` file is judged by SEMVER ranges only. A
distro's range (Debian, Alpine, Ubuntu) never judges an upstream version. With no applicable range
the match stays.

Notes. Only the root files are read: a monorepo's root version is not another package's version,
hence the package-name check. The limits: a head on a stable line fixed earlier than the merged end
of a range (a 6.6.x head against "introduced 5.4.0, fixed 7.1.4") is still called affected, which
over-reports and never under-reports; when one advisory lists several packages any applicable
range that holds the version keeps it. The CNA's conversion merges the series of a flaw into one
range up to the newest stable fix and gives no mainline fix version, so a head on a newer series
than every fix is called fixed. Checked on 2,322 real kernel records (2026-12-07): their ranges are
per series, and the -rc window (a head before the mainline fix lands, with only a stable fix
listed) arises only for old snapshots or stable-only records.

Two edges closed (2026-12-07, issue 1106; both only keep more findings). A file's version counts as
a pre-release only with a real marker (alpha, beta, rc, pre, preview, dev, snapshot, canary,
nightly, as `-rc6` or `-dev.3`); a hyphen alone does not, because a post-release or packaging suffix
(`1.2.3-1`, `1.2.3-r1`) is no pre-release of an unreleased version (`deps.Compare` may rank it below
`1.2.3`, but the file may still be ahead of the commit), so trusting it less is the safe side.
A SEMVER range has no package check of its own, so it now judges a version only when the version
can be that package's: a file that names another package never meets it, and a bare release tag
meets it only when the repository's tags are repository-wide (no tag that carries a version in a
per-package name such as `api-v1.2.0`) or the range's package is the repository's own name (the
name it is shown by or its last path element). Unsure: the match stays.
A version that is only a floor (the highest reachable release tag, also what is left when a file is
not trusted) never clears a range through `introduced`: the true version may be higher. It clears
a range only when the range's last event is a fixed one and the floor is at or above its highest
fixed value; below `introduced` or between fixes the finding stays. Loose and equal to before, a
possible follow-up: `samePackage` also accepts the repository's last path element, and a trusted
file without a package name meets every applicable range.

Built: `headVersion`, `versionFiles` and `byVersion` in `src/query/headversion.go`; `MatchCommits`
calls `byVersion`; the version text check is `deps.IsVersion`; `deps.Linux`, `deps.ParseKernel` and
the `kernel` rule in `deps.Compare`. Tests: `TestVersionRangesDecide` (a kernel mainline head, a
kernel stable head, no known version, a library main bumped to a pre-release, a file naming a tagged
release, a file ahead of the commit with no tag, a pre-release before its release, a monorepo
root file against another package's range, a distro range, a version from a tag with SEMVER and
with ECOSYSTEM ranges, a tag that is no release; each makes an MCP `security_list_findings` call),
`TestVersionFiles` and `TestCompareKernel`.

## Addition (2026-12-14): the Flawed dependencies tile subtracts what is set aside (issue 1288)

Asked: on golang/go the Security overview said "Flawed dependencies 5 of 42 (20 direct), 11.9%" with a red bar next to
"Fixable by upgrading 0, no flawed dependency", "Looks safe" and "no known vulnerable version among 42 packages".

Found (demo gateway read 2026-12-14, `ListDependencies` with `vulnerable_only` on golang/go: `total` 5, `aside` 5;
`src/source/posture.go` `ListDependencies`): `vulnerable_only` keeps every package whose `Findings` is not 0, and
`Package.Findings` counts findings set aside (see the 2026-12-08 addition above). The tile read `total`, so it counted
the 5 packages whose only findings sit in tests, examples or generated folders, which the findings, the grade and the
verdict leave out. Other demo repositories do not show it (`aside` is 0 on go-ethereum, node, ahto; rust has 49 with 4 set aside). The
same `total` read was written in three places (the overview, the code lens summary, the Dependencies tab's "With a known flaw" row).

Decided: this is a UI bug, not a gateway one (the gateway already sends `aside`, as decided on 2026-12-08), so the tile
counts what the page counts: `total` minus `aside`. One helper, `flawedDependencies` in `ui/app/src/security-data.ts`,
is read by all three places. The tile still opens the Dependencies tab filtered to "With a known flaw", whose rows carry
their "set aside" tag, so a person can see the packages that were left out.

Built: the helper and its use in `views/security-overview.tsx`, `views/security.tsx`, `views/security-findings.tsx`; test
`flawedDependencies counts the dependencies the page counts...` in `ui/app/test/security-data.test.ts` (5 matching, 5 set aside gives 0).
Golang/go on the demo through the dev server's proxy: 5 before, 0 after, at 390 and 1440 px, light and dark.

The same again (2026-12-28): the boxes "Packages with the most findings" (overview) and "Most findings" (Dependencies tab)
read the packages themselves and still drew the set-aside ones. On the demo agave showed 0 findings and 23 packages, each
with its `aside` set. `countedDependencies`, beside `flawedDependencies`, leaves them out for both boxes, and `ahto
security deps` says "2 (unsound, not counted)" where it printed the number alone. "Can it be fixed, and by whom" said
"Reading…" for ever when nothing is counted; it asks now whether the answer came. A package with counted and set-aside
findings still shows both in one number.

## Addition (2026-12-28): informational advisories and the project's own accepted list

Diagram: art-119cbee314ee890b6a5c (artifacts/diagrams/ahto-informational-advisories-and-the-project-s-own-ignore-l.json)

Asked: the verdict of a Rust repository counted findings that nobody would call open
vulnerabilities. `github.com/anza-xyz/agave` at `f38fae587587` showed 26 findings and "Needs
attention". Six are on a list the project itself keeps; the other twenty are RustSec notices that a
crate is unmaintained or unsound.

Found (2026-12-28):

- RustSec's OSV records carry `affected[].database_specific.informational` (`unmaintained`,
  `unsound`, `notice`). `src/advisory/osv.go` did not read it, so a notice graded like a flaw.
- cargo-audit 0.23.0, `src/commands.rs`
  (https://docs.rs/crate/cargo-audit/latest/source/src/commands.rs, read 2026-12-28): the
  configuration file is `./.cargo/audit.toml` under the working directory when it exists, else
  `<CARGO_HOME>/audit.toml`. Parents are not searched and only one file is read. The list is
  `[advisories] ignore = []` (rustsec/rustsec, `cargo-audit/audit.toml.example`), and `--ignore`
  arguments are added to it.
- cargo-deny (https://embarkstudios.github.io/cargo-deny/checks/advisories/cfg.html, read
  2026-12-28): `[advisories] ignore` entries are an id, or a table with `id`, `reason`, `expiry`
  (a date or an ISO 8601 duration) and `allow`; `name@version` or `crate` entries skip a crate
  for being yanked.
- agave's `ci/do-audit.sh` (read at the commit above) has two bash arrays of `--ignore`
  arguments: one for `ci/xtask/Cargo.lock` only, one for every other lock file, chosen by a
  `case` inside a loop over the tracked lock files. Reading every `--ignore` in the file as one
  list would apply xtask's entries to the product.

Decided:

- **One mechanism.** Both kinds are set aside through `Finding.Aside`, each with its own value:
  `unmaintained`, `unsound`, `notice`, `accepted_by_project`. They are listed with `--aside`,
  split in `aside_by_reason`, named in the reason text of the check, and not graded. No proto field
  changed.
- **Accepting does not hide how bad it is (2026-12-28).** The status reason and the posture check
  name the worst severity of what the project accepted, also when nothing else is left to count.
  An accepted finding rated high or critical is also in the default list (`ListFindings`, the
  stream, the CLI and the web Findings page), marked with its aside value and its reason, and in
  no count: the total, the severities, `kev`, `fixable` and the facets still equal
  `graded_findings` and `graded_by_severity`. A project can lower its own count by editing its
  list, the same reason ADR 0072 gave for dangerous calls, so it is the same code
  (`query.ShownAside`). Pages of the list run over the shown rows, so a page can hold more rows
  than the total counts. Notices are not shown this way.
- **A notice is judged per affected entry and per folded finding, and a low or unrated twin
  follows it.** The entry that matched the package and the version decides. Findings fold only by
  alias, so the folded records are the same flaw. When every matching `RUSTSEC-` record is
  informational, a matching record of another database (a GHSA twin) follows it if its severity is
  LOW or missing: that rating adds no judgement that the notice lacks, and counting it kept a
  finding open for a flaw RustSec calls a notice (agave: `rand` 0.7.3, `RUSTSEC-2026-0097`
  unsound, `GHSA-cq8v-f236-94qc` low). A twin of MODERATE or higher is somebody's own judgement
  and keeps counting. So does a finding where only the twin matches the version, and one on the
  KEV list. Only `RUSTSEC-` records can carry the marker. The first rule (set aside only when
  every record is informational) was replaced the same day as too strict.
- **Stored rows.** `informational` is a new column of the advisory event and version tables. Rows
  written before it read as empty. `ahto serve` sees that at start and reads the kept feed copies
  once more, without a download, in one run. A missing copy leaves the old rows until the next
  sync. The cost is one parse and rewrite of the advisory tables: with the feeds of 2026-12-28, four cores
  and a Go memory limit of 1,536 MiB about 40 seconds, and 987 MB at most where the same start
  without it holds 430 MB.
- **The project's list does not lapse on a known fix.** The maintainers list advisories whose fix
  they cannot take yet. Our own `.ahto/security.vex.yaml` keeps its rule: an `accepted` record
  lapses when a fix is known. A KEV-listed advisory is never set aside by a cargo list.
- **Scope is proven or the entry is not applied.** `.cargo/audit.toml` and `deny.toml` govern the
  `Cargo.lock` of the same folder. A finding is set aside only when every shipped lock file that
  holds the package is covered. Every RustSec
  record that matches the version has to be on one and the same list, for cargo audit names each; the flaw's
  records of other crates or versions do not count.
- **A script is applied in one exact form only, agave's.** What a script does cannot be read from
  its text in general: a review found 13 shell forms (a branch or function that never runs, a here
  document, `env -C`, a second `cargo audit`, `continue` before the case and others) and 3 YAML forms
  where an earlier reader set aside more than cargo audit ignores. So the file is compared line by
  line with the form in `src/query/cargoscript.go`: every line is known, and only the names of the
  variables, the ids, the case arms and comments may differ. The script has to stand in a folder of
  the root, for the form changes to the folder above it. Every other script or CI file that ignores
  advisories applies nothing and gives one warning that names its ids and says to put them into
  `.cargo/audit.toml`, where the same list is data. At most one script of a commit is applied. The form is agave's text
  of 2026-12-24: when they edit that script, its entries are no longer applied and the warning says
  so, with the way out.
- Lists are read at the graded commit, only when a finding could use them, up to 200 files of
  1 MiB, 8 MiB in all, and 10,000 entries. Lock files share a list, so the work grows with the size
  of the files and not with ids times lock files (`TestAcceptedIsBounded`). A broken file is a warning. An unknown id is no error. Text from
  the repository is cleaned like other repository text, with its file and line.

Not read: `~/.cargo/audit.toml`; a `deny.toml` given with `--config` from another folder, or
governing the members of a workspace from its root; ISO duration expiry (the entry is warned
and not applied); entries with `allow`; scripts outside `ci`, `scripts`, `.github`, `.ci`, `.circleci`, `.buildkite` and the root
(plus the root `Makefile`, `justfile` and `.gitlab-ci.yml`).

A gateway in public mode never writes its own lake: `ahto security sync` does, from the timer the
deployment installs. That run reads every feed's kept copy and replaces the advisory tables even
when the feeds answer "not modified", so the first scheduled run fills old rows and nothing has to
be done by hand. An install that only uses the CLI gets the column at its next `security sync`,
scheduled or not. A read command does not write the lake to fill it; its feeds read as stale after
their age limit and `posture` then names `security sync`.

Built: `src/advisory/osv.go`, `src/advisory/sync.go` (`Reread`), `src/lake/advisory.go`,
`src/query/vulnerable.go`, `src/query/analysis.go`, `src/query/cargoignore.go`,
`src/query/cargoscript.go`, `src/source/security.go`, `src/source/posture.go`, `cli/security.go`,
the labels in `ui/app/src/security-data.ts`, the warnings on the web Findings page
(`ui/app/src/views/security-findings.tsx`) and the values named in `security.proto`. Tests: `TestAcceptedScript`, `TestAcceptedToml`,
`TestAcceptedApply`, `TestMatchRecordsInformationalByEntry`, `TestMatchRecordsNoticeTwin`,
`TestCargoAside` (rows without the column, the start and a sync with unchanged feeds, then every
source end to end), the `vexNotes` web test; benchmark `BenchmarkReadOSV`.

## Addition (2026-12-28): the counts per severity, and crate names with - and _

Diagram: art-51deabd2c66914a78be9 (artifacts/diagrams/security-counts-per-severity-and-crate-names.json)

Asked: the status of github.com/rust-lang/rust said "61 findings counted, the worst critical". It was read as 61 critical
findings, by the first person who saw it.

Found, by comparing each of the 61 with OSV's own service on 2026-12-28: every one is a right match. They are 3 critical, 27
high, 16 medium and 15 not rated. One was missing: `src/tools/rustbook/Cargo.lock` holds `block-buffer` 0.12.0, and
GHSA-qwgh-2vcv-g2f7 writes the crate as `block_buffer`. ahto compared crate names as written.

Decided:
- The reason says every severity with its number: "61 findings counted: 3 critical, 27 high, 16 medium, 15 not rated". The
  same words for what the project's own list accepts. The grade's rule does not change, nor does the sentence about known
  exploited flaws.
- `deps.NormalName` takes `-` and `_` of a crate as one, and ignores case. crates.io accepts no second crate that differs
  only in that, so no foreign crate can match. The query compares by the same rule, and so does the package filter of the
  advisories (`ahto security advisories --package`), for crates.io and for PyPI, where it had the same gap.

Not in this change: a severity word from GitHub can stand beside an older CVSS 3 score ("High 5.9"), and CVSS 4 is not
scored, so some critical findings show no number. Packages a project marks as development-only get a count of their own later.

Built: `perSeverity` in `src/query/analysis.go`, `NormalName` in `src/deps/deps.go`, the match in `src/query/vulnerable.go`.
Tests: `ExampleNormalName`, `TestHighAsideShownByDefault`, and `TestCargoAside`, where the advisory writes `Ed_ward` and the
lock file `ed-ward`.

## Addition (2026-12-28): a count of their own for development-only packages

Diagram: art-9c3e711114e9a25fbbc7 (artifacts/diagrams/development-only-findings-get-a-count-of-their-own.json)

Asked: findings in packages a project itself marks as development-only get a count of their own, always visible. The
grade, the status and the worst severity go by the shipped findings. The development ones are listed, marked and named
with their severities. The same numbers in the API, the web app, MCP, the command line and the package boxes. Known
exploited and malware findings count in full. Only the project's own mark counts, never a path or a name.

Found (2026-12-28, by reading `src/deps` and `src/query`):

- A mark exists in `package-lock.json` v1, v2 and v3 (`dev`; `devOptional` is not `dev`, so it ships), in
  `pnpm-lock.yaml` before version 9 (`dev`), `composer.lock` (`packages-dev`), `Pipfile.lock` (`develop`) and
  `poetry.lock` (`category = "dev"`, or groups that are all `dev`).
- No mark: `yarn.lock`, `pnpm-lock.yaml` version 9, `uv.lock`, `Cargo.lock`, `go.mod`, `Gemfile.lock` and
  `requirements*.txt`. `package.json` is read only to tell direct dependencies, not as a lock file.
- Dependencies are not stored in the lake. They are parsed at each question, and the cache of analyses lives in memory,
  so there is nothing to migrate and a new binary cannot serve an old answer.

Decided:

- A field of its own, `development`, not a new `aside` value. `aside` means "set aside, not an issue", and a client treats
  any value so. These rows stay in the default list at every severity, keep any other reason they have, and need counts
  per severity. A client that does not know the field sees ordinary findings, which errs on the safe side.
- A package (ecosystem, name, version) is development-only when every use of it, in every lock file, is marked so. One
  unmarked use makes it shipped.
- In poetry only the group `dev` counts. A group called `test` or `lint` would be a guess from its name. Where groups are
  written they decide, not the older category.
- A mark counts only as its own format writes it: the exact key, the exact value, and only in the versions that have it.
  A mark that cannot be read means shipped, and the rest of the file is still read.
- The project file decides over the lock file. What `package.json`, `pyproject.toml`, `Pipfile`, `composer.json`, a
  workspace in the lock file or pnpm's own list names outside development is shipped. When the project file is there and
  cannot be read as its own tool reads it, no mark counts, nor does one in a lock file with folders or values written in a
  way the package manager does not write. What a shipped package needs in turn is not worked out again: the lock file says it.
- A known exploited flaw, or an id or alias that starts with `MAL-`, is never `development`.
- A finding set aside for another reason stays in that count and is not counted again as development.
- The project's VEX summary counts development findings as before.

Built: `Dependency.Dev` and `ShipUsed` in `src/deps`; `Finding.Development`, `Package.Development` and
`Package.DevelopmentFindings` in `src/query`; new fields only in `proto/ahto/security/v1/security.proto`
(`development`, `development_by_severity`, `development_findings`); the counts in `src/source/posture.go`; text in
`cli/security.go`; the Security pages and Home in `ui/app`; a section in `docs/security.md`.

Tests: `TestParseDevMarks` (each format), `TestDevelopmentFindings` (a fake feed, a lock file with a development-only,
a both-ways, a known exploited, a malware and a shipped package; posture, findings, facets and packages agree),
`TestSecurityDevelopmentText`, and two tests in `ui/app/test/security-data.test.ts`.

Speed (Apple M4 Pro, three runs, against commit 21e7a896): the version match, `Grade` and the package-lock parse keep the
same bytes and allocations per operation (`BenchmarkMatchDependencies` 4.58 MB and 50459; `BenchmarkGrade` 164 MB and
45; `BenchmarkParsePackageLock` 781 kB and 1066, with exact keys 844 kB and 1068). Time per operation was not higher; the machine was not quiet enough to
claim a gain.

Sizes on a real repository (2026-12-28, nodejs/node at c81ac642, its six `package-lock.json` files against a saved
answer of 131 findings, computed with `deps.Parse` outside a gateway): 62 counted (2 critical, 28 high, 25 medium, 7
low) and 69 more in development tools (3 critical, 30 high, 28 medium, 8 low).

Seen in a running gateway (2026-12-29): a sample project with one shipped package and three development-only ones, by
`GetPosture` and on the Overview, Findings and Dependencies pages. All say 9 findings counted and 26 more in development
tools (7 critical, 13 high, 5 medium, 1 low). The mark in the dependency table was cut off and now wraps.

Not in this change: the findings in the self review carry no development mark. The rows per repository on Home show the
shipped count only.

## Addition (2026-12-29): a fault of a reader is an error of its file

Diagram: none (one function changed, no part is new)

Decided: when a manifest reader fails in a way it did not foresee, that manifest is listed with "could not be read", as one
it cannot parse. The other manifests of the repository, and the other repositories, are read as before. Built in `Parse`
(`src/deps/deps.go`); the reader of `Cargo.lock` takes the name of a dependency without splitting the line into fields.
The log names the file, the kind of fault and the place in the code, never what the file holds.
Test: `TestParseFaultIsAnError`.

## Addition (2026-12-29): the findings check says what was not read

Diagram: art-725dfe1c0a27fb0648a8 (artifacts/diagrams/findings-check-says-what-was-not-read.json)

Asked: the findings check names what was not read.

Decided:
- While a manifest of the product was not read, or there are more than `MaxManifests`, the findings check is at best "watch".
  Its reason says how many: "1 manifest could not be read". With no finding its answer is "Not all packages checked". A
  finding still counts, and may make the check worse.
- The grade for API clients is then not A but unspecified, as with old advisory feeds. Every other grade stays.
- A manifest outside the product (a test, an example) does not count here, by the rule that sets its findings aside.
- `pnpm-lock.yaml` version 5 (pnpm 6 and 7) writes the peers after an underscore: `/react-dom/17.0.2_react@17.0.2`. The
  package is `react-dom` 17.0.2, in the list of packages and in what the project names. An entry for a folder (`file:`) is
  not a package, and the host of another registry before the name is not part of it.
- A file is read as its own tool reads it: every YAML document of a `pnpm-lock.yaml` (pnpm writes one of its own for
  `configDependencies`), and a requirements file in the encoding its byte order mark names, as pip does. A Git LFS pointer
  and a file with a merge conflict in it count as not read, in every format.
- A `package-lock.json` of version 1 is decoded once, whatever the depth of its tree.

Built: `Analysis.unread` in `src/query/analysis.go`, `findingsCheck` in `src/query/posture_status.go`, `pnpmLock`, `pnpmKey` and
`parseRequirements` in `src/deps/parse.go`, `notItself` in `src/deps/deps.go`. Tests: `TestUnreadManifest`,
`TestParsePnpm5Peers`, `TestParseReadsWhatTheToolReads`. The lock files of vuejs/core 3.2.45, vitejs/vite
3.2.0 and @sveltejs/kit 1.0.0, all version 5.4, read on 2026-12-29: every package has its own name and version.

## Addition (2026-12-29): a sync downloads before it locks the lake

Diagram: art-1fc1505a284bea6eae00 (artifacts/diagrams/advisory-feeds-are-downloaded-before-the-lock.json)

On a new gateway the first sync of the advisory feeds held the lake's write lock while it downloaded. A crawl by the command line
does not wait for that lock by default (`lake.lock_timeout: 0`), so for this time the first `ahto crawl` ended with "another
ahto process is writing this lake", and a crawl by the gateway waited. Found on 2026-12-29 on a new lake: refused for more than
30 s, until the test stopped.

`advisory.Download` now gets the feeds into `feeds/` with no lake open, and `advisory.Sync` takes what it got and holds the lock
only to read the copies and write the tables. The first sync, `SyncAdvisories` and `ahto security sync` all go this way.

- *Two syncs at the same time* take turns to download (`feeds/download.lock`), and the second gets "not modified". The lake's lock
  did that before. A copy and its ETag are two files, so two downloads at once could leave the old copy under the new ETag.
- *A feed that could not be got* and has no copy is looked for once more when the lake is locked: another sync may have got it since,
  and a sync replaces the tables whole.
- *`ahto security sync` while another process writes* now downloads and then says that the lake is locked; before it said so at once.
  The copies are kept, so the next one is quick.
- *The progress* names all downloads first and then each feed as it is read. The phases have the same names.

With the real feeds on a new gateway (359 MB, 320,570 advisories, four processors, load average about 20) the download took 102 s and
storing them 14 s. Three crawls during the download were taken. **In those 14 s a crawl by the command line is still refused**, where it was
refused for all 116 s before. `ahto deps sync` still asks its registries while it holds the lock.

**Tests**: `TestFirstSyncDownloadsBeforeTheLock` holds a feed back, crawls a new commit meanwhile, and finds the feed's rows after it.
`TestFailedDownloadThenAnotherSync` and `TestDownloadsTakeTurns` are the two syncs at the same time.

**Hot path**: none of a question's. A sync runs once at the first start and when it is asked for.

## Addition (2026-12-30): a new head scans only its new files

Diagram: art-efa13307bacb01a9bd80 (artifacts/diagrams/a-new-head-scans-only-its-new-files.json)

Asked (owner): find where a gateway loses time, and make it better without breaking anything else.

Found: a code scan is kept by commit, so each move of a default branch read and scanned every file of the new head. On a working
gateway (four processors, 11 repositories) about 30 scans in 4.6 hours took more than half a second, most of them 3 to 14 s on three
workers. Two heads next to each other differ in a few files.

Decided:
- `ScanCodeFrom` starts from the files of an earlier scan of the same repository. A file with the same path and blob is not read
  and not scanned again: `secscan.Scan` looks at nothing else. What the read decided is kept with the raw hits: the bytes, whether the file was
  binary or too big, whether it is a public certificate.
- What a hit becomes is worked out for each commit: severity in a test, counted or listed, set aside. That depends on other files
  too: a new test that names a key sets the key aside while the key's blob stays the same.
- A read that failed is not kept. `ahto security` starts from nothing, as before.
- `keptCode` in `src/source/posture.go` holds one value per repository, the files of its head's last scan, 32 MB for all of them. One entry per
  file would not do: a scan goes through all paths in order, and a cache smaller than a repository would drop each one just before
  its turn. The scan of an older commit starts from the head's files and does not take their place. It is in memory only, so a
  start scans each head once.
- A file is kept as 16 bytes of a hash of its blob id and path, not as the two strings.
- The bound of 32 MB holds during a scan too: once the hits weigh more, the scan stops keeping them and gives nothing to the next one.
  Counted hits (`unsafe` and the like) have no limit in a file, and before this change they went away with it.

Measured (2026-12-30, linux/amd64, eight processors, blobs in memory, load average 5 to 9, three rounds that took turns with main 76ba66fa):

| Repository | Scan | main | now |
|---|---|---|---|
| golang/go, 14,892 files, 96 MB | first | 3.04 to 3.06 s, 182 MB | 3.02 to 3.05 s, 184 MB |
| | next head | 3.07 to 3.10 s, 182 MB, 172,000 allocations | 0.82 to 0.84 s, 16 MB, 134,000 allocations |
| tokio, 900 files, 7 MB | first | 152 to 157 ms, 26 MB | 148 to 154 ms, 26 MB |
| | next head | 148 to 155 ms, 26 MB | 65 to 69 ms, 1.5 MB |

The estimated weight of the kept files is 2.8 MB for golang/go and 0.2 MB for tokio.

In a running gateway on a busy Mac with ahto's own repository, three commits each: the security work after a commit took 1.9 and 2.0 s on main (the
third did not end before the measurement did) and 0.16 to 0.18 s now.

**Tests**: `TestScanCodeFrom` compares every field with a scan of every file over an edit, a rename, a delete, a file that turns binary
or too big, a new test that names a key, changed review notes, a move back to an older commit and a rewritten branch. It fails when the key
leaves out the path, when Aside is kept with the file and when kept hits are not passed on. `TestScanCodeKeepsNoMoreThanTheBound` has 300,000
counted hits. `TestScanCodeFromFailedRead` and
`TestCodeScanKeepsTheHeadsFiles` are the failed read and the gateway. `TestScanCodeFromHistory` does the same comparison over the
last 40 heads of the repository `AHTO_BENCH_REPO` names: the same answers for tokio, and for golang/go with its last 60 trees on a history of
their own; a scan read 1 to 18 blobs of 900 and 35 to 157 of 14,927.

**Hot path**: the security warm-up after a commit, and the first question about a new head. No question reads more than before.
