## Summary
`ahto serve` logs one warning at startup when no advisory feed has ever synced, or the sync is stale, and names `ahto security sync`. The README quick start, the Docker section and the serve docs now name the step.

## Why
Issue 777 (follow-up of 756): a new install has no feeds, and nothing told the user. Posture is already unknown in that state (778, 790); this makes the fix visible at startup and in the docs.

## What changed
- `Security.FeedNotice` in src/source/security.go reuses `feedState` (no second computation); a lake not created yet counts as never synced.
- `logFeedNotice` in the serve start path (cli/settings.go); `--stdio` stays silent.
- README quick start, docs/getting-started.md (serve and Docker), docs/security.md.
- atlas/rfc/0009 extended.

## Results
Targeted tests pass: `TestServeLogsFeedNotice` (new), `TestSecurityRoutes` (notice before sync, after sync, stale), `TestAwaitWarm`.

## Proof
`go test -tags=duckdb_arrow` on ./cli and ./src/source, the tests named above.

## Not proven live
A real `ahto serve` on a container volume was not started. No bench run: no parse, index or query path changed.

## Follow-ups
- The feeds banner in the UI is the UI session's part (`ui/` untouched here); #777 stays open.
- Open question: should `serve` sync the default feeds on its own (background, opt-in setting, or banner only)? It is a network call at startup, so it is a product decision; not done.

## Notes
Refs #777

Monitors: none (it adds one log line and docs)
