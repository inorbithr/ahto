## Summary

The light gateway now serves the read rpcs as typed calls, not only the five from #891. Thirteen more rpcs (tree, file, syntax, history, commit, review, find files, activity, file stats, file summary, authors, upkeep and search) are on the typed allow list, each with one forwarding method.

## Why

#891 shipped five typed calls and left the rest for later (#830). Clients that want a holder, head or store answer had to go through SQL. Stacked on #906, which made the typed allow list the single place that names the rpcs and made typed calls take a slot and count toward the peer cap.

## What changed

- `src/light/rpcs.go`: `typedAllowed` gains GetTree, GetFile, GetSyntax, ListHistory, GetCommit, GetReview, FindFiles, GetActivity, ListFileStats, GetFileSummary, ListAuthors, GetUpkeep and Search. `Rpcs`, `Typed` and the handler lookup follow from it, so nothing else lists names.
- `src/light/actions.go`: one forwarding method per new rpc.
- Errors keep going through `Service.fail`, so the public text is masked the same way as for the first five.
- `cli/light_test.go`: `TestLightTypedReadRpcs`.
- Study 0052 extended.

## Results

Ten interleaved rounds kept (main vs head, each head merged with current main so the #908 benchmark compiles), pinned to 4 cores with `taskset`, under a bench lock on a shared build host, load checked after the lock (rounds at load 8 or more were dropped and redone). Compared with benchstat, `BenchmarkQueryService`, n=10 each.

| Benchmark (sec/op) | main | head | vs main |
|---|---|---|---|
| Arrow small in-process | 13.25ms | 13.22ms | ~ (p=0.63) |
| Arrow small flight | 16.21ms | 16.53ms | ~ (p=0.35) |
| Arrow large in-process | 64.69ms | 66.46ms | ~ (p=0.22) |
| Arrow large flight | 111.6ms | 114.6ms | +2.63% (p=0.023) |
| Light SelectEach select-1 | 3.322ms | 3.336ms | ~ (p=0.25) |
| Light SelectEach count-commits | 15.71ms | 14.97ms | ~ (p=0.14) |
| Light Call ListRepositories | 109.8us | 112.4us | +2.43% (p=0.003) |
| Light Call GetSchema | 119.4us | 120.2us | ~ (p=0.17) |
| Light Slots p1 | 6.197ms | 6.149ms | ~ (p=0.97) |
| Light Slots p4 | 7.570ms | 7.802ms | ~ (p=0.28) |

Geomean +0.79% (5.884ms to 5.931ms). Worst row: Arrow large flight, +2.63% (p=0.023), under the 3% line; the PR does not touch that path. No row is slower than 3% with p<0.05, so the bench passes. Allocations: geomean +1.0% allocs/op; the typed Call rows gain 4 allocs each.

## Proof

- `TestLightTypedReadRpcs`: for each of the 13 rpcs a good call answers correctly, and a call on an unknown repo returns a status that is not Unknown or OK and does not leak the lake directory.
- `TestAllowListsAreProtoSubsets` (from #906) still holds with the longer list.
- On a shared build host with `-tags=duckdb_arrow`: `go vet`, `go test ./src/light/... ./src/queryservice/...`, `go test -run 'TestLight|QueryService' ./cli`, and golangci-lint on the touched packages (0 issues).

## Not proven live

No deployed query service was run here. A gate MCP smoke on 2026-12-05 covered the light gateway.

## Follow-ups

- #905 (from #906): turn the query service spike tests into real benchmarks.

## Notes

The 13 forwarding methods are repeated boilerplate, but each one is needed to satisfy the typed `SourceServiceServer` signatures, as study 0052 decided. #906 is squash-merged, so this PR targets main and has main merged in (no rebase).

Closes #830

Monitors: none (additive typed calls over an existing read path, covered by the new per-rpc test)

