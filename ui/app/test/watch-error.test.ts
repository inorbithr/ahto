// What a failed watch puts in the page (src/watch.ts stores readError(e); #1435, after #1416). Written for ahto on 2026-12-10.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError, readError, userError } from "../src/api.ts";
import { tapError } from "../src/agent-tap.ts";

const SHORT = "ahto could not read this right now.";
const PARAGRAPH = "Out of Memory Error: failed to allocate 268.4 MiB (4.7 GiB/4.7 GiB used). Database was started in in-memory mode; set memory_limit and temp_directory, see https://duckdb.org/docs/guides/performance/how_to_tune_workloads ".repeat(3);

test("a 5xx on a watch stores the short line; the paragraph reaches neither ReadFailed nor the tap note", () => {
  const debug = console.debug;
  const seen: unknown[][] = [];
  console.debug = (...a: unknown[]) => void seen.push(a);
  try {
    for (const e of [new ApiError(PARAGRAPH, 500, "internal"), new ApiError(PARAGRAPH, 503), new Error(`rpc error: code = Internal desc = ${PARAGRAPH}`)]) {
      const stored = readError(e); // what useWatch puts as `error`
      assert.equal(stored, SHORT);
      const card = userError(stored).text; // ReadFailed(error=stored)
      const tap = tapError(stored); // the Agent tap note
      for (const shown of [stored, card, tap?.text ?? ""]) {
        assert.ok(!shown.includes("Out of Memory") && !shown.includes("duckdb.org"));
        assert.equal(shown, SHORT);
      }
    }
    assert.ok(seen.length >= 3, "the raw text goes to console.debug");
  } finally {
    console.debug = debug;
  }
});

test("a permission_denied line passes through, and the tap still marks it refused", () => {
  const stored = readError(new ApiError("permission denied: this repository is not public", 403, "permission_denied"));
  assert.equal(stored, "permission denied: this repository is not public");
  assert.equal(userError(stored).text, stored);
  assert.deepEqual(tapError(stored), { refused: true, text: stored });
  assert.equal(tapError(SHORT)?.refused, false);
});
