<!-- private:start -->
<p align="center">
  <img src="docs/images/logo.svg" alt="" width="88">
</p>
<!-- private:end -->

# ahto

**Every commit, queryable.**

ahto is a code intelligence engine that runs on your machine. Point it at a repository and
it copies the whole history to your disk as tables you can query with SQL, parses the code
into symbols, imports and calls, and matches its packages against security advisories. One
local port serves all of it to you, your programs and your coding agents.

`No account` · `No hosted service` · `Nothing uploaded` · `Parquet on your disk` · `DuckDB inside`

**[Try the live demo](https://demo.ahto.dev)**: Linux, Go, Rust, PHP and Node, 2.19 billion
rows in 35 tables. More at [ahto.dev](https://ahto.dev).

<!-- private:start -->
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-linux-city.webp">
  <img src="docs/images/light-linux-city.webp" alt="The history of the Linux kernel as a 3D city in the ahto web app">
</picture>
<!-- private:end -->

Status: open source and in active development. Commands, tables and settings can still
change between releases.

## Quick start

One line installs the newest release on Linux and macOS (amd64 and arm64). It checks the
binary against the release's `SHA256SUMS`, puts it in `~/.local/bin` and never uses sudo;
add `-s -- --claude` after `sh` to register it in Claude Code as well:

```sh
curl -fsSL https://ahto.dev/install.sh | sh
```

<!-- private:start -->
`ahto.dev/install.sh` redirects to the newest release's `get.sh`, so this line does the same:

```sh
curl -fsSL https://github.com/inorbithr/ahto/releases/latest/download/get.sh | sh
```
<!-- private:end -->

Later, `ahto upgrade` (or `ahto update`) replaces that binary with the newest release, with
the same `SHA256SUMS` check; `ahto upgrade --check` only says whether there is one. Restart a
running `ahto serve` afterwards.

To build ahto from source instead, you need three things:

- Git 2.42.0 or newer
- a C compiler (ahto uses cgo for DuckDB and the parsers)
- [mise](https://mise.jdx.dev)

<!-- private:start -->
```sh
git clone https://github.com/inorbithr/ahto && cd ahto
```
<!-- private:end -->

In the checkout, `mise install` is the only setup step. It installs the pinned tools, builds
ahto and puts it in `~/.local/bin` (it warns you if that directory is not on your `PATH`).
Then crawl a repository, ask it a question and start the gateway:

```sh
mise install
ahto crawl https://github.com/golang/example
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto serve      # then open http://127.0.0.1:8080: the web app, the API also below /api
```

[Getting started](docs/getting-started.md) walks through each step, opens the web app and
shows how to let a coding agent query the lake (the tables ahto keeps on your disk).

## What you get

ahto turns a repository's history into tables, parsed code and security findings on your own disk, and serves them on one local port.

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
- **Closed networks of your own machines.** Nodes find and admit each other by key, with a
  signed membership log, and people sign in with a device key or a passkey. Lake data does
  not move between peers yet ([networking](docs/networking.md), [identity](docs/identity.md)).
- **A task tree, checks and a debugger.** `ahto task` keeps your work as a tree, `ahto check`
  skips CI checks whose inputs did not change, and `ahto serve` takes OpenTelemetry traces
  and crashes and maps them to commits ([how to](docs/how-to.md), [checks](docs/checks.md),
  [debugger](docs/debugger.md)).
- **Agents that run from the gateway.** Claude, Codex and others can be run on your machine
  through the REST API; off by default ([agents](docs/agents.md)).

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
| [How to](docs/how-to.md) | short recipes with the commands to copy |
| [Querying](docs/querying.md) | the query commands, macros, functions and every table |
| [Parsing](docs/parsing.md) | languages, the parsing tables, when files are parsed again |
| [Private repositories](docs/private-repositories.md) | ssh, https logins, `ahto login`, how a token is kept safe |
| [The lake](docs/lake.md) | where it lives, looking after it, reading it with other tools |
| [Configuration](docs/configuration.md) | where settings come from, public mode, every lake key |
| [Commands](docs/commands.md) | every command and global flag |
| [Security](docs/security.md) | the advisory feeds, findings, and how ahto keeps itself safe |
| [The gateway](docs/gateway.md) | its surfaces, calling an rpc, the source service |
| [Storage adapters](docs/adapters.md) | PostgreSQL, ClickHouse, DuckDB and Parquet, migrations |
| [Networking and peers](docs/networking.md) | closed peer-to-peer networks: set one up, and what is not built yet |
| [Sign-in and recovery](docs/identity.md) | people, passkeys, the authority group, audit, guardians |
| [Agents](docs/agents.md) | running Claude, Codex and others from the gateway |
| [Debugger](docs/debugger.md) | OpenTelemetry in, crash reports, code mapped to commits |
| [Checks and the build cache](docs/checks.md) | `ahto check`, and a Go build cache |
| [Development](docs/development.md) | building, testing, the web app, the repository layout |
| [atlas/](atlas/) | design documents: what was asked, found, decided and built |

## Licence

ahto is licensed under the [Apache License 2.0](LICENSE), and the third-party grammars it uses keep their own licences. [NOTICE](NOTICE) lists them. The Noir grammar is GPL-3.0, so it is compiled only
with `-tags noir`, and the binaries ahto ships leave it out
([ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
