// The workbench's derived numbers in src/workbench-data.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { initials } from "../src/format.ts";
import { baseOf, childOf, churn, fillMonths, groupUnder, languageMix, languageOf, monthBuckets, monthsBetween, outlineOf, stopAt, stopsOf, treemap, upkeep } from "../src/workbench-data.ts";

const at = (s: string) => Date.parse(s);

test("fillMonths makes the months continuous and runs to `until`", () => {
  const m = fillMonths([
    { start: at("2025-01-01T00:00:00Z"), commits: 2, authors: 1 },
    { start: at("2025-04-01T00:00:00Z"), commits: 5, authors: 3 },
  ], at("2025-06-15T00:00:00Z"));
  assert.equal(m.length, 6);
  assert.deepEqual(m.map((x) => x.commits), [2, 0, 0, 5, 0, 0]);
  assert.equal(new Date(m[5].start).toISOString().slice(0, 7), "2025-06");
  assert.deepEqual(fillMonths([]), []);
});

test("upkeep: active, slowing, not maintained, unknown", () => {
  const months = fillMonths([{ start: at("2025-09-01T00:00:00Z"), commits: 3, authors: 1 }]);
  assert.equal(monthsBetween(at("2025-09-01T00:00:00Z"), at("2026-11-23T00:00:00Z")), 14);
  assert.equal(upkeep(months, at("2025-12-01T00:00:00Z")).state, "active");
  const s = upkeep(months, at("2026-11-23T00:00:00Z"));
  assert.equal(s.state, "slowing");
  assert.equal(s.idle, 14);
  assert.equal(s.lastYear, 0);
  assert.equal(upkeep(months, at("2027-09-01T00:00:00Z")).state, "unmaintained");
  assert.equal(upkeep([], 0).state, "unknown");
  // The edges the pill's explanation quotes: 5 months is maintained, 6 slowing, 17 slowing, 18 not.
  assert.equal(upkeep(months, at("2026-02-01T00:00:00Z")).state, "active");
  assert.equal(upkeep(months, at("2026-03-01T00:00:00Z")).state, "slowing");
  assert.equal(upkeep(months, at("2027-02-01T00:00:00Z")).state, "slowing");
  assert.equal(upkeep(months, at("2027-03-01T00:00:00Z")).state, "unmaintained");
  assert.equal(s.total, 3);
});

test("childOf, groupUnder and languageMix", () => {
  assert.deepEqual(childOf("hello/reverse/a.go", ""), { name: "hello", folder: true });
  assert.deepEqual(childOf("hello/reverse/a.go", "hello/reverse"), { name: "a.go", folder: false });
  assert.equal(childOf("outyet/main.go", "hello"), null);
  const files = [
    { path: "hello/hello.go", size: 100, lines: 10 },
    { path: "hello/reverse/reverse.go", size: 300, lines: 30 },
    { path: "outyet/main.go", size: 50, lines: 5 },
    { path: "README.md", size: 20, lines: 2 },
  ];
  assert.deepEqual(groupUnder(files, "").map((g) => [g.name, g.folder, g.files, g.lines]), [
    ["hello", true, 2, 40],
    ["outyet", true, 1, 5],
    ["README.md", false, 1, 2],
  ]);
  assert.equal(languageOf("a/b/Makefile"), "makefile");
  assert.equal(languageOf("go.mod"), "gomod");
  assert.equal(languageOf("LICENSE"), "text");
  assert.equal(languageOf("x.weird"), "weird");
  assert.equal(languageMix(files)[0].lines, 45);
  // ListFileStats carries the lake's language (go-enry); it wins over the extension.
  assert.equal(languageOf("x.weird", "Go Module"), "go module");
  assert.deepEqual(
    languageMix([{ path: "go.mod", size: 1, lines: 3, language: "Go Module" }, { path: "a.go", size: 1, lines: 9 }]).map((l) => l.lang),
    ["go", "go module"],
  );
});

test("churn, monthBuckets, initials and treemap", () => {
  const changes = [
    { commit: "c", author: "Rob Findley", time: at("2025-09-15T00:00:00Z"), subject: "weave", paths: ["internal/cmd/weave/weave.go"] },
    { commit: "b", author: "Alan Donovan", time: at("2025-05-18T00:00:00Z"), subject: "gotypes", paths: ["gotypes/README.md", "README.md"] },
    { commit: "a", author: "Alan Donovan", time: at("2024-10-14T00:00:00Z"), subject: "gotypes", paths: ["gotypes/README.md"] },
  ];
  const all = churn(changes);
  assert.equal(all.commits, 3);
  assert.deepEqual(all.files.map((f) => `${f.path} ${f.changes} ${f.owner}`), [
    "gotypes/README.md 2 Alan Donovan",
    "internal/cmd/weave/weave.go 1 Rob Findley",
    "README.md 1 Alan Donovan",
  ]);
  assert.deepEqual(all.authors.map((a) => `${a.name} ${a.changes} ${a.files}`), ["Alan Donovan 2 2", "Rob Findley 1 1"]);
  const g = churn(changes, "gotypes");
  assert.equal(g.commits, 2);
  assert.deepEqual(g.files.map((f) => f.path), ["gotypes/README.md"]);
  assert.deepEqual(monthBuckets(changes, "gotypes").map((b) => b.commits), [1, 1]);
  assert.equal(initials("Rob Findley"), "RF");
  assert.equal(initials("gopherbot"), "G");
  const tiles = treemap([{ value: 3, item: "a" }, { value: 1, item: "b" }], { w: 4, h: 1 });
  assert.deepEqual(tiles.map((t) => [t.item, t.w]), [["a", 3], ["b", 1]]);
  assert.equal(Math.round(treemap([1, 2, 3, 4].map((v) => ({ value: v, item: v })), { w: 10, h: 6 }).reduce((n, t) => n + t.w * t.h, 0)), 60);
});

test("outlineOf reads Go declarations, blocks and methods", () => {
  const go = "package main\n\nimport (\n\t\"fmt\"\n)\n\nfunc usage() {\n}\n\nvar (\n\tgreeting = 1\n\t_ = 2\n)\n\ntype T struct{}\n\nfunc (t *T) Run() {}\n";
  assert.deepEqual(
    outlineOf(go, "go").map((s) => `${s.kind} ${s.name} ${s.line}`),
    ["pkg main 1", "func usage() 7", "var greeting 11", "type T 15", "func T.Run() 17"],
  );
});

test("outlineOf skips Markdown headings inside a fence and knows nothing of plain text", () => {
  const md = "# Title\n\n```sh\n# not a heading\n```\n## Part\n## [hello](hello/) and `go`\n";
  assert.deepEqual(outlineOf(md, "markdown").map((s) => `${s.kind} ${s.name} ${s.line}`), ["h1 Title 1", "h2 Part 6", "h2 hello and go 7"]);
  assert.deepEqual(outlineOf("ANY TEXT\n", "text"), []);
});

test("outlineOf for Markdown is the renderer's contents: setext and unspaced headings, front matter skipped", () => {
  const md = "---\ntitle: x\n---\nGo ESL\n====\n\n###Introduction\n```\n# not one\n```\n";
  assert.deepEqual(outlineOf(md, "markdown").map((s) => `${s.kind} ${s.name} ${s.line}`), ["h1 Go ESL 4", "h3 Introduction 7"]);
});

test("stopsOf keeps each month's newest commit, oldest month first, and stopAt finds the path as it stood", () => {
  const s = stopsOf([
    { commit: "e", time: at("2024-03-02T00:00:00Z") },
    { commit: "d", time: at("2024-03-20T00:00:00Z") }, // later in time though older in the history
    { commit: "c", time: at("2024-01-31T23:00:00Z") },
    { commit: "b", time: at("2024-01-05T00:00:00Z") },
    { commit: "z", time: 0 },
  ]);
  assert.deepEqual(s.map((x) => `${new Date(x.month).toISOString().slice(0, 7)}:${x.commit}`), ["2024-01:c", "2024-03:d"]);
  assert.equal(stopAt(s, at("2024-02-01T00:00:00Z"))?.commit, "c");
  assert.equal(stopAt(s, at("2024-03-01T00:00:00Z"))?.commit, "d");
  assert.equal(stopAt(s, at("2023-12-01T00:00:00Z"))?.commit, "c");
  assert.equal(stopAt([], 0), undefined);
  // Each month's oldest commit too, and what a stop is shown against.
  assert.deepEqual(s.map((x) => x.first), ["b", "e"]);
  assert.equal(baseOf(s, 0), "b^");
  assert.equal(baseOf(s, 1), "c");
  const same = stopsOf([{ commit: "y", time: at("2024-05-01T00:00:00Z") }, { commit: "x", time: at("2024-05-01T00:00:00Z") }]);
  assert.deepEqual(same.map((x) => [x.commit, x.first]), [["y", "x"]], "newest first: the first seen is the newer of equals");
});
