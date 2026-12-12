// userError (src/api.ts): what a page says of a failed read (issue #1414). A person-actionable failure keeps the
// server's line; internal, unknown, unavailable, resource_exhausted, deadline_exceeded, any 5xx and a network error
// say one short line, never the gateway's text (a DuckDB out-of-memory paragraph). No network.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError, userError } from "../src/api.ts";

const SHORT = "ahto could not read this right now.";
const DUCK =
  "rpc error: code = Internal desc = Out of Memory Error: failed to allocate data of size 256.0 MiB (3.7 GiB/3.7 GiB used)\n\nPlease see https://duckdb.org/docs/stable/guides/performance/how_to_tune_workloads for 'memory_limit'";

test("a person can act on these: the server's own line stays, no retry", () => {
  for (const [code, status] of [["permission_denied", 403], ["unauthenticated", 401], ["invalid_argument", 400], ["failed_precondition", 412], ["not_found", 404], ["already_exists", 409]] as const) {
    const u = userError(new ApiError("rpc error: code = X desc = that name is taken", status, code));
    assert.deepEqual(u, { text: "that name is taken", retry: false, detail: "" }, code);
  }
});

test("a permission_denied line is kept whole", () => {
  assert.equal(userError(new ApiError("no grant of yours allows this call", 403, "permission_denied")).text, "no grant of yours allows this call");
});

test("the gateway's own trouble says one short line and offers Retry", () => {
  for (const [code, status] of [["internal", 500], ["unknown", 500], ["unavailable", 503], ["resource_exhausted", 429], ["deadline_exceeded", 504]] as const) {
    const u = userError(new ApiError("raw " + code, status, code));
    assert.equal(u.text, SHORT, code);
    assert.equal(u.retry, true, code);
    assert.equal(u.detail, "raw " + code, code);
  }
});

test("with no code the status decides", () => {
  assert.equal(userError(new ApiError("bad name", 400)).text, "bad name");
  assert.equal(userError(new ApiError("down", 502)).text, SHORT);
  assert.equal(userError(new ApiError("boom", 500)).text, SHORT);
  assert.equal(userError(new ApiError("slow", 0)).text, SHORT);
});

test("a network error is the short line", () => {
  const u = userError(new TypeError("Failed to fetch"));
  assert.equal(u.text, SHORT);
  assert.equal(u.retry, true);
});

test("a long DuckDB internal message never reaches the text", () => {
  const u = userError(new ApiError(DUCK, 500, "internal"));
  assert.equal(u.text, SHORT);
  assert.doesNotMatch(u.text, /DuckDB|memory|Out of Memory|https?:/i);
  assert.match(u.detail, /Out of Memory/);
  assert.doesNotMatch(u.detail, /^rpc error/);
});

test("a string is a failure already put into words and passes through", () => {
  assert.deepEqual(userError(SHORT), { text: SHORT, retry: false, detail: "" });
});
