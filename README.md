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
ahto crawl https://github.com/golang/example
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto serve      # then open http://127.0.0.1:8080: the web app, with the API also below /api
```

The install checks the binary against the release's `SHA256SUMS` and puts it in
`~/.local/bin`. [Getting started](docs/getting-started.md) has the rest: prerequisites,
building from source, upgrading and the write token. [Development](docs/development.md)
covers building and testing.

<!-- private:start -->
`ahto.dev/install.sh` redirects to the newest release's `get.sh`, so this line does the same:

```sh
curl -fsSL https://github.com/inorbithr/ahto/releases/latest/download/get.sh | sh
```
<!-- private:end -->

## What you get

- **The whole history as tables.** Commits, trees, blobs, tags and refs as Parquet, read
  with the DuckDB engine inside the binary ([querying](docs/querying.md), [the lake](docs/lake.md)).
- **Code that is understood.** Symbols, imports, calls and syntax trees ([parsing](docs/parsing.md)).
- **Risk at any commit.** OSV, CISA KEV and EPSS advisories against your pinned packages,
  and a scan for secrets and dangerous calls ([security](docs/security.md)).
- **A web app.** Code browser, 3D city, canvas, SQL workbench and these docs, built in
  ([the web app](docs/gateway.md#the-web-app)).
- **One port.** MCP for agents; REST, gRPC, JSON-RPC, GraphQL, WebSocket and MQTT for
  programs ([the gateway](docs/gateway.md)).
- **Agents that run from the gateway,** off by default ([agents](docs/agents.md)).
- **Tools around your code.** `ahto check`, `ahto task` and traces mapped to commits
  ([checks](docs/checks.md), [how to](docs/how-to.md), [debugger](docs/debugger.md)).
- **Networks of your own machines,** with keys, a signed membership log and sign-in; lake
  data does not move between peers yet ([networking](docs/networking.md), [identity](docs/identity.md)).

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

For agents: `ahto serve` puts MCP at `http://127.0.0.1:8080/mcp` (port 8080 by default,
loopback only). Register it with every coding agent on the machine, and install the skill:

```sh
ahto setup --dry-run    # say what it would do
ahto setup              # Claude Code, Codex, Gemini CLI, Cursor and VS Code
```

`ahto serve --stdio` and the older SSE transport (`/sse`) serve the same tools. For
programs, the same port answers REST at `/v1/...`, JSON-RPC at `/rpc`, GraphQL at
`/graphql`, WebSocket at `/ws`, MQTT over WebSocket at `/mqtt`, gRPC and Arrow streams;
`/openapi.json` and `/llms.txt` describe them. [The gateway](docs/gateway.md) covers each
surface, and the [API explorer](https://demo.ahto.dev/docs/api) runs on the live demo.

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

ahto is licensed under the [Apache License 2.0](LICENSE). [CONTRIBUTING.md](CONTRIBUTING.md)
says how a change gets merged, and [SECURITY.md](SECURITY.md) how to report a vulnerability
privately. Vendored third-party grammars keep their own licences ([NOTICE](NOTICE)); the
GPL-3.0 Noir grammar is compiled only with `-tags noir` ([parsing](docs/parsing.md),
[ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)).
