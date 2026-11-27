---
id: the-ahto-ui-computes-a-file-s-diff-in-th-da3cce
kind: fact
scope: project
created: 2026-11-24T14:57:11.798194Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: There is no DiffFile RPC yet (2026-11-24); a UI probe failed on the 404 of a new file's parent read until the skip was added.
pinned: false
refs: []
---
The ahto UI computes a file's diff in the browser from two GetFile reads. A `vs` value ending in ^ means the commit's parent, and when GetCommit.changes says status A for the path, the parent read is skipped (it would 404).
