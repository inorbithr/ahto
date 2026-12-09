# A dependency finding named the record that did not match

- Date: 2026-12-09
- Issues: #1390, #1389
- Fix: PR #1395

## What was asked

The owner looked at ahto's own security page on the demo (github.com/inorbithr/ahto at d3f74c91) and doubted the libp2p kad-dht advisory: ahto pins github.com/libp2p/go-libp2p-kad-dht v0.43.1, and the advisory the page named did not seem to cover that version.

## What was found

The advisory has two records in OSV, aliases of each other and of CVE-2023-26248 (read from api.osv.dev on 2026-12-09):

| Record | Published | Modified | Range for go-libp2p-kad-dht |
|---|---|---|---|
| GHSA-mqr9-hjr8-2m9w | 2024-10-25 | 2026-09-10 | introduced 0, last_affected 0.20.0 |
| GO-2024-3218 | 2024-12-12 | 2026-07-01 | introduced 0, no end |

ahto folds alias records (`foldAliases`) and counts a hit on either record, which is right under the OSV schema: by GO-2024-3218 every version is affected, so v0.43.1 matches. The version matcher (`src/deps/version.go` `Affected`) handles `last_affected` correctly; the GHSA record alone would not match 0.43.1. govulncheck on origin/main d3f74c91 (2026-12-09) reports the same advisory, with call stacks into kad-dht from `src/p2p/dht.go`.

The page named only the first id of the alias group, GHSA-mqr9-hjr8-2m9w, whose range ends at 0.20.0, while the match came from GO-2024-3218. That made a correct match look false. It misled the owner, and it misled the review too: the first reading on 2026-12-09 called it a false match and asked for a matcher fix, before the GO record was checked. That first reading is the evidence of the confusion the page caused.

The finding stays not-affected on the page for a different reason, recorded in ADR 0016: ahto's DHT keeps no provider or value records (`DisableProviders`, `DisableValues`), so the vulnerable path is not used.

## What was decided

Keep the matcher. Make the finding say which record matched and show every alias record with its range, so a reader sees why a version matched. Name both ids in the VEX not-affected evidence, and guard the two DHT options the evidence depends on with a test.

## What was built (PR #1395)

- `Finding.Records` with each alias record's id, range and whether it matched (`src/query/vulnerable.go` `matchRecords`); proto `Finding.records` and message `FindingRecord`; SDKs and the UI's generated types regenerated.
- `.ahto/security.vex.yaml` names GO-2024-3218 and the guard test.
- `TestDHTKeepsNoProviderOrValueRecords` fails if `DisableProviders` or `DisableValues` is removed.
- The page shows the new field once the UI change lands (the UI half of #1390).
