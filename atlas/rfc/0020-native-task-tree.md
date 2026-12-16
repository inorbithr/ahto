

## Amended by RFC 0056 (2026-12-14)

The merge rule is unchanged. Chunk 4 is cut into the steps of RFC 0056: only trees marked as shared
travel; what is signed gains `network`, `tree` and `prev_hash` (op hash v3); a `run` op kind carries
run summaries; the signature, the signer's right at that time and the clock are checked on import
and on sync.
