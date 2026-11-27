---
id: go-tools-for-the-dependency-check-the-st-cdd43e
kind: fact
scope: project
created: 2026-11-22T14:21:30.845847Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: seed from the Go checklist; source https://proxy.golang.org/
pinned: false
refs: []
---
Go tools for the dependency check (the steps are in the memory on adding or bumping a dependency): proxy.golang.org lists a module's versions; go list -m -u all shows newer ones and go get example.com/pkg@latest takes the latest; vuln.go.dev holds the reviewed vulnerability reports; govulncheck reports only vulnerabilities that affect code you call (exit 0 when none, non-zero when found); go mod tidy after.
