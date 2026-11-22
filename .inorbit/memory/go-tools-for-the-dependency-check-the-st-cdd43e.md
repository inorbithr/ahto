---
id: go-tools-for-the-dependency-check-the-st-cdd43e
kind: fact
scope: project
created: 2026-11-22T14:21:30.845847Z
updated: 2026-11-22T14:21:30.845847Z
checked: 2026-11-06
why: seed from the Go engineer role (catalogue v2); source https://proxy.golang.org/
pinned: false
refs: []
---
Go tools for the dependency check (the steps are in the security role's supply-chain lines): proxy.golang.org lists a module's versions; go list -m -u all shows newer ones and go get example.com/pkg@latest takes the latest; vuln.go.dev holds the reviewed vulnerability reports; govulncheck reports only vulnerabilities that affect code you call (exit 0 when none, non-zero when found); go mod tidy after.
