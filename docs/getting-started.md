# Getting started

This page takes you from a checkout to a first answer: build ahto, crawl a repository, ask
it a question in SQL and open the web app.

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
mise run build        # writes dist/ahto and dist/ahto-engine
./dist/ahto doctor    # checks Git, the lake directory and DuckDB
```

You need Git 2.42.0 or newer on your `PATH` and a C compiler: the engine uses cgo for
DuckDB and the tree-sitter grammars. `ahto doctor` says what is missing or too old.

The build writes two binaries. `ahto` is the command you run: it starts in a few
milliseconds and answers a file listing it has cached on its own. Every other command runs
in `ahto-engine`, the binary with DuckDB and the parsers, which `ahto` starts with the same
arguments. Keep them in the same directory.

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

After it publishes, a crawl also derives the read models and parses the new source files
([parsing](parsing.md)), so the symbols and the call graph are there when it ends.

## Choosing what to crawl

By default ahto crawls the default branch. Flags choose more:

```sh
ahto crawl --all-branches <url>              # every branch
ahto crawl --branch 'release-*' <url>        # branches matching a glob
ahto crawl --tag 'go1.23.*' <url>            # tags matching a glob
ahto crawl --depth 1 <url>                   # only the newest commit; a later full crawl fills in the rest
ahto crawl --dry-run <url>                   # list the refs it would crawl, fetch nothing
ahto crawl --no-parse <url>                  # leave the parse stage out of this crawl
ahto crawl ~/src/my-project                  # a local repository
```

`ahto crawl --help` lists every flag. Several URLs in one command are crawled one after
another. For a repository that needs a login, see [private repositories](private-repositories.md).

## A first question

```sh
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto files                        # the files on the default branch
ahto history README.md            # the commits that changed a file, newest first
```

[Querying](querying.md) has the tables, the macros and the output formats.

## The gateway and the web app

```sh
ahto serve                        # the gateway on http://127.0.0.1:8080
mise run dev:all                  # the gateway, then the web app on http://127.0.0.1:8081
```

`serve` runs the gateway on one port, on 127.0.0.1 only, with no authentication (unless
the node is an authority member; see [security](security.md)): MCP for
coding agents, and REST, gRPC, JSON-RPC, GraphQL and more for programs.
[The gateway](gateway.md) explains each surface. To give a coding agent the lake as MCP
tools, point it at `http://127.0.0.1:8080/mcp` while `serve` runs (`mise run mcp:add` does
that for Claude Code).

The web app (code browser, 3D city, SQL workbench, security pages and these docs) talks to
the gateway. `mise run ui:setup` installs its packages once; `mise run dev:all` then starts
both and stops both on Ctrl-C.

A public demo with Linux, Go, Rust, PHP and Node runs at <https://demo.ahto.dev>.
