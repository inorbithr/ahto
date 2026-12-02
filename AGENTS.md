# Agent instructions

## ahto in this repository

- ahto is a Go gateway (`src/`, `cli/`) and a web UI (`ui/app`) over a lake of git
  repositories. Read `README.md` first, then `docs/gateway.md` for the MCP server and
  `atlas/` for the PRDs, RFCs and ADRs behind the code.
- **Use ahto's own MCP server on this repository.** `.mcp.json` names it at
  `http://127.0.0.1:8080/mcp`. Set `AHTO_MCP_URL` to use another address. Start the
  gateway with `mise run dev:all` (`mise run dev:all -- --listen 127.0.0.1:9090` for another
  port). Check it is up with `curl -s 127.0.0.1:8080/healthz`.
- **Which tool, when:**
  - Start with `source_list_repositories`: every other tool takes the repository id it answers.
  - Questions about counts, history, authors or symbols: `source_run_query` (DuckDB SQL over
    the lake), after `source_get_schema`.
  - Reading code: `source_find_files`, `source_search`, then `source_get_file` with
    `start_line` and `end_line`.
  - Ready-made answers (`explain_symbol`, `impact`, `hot_files` and more): `function_list`,
    then `function_call`.
  - Security: `security_get_posture`, then `security_list_findings`.
  - The tool list may be brief: `describe_tools` gives a tool's full description.
- **A cut answer says so.** An answer over `max_bytes` has a `_truncated` field. Call again
  with `skip` set to its `next_skip`, or read on from `next_start_line`.
- **Test against the running gateway first,** then read the code. A change to a tool is done
  when a call to the gateway proves it.
- **Say what is proven and how.** A pull request body keeps the template's sections: each
  claim with its proof, what is not proven live, and an issue for every follow-up. Do not mark
  your own pull request ready for review: a separate reviewer reads the diff first.
- `mise run lint` and `mise run test` must pass. Commits follow Conventional Commits.
- **A protocol change changes its TLA+ spec** in `atlas/specs/` in the same PR, and
  `mise run spec:check` passes (opt-in, needs Java; `docs/specs.md`, RFC 0036).
- `.claude/settings.json`, the `ahto-mcp` skill (`.claude/skills/ahto-mcp`, with
  `.agents/skills/ahto-mcp` pointing to it) and this file are shared (ADR 0012). Personal
  settings go in `.claude/settings.local.json`, which git ignores.

<!-- iohr:memory -->
## Project documents, memory and roles

- These commands need `iohr`, the InOrbit CLI, installed on this machine; without it the files below are plain Markdown to read and edit by hand.
- Documents: PRDs, RFCs, ADRs and studies are Markdown files in `atlas/prd/`, `atlas/rfc/`, `atlas/adr/` and `atlas/studies/`, each starting with front matter (`title`, `status`, `date`, `public`, `summary`). Make one with `iohr atlas new <prd|rfc|adr|study> "<title>"`: it takes the next free number and writes the front matter and the headings; then edit the file and write a one-sentence `summary`. A file that still says "Stub" is a starter: rewrite it rather than add another.
- Memory: before work, run `iohr memory recall "<topic>"`. After a lesson, run `iohr memory remember "<fact>" --why "<reason>"`. Memories are files in `.inorbit/memory/`, one per memory, committed with the code; no sign-in is needed. `iohr memory check` finds the wrong and the stale ones. See `.inorbit/memory/README.md`.
- Sync: the person sends `atlas/` to the project's Decisions space with `iohr sync`. `iohr atlas sync --dry-run` lists what would be sent and sends nothing.
- Context: `IO.md` (or `io.md`) files hold what the person wants Io to know about a folder and its project; `?` and `??` load them from the project root down to the current folder, the nearest last. `iohr context` shows what would be loaded; keep them short.
- The built-in roles for this project are in `atlas/roles/`.
