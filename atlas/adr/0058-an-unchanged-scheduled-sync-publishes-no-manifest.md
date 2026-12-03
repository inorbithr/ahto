---
kind: adr
number: 58
title: An unchanged scheduled sync publishes no manifest
status: accepted
date: 2026-12-03
public: true
summary: "A scheduled sync that found nothing new still wrote a crawl_runs row and published a lake manifest, and each manifest makes a gateway open the lake again and warm every repository. A scheduled sync now aborts its run when nothing changed; the syncer keeps the time it checked, and the schedule counts from it."
---

## Context

The syncer queues a sync for each repository when its schedule is due. Most of those syncs
find nothing new and end `status=unchanged`. The crawl still finished its run: it wrote a
`crawl_runs` row and published a new lake manifest that changed nothing but that row.

A gateway follows the lake's manifest. On each new one it opens a new query engine
(`OpenLakes`), loads the catalog and the last runs again, starts fresh answer caches, and
warms every repository (`warm`: stats, the search index stamp, the head, the code and
search indexes). With ten repositories on an hourly schedule, a local gateway saw from 2 to
9 manifests a minute and served about 6,500 of them in one log. It spent 58% of a core on
average with peaks above 400%, and 84% of its samples were in DuckDB, most of them in
`warm` and `SearchIndexStamp`.

Compaction of the small files (`smallFile`, 2026-11-28) kept the lake from growing, but
not the reload each manifest causes.

## Decision

- `crawl.Options.SkipUnchanged`: when the crawl finds nothing new, it aborts its writers and
  its run, writes no `crawl_runs` row, publishes nothing and answers an empty `RunID`.
- The syncer sets it only for a sync its schedule queued (`TriggerSchedule`). A sync a
  person or a push asked for, and `ahto crawl`, still record their run.
- The syncer keeps the time each such sync finished (`Syncer.Checked`). `Next` counts from
  the later of the last run and that time, so the schedule does not queue the repository
  again at once.
- The repository answer (`source_list_repositories`, `source_get_repository`) shows that
  time and `unchanged` as its last sync when it is newer than the last run.

## Consequences

- A lake whose repositories have nothing new publishes no manifest, and a gateway keeps the
  engine, caches and indexes it has.
- The checked times live in memory. After a restart, the first scheduled pass fetches each
  repository once, as before, and writes nothing when nothing changed.
- `crawl_runs` no longer has a row for each scheduled check that found nothing. A count of
  checks is not in the lake; the sync jobs (`source_list_sync_jobs`) still list them.
- A gateway still reloads fully for a manifest that changes only `crawl_runs` (a manual
  sync with nothing new). A lighter reload for that case is left open.
