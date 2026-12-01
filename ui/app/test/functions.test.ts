// The function client's pure parts in src/functions.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { fromJson } from "@bufbuild/protobuf";
import { ApiError } from "../src/api.ts";
import { BatchSchema } from "../src/gen/ahto/function/v1/function_pb.ts";
import {
  argsFrom,
  batchJson,
  callBody,
  CALL_OP,
  goStarter,
  isBuiltin,
  manifestProblems,
  manifestYaml,
  parseBytes,
  starterSpec,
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

test("batchTable: the server's answer as rows, int64 and uint64 whole, nulls kept", () => {
  // As POST /v1/functions/todo_count/call answered on 2026-11-24.
  const b = fromJson(BatchSchema, {
    rows: "2",
    columns: [
      { name: "blob_oid", type: "COLUMN_TYPE_VARCHAR", strings: ["aa", "bb"] },
      { name: "todos", type: "COLUMN_TYPE_INT32", ints: ["0", "3"] },
      { name: "big", type: "COLUMN_TYPE_INT64", ints: ["9007199254740993", "1"], nulls: [false, true] },
      { name: "ok", type: "COLUMN_TYPE_BOOLEAN", bools: [true, false] },
      { name: "hash", type: "COLUMN_TYPE_UINT64", uints: ["18446744073709551615", "9223372036854775808"] },
    ],
  });
  const t = batchTable(b);
  assert.deepEqual(t.columns, ["blob_oid", "todos", "big", "ok", "hash"]);
  assert.deepEqual(t.rows, [
    ["aa", "0", "9007199254740993", "true", "18446744073709551615"],
    ["bb", "3", null, "false", "9223372036854775808"],
  ]);
  // And back out as the gateway reads it: uint64 values as exact decimal strings.
  const out = batchJson(b) as { columns: { name: string; uints?: string[] }[] };
  assert.deepEqual(out.columns.find((c) => c.name === "hash")?.uints, ["18446744073709551615", "9223372036854775808"]);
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

test("argsFrom: trimmed, empty optional ones left to the server, and what is wrong with the rest", () => {
  const params = [
    { name: "path", type: "path", description: "", default: "", required: false, choices: [] },
    { name: "limit", type: "int", description: "", default: "50", required: false, choices: [] },
    { name: "bucket", type: "choice", description: "", default: "month", required: false, choices: ["week", "month"] },
    { name: "import", type: "string", description: "", default: "", required: true, choices: [] },
  ] as Parameters<typeof argsFrom>[0];
  assert.deepEqual(argsFrom(params, { path: " src/ ", limit: "", bucket: "week", import: "fmt" }), { args: { path: "src/", bucket: "week", import: "fmt" }, problems: [] });
  const bad = argsFrom(params, { limit: "5x", bucket: "day" });
  assert.deepEqual(bad.problems, ["limit wants a whole number", "bucket wants one of week, month", "import is needed"]);
  assert.ok(isBuiltin({ kind: "builtin" }) && !isBuiltin({ kind: "" }));
});

test("callBody and CALL_OP: the body callFunction sends and the route the samples show", () => {
  assert.deepEqual(callBody({ repository: "github.com/a/b", args: { limit: "5" } }), { repository: "github.com/a/b", args: { limit: "5" } });
  assert.deepEqual(callBody({ repository: "r", commit: "c", args: {} }), { repository: "r", commit_oid: "c" });
  assert.equal(CALL_OP.path, "/v1/functions/{name}/call");
  assert.equal(CALL_OP.method, "POST");
});

test("the designer's starter is a manifest the server takes, written like the todo_count example", () => {
  const m = { ...starterSpec("on_blob", "todo_count"), languages: "go, rust, python" };
  assert.deepEqual(manifestProblems(m), []);
  assert.equal(
    manifestYaml(m),
    [
      "name: todo_count",
      "module: todo_count.wasm",
      "trigger: on_blob",
      "input:",
      "  match: { language: [go, rust, python], max_bytes: 1MiB }",
      "  columns: [blob_oid]",
      "output:",
      "  columns: { blob_oid: varchar, count: int64 }",
      "grants: [blobs]",
      "limits: { memory: 64MiB, deadline_per_batch: 5s, batch_rows: 4096 }",
      "",
    ].join("\n"),
  );
  for (const t of ["on_commit", "on_snapshot", "on_view", "on_call"] as const) assert.deepEqual(manifestProblems(starterSpec(t)), [], t);
  assert.doesNotMatch(manifestYaml(starterSpec("on_call")), /input:|match/);
});

test("manifestProblems: what the server would refuse", () => {
  const m = starterSpec("on_blob");
  assert.match(manifestProblems({ ...m, name: "My-fn" }).join(), /lower case/);
  assert.match(manifestProblems({ ...m, input: [] }).join(), /reads blob_oid/);
  assert.match(manifestProblems({ ...m, output: [{ name: "blob_oid", type: "int64" }] }).join(), /writes blob_oid as varchar/);
  assert.match(manifestProblems({ ...m, output: [] }).join(), /at least one output/);
  assert.match(manifestProblems({ ...m, output: [...m.output, { name: "count", type: "int32" }] }).join(), /count is named twice/);
  assert.match(manifestProblems({ ...m, batchRows: "0" }).join(), /1 to 1048576/);
  assert.match(manifestProblems({ ...m, maxBytes: "1MB" }).join(), /KiB, MiB or GiB/);
  assert.match(manifestProblems({ ...m, paths: "src/[a" }).join(), /unclosed/);
  assert.equal(parseBytes("1MiB"), 1 << 20);
  assert.equal(parseBytes("512"), 512);
  assert.equal(parseBytes("1 GB"), null);
});

test("goStarter: reads the key column, a slice per output column, and the placeholder import", () => {
  const go = goStarter(starterSpec("on_blob", "todo_count"));
  assert.match(go, /guest\.Handle\(run\)/);
  assert.match(go, /range req\.Rows\.Strings\("blob_oid"\)/);
  assert.match(go, /host\.ReadBlob\(blobOidIn\)/);
  assert.match(go, /AddStrings\("blob_oid", blobOid\)\.\n\t\tAddInt64\("count", count\), nil/);
  assert.match(go, /"<ahto module>\/src\/function\/guest"/);
  assert.doesNotMatch(go, /github\.com\/(inorbithr|0x19)\//);
  assert.match(goStarter(starterSpec("on_call")), /host\.Query/);
});
