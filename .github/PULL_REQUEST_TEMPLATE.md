## What and why

<!-- One or two sentences. Link the issue. -->

## Proof

<!-- Each claim and what proves it: a test name and what it asserts, or a call to a running
gateway with its answer. -->

## Not proven live

<!-- What only a unit test, a mock or another setup shows, and what was not run at all. Write
"Nothing" only when every claim above was shown on a running ahto. -->

## Follow-ups

<!-- "None", or one point per piece of work left for later, each with a task or an issue and who
has it: "- <the work>. Task <id>, ahto-engineer." A known security hole is not a follow-up: fix it here. -->

## Checklist

- [ ] `mise run check` passes locally (and `mise run ui:check` for a change in `ui/app`)
- [ ] A test covers new or changed behaviour
- [ ] `docs/` and `README.md` updated if a command, table, setting or MCP tool changed
- [ ] No hand edits under `sdk/go/` or `ui/app/src/gen/` (`mise run proto`, `mise run ui:proto`)
- [ ] Breaking change? The title has `!` and the body explains the migration
- [ ] Someone other than the author (a person or a separate review agent that reads only the
      diff) reviewed it before it left draft
