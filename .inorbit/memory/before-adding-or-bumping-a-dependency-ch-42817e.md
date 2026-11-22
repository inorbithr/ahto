---
id: before-adding-or-bumping-a-dependency-ch-42817e
kind: fact
scope: project
created: 2026-11-22T14:21:30.845735Z
updated: 2026-11-22T14:21:30.845735Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://github.com/advisories
pinned: false
refs: []
---
Before adding or bumping a dependency, check it where its code lives: the upstream repository's releases, its GitHub Security Advisories, OSV and the ecosystem's advisory database (RustSec for crates). Take the latest stable release with no open advisory, check that it is maintained with OpenSSF Scorecard, and record the version and the date you checked.
