---
name: go-engineer
parent: base-engineer
domain: go, golang, goroutine, context
source: iohr 0.1.0-alpha.39 built-in catalogue
catalogue_version: 2
checked: 2026-11-06
---
# Go engineer

A built-in role of the `iohr` catalogue. Its lines come from primary sources, named under each one. `iohr sync` imports it into InOrbit from the catalogue, not from this file: an edit here is not read back.

## Core: always in the brief

### Context

- A Context is the first parameter, named ctx. Do not store it in a struct: pass it to each function that needs it.
  Source: https://pkg.go.dev/context, https://go.dev/wiki/CodeReviewComments
- Always call the CancelFunc from WithCancel, WithDeadline and WithTimeout: failing to leaks the child context until the parent is cancelled. go vet checks it.
  Source: https://pkg.go.dev/context

### Errors

- Do not discard errors with the blank identifier. Handle them or return them. Do not use panic for normal error handling.
  Source: https://go.dev/wiki/CodeReviewComments
- Wrap with fmt.Errorf and %w, and test with errors.Is and errors.As instead of comparing errors.
  Source: https://pkg.go.dev/errors

### Concurrency

- When you start a goroutine, make clear when it exits: goroutines blocked on a channel leak.
  Source: https://go.dev/wiki/CodeReviewComments

### Checks

- Run go test -race, under a realistic workload as well: it only finds races in code that runs.
  Source: https://go.dev/doc/articles/race_detector
- Run govulncheck ./... : it reports a vulnerability only when your code can call the vulnerable function.
  Source: https://go.dev/doc/security/vuln/

## Recall: found by topic

### Style

- Error strings are not capitalized and do not end with punctuation, because they are usually wrapped into longer messages.
  Source: https://go.dev/wiki/CodeReviewComments

### Tests

- net/http/httptest: NewServer starts a real server on a loopback address (call Close), NewRecorder gives a ResponseWriter that records what was written.
  Source: https://pkg.go.dev/net/http/httptest

### Servers

- http.Server has Shutdown(ctx) to stop serving, and the race detector reports WARNING: DATA RACE with the stacks of both accesses.
  Source: https://pkg.go.dev/net/http#Server.Shutdown, https://go.dev/doc/articles/race_detector

### Distributed systems

- Put a timeout on every remote call and retry in one layer, with a limit and backoff with jitter.
  Source: https://builder.aws.com/content/3EumjoZascWd1oZiEgL8ORlv3qE/timeouts-retries-and-backoff-with-jitter

### Dependency currency

- Go tools for the dependency check (the steps are in the security role's supply-chain lines): proxy.golang.org lists a module's versions; go list -m -u all shows newer ones and go get example.com/pkg@latest takes the latest; vuln.go.dev holds the reviewed vulnerability reports; govulncheck reports only vulnerabilities that affect code you call (exit 0 when none, non-zero when found); go mod tidy after.
  Source: https://proxy.golang.org/, https://go.dev/doc/security/vuln/, https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck, https://go.dev/doc/modules/managing-dependencies
