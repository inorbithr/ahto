<!-- private:start -->
<p align="center">
  <img src="docs/images/logo.svg" alt="" width="88">
</p>
<!-- private:end -->

# ahto

ahto is a code intelligence engine that runs on your machine. Point it at a repository and it copies the whole history to your disk as tables you can query with SQL, parses the code into symbols, imports and calls, and matches its packages against security advisories. One local port serves all of it to you, your programs and your coding agents.

**Every commit, queryable.**

Questions about a codebase, like who changed a file, what calls a function or which package is at risk, usually mean scripting around git, a code search tool and an advisory feed. ahto answers them from one place on your machine, in SQL.

- The whole Git history as tables you can query.
- Source parsed into symbols, imports and calls.
- Security advisories matched to your pinned packages.
- A web app, with a code browser and a SQL workbench, built in.
- MCP for your coding agents and REST, gRPC and more for your programs, on one local port.

All of it is in [What you get](#what-you-get).

`No account` · `No hosted service` · `Nothing uploaded` · `Parquet on your disk` · `DuckDB inside`

**[Try the live demo](https://demo.ahto.dev)**: the histories of Linux, Go, Rust, PHP and Node in 34
tables, with the web app, the SQL workbench and the [API explorer](https://demo.ahto.dev/docs/api).
More at [ahto.dev](https://ahto.dev).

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
binary against the release's `SHA256SUMS`, puts it in `~/.local/bin` and never uses sudo.
Add `-s -- --setup` after `sh` to register ahto with the coding agents on the machine
(Claude Code, Codex, Gemini CLI, Cursor, VS Code) and install its skill as well:

```sh
curl -fsSL https://ahto.dev/install.sh | sh
```

<!-- private:start -->
`ahto.dev/install.sh` redirects to the newest release's `get.sh`, so this line does the same:

```sh
curl -fsSL https://github.com/inorbithr/ahto/releases/latest/download/get.sh | sh
```
<!-- private:end -->

Then crawl a repository, ask it a question and start the gateway:

```sh
ahto crawl https://github.com/golang/example
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto serve      # then open http://127.0.0.1:8080: the web app, with the API also below /api
```

`ahto upgrade` later replaces the binary with the newest release, with the same checksum
check. To build from source you need Git 2.42.0 or newer, a C compiler (ahto uses cgo for
DuckDB and the parsers) and [mise](https://mise.jdx.dev):

<!-- private:start -->
```sh
git clone https://github.com/inorbithr/ahto && cd ahto
```
<!-- private:end -->

In the checkout, `mise install` is the only setup step: it installs the pinned tools, builds
ahto and puts it in `~/.local/bin`. [Getting started](docs/getting-started.md) walks through
each step, and [Development](docs/development.md) covers building and testing.

## What you get

Everything below runs on your own disk and answers on one local port.

- **The whole history as tables.** Every commit, tree, blob, tag and ref, written as Parquet
  and read with the DuckDB engine inside the binary. A second crawl adds only what is new
  ([querying](docs/querying.md), [the lake](docs/lake.md)).
- **Code that is understood, not only stored.** Source files are parsed into symbols,
  imports, calls and syntax trees, once per distinct file ([parsing](docs/parsing.md)).
- **Risk at any commit.** Advisories from OSV, CISA KEV and EPSS sit next to your code and
  meet its pinned packages; a scan adds the secrets, dangerous calls and sensitive files
  ([security](docs/security.md)).
- **A web app to look around.** A code browser, a 3D city of the repository, a canvas, a SQL
  workbench, the security pages and these docs, built into the binary
  ([the web app](docs/gateway.md#the-web-app)).
- **One port for people and agents.** MCP for coding agents, and REST, gRPC, JSON-RPC,
  GraphQL, WebSocket and MQTT for programs ([the gateway](docs/gateway.md)).
- **Agents that run from the gateway.** Claude, Codex and others can run on your machine
  through the REST API; off by default ([agents](docs/agents.md)).
- **Tools around your code.** `ahto check` skips CI checks whose inputs did not change,
  `ahto task` keeps your work as a tree, and `ahto serve` takes OpenTelemetry traces and
  crashes and maps them to commits ([checks](docs/checks.md), [how to](docs/how-to.md),
  [debugger](docs/debugger.md)).
- **Closed networks of your own machines.** Nodes find and admit each other by key, with a
  signed membership log, and people sign in with a device key or a passkey. Lake data does
  not move between peers yet ([networking](docs/networking.md), [identity](docs/identity.md)).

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

## The API

`ahto serve` puts every rpc on one port, `127.0.0.1:8080` by default, on every surface at
once: MCP at `/mcp`, REST at `/v1/...`, JSON-RPC at `/rpc`, GraphQL at `/graphql`, WebSocket
at `/ws`, MQTT over WebSocket at `/mqtt`, gRPC on any path, and Arrow streams at
`/arrow/v1/`. `/openapi.json` describes the REST routes, and `/llms.txt` is a short guide
for agents, built from the live catalog.

```sh
curl 127.0.0.1:8080/v1/source/repositories    # the repositories in the lake
curl 127.0.0.1:8080/llms.txt                  # one line per call
```

A gateway that listens on loopback asks for no sign-in unless the node is an authority
member. [The gateway](docs/gateway.md) covers each surface and the source service. The API
explorer, at `/docs/api` in the web app, sends real requests and runs on the
[live demo](https://demo.ahto.dev/docs/api).

## Languages

ahto parses these languages into symbols, imports, calls, comments and syntax trees. Go uses
Go's own `go/parser`; every other language uses a tree-sitter grammar compiled into the
binary.

| Language | Extensions |
|---|---|
| Go | `.go` |
| Rust | `.rs` |
| C, C++ | `.c` `.h`, `.cc` `.cpp` `.cxx` `.hh` `.hpp` and more |
| JavaScript, TypeScript, TSX | `.js` `.mjs` `.cjs` `.jsx`, `.ts` `.mts` `.cts`, `.tsx` |
| Python, Java, PHP | `.py` `.pyi`, `.java`, `.php` |
| Solidity, Cairo, FunC, Circom, Tact, Move, Sway | `.sol`, `.cairo`, `.fc` `.func`, `.circom`, `.tact`, `.move`, `.sw` |
| Noir | `.nr`, only in a build with `-tags noir` |

A build without cgo parses Go only. [Parsing](docs/parsing.md) lists the parsing tables and
says when files are parsed again.

## More

| Group | Pages |
|---|---|
| Start | [Getting started](docs/getting-started.md), [Quick start](#quick-start), [What you get](#what-you-get), [How to](docs/how-to.md) |
| Use ahto | [Querying](docs/querying.md), [Parsing](docs/parsing.md), [Languages](#languages), [The lake](docs/lake.md), [Commands](docs/commands.md) |
| Agents and tools | [Agents](docs/agents.md), [Checks and the build cache](docs/checks.md), [Debugger](docs/debugger.md) |
| API | [The API](#the-api), [The gateway](docs/gateway.md) |
| Security and access | [Security](docs/security.md), [Sign-in and recovery](docs/identity.md), [Private repositories](docs/private-repositories.md) |
| Run and operate | [Configuration](docs/configuration.md), [Networking and peers](docs/networking.md), [Organizations](docs/p2p.md), [Storage adapters](docs/adapters.md) |
| Project | [Development](docs/development.md), [Formal specs](docs/specs.md), [Licence](#licence), [atlas/](atlas/): the design documents, what was asked, found, decided and built |

## Licence

ahto is licensed under the [Apache License 2.0](LICENSE). Contributions are accepted under
the same licence; [CONTRIBUTING.md](CONTRIBUTING.md) says how a change gets merged, and
[SECURITY.md](SECURITY.md) says how to report a vulnerability privately.

The third-party tree-sitter grammars ahto vendors keep their own licences, MIT or
Apache-2.0, and [NOTICE](NOTICE) lists each one with its copyright. The Noir grammar is
GPL-3.0, so it is compiled only with `-tags noir`, and the binaries ahto ships leave it out.
A binary you build with that tag is a GPL-3.0 work
([ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
