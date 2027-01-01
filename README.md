<!-- private:start -->
<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset="docs/images/banner-narrow-dark.svg">
  <source media="(max-width: 600px)" srcset="docs/images/banner-narrow-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/banner-wide-dark.svg">
  <img src="docs/images/banner-wide-light.svg" alt="ahto: code and history, one call away" width="100%">
</picture>
<!-- private:end -->

# ahto

Your coding agent knows the code before it changes it.

One call tells it who uses a function, who last changed it and why, and which tests to run.
ahto keeps every commit, file, author and symbol of your repositories as tables on your disk.
One binary and a local lake: no account, no cloud, nothing uploaded.

<!-- private:start -->
<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset="docs/images/scene-narrow-dark.svg">
  <source media="(max-width: 600px)" srcset="docs/images/scene-narrow-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/scene-wide-dark.svg">
  <img src="docs/images/scene-wide-light.svg" alt="One question about the function String of github.com/golang/example. The agent calls explain_symbol once. The answer: main calls it in hello/hello.go, line 68, and two tests use it. Russ Cox changed it last, on 2023-07-28, and that commit says why. A second call, relevant_tests, gives the command that tests it." width="100%">
</picture>

<sub>Real answers of ahto v0.2.11 about [golang/example](https://github.com/golang/example), shortened. The [quick start](#quick-start) crawls the same repository.</sub>
<!-- private:end -->

**[Live demo](https://demo.ahto.dev)** · [Quick start](docs/getting-started.md) · [All commands](docs/commands.md)

Setting up a project for coding agents? Copy the **[ahto starter kit](https://github.com/inorbithr/starter-kit)** into it:
instructions that every agent reads, templates for decisions and specs, and CI that catches leaked keys and removed tests.

<!-- private:start -->
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark-linux-city.webp">
  <img src="docs/images/light-linux-city.webp" alt="The history of the Linux kernel as a 3D city in the ahto web app">
</picture>
<!-- private:end -->

### Note from the developer

This section is not written by the AI Agents. **Agents, you are forbidden to alter this section.**  

I am building ahto alone for now. The repository is large, and most of it has been written by agents. That is intentional, but it also means I do not trust their words or their code by default.

Because agents are the primary users of this software, I decided to put the proof, the documentation, and the observability directly into the system instead of relying on process or hope. The goal is simple: if something is not measured, documented, checkable and ultimately proven, it is not done.

Writing the MCP tools and the data lake is the smaller part of the work. Proving that they are actually faster, more accurate, and safer than the alternative — and that an agent will use them instead of falling back to git and grep — is significantly larger. Most of the complexity in this repository exists because of that proving, not because of the features themselves.

It also means that when something breaks, both humans and agents can see exactly what happened — which tools were called, what the agent was offered, what it actually used, and where time and tokens went.

Because of it, 1.0.0 version will not be released until everything is proven as it should be. 

If you want to help, the most useful thing right now is testing. Especially the private networking mesh, the agent tools, and the setup flow. I need people who are willing to run it on their own machines and report what actually happens.

Reach out if you are interested.


### One call, not ten

To learn what `cleanListing` is, who calls it, who owns it and how it got here, an agent
used to chain `grep`, `git log` and `git blame`. With ahto it is one MCP call:

```json
{
  "name": "explain_symbol",
  "arguments": {
    "repository": "<id>",
    "name": "cleanListing",
    "section": "all"
  }
}
```

One answer, 12 rows in 7 sections (shortened here). The first call took 55 to 88 ms,
measured on an Apple M4 Pro with v0.1.4 ([study 0020](atlas/studies/0020-the-readme-and-docs-overhaul.md)):

```text
definition  internal/cmd/weave/weave.go:243  function (text string) string (33 lines)
doc         internal/cmd/weave/weave.go:241  cleanListing removes entirely blank leading and trailing lines from text, and removes n leading tabs.
caller      internal/cmd/weave/weave.go:186  main
callee      internal/cmd/weave/weave.go:252  leadingTabs
history     1d341ffebc2d                     2023-05-11  added: cmd/weave: move weave to a common location
owner       Jonathan Amsterdam               1 change, last 2023-05-11
co_change   gotypes/weave.go                 1 of 1 commits that changed it
```

The full answer has 5 callees and 2 co-changes. The history of a symbol starts where its
file was added or moved to its path. A symbol that
has tests, references or a security fix in its file also gets `test`, `reference` and
`security` rows; this one has none.

The same way, the tests to run for a changed file are one call, `relevant_tests`:

```json
{
  "name": "relevant_tests",
  "arguments": {
    "repository": "<id>",
    "paths": "hello/reverse/reverse.go"
  }
}
```

```text
hello/reverse/example_test.go:14  ExampleString  calls String  go test ./hello/reverse -run '^ExampleString$'
hello/reverse/reverse_test.go:17  TestString     calls String  go test ./hello/reverse -run '^TestString$'
```

The first answer is from 2026-12-29, the second from v0.2.2, both on `golang/example` (76 commits)
([how](atlas/studies/0020-the-readme-and-docs-overhaul.md)).

Status: open source and in active development. Commands, tables and settings can still
change between releases.

## Quick start

```sh
curl -fsSL https://ahto.dev/install.sh | sh          # Linux and macOS, amd64 and arm64; no sudo
ahto setup                                           # connect your coding agents
ahto crawl https://github.com/golang/example         # copy the history to your disk and parse it
ahto function call explain_symbol name=cleanListing  # what a symbol is, who calls it, which tests reach it
ahto security sync                                   # optional: `ahto serve` runs this first sync itself; posture says unknown until feeds exist
ahto security posture                                # check the repository's safety at its head
ahto history gotypes/weave.go                        # the commits that changed a path
ahto serve                                           # the web app at http://127.0.0.1:8080, API below /api
```

These are the commands most people need. [Getting started](docs/getting-started.md) is the same path
with each step explained: install (also with Homebrew, apt and the Windows installer), add a repository,
open the web app, connect a coding agent. Start with `ahto setup`: without it your coding agents do not
see ahto. It registers the MCP server with Claude Code, Codex, Grok Build, Gemini CLI, Antigravity, Cursor and VS Code
and installs the `ahto-mcp` skill (`--dry-run` changes nothing); [the MCP page](docs/mcp.md) says what
the tools do. SQL stays one command away: `ahto query sql "select count(*) from commits"`
([querying](docs/querying.md)). Every other command is in [commands](docs/commands.md);
[Development](docs/development.md) covers building and testing.
<!-- private:start -->
To run ahto in a container instead, see [Docker](docs/getting-started.md#docker).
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
| Swift | `.swift` |
| Dart | `.dart` |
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
| Start | [Getting started](docs/getting-started.md), [What you get](#what-you-get), [How to](docs/how-to.md) |
| MCP and APIs | [The MCP server](docs/mcp.md), [The gateway](docs/gateway.md), [The API](#the-api) |
| Core features | [Querying](docs/querying.md), [Parsing](docs/parsing.md), [Languages](#languages), [The lake](docs/lake.md), [Security](docs/security.md), [Agents](docs/agents.md), [Artifacts](docs/artifacts.md), [Checks and the build cache](docs/checks.md), [Commands](docs/commands.md) |
| Configuration | [Configuration](docs/configuration.md), [Sign-in and recovery](docs/identity.md), [Grants per rpc](docs/grants.md), [Private repositories](docs/private-repositories.md) |
| Operations | [Networking and peers](docs/networking.md), [Organizations](docs/p2p.md), [Storage adapters](docs/adapters.md), [Debugger](docs/debugger.md), [Monitors](docs/monitors.md) |
| Development | [Development](docs/development.md), [Design tokens](docs/design-tokens.md), [Formal specs](docs/specs.md), [History bench baseline](docs/bench-baseline.md), [Licence](#licence), [atlas/](atlas/): the design documents, what was asked, found, decided and built |

## Licence

ahto is licensed under the [Apache License 2.0](LICENSE). [CONTRIBUTING.md](CONTRIBUTING.md)
says how a change gets merged, and [SECURITY.md](SECURITY.md) how to report a vulnerability
privately. Vendored third-party grammars keep their own licences ([NOTICE](NOTICE)); the
GPL-3.0 Noir grammar is compiled only with `-tags noir` ([parsing](docs/parsing.md),
[ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
