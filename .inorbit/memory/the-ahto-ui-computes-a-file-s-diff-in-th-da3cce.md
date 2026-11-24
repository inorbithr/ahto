---
id: the-ahto-ui-computes-a-file-s-diff-in-th-da3cce
kind: fact
scope: project
created: 2026-11-24T14:57:11.798194Z
updated: 2026-11-24T14:57:11.798194Z
checked: 2026-11-24
why: There is no DiffFile RPC yet (asked of ahto 2026-11-24); the probe failed on that 404 before the skip.
pinned: false
refs: []
---
The ahto UI computes a file's diff in the browser from two GetFile reads; a vs ending in ^ means the commit's parent, and when GetCommit.changes says status A for the path the parent read is skipped (it would 404).
