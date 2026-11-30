// The selection toolbar's helpers in src/selection-bar.ts (study 0025, step 3), against a fake fetch. The
// symbol_history columns follow the live gateway's answer on 2026-11-29 (commit_oid, time in seconds, author,
// subject, path, kind, container, change, signature, line, lines), with invented commits, names and paths.
// Written for ahto on 2026-11-29.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import {
  changeText,
  clearSelectionBar,
  enclosing,
  historyOf,
  loadHistory,
  loadSpans,
  pinnedLink,
  selectedLines,
  spansOf,
  spansSql,
  type Span,
} from "../src/selection-bar.ts";
import { clearSourceCache } from "../src/source.ts";

const BLOB = "a".repeat(40);
const C = "c".repeat(40);

test("spansSql takes only an object id, so nothing but hex reaches the SQL", () => {
  assert.match(spansSql(BLOB), new RegExp(`blob_oid = '${BLOB}'`));
  assert.doesNotThrow(() => spansSql("b".repeat(64)), "a SHA-256 id");
  for (const bad of ["", "abc", `${BLOB}' or '1'='1`, "A".repeat(40), "g".repeat(40)]) assert.throws(() => spansSql(bad), /not a blob id/);
});

test("spansOf keeps rows that are a named span and skips the rest", () => {
  const s = spansOf([
    ["ChangesQuery", "method", "Repo", 9, "43"],
    ["", "function", "", 1, 2],
    ["Bad", "function", "", 5, 4],
    ["Zero", "function", null, 0, 3],
    [7, "function", "", 1, 2],
    ["Loose", null, null, 3n, 3n],
  ]);
  assert.deepEqual(s, [
    { name: "ChangesQuery", kind: "method", container: "Repo", from: 9, to: 43 },
    { name: "Loose", kind: "", container: "", from: 3, to: 3 },
  ]);
});

test("enclosing picks the narrowest definition with a history that covers every selected line", () => {
  const all: Span[] = [
    { name: "Repo", kind: "struct", container: "", from: 1, to: 100 },
    { name: "ChangesQuery", kind: "method", container: "Repo", from: 9, to: 43 },
    { name: "rows", kind: "variable", container: "", from: 12, to: 12 },
    { name: "Other", kind: "function", container: "", from: 50, to: 60 },
  ];
  assert.equal(enclosing(all, { from: 12, to: 12 })?.name, "ChangesQuery", "a variable has no history of its own");
  assert.equal(enclosing(all, { from: 9, to: 43 })?.name, "ChangesQuery", "both ends inclusive");
  assert.equal(enclosing(all, { from: 40, to: 55 })?.name, "Repo", "lines across two definitions belong to the one around both");
  assert.equal(enclosing(all, { from: 99, to: 101 }), null);
  assert.equal(enclosing([], { from: 1, to: 1 }), null);
});

test("pinnedLink names the commit, not the branch, and the lines", () => {
  const link = pinnedLink("https://demo.ahto.dev/", "r1", C, "src/query/changes.go", { from: 94, to: 96 });
  assert.ok(link.startsWith("https://demo.ahto.dev/#/code/"), link);
  assert.ok(link.includes(C), link);
  assert.ok(link.endsWith("#L94-L96") || /L94-L96$/.test(link), link);
});

test("selectedLines orders the two ends and refuses an end outside the code", () => {
  assert.deepEqual(selectedLines(7, 3), { from: 3, to: 7 });
  assert.deepEqual(selectedLines(5, 5), { from: 5, to: 5 });
  assert.equal(selectedLines(null, 3), null);
  assert.equal(selectedLines(3, 0), null);
  assert.equal(selectedLines(Number.NaN, 2), null);
});

const COLS = ["commit_oid", "time", "author", "subject", "path", "kind", "container", "change", "signature", "line", "lines"];

test("historyOf reads rows by column name, turns seconds into milliseconds and skips a row without a commit", () => {
  const h = historyOf(COLS, [
    ["1".repeat(40), "1795791864", "Ada Lovelace", "feat(query): changes", "src/query/changes.go", "method", "Repo", "added", "func (r *Repo) ChangesQuery()", "9", "35"],
    ["", "1795791864", "Nobody", "x", "x.go", "method", "", "body", "", "1", "1"],
  ]);
  assert.deepEqual(h, [{ commit: "1".repeat(40), time: 1795791864000, author: "Ada Lovelace", subject: "feat(query): changes", path: "src/query/changes.go", change: "added" }]);
  assert.deepEqual(historyOf(["commit_oid"], [["2".repeat(40)]])[0], { commit: "2".repeat(40), time: 0, author: "", subject: "", path: "", change: "" });
});

test("changeText says what a change did and passes an unknown one through", () => {
  assert.equal(changeText("added"), "Added");
  assert.equal(changeText("signature"), "Signature changed");
  assert.equal(changeText("renamed"), "renamed");
});

// A gateway: RunQuery answers the spans, symbol_history its rows (or an error once `fail` is set).
let asked: { url: string; body: string }[] = [];
let fail = false;
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
const strings = (name: string, v: string[]) => ({ name, type: "COLUMN_TYPE_VARCHAR", ints: [], floats: [], bools: [], blobs: [], strings: v, nulls: v.map(() => false) });
beforeEach(() => {
  asked = [];
  fail = false;
  clearSourceCache();
  clearSelectionBar();
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    asked.push({ url, body: String(init?.body ?? "") });
    if (url.includes("/source/query")) {
      if (fail) return new Response(JSON.stringify({ code: "unavailable", message: "lake busy" }), { status: 503, headers: { "content-type": "application/json" } });
      return json({ columns: [], rows: [["ChangesQuery", "method", "Repo", 9, 43]], truncated: false });
    }
    if (url.includes("/symbol_history/call")) {
      if (fail) return json({ error: { code: "invalid_argument", message: "no such symbol" } });
      const row = ["1".repeat(40), "1795791864", "Ada Lovelace", "feat(query): changes", "src/query/changes.go", "method", "Repo", "added", "", "9", "35"];
      return json({ rows: { rows: "1", columns: COLS.map((c, i) => strings(c, [row[i]])) } });
    }
    return new Response("not here", { status: 404 });
  }) as typeof fetch;
});

test("loadSpans asks once per blob and forgets a failed read", async () => {
  const a = await loadSpans(BLOB);
  await loadSpans(BLOB);
  assert.deepEqual(a, [{ name: "ChangesQuery", kind: "method", container: "Repo", from: 9, to: 43 }]);
  assert.equal(asked.filter((x) => x.url.includes("/source/query")).length, 1, "a blob never changes, so the second read is kept");

  fail = true;
  await assert.rejects(loadSpans("d".repeat(40)));
  fail = false;
  assert.equal((await loadSpans("d".repeat(40))).length, 1, "the failure was not kept");
  await assert.rejects(loadSpans("not-a-blob"), /not a blob id/);
});

test("loadHistory asks symbol_history for the definition at the commit and throws its error", async () => {
  const s: Span = { name: "ChangesQuery", kind: "method", container: "Repo", from: 9, to: 43 };
  const h = await loadHistory("r1", C, "src/query/changes.go", s, 20);
  assert.equal(h.length, 1);
  assert.equal(h[0].change, "added");
  const call = asked.find((x) => x.url.includes("/symbol_history/call"));
  assert.ok(call);
  const body = JSON.parse(call.body);
  assert.equal(body.repository, "r1");
  assert.equal(body.commit_oid, C);
  assert.deepEqual(body.args, { name: "ChangesQuery", path: "src/query/changes.go", limit: "20", container: "Repo" });

  const noContainer = await loadHistory("r1", C, "a.go", { ...s, container: "" });
  assert.equal(noContainer.length, 1);
  assert.equal("container" in JSON.parse(asked.at(-1)!.body).args, false, "a top-level function names no container");

  fail = true;
  await assert.rejects(loadHistory("r1", C, "a.go", s), /no such symbol/);
});
