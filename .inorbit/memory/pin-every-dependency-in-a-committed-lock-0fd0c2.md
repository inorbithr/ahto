---
id: pin-every-dependency-in-a-committed-lock-0fd0c2
kind: fact
scope: project
created: 2026-11-22T14:21:30.845742Z
updated: 2026-11-22T14:21:30.845742Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://osv.dev/
pinned: false
refs: []
---
Pin every dependency in a committed lockfile and scan it in CI (osv-scanner reads lockfiles, SBOMs and container images; cargo-audit and cargo-deny read Cargo.lock).
