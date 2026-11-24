// The lake's query errors (proto ahto.source.v1.QueryError, ahto 0019639): reading the detail out of a failure
// body, and turning its position into a line, a column and a span to underline.
import assert from "node:assert/strict";
import { test } from "node:test";
import { queryFault } from "../src/api.ts";
import { spotOf } from "../src/query-data.ts";

const QE = "type.googleapis.com/ahto.source.v1.QueryError";

test("queryFault reads the QueryError detail the server sends", () => {
  const details = [{ "@type": QE, kind: "parser", message: 'syntax error at or near "SELEC"', position: 0, length: 5 }];
  assert.deepEqual(queryFault(details), { kind: "parser", message: 'syntax error at or near "SELEC"', position: 0, length: 5 });
});

test("queryFault: no position when the server names none, length 0 when unknown", () => {
  const d = [{ "@type": QE, kind: "catalog", message: "Table with name x does not exist!" }];
  assert.deepEqual(queryFault(d), { kind: "catalog", message: "Table with name x does not exist!", position: undefined, length: 0 });
});

test("queryFault ignores other details, bad shapes and public mode's missing details", () => {
  assert.equal(queryFault(undefined), undefined);
  assert.equal(queryFault([]), undefined);
  assert.equal(queryFault("x"), undefined);
  assert.equal(queryFault([null, { "@type": "type.googleapis.com/google.rpc.ErrorInfo", reason: "x" }]), undefined);
  assert.equal(queryFault([{ "@type": QE }]), undefined);
  assert.deepEqual(queryFault([{ "@type": QE, kind: "parser", message: "m", position: -1, length: -2 }]), {
    kind: "parser",
    message: "m",
    position: undefined,
    length: 0,
  });
});

test("spotOf: first line, the word underlined", () => {
  assert.deepEqual(spotOf("SELEC * FROM commits", 0, 5), { line: 1, column: 1, text: "SELEC * FROM commits", from: 0, to: 5 });
});

test("spotOf: a later line, leading whitespace counted", () => {
  const sql = "  SELECT *\nFROM commits\nWHER x = 1";
  assert.deepEqual(spotOf(sql, sql.indexOf("WHER"), 4), { line: 3, column: 1, text: "WHER x = 1", from: 0, to: 4 });
  assert.deepEqual(spotOf(sql, sql.indexOf("commits"), 0), { line: 2, column: 6, text: "FROM commits", from: 5, to: 6 });
});

test("spotOf: the span stops at the line's end; at the very end it still marks one place", () => {
  const sql = "SELECT a\nFROM t";
  assert.deepEqual(spotOf(sql, 7, 50), { line: 1, column: 8, text: "SELECT a", from: 7, to: 8 });
  assert.deepEqual(spotOf(sql, sql.length, 0), { line: 2, column: 7, text: "FROM t", from: 6, to: 7 });
  assert.equal(spotOf(sql, sql.length + 1), null);
  assert.equal(spotOf(sql, -1), null);
});
