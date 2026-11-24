// The function client's pure parts in src/functions.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { fromJson } from "@bufbuild/protobuf";
import { ApiError } from "../src/api.ts";
import { BatchSchema } from "../src/gen/ahto/function/v1/function_pb.ts";
import {
  batchJson,
  batchTable,
  ColumnType,
  failureText,
  inputBatch,
  matchFiles,
  pathMatches,
  refusalText,
  serverText,
  shortVersion,
  Trigger,
  triggerText,
  triggerWord,
  typeText,
} from "../src/functions.ts";

test("inputBatch: varchar columns, padded as nulls, and its JSON is what the server takes", () => {
  const b = inputBatch(["blob_oid", "path"], [["a", "b"], ["x.go"]]);
  assert.equal(b.rows, 2n);
  assert.deepEqual(batchJson(b), {
    rows: "2",
    columns: [
      { name: "blob_oid", type: "COLUMN_TYPE_VARCHAR", strings: ["a", "b"] },
      { name: "path", type: "COLUMN_TYPE_VARCHAR", strings: ["x.go", ""], nulls: [false, true] },
    ],
  });
  assert.equal(inputBatch(["blob_oid"], [[]]).rows, 0n);
});

test("batchTable: the server's answer as rows, int64 whole, nulls kept", () => {
  // As POST /v1/functions/todo_count/call answered on 2026-11-24.
  const b = fromJson(BatchSchema, {
    rows: "2",
    columns: [
      { name: "blob_oid", type: "COLUMN_TYPE_VARCHAR", strings: ["aa", "bb"] },
      { name: "todos", type: "COLUMN_TYPE_INT32", ints: ["0", "3"] },
      { name: "big", type: "COLUMN_TYPE_INT64", ints: ["9007199254740993", "1"], nulls: [false, true] },
      { name: "ok", type: "COLUMN_TYPE_BOOLEAN", bools: [true, false] },
    ],
  });
  const t = batchTable(b);
  assert.deepEqual(t.columns, ["blob_oid", "todos", "big", "ok"]);
  assert.deepEqual(t.rows, [
    ["aa", "0", "9007199254740993", "true"],
    ["bb", "3", null, "false"],
  ]);
  assert.deepEqual(batchTable(null), { columns: [], types: [], rows: [] });
});

test("words: triggers, types and versions", () => {
  assert.equal(triggerText(Trigger.BLOB), "Every new file version");
  assert.equal(triggerText(Trigger.CALL), "When called");
  assert.equal(triggerWord(Trigger.COMMIT), "on_commit");
  assert.equal(triggerWord(0 as Trigger), "unset");
  assert.equal(typeText(ColumnType.INT32), "int32");
  assert.equal(typeText(ColumnType.VARCHAR), "varchar");
  assert.equal(shortVersion("sha256:0123456789abcdef0123"), "0123456789ab");
});

test("failureText and refusalText: a plain line per code", () => {
  assert.match(failureText({ code: "deadline_exceeded" }), /deadline/);
  assert.match(failureText({ code: "bad_input" }), /columns it reads/);
  assert.equal(failureText({ code: "my_own" }), "It reported “my_own”.");
  assert.equal(failureText(null), "");
  assert.match(refusalText(new ApiError("x", 409, "already_exists")), /Replace it/);
  assert.match(refusalText(new ApiError("x", 403, "permission_denied")), /Upload the files/);
  assert.match(refusalText(new ApiError("the body is larger than 1 bytes", 413, "invalid_argument")), /server could not use/);
  assert.match(refusalText(new ApiError("big", 413)), /64 MiB/);
  assert.equal(refusalText(new ApiError("odd", 418)), "odd");
  assert.equal(refusalText(new Error("plain")), "plain");
  assert.equal(
    serverText(new Error('rpc error: code = AlreadyExists desc = a function "todo_count" exists; set replace to replace it')),
    'a function "todo_count" exists; set replace to replace it',
  );
});

test("pathMatches: Go's path.Match on the whole path", () => {
  assert.ok(pathMatches("*.go", "main.go"));
  assert.ok(!pathMatches("*.go", "cmd/main.go"));
  assert.ok(pathMatches("cmd/*.go", "cmd/main.go"));
  assert.ok(pathMatches("src/?ib.rs", "src/lib.rs"));
  assert.ok(pathMatches("[a-c]*.py", "b.py"));
  assert.ok(!pathMatches("[^a-c]*.py", "b.py"));
  assert.ok(pathMatches("a\\*b", "a*b"));
  assert.ok(pathMatches("v1.2/x", "v1.2/x") && !pathMatches("v1.2/x", "v1x2/x"));
  assert.ok(!pathMatches("[a-", "a"));
});

test("matchFiles: languages in any case, the size limit and the paths", () => {
  const files = [
    { path: "a.go", oid: "1", size: 10, language: "Go" },
    { path: "b.py", oid: "2", size: 2 << 20, language: "Python" },
    { path: "README.md", oid: "3", size: 5, language: "Markdown" },
    { path: "cmd/c.go", oid: "4", size: 10, language: "Go" },
  ];
  const f = { matchLanguages: ["go", "python"], matchPaths: [] as string[], matchMaxBytes: 1n << 20n };
  assert.deepEqual(matchFiles(f, files).map((e) => e.oid), ["1", "4"]);
  assert.deepEqual(matchFiles({ ...f, matchPaths: ["cmd/*"] }, files).map((e) => e.oid), ["4"]);
  assert.equal(matchFiles({ matchLanguages: [], matchPaths: [], matchMaxBytes: 0n }, files).length, 4);
});
