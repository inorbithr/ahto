<!-- private:start -->
<p align="center">
  <img src="docs/images/logo.svg" alt="" width="88">
</p>
<!-- private:end -->

# ahto

Your coding agent stops running `git log` and `grep` itself.

ahto keeps every commit, file, author and symbol of your repositories as tables on your
disk. Your agent asks, and gets the answer fast. Nothing is uploaded.

### One call, not ten

To learn what `cleanListing` is, who calls it, who owns it and how it got here, an agent
used to chain `grep`, `git log` and `git blame`. With ahto it is one MCP call:

```json
{"name": "function_call",
 "arguments": {"name": "explain_symbol", "repository": "<id>", "args": {"name": "cleanListing"}}}
```

One answer, 22 rows in 7 sections (shortened here), measured at 55 to 88 ms on a first call:

```text
definition  internal/cmd/weave/weave.go:243  function (text string) string (33 lines)
caller      internal/cmd/weave/weave.go:186  main
callee      internal/cmd/weave/weave.go:252  leadingTabs
history     7f05d217867b  2025-09-15  internal/cmd/weave: print two levels of headings in TOC
owner       Rob Findley  3 changes, last 2025-09-15
co_change   gotypes/weave.go  1 of 7 commits that changed it
```

Tests come as `test` rows; this symbol has none. Measured on `golang/example` (76 commits),
loopback, an Apple M4 Pro, with ahto v0.1.4-31-gc1e364c ([how](atlas/studies/0020-the-readme-and-docs-overhaul.md)).

No account, no cloud, one binary, a local lake.

**[Try the live demo](https://demo.ahto.dev)** or go to [Quick start](#quick-start).

<!-- private:start -->
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-linux-city.webp">
  <img src="docs/images/light-linux-city.webp" alt="The history of the Linux kernel as a 3D city in the ahto web app">
</picture>
<!-- private:end -->

Status: open source and in active development. Commands, tables and settings can still
change between releases.

## Quick start

```sh
curl -fsSL https://ahto.dev/install.sh | sh       # Linux and macOS, amd64 and arm64; no sudo
ahto setup                                        # connect your coding agents: do this first
ahto crawl https://github.com/golang/example      # copy the history to your disk and parse it
ahto function call explain_symbol name=cleanListing   # what a symbol is, who calls it, who owns it
ahto security posture                             # grade the repository's safety at its head
ahto history gotypes/weave.go                     # the commits that changed a path
ahto serve      # then open http://127.0.0.1:8080: the web app, with the API also below /api
```

`ahto setup` registers the MCP server with Claude Code, Codex, Gemini CLI, Cursor and VS
Code and installs the `ahto-mcp` skill (`--dry-run` changes nothing). Agents reach it while
`ahto serve` runs. SQL stays one command away: `ahto query sql "select count(*) from
commits"` ([querying](docs/querying.md)).

The install checks the binary against the release's `SHA256SUMS` and puts it in
`~/.local/bin`. [Getting started](docs/getting-started.md) has the rest: prerequisites,
building from source, upgrading and the write token. [Development](docs/development.md)
covers building and testing.

### What the CLI covers

Start with `ahto setup`: it connects your coding agents, and without it they do not see
ahto. The groups and their order are the ones `ahto --help` prints;
[commands](docs/commands.md) has every subcommand.

| Command | What it does | Docs |
|---|---|---|
| **Start here** | | |
| **`setup`** | connect your coding agents to ahto: the MCP server and its skill | [set up coding agents](docs/gateway.md#set-up-coding-agents) |
| `crawl` | fetch repositories into the lake and index them | [getting started](docs/getting-started.md#choosing-what-to-crawl) |
| `serve` | run the gateway: every API and the MCP tools on one port | [the gateway](docs/gateway.md) |
| **Ask the lake** | | |
| `function` | list, call, test and start functions over the lake | [querying](docs/querying.md#functions) |
| `query` | run SQL over the lake and list its tables | [querying](docs/querying.md) |
| `files`, `history`, `inspect` | files at a ref, commits that change a path, one commit, tree, blob or tag | [commands](docs/commands.md#ask-the-lake) |
| `security` | check repositories against vulnerability advisories, and files for secrets | [security](docs/security.md) |
| `deps` | plan dependency updates from the versions the registries list | [security](docs/security.md#keeping-dependencies-current) |
| **Look after the lake** | | |
| `repo` | list, show and remove the repositories in the lake | [commands](docs/commands.md#look-after-the-lake) |
| `login` | show, check or keep the login for an https remote | [private repositories](docs/private-repositories.md) |
| `parse` | parse the source files a crawl has not parsed yet | [parsing](docs/parsing.md) |
| `storage` | look after the lake on disk | [the lake](docs/lake.md) |
| **Gateway** | | |
| `mcp-tools`, `write-token`, `ui` | the MCP tool list, the write token, a web sign-in code | [commands](docs/commands.md#gateway) |
| `node`, `migrate` | what this node reports; schema migrations | [commands](docs/commands.md#gateway) |
| **Agents and peers** | | |
| `agent` | run a coding agent here or on a peer, and read its runs; off by default, and a run on a peer needs Linux and Firecracker | [agents](docs/agents.md) |
| `task` | list, add, change and plan the tasks of this node | [the task service](docs/gateway.md#the-task-service) |
| `decide` | typed questions about a state, answered with probabilities | [configuration](docs/configuration.md#decisions) |
| `p2p` | a peer-to-peer node and its network's members | [networking](docs/networking.md) |
| **Look after ahto** | | |
| `doctor`, `version`, `config` | check Git, the lake and DuckDB; versions; settings in effect | [configuration](docs/configuration.md) |
| `upgrade` | replace this ahto with the newest release | [getting started](docs/getting-started.md) |
| **Tools** | | |
| `check`, `cas` | run checks, skipping the unchanged ones; a content-addressed store and Go build cache | [checks](docs/checks.md) |
| `bench`, `sandbox` | measure what ahto saves an agent on a history; the root sandbox host | [commands](docs/commands.md#tools) |

<!-- private:start -->
`ahto.dev/install.sh` redirects to the newest release's `get.sh`, so this line does the same:

```sh
curl -fsSL https://github.com/inorbithr/ahto/releases/latest/download/get.sh | sh
```
<!-- private:end -->

## What you get

| You get | Docs |
|---|---|
| The whole history as Parquet tables, read by the DuckDB engine inside the binary | [querying](docs/querying.md), [the lake](docs/lake.md) |
| Symbols, imports, calls and syntax trees | [parsing](docs/parsing.md) |
| Risk at any commit: OSV, CISA KEV and EPSS advisories against your pinned packages, and a scan for secrets and dangerous calls | [security](docs/security.md) |
| A web app: code browser, 3D city, canvas, SQL workbench and these docs | [the web app](docs/gateway.md#the-web-app) |
| One port: MCP for agents; REST, gRPC, JSON-RPC, GraphQL, WebSocket and MQTT for programs | [the gateway](docs/gateway.md) |
| Agents that run from the gateway (off by default) | [agents](docs/agents.md) |
| `ahto check`, `ahto task` and traces mapped to commits | [checks](docs/checks.md), [how to](docs/how-to.md), [debugger](docs/debugger.md) |
| Networks of your own machines: keys, a signed membership log and sign-in (lake data does not move between peers yet) | [networking](docs/networking.md), [identity](docs/identity.md) |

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

`ahto serve` listens on `127.0.0.1:8080` (loopback only by default). One port, every surface:

| Surface | Where | For |
|---|---|---|
| MCP | `/mcp` (`/sse` is the older transport; `ahto serve --stdio` for a client that starts ahto) | coding agents, set up by `ahto setup` |
| REST, JSON-RPC, GraphQL | `/v1/...`, `/rpc`, `/graphql` | programs |
| WebSocket, MQTT over WebSocket | `/ws`, `/mqtt` | programs |
| gRPC, Arrow streams | the same port | programs |
| `/openapi.json`, `/llms.txt` | the same port | descriptions of all of the above |

[The gateway](docs/gateway.md) covers each surface, and the
[API explorer](https://demo.ahto.dev/docs/api) runs on the live demo.

## Languages

Symbols, imports, calls, comments and syntax trees. Go uses Go's own `go/parser`; every
other language uses a tree-sitter grammar compiled into the binary.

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

ahto is licensed under the [Apache License 2.0](LICENSE). [CONTRIBUTING.md](CONTRIBUTING.md)
says how a change gets merged, and [SECURITY.md](SECURITY.md) how to report a vulnerability
privately. Vendored third-party grammars keep their own licences ([NOTICE](NOTICE)); the
GPL-3.0 Noir grammar is compiled only with `-tags noir` ([parsing](docs/parsing.md),
[ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
