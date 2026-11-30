## What and why

<!-- One or two sentences. Link the issue. -->

## Checklist

- [ ] `mise run check` passes locally (and `mise run ui:check` for a change in `ui/app`)
- [ ] A test covers new or changed behaviour
- [ ] `docs/` and `README.md` updated if a command, table, setting or MCP tool changed
- [ ] No hand edits under `sdk/go/` or `ui/app/src/gen/` (`mise run proto`, `mise run ui:proto`)
- [ ] Breaking change? The title has `!` and the body explains the migration
