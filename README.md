<!-- private:start -->
<p align="center">
  <img src="docs/images/logo.svg" alt="" width="88">
</p>
<!-- private:end -->

# ahto

ahto is Git analytics that runs on your machine. Point it at a repository: it keeps the
whole history on your disk and tells you and your coding agents who changed what, and where
the risk is.

**Every commit, queryable. On your machine.**

`No account` · `No server` · `Nothing uploaded` · `Parquet on your disk` · `DuckDB inside`

**[Try the live demo](https://demo.ahto.dev)**: Linux, Go, Rust, PHP and Node, 2.19 billion
rows in 34 tables. More at [ahto.dev](https://ahto.dev).

<!-- private:start -->
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-linux-city.webp">
  <img src="docs/images/light-linux-city.webp" alt="The history of the Linux kernel as a 3D city in the ahto web app">
</picture>
<!-- private:end -->

Status: a private preview of the CLI. Commands, tables and settings can still change.

## Quick start

You need Git 2.42.0 or newer, a C compiler and [mise](https://mise.jdx.dev). There is no
packaged release yet, so build it from a checkout of the source:

<!-- private:start -->
```sh
git clone https://github.com/0x19/ahto && cd ahto
```
<!-- private:end -->

```sh
mise install                                # the tools, then builds dist/ahto
./dist/ahto crawl https://github.com/golang/example
./dist/ahto query sql "select author_name, count(*) as commits
                       from commits group by 1 order by 2 desc limit 10"
./dist/ahto serve                           # the gateway on http://127.0.0.1:8080
```

[Getting started](docs/getting-started.md) walks through it, with the web app and how to
give a coding agent the lake.

## What you get

- **The whole history as tables.** Every commit, tree, blob, tag and ref, written as Parquet
  and read with the DuckDB engine inside the binary. A second crawl adds only what is new
  ([querying](docs/querying.md), [the lake](docs/lake.md)).
- **Code that is understood, not only stored.** Source files are parsed into symbols,
  imports, calls and syntax trees, once per distinct file ([parsing](docs/parsing.md)).
- **Risk at any commit.** Advisories from OSV, CISA KEV and EPSS sit next to your code and
  meet its pinned packages; a scan adds the secrets, dangerous calls and sensitive files
  ([security](docs/security.md)).
- **One port for people and agents.** `ahto serve` answers MCP for coding agents, and REST,
  gRPC, JSON-RPC, GraphQL, WebSocket and MQTT for programs ([the gateway](docs/gateway.md)).
- **A web app to look around.** A code browser, a 3D city of the repository, a canvas, a SQL
  workbench and the security pages.

<!-- private:start -->
<table>
  <tr>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-go-query.webp">
        <img src="docs/images/light-go-query.webp" alt="The SQL workbench on golang/go">
      </picture>
    </td>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-go-canvas.webp">
        <img src="docs/images/light-go-canvas.webp" alt="The canvas on golang/go, with its recent commits and people">
      </picture>
    </td>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-go-security.webp">
        <img src="docs/images/light-go-security.webp" alt="The security page of golang/go">
      </picture>
    </td>
  </tr>
  <tr>
    <td align="center">SQL workbench</td>
    <td align="center">Canvas</td>
    <td align="center">Security</td>
  </tr>
</table>
<!-- private:end -->

## Languages

Go with Go's own `go/parser`; Rust, C, C++, JavaScript, TypeScript, Python, Java, PHP,
Solidity, Cairo, FunC, Circom, Tact, Move and Sway with tree-sitter. Noir only in a build
with `-tags noir`. [Parsing](docs/parsing.md#languages) has the file extensions.

## More

| Page | What is there |
|---|---|
| [Getting started](docs/getting-started.md) | install, a first crawl, a first question, the web app |
| [Querying](docs/querying.md) | the query commands, macros, functions and every table |
| [Parsing](docs/parsing.md) | languages, the parsing tables, when files are parsed again |
| [Private repositories](docs/private-repositories.md) | ssh, https logins, `ahto login`, how a token is kept safe |
| [The lake](docs/lake.md) | where it lives, looking after it, reading it with other tools |
| [Configuration](docs/configuration.md) | where settings come from, public mode, every lake key |
| [Commands](docs/commands.md) | every command and global flag |
| [Security](docs/security.md) | the advisory feeds, findings, and how ahto keeps itself safe |
| [The gateway](docs/gateway.md) | its surfaces, calling an rpc, the source service |
| [Storage adapters](docs/adapters.md) | PostgreSQL, ClickHouse, DuckDB and Parquet, migrations |
| [Development](docs/development.md) | building, testing, the web app, the repository layout |
| [atlas/](atlas/) | design documents: what was asked, found, decided and built |

## Licence

ahto is licensed under the [Apache License 2.0](LICENSE). [NOTICE](NOTICE) lists the
third-party grammars and their licences. The Noir grammar is GPL-3.0, so it is compiled only
with `-tags noir`, and the binaries ahto ships leave it out
([ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
