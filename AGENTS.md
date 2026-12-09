# Agent instructions

## ahto in this repository

- ahto is a Go gateway (`src/`, `cli/`) and a web UI (`ui/app`) over a lake of git
  repositories. Read `README.md` first, then `docs/gateway.md` for the MCP server and
  `atlas/` for the PRDs, RFCs and ADRs behind the code.
- **Use ahto's own MCP server on this repository.** `.mcp.json` names it at
  `http://127.0.0.1:8080/mcp`. Set `AHTO_MCP_URL` to use another address. Start the
  gateway with `mise run dev:all` (`mise run dev:all -- --listen 127.0.0.1:9090` for another
  port). Check it is up with `curl -s 127.0.0.1:8080/healthz`.
- **Which tool, when:** the `ahto-mcp` skill (`skills/ahto-mcp/SKILL.md`) says it, and the
  gateway serves the same file as `skill://ahto-mcp/SKILL.md` (`skills/list`). In short:
  `source_list_repositories` first; before changing code, `explain_symbol`
  for the symbol, `impact` and `relevant_tests` with the diff or the name, then run the
  commands `relevant_tests` gives; `explain_change` for why code is as it is. No `git log`,
  `git blame`, `grep -r` or `find` when an ahto tool answers: the shell is for build, test,
  format and edits. ahto answers from crawled commits: read the checkout for files you
  changed this session, pass `diff` to `impact` and `relevant_tests`, pass `commit`
  (`git rev-parse HEAD`) off the default branch. Examples use the direct tool shape.
  `source_get_file` with line ranges, never a whole file. An answer over
  `max_bytes` says `_truncated`: call again with `skip` set to `next_skip`.
- **Test against the running gateway first,** then read the code. A change to a tool is done
  when a call to the gateway proves it.
- **Say what is proven and how,** and never mark your own pull request ready for review: follow
  the pull request rules in `CONTRIBUTING.md`.
- **Credentials: read `CREDENTIALS.md` first.** Before any step that needs a secret, token or key,
  look it up there. If it is listed, run the work where it lives: a workflow step in the
  environment that holds it (the `release` environment for the publish, tap and APT secrets), or
  a manual `workflow_dispatch` job. GitHub does not give a secret back, so never ask the
  maintainer to re-enter or paste a value that exists. A credential listed nowhere is one ask,
  and the ask says where it will be stored. A workflow change that reads a new `secrets.X` or
  `vars.X` adds its row in the same PR (`src/upgrade/credentials_test.go` fails otherwise).
- `mise run lint` and `mise run test` must pass. Commits follow Conventional Commits.
- **A protocol change changes its TLA+ spec** in `atlas/specs/` in the same PR, and
  `mise run spec:check` passes (opt-in, needs Java; `docs/specs.md`, RFC 0036).
- `.claude/settings.json`, the `ahto-mcp` skill (`skills/ahto-mcp`, embedded in the binary;
  `.claude/skills/ahto-mcp` and `.agents/skills/ahto-mcp` link to it) and this file are
  shared (ADR 0012). A change to the skill is a change to what `ahto setup` installs and the
  gateway serves. Personal settings go in `.claude/settings.local.json`, which git ignores.

<!-- iohr:memory -->
## Project documents, memory and roles

- Documents: PRDs, RFCs, ADRs and studies are Markdown files in `atlas/prd/`, `atlas/rfc/`, `atlas/adr/` and `atlas/studies/`, each starting with front matter (`title`, `status`, `date`, `public`, `summary`). Add one with `iohr atlas new <prd|rfc|adr|study> "<title>"` (next free number, front matter and headings), or copy an existing one by hand. Then write a one-sentence `summary`. A file that still says "Stub" is a starter: rewrite it rather than add another. More in `atlas/README.md`.
- Memory: `iohr memory recall "<topic>"` before work and `iohr memory remember "<fact>" --why "<reason>"` after a lesson. Memories are local files in `.inorbit/memory/`, ignored by git. `IO.md` says what `iohr` is.
- Roles: the built-in roles for this project are in `atlas/roles/`.
