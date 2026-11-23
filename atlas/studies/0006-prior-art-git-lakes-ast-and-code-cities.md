---
kind: study
number: 6
title: Prior art for a git lake with full syntax trees and a code city
status: done
date: 2026-11-23
public: false
summary: "Web search of 2026-11-23 for open source tools that do what ahto does. Many tools do one or two parts: SQL over git, ASTs in DuckDB, symbol history or a code city that replays history. None found does all of it in one local open source binary. The closest are gitbase (dead) and the pair of DuckDB extensions duck_tails and sitting_duck."
---

## What was asked

The owner asked on 2026-11-23 whether something like ahto already exists as open source, to
the extent ahto is open source today. ahto here means all of these together:

- a lake of Parquet tables over every git object in the full history, queried with DuckDB;
- the full syntax tree of every file version stored (`syntax_nodes`, RFC 0004 Phase 3), with
  symbols, imports, calls and comments;
- a local gateway that serves the lake over gRPC, MCP, REST and more (RFC 0002, RFC 0005);
- a code city that replays the history in time (RFC 0006);
- one binary, no server, no account.

## Method

Seven web searches on 2026-11-23 (standard mode), then reading the result pages' summaries.
No repository was cloned or run. Star counts, activity and licences were not checked.

## What was found

### SQL or DuckDB over git history, no syntax trees

| Project | What it does | Missing next to ahto |
|---|---|---|
| [duck_tails](https://github.com/teaguesterling/duck_tails) (DuckDB community extension) | `git_log()`, branches, tags and files at any revision through `git://` URLs, on libgit2 | no lake on disk, no syntax trees by itself |
| [git2duck](https://github.com/dariusgm/git2duck) (Rust DuckDB extension) | commits, line metrics, branches, tags | no objects or trees, no syntax |
| [mergestat-lite](https://github.com/mergestat/mergestat-lite) (was askgit) | SQL over git, on SQLite | no syntax, no stored lake |
| [git-history](https://github.com/simonw/git-history), [git-logger](https://github.com/LVG77/git-logger) | the history of one file, or a log, into SQLite or DuckDB | narrow |

### Syntax trees in SQL, no history

[sitting_duck](https://duckdb.org/community_extensions/extensions/sitting_duck) (same author as
duck_tails) parses source code with tree-sitter (25 or more languages) and returns the syntax
tree as rows: `FROM read_ast('src/**/*.py')`. It is the closest thing to `syntax_nodes`.
Together with duck_tails a person could, in principle, read files at a revision and parse
them. No source found that does this, and it would parse again on every query rather than
store the trees once per blob.

### Syntax trees and history together

- [gitbase](https://www.github.com/src-d/gitbase) from source{d}: SQL over git repositories
  over the MySQL protocol, with Babelfish's universal syntax trees as functions. This is the
  closest earlier project. source{d} closed; its Engine repository is marked discontinued.
  The archive flag of the gitbase repository itself was not confirmed. RFC 0004 already
  records it as dead.
- [Boa](https://design.cs.iastate.edu/papers/TOSEM-15) (Iowa State): syntax trees across full
  histories, mostly Java, as research infrastructure that people query through hosted
  datasets. Not a local tool.
- [World of Code](https://arxiv.org/pdf/2010.16196) and
  [Software Heritage](https://arxiv.org/pdf/2307.15709): archives of the world's code at
  object level, with dependencies and graphs. No stored syntax trees found.

### Symbol history

- [ohara](https://vss96.github.io/ohara/print.html): indexes commits, diffs and symbols and
  serves them over MCP. The nearest to the gateway plus symbols.
- [tokensave](https://docs.rs/crate/tokensave/6.4.4/source/src/blame_engine.rs): blame per
  symbol.
- A 2026 TU Wien thesis visualizes symbol level changes across versions
  ([Mategka](https://repositum.tuwien.at/bitstream/20.500.12708/227281/1/Mategka%20Andre%20-%202026%20-%20Visualization%20of%20Symbol-Level%20Code%20Changes%20Across%20Version..pdf)).

### Code cities and history replay

- Replay of history: [Holy Graph](https://github.com/cdliai/holy-graph) replays
  `git log --numstat` commit by commit in 3D (files as points, not a city);
  [mindwalk](https://github.com/cosmtrek/mindwalk/pull/3) has a history mode in an open pull
  request.
- Cities, mostly of one snapshot: [CodeCharta](https://github.com/maibornwolff/codecharta),
  [thalida codecity](https://github.com/thalida/codecity),
  [RepoVerse](https://discourse.threejs.org/t/repoverse-turning-a-github-repo-into-a-navigable-3d-city/93702),
  [Git City](https://sites.duke.edu/ddmc/2026/04/13/we-built-this-github-city-on-rock-and-roll/),
  and a Code City whose time travel is only planned.
- [GitLab Orbit](https://docs.gitlab.com/orbit/) is a code and SDLC graph of the default branch
  only, with no history.

### Code intelligence for agents over MCP (second search, 2026-11-23)

The owner then asked whether adding agents makes ahto unique. It does not, on its own: this is
the most crowded part.

- [GitLab Orbit Local](https://docs.gitlab.com/orbit/local/) (open source,
  [repository](https://github.com/gitlabhq/orbit-knowledge-graph), general availability
  announced 2026-10-29): parses a local repository into a code graph in a local DuckDB file,
  needs no account, and serves `run_sql`, `get_graph_schema` and `index` over MCP
  ([MCP docs](https://docs.gitlab.com/orbit/local/access/mcp/)). Its docs say it indexes the
  default branch only, so it has no history. The closest match to ahto plus agents.
- [Pecorino](https://mcpservers.org/servers/lechibang-1512/pecorino): an MCP server with git
  history statistics in DuckDB and tree-sitter symbols.
- Fledgling: DuckDB SQL views over code, git and docs, served as MCP tools for agents
  (named in a search summary; no page of its own was opened).
- Local MCP code indexes with symbols and some git change data, on other stores:
  [GitCortex](https://docs.rs/gitcortex/0.3.0/gcx/) (tree-sitter on every commit, KuzuDB),
  [Srclight](https://mcpservers.org/servers/srclight/srclight) (SQLite),
  [Codanna](https://raw.githubusercontent.com/bartolli/codanna/HEAD/README.md),
  [Qartez](https://mcpservers.org/servers/kuberstar/qartez-mcp),
  [Sverklo](https://cdn.jsdelivr.net/npm/sverklo@0.29.3/README.md),
  [jcodemunch-mcp](https://github.com/SquareandCompass/jcodemunch-mcp).

None found stores every object of the full history with a syntax tree for every file version.
They index the working tree or the default branch, plus commit statistics.

### Closed tools

Sourcegraph, CodeQL, Glean and GitHub's own code navigation index code and some history, but
they are not local, single binary open source, so they are out of scope for the question.

## Conclusion

No single open source tool found does all of ahto's parts in one local binary: a full history
Parquet and DuckDB lake, stored syntax trees and symbols for every version, a gateway, and a
city in time. Each part exists somewhere:

- the lake idea: duck_tails, mergestat, gitbase;
- syntax trees in SQL: sitting_duck, gitbase with Babelfish, Boa;
- symbols over history with MCP: ohara;
- history replay in 3D: Holy Graph.

What looks new is the combination, and storing every version's syntax tree once per blob so
the questions are plain SQL over files on disk. The city's time-lapse on its own is not new.
Serving the lake to agents is not new either (GitLab Orbit Local, Pecorino): what is new for
agents is the depth of history they can ask about, not the MCP door.

## Gaps

- gitbase's archive flag, and the licences and activity of every project above, were not
  checked.
- The search can miss projects; "none found" is not "none exists".
- duck_tails plus sitting_duck is the most likely thing someone will point to. A spike that
  measures it on golang/go against ahto would settle how far apart they are.
