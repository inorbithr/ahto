# ahto

ahto reads Git repositories into a local data lake you can query with SQL.

Point it at a repository URL or a local path. It keeps a bare mirror, reads every commit,
tree, blob, tag and ref, and writes them as Parquet tables. Run it again and it adds only
what is new. Then ask questions in SQL, through the DuckDB engine built into the binary:
who changed what, when, and how a repository grew.

It runs on your own machine, as one binary, with no server and no account. ahto also has a
local gateway that serves gRPC services as MCP tools, REST, JSON-RPC, GraphQL and more
([the gateway](docs/gateway.md)).

Status: a prototype. Commands, tables and settings can change.

## Contents

- [Install](#install)
- [First crawl](#first-crawl)
- [Choosing what to crawl](#choosing-what-to-crawl)
- [Asking questions](#asking-questions)
- [Private repositories](#private-repositories)
- [The lake](#the-lake)
- [Commands](#commands)
- [Configuration](#configuration)
- [Security](#security)
- [More](#more)

## Install

There is no packaged release yet, and the source is not public yet. Build it from a checkout
of the source:

<!-- private:start -->
```sh
git clone https://github.com/0x19/ahto && cd ahto
```
<!-- private:end -->

```sh
mise install          # Go and the build tools at the pinned versions (https://mise.jdx.dev)
mise run build        # writes dist/ahto
./dist/ahto doctor    # checks Git, the lake directory and DuckDB
```

You need Git 2.42.0 or newer on your `PATH` and a C compiler (the build uses cgo for
DuckDB). `ahto doctor` says what is missing or too old.

## First crawl

```sh
ahto crawl https://github.com/golang/example
```

```text
REPOSITORY                 STATUS     REFS  COMMITS  TREES  BLOBS  TAGS  SNAPSHOT
github.com/golang/example  published  1     76       225    220    0     480ac9e41e15
```

That took about 2 seconds. Run the same command again and the status is `unchanged`, with 0
new objects. A crawl that is stopped halfway leaves the lake as it was before the crawl.

## Choosing what to crawl

By default ahto crawls the default branch. Flags choose more:

```sh
ahto crawl --all-branches <url>              # every branch
ahto crawl --branch 'release-*' <url>        # branches matching a glob
ahto crawl --tag 'go1.23.*' <url>            # tags matching a glob
ahto crawl --depth 1 <url>                   # only the newest commit; a later full crawl fills in the rest
ahto crawl --dry-run <url>                   # list the refs it would crawl, fetch nothing
ahto crawl ~/src/my-project                  # a local repository
```

`ahto crawl --help` lists every flag. Several URLs in one command are crawled one after
another.

## Asking questions

```sh
ahto query tables                            # every table with its files, rows and bytes
ahto query sql "describe commits"            # the columns of a table
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto query sql -o csv "select commit_oid, message from commits" > commits.csv
ahto query schema commits                    # the columns of a table, with what each one means
ahto query file report.sql                   # run the SQL in a file
ahto query explain "select ..."              # the plan of a query, with rows and time per step
ahto query export --format parquet --out authors.parquet "select ..."   # json, csv, parquet or arrow
```

Four macros save the joins most questions need:

| Macro | Gives | Columns |
|---|---|---|
| `files_at(tree_oid)` | the files under a root tree, as `git ls-tree -r` | `path`, `mode`, `kind`, `oid` |
| `head_tree(repo_id)` | the root tree of the default branch in the last crawl (one value) | |
| `head_files(repo_id)` | `files_at(head_tree(repo_id))` | `path`, `mode`, `kind`, `oid` |
| `commits_of(repo_id)` | the commits a repository reaches | the columns of `commits` |

`kind` is `file`, `exec`, `symlink`, `gitlink` or `other`; `oid` is the blob, or the commit
of a gitlink; `path` is NULL when it is not valid UTF-8. SQL sent to the gateway (the SQL
workbench, functions, Arrow) refuses `files_at` and `WITH RECURSIVE`: DuckDB does not hold
a recursive walk to the memory limit, and one old linux tree took more than 5 GB in 5
seconds. Use `head_files`, or the files API at a commit, which walks one level per query.
The local `ahto query` commands still run them. For example:

```sh
ahto query sql "select path from head_files((select repo_id from repositories limit 1))
                where path like '%.go' order by path"
```

`ahto inspect <object id | HEAD | ref>` shows one commit, tree, blob or tag, like
`git cat-file -p`.

Two commands answer the common questions without SQL:

```sh
ahto files                        # the files on the default branch: path, mode, object id, language
ahto files --at v1.2.0 cmd/       # under cmd/ at a tag, branch or full commit or tree id
ahto history README.md            # the commits that changed a file or directory, newest first
```

`history` follows first parents, like `git log --first-parent --no-renames -- <path>`. Both
pick the only repository in the lake, or take `--repo`.

Every command prints a table by default; `-o json`, `-o jsonl` and `-o csv` give machine
output.

The tables, in short:

| Table | One row per |
|---|---|
| `repositories`, `remotes` | repository, and each URL it was crawled from |
| `crawl_runs`, `snapshots` | crawl, and each distinct state of a repository's refs |
| `refs`, `ref_updates` | ref in a snapshot, and each time a ref moved |
| `commits`, `commit_parents` | commit (author, committer, dates, message), and each parent link |
| `repo_commits` | commit a repository reaches |
| `tags` | annotated tag |
| `trees`, `tree_entries` | directory, and each file or directory in it |
| `blobs` | file content (size and line count; the bytes stay in the mirror) |
| `blob_contents` | text of a file that is valid UTF-8, has no NUL byte and is at most 1 MiB |
| `changes` | file a commit added, changed or deleted, against its first parent |
| `file_versions` | file at a version: language and vendor, generated, test and docs flags |
| `submodules`, `languages` | submodule in `.gitmodules`, and each known language |
| `tree_files` | file under the root tree of a crawled ref tip (a read model) |
| `path_changes` | row of `changes`, sorted by path, with its author, subject and blob facts (a read model) |

The read models are derived from the tables above, so the code browser reads one table for
a tree or a history. A crawl brings them up to date after it publishes, and
`ahto storage derive` does the same on its own.

Go files are parsed too, once per distinct blob, with Go's own `go/parser`:

| Table | One row per |
|---|---|
| `parse_status` | Go blob: parsed, parsed with syntax errors, or skipped (too large or generated) |
| `symbols` | declaration: function, method, type, struct, interface, variable, constant or field, with its signature, body hash and doc |
| `imports` | import of a file, with its alias |
| `symbol_refs` | identifier that uses a name, resolved to its declaration in the same file when it can be |
| `calls` | call, with its callee, how it resolved and the declaration it is inside |
| `comments` | comment, with the declaration it documents and whether it is a directive |
| `syntax_nodes` | node of the raw syntax tree; the `syntax_tree` view gives each node its index, parent and offsets |

A crawl parses the new Go blobs after it derives the read models, and `ahto parse [--repo]`
does the same on its own. `crawl --no-parse` leaves the parse stage out for one crawl, and
`lake.parse.enabled: false` for every crawl; `ahto parse` catches up later.

A blob is parsed once, and parsed again only in two cases:

- **Automatically, when ahto's extraction changes.** Each `parse_status` row records the
  extraction version that wrote it (the last word of `parser`, such as `v1`). When a newer
  ahto extracts more or differently, the next crawl or `ahto parse` parses every blob an
  older version parsed and drops its old rows, in the same publish. Nothing has to be
  dropped by hand.
- **On purpose, with `ahto parse --rebuild`.** It parses every Go blob again, whatever
  version parsed it, and replaces its rows. Use it after a crash or an interrupted run you
  do not trust, on a lake whose parsing tables look wrong, after changing
  `lake.parse.max_bytes` or `skip_generated`, or to write the tables anew. It takes
  `--repo` (only the blobs of those repositories), `--no-syntax-nodes` and
  `--lock-timeout` like the rest of `ahto parse`.

Either way the new rows and the dropped ones are published together, so a blob never
counts twice. `ahto parse` reports how many blobs it parsed again as `reparsed`.

`syntax_nodes` is by far the largest of them, and it is on by default
(`lake.parse.syntax_nodes`). For the whole history of golang/go (191,272 distinct Go blobs,
6.90 GB of source) it is 1.04 billion rows and 3.1 GB on disk, out of 4.84 GB for all the
parsing tables, and it adds 18 to 28 s to a parse that takes 30 s without it (Apple M4 Pro,
14 cores, measured 2026-11-23). `--no-syntax-nodes` on `crawl` or `parse` leaves it out for
one run, and `ahto inspect --ast <ref>:<path>` and the `GetSyntax` rpc then parse the file
again when asked. `ahto storage status` shows its size.

The full list of columns, and the tables still to come (other languages, cross-file symbol
resolution), is in [RFC 0004](atlas/rfc/0004-ahto-source-intelligence.md).

## Private repositories

An ssh remote (`git@github.com:org/repo.git`) uses your ssh keys and agent, as `git` does.

An https remote that asks for a login gets one from the first of these that has it:

1. the URL itself (`https://user:token@host/org/repo`; better kept out of shell history);
2. `lake.git.credentials` in the config, for a host and an optional path;
3. the `GH_TOKEN` and `GITHUB_TOKEN` variables (github.com, `GITHUB_SERVER_URL`, `*.ghe.com`),
   `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` (`GH_HOST`), `GITLAB_TOKEN`
   (gitlab.com or `GITLAB_HOST`) and `CI_JOB_TOKEN` (the GitLab CI server);
4. your git credential helpers (macOS keychain, Git Credential Manager, libsecret, `store`,
   `gh auth setup-git`), asked with `git credential fill` and prompts off;
5. `gh auth token` and `glab config get token` for that host.

Sources 3 to 5 are read from your machine; `lake.git.local_logins: false` turns them off,
for a server that should use only its config. A login the remote refuses moves on to the
next source. ahto never prompts and never writes to a helper on its own.

```sh
ahto login github.com                          # what each source holds (never the token)
ahto login https://git.example.com/org/repo    # also check the remote takes it
ahto login --with-token git.example.com < token.txt   # keep a token in your credential helper
```

For a server or CI, name the token in the config. The password is a secret: `env`, `file`
or `command` (the first line it prints, for a vault or a password manager):

```yaml
lake:
  git:
    credentials:
      - host: git.example.com
        path: /platform          # optional: only repositories under this path
        password: {env: GIT_TOKEN}
      - host: bitbucket.org
        username: x-token-auth   # the default user name is x-access-token
        password: {command: [op, read, "op://ci/bitbucket/token"]}
```

GitHub, GitHub Enterprise, GitLab (and self-managed), Gitea, Forgejo and Azure DevOps take a
token as the password with any user name; Bitbucket wants `x-token-auth` or your account name.
A token needs read access to the repository's contents; an organisation with SAML SSO also
wants the token authorized for it.

## The lake

The lake is a directory, by default `~/.local/share/ahto/lake`. Use another with `--lake <dir>`
or `AHTO_LAKE_DIR`.

```sh
ahto storage status          # size of the tables, the mirrors and the index
ahto repo list               # the repositories in the lake
ahto repo show <repository>  # its remotes, refs and last crawls
ahto repo rm <repository>    # remove it (its shared objects stay until a later gc)
ahto storage gc              # delete what removed repositories left behind
ahto storage compact [table] # merge small files; with no table, those with more than 64 files
ahto storage verify          # check every file, row count and id index of the lake
```

The tables are plain Parquet files under `data/`, so DuckDB, Python or any other Parquet
reader can read them too. Only one crawl writes to a lake at a time: a second one exits with
code 75, or first waits as long as `--lock-timeout` says.

## Commands

| Command | What it does |
|---|---|
| `crawl` | fetch repositories and add them to the lake |
| `login` | show, check or keep the login for an https remote ([private repositories](#private-repositories)) |
| `files`, `history` | the files at a ref, and the commits that changed a path |
| `inspect` | one commit, tree, blob or tag; `--ast <ref>:<path>` the syntax tree of a Go file |
| `parse` | parse the Go files a crawl has not parsed yet into the parsing tables; `--rebuild` parses them all again |
| `query sql`, `query file`, `query tables`, `query schema`, `query explain`, `query export` | SQL over the lake, its tables and columns, query plans, and export to a file |
| `repo list`, `repo show`, `repo rm` | the repositories in the lake |
| `storage status`, `storage compact`, `storage gc`, `storage verify`, `storage derive` | the lake on disk, and its read models |
| `doctor` | check Git, the lake and DuckDB |
| `version` | the versions of ahto, Go, Git, DuckDB and the lake schema |
| `config` | print the settings in effect |
| `serve`, `mcp-tools` | run the [gateway](docs/gateway.md), with the lake as the [source service](docs/gateway.md#the-source-service) for a code browser, its workbench boards (file stats, authors, upkeep, blame, read-only SQL) and agents, or print its MCP tools |
| `migrate` | schema migrations of configured databases ([adapters](docs/adapters.md#migrations)) |

`ahto <command> --help` shows the options of each.

## Configuration

Settings come from five places; a later one wins:

1. the defaults of the environment (`development`, `test`, `staging`, `production`; `--env`);
2. YAML files (`--config`, repeatable; a directory is read as `base.yaml`,
   `<environment>.yaml`, `local.yaml`);
3. the saved settings file (`AHTO_SETTINGS_FILE`, else `~/.config/ahto/settings.yaml`), which
   the settings page writes;
4. `AHTO_*` variables (`log.level` is `AHTO_LOG_LEVEL`);
5. flags.

`GET /v1/settings` lists every setting with its value, default and source. `POST
/v1/settings` with `{"values": {"log.level": "debug"}}` saves to the saved file. All the
values are checked first, and one bad value saves nothing. `log.level` and `log.format`
apply at once. Every other key applies after a restart. A key that a variable or a flag
sets is locked, and so are `env`, `public`, `protocol.allow_remote`, secrets and maps.
A public gateway refuses every save ([RFC 0011](atlas/rfc/0011-settings-saved-from-the-ui.md)).

`public: true` (`AHTO_PUBLIC=true`) is public mode, for a gateway other people reach. A
query DuckDB refuses then says only its kind (`the query does not parse (parser error)`),
not DuckDB's message and where it points. Off by default, so on your own machine an error
says what is wrong and at which character. `GET /v1/base/info` reports it as `public`.
Email addresses are hidden from query answers in both modes.

A crawl writes each repository into one lake: the location that names the repository,
else the location with the longest organization that holds it, else `lake.dir`. `--lake`
given on the command line sends the whole crawl to that lake instead. Each location is a
whole lake of its own; read it with `--lake <dir>`.

`ahto config` prints the result. The lake's section:

```yaml
lake:
  dir: ~/.local/share/ahto/lake
  locations:               # other lakes for some repositories; the rest go to dir
    - dir: /Volumes/Disk0/ahto/lake
      repos: [github.com/torvalds/linux]   # these repositories
      orgs: [github.com/rust-lang]         # and every repository under these
  lock_timeout: 0s         # wait this long for another writer; 0 fails at once
  sync_interval: 5m        # the server syncs a repository with no interval of its own this often; 0 is off
  git:
    timeout: 1h            # per git command
    fsck: true             # check every fetched object
    allow_http: false      # plain http:// remotes
    allow_local: true      # local paths and file:// remotes
    local_logins: true     # tokens from your environment, credential helpers, gh and glab
    credentials: []        # logins for https remotes, see Private repositories
  parquet:
    compression: zstd
  content:
    scope: baseline        # which files fill blob_contents: those in the baseline commit's tree, all or none
    max_bytes: 1048576     # larger files are left out
  parse:
    enabled: true          # parse the new Go files after each crawl; --no-parse skips it once
    syntax_nodes: true     # store every syntax node in syntax_nodes; about 3.1 GB for golang/go
    max_bytes: 4194304     # larger Go files are skipped; at most 1 GiB
    skip_generated: true   # skip generated Go files
  derive:
    tag_trees: false       # also write tree_files for tags the crawl did not select, when their commit is in the lake; about 14,000 rows per golang/go tag
```

The gateway's settings are in [docs/gateway.md](docs/gateway.md#configuration), and the
database adapters' in [docs/adapters.md](docs/adapters.md).

## Security

- ahto runs `git` with a cleaned environment: no hooks, and no global or system Git config.
  Mirrors are bare, so nothing is checked out.
- A remote URL is never written to a log or the lake with its password or token in it.
- A login for an https remote reaches `git` through an inline credential helper that answers
  only for that remote's host, so a redirect to another host never gets the token. The token
  is passed in the environment of that one `git` process, never on its command line, and is
  never logged or printed, also not by `ahto login`. ahto keeps a token only when you run
  `ahto login --with-token`, and then in your own credential helper.
- The gateway has no authentication and listens only on 127.0.0.1 unless you set
  `protocol.allow_remote`. Do not do that on a network you do not trust.

To report a vulnerability, see `SECURITY.md`.

## More

- [docs/gateway.md](docs/gateway.md): the gateway, its surfaces and how to call an rpc.
- [docs/adapters.md](docs/adapters.md): the PostgreSQL, ClickHouse, DuckDB and Parquet
  adapters, and migrations.
- [docs/development.md](docs/development.md): building, testing and the repository layout.
- [atlas/](atlas/): design documents, with what was asked, found, decided and built.

## Licence

ahto is licensed under the [Apache License 2.0](LICENSE). [NOTICE](NOTICE) lists the
third-party grammars and their licences. The Noir grammar is GPL-3.0, so it is compiled only
with `-tags noir`, and the binaries ahto ships do not include it
([ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
