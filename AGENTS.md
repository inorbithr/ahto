# Agent instructions

<!-- iohr:memory -->
## Project documents, memory and roles

- Documents: PRDs, RFCs, ADRs and studies are Markdown files in `atlas/prd/`, `atlas/rfc/`, `atlas/adr/` and `atlas/studies/`, each starting with front matter (`title`, `status`, `date`, `public`, `summary`). Make one with `iohr-preview atlas new <prd|rfc|adr|study> "<title>"`: it takes the next free number and writes the front matter and the headings; then edit the file and write a one-sentence `summary`. A file that still says "Stub" is a starter: rewrite it rather than add another.
- Memory: before work, run `iohr-preview memory recall "<topic>"`. After a lesson, run `iohr-preview memory remember "<fact>" --why "<reason>"`. Memories are files in `.inorbit/memory/`, one per memory, committed with the code; no sign-in is needed. `iohr-preview memory check` finds the wrong and the stale ones. See `.inorbit/memory/README.md`.
- Sync: the person sends `atlas/` to the project's Decisions space with `iohr-preview sync`. `iohr-preview atlas sync --dry-run` lists what would be sent and sends nothing.
- Context: `IO.md` (or `io.md`) files hold what the person wants Io to know about a folder and its project; `?` and `??` load them from the project root down to the current folder, the nearest last. `iohr-preview context` shows what would be loaded; keep them short.
- The built-in roles for this project are in `atlas/roles/`.
