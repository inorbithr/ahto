// The workbench's derived numbers in src/workbench-data.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { initials } from "../src/format.ts";
import { add, baseOf, bucketText, childOf, churn, fillBuckets, fillMonths, fitScale, nextStop, rangeOf, rangeText, snap, startOf, stepsBetween, windowOf, groupUnder, languageMix, languageOf, monthBuckets, monthsBetween, outlineOf, roleCounts, roleLabel, stopAt, stopsOf, treemap, upkeep } from "../src/workbench-data.ts";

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
  assert.deepEqual(s.map((x) => `${new Date(x.start).toISOString().slice(0, 7)}:${x.commit}`), ["2024-01:c", "2024-03:d"]);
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

test("startOf, add and stepsBetween agree at every scale, in UTC, across a leap day and year end", () => {
  const t = at("2024-02-29T13:45:10Z");
  assert.equal(startOf(t, "year"), at("2024-01-01T00:00:00Z"));
  assert.equal(startOf(t, "month"), at("2024-02-01T00:00:00Z"));
  assert.equal(startOf(t, "day"), at("2024-02-29T00:00:00Z"));
  assert.equal(startOf(t, "hour"), at("2024-02-29T13:00:00Z"));
  assert.equal(add(t, "month", 11), at("2025-01-01T00:00:00Z"));
  assert.equal(add(t, "day", 1), at("2024-03-01T00:00:00Z"));
  assert.equal(add(t, "hour", -14), at("2024-02-28T23:00:00Z"));
  assert.equal(add(t, "year", -1), at("2023-01-01T00:00:00Z"));
  assert.equal(stepsBetween(at("2023-11-30T00:00:00Z"), t, "month"), 3);
  assert.equal(stepsBetween(at("2023-12-31T23:59:00Z"), at("2024-01-01T00:00:00Z"), "day"), 1);
  assert.equal(stepsBetween(t, t, "hour"), 0);
  assert.equal(bucketText(t, "year"), "2024");
  assert.equal(bucketText(t, "month"), "2024-02");
  assert.equal(bucketText(t, "day"), "2024-02-29");
  assert.equal(bucketText(t, "hour"), "2024-02-29 13:00");
});

test("a range is whole buckets in either order, reads as words, and widens to a coarser scale", () => {
  const r = rangeOf(at("2024-07-15T00:00:00Z"), at("2024-03-02T00:00:00Z"), "month");
  assert.deepEqual(r, { from: at("2024-03-01T00:00:00Z"), to: at("2024-08-01T00:00:00Z") });
  assert.equal(rangeText(r, "month"), "2024-03 → 2024-07");
  assert.equal(rangeText(rangeOf(at("2024-03-05T10:00:00Z"), at("2024-03-05T10:00:00Z"), "day"), "day"), "2024-03-05");
  assert.deepEqual(snap(r, "year"), { from: at("2024-01-01T00:00:00Z"), to: at("2025-01-01T00:00:00Z") });
  assert.deepEqual(snap(r, "day"), r);
  // Zoom: the finest scale the range fits in, of those offered.
  assert.equal(fitScale(r, 160), "day");
  assert.equal(fitScale(r, 60), "month");
  assert.equal(fitScale(r, 4), "year");
  assert.equal(fitScale(rangeOf(at("2024-03-05T00:00:00Z"), at("2024-03-06T00:00:00Z"), "day"), 60), "hour");
  assert.equal(fitScale(rangeOf(at("2024-03-05T00:00:00Z"), at("2024-03-06T00:00:00Z"), "day"), 60, ["year", "month", "day"]), "day");
});

test("the window shows everything that fits, else the range in the middle, else ends at the anchor; never past the ends", () => {
  const first = at("2020-01-01T00:00:00Z");
  const last = at("2024-12-01T00:00:00Z"); // 60 months
  assert.deepEqual(windowOf({ first, last, scale: "month", cap: 80 }), { from: first, n: 60 });
  assert.deepEqual(windowOf({ first, last, scale: "month", cap: 24 }), { from: at("2023-01-01T00:00:00Z"), n: 24 });
  assert.deepEqual(windowOf({ first, last, scale: "month", cap: 24, anchor: at("2021-06-10T00:00:00Z") }), { from: at("2020-01-01T00:00:00Z"), n: 24 });
  const r = rangeOf(at("2022-01-01T00:00:00Z"), at("2022-04-01T00:00:00Z"), "month"); // 4 months
  assert.deepEqual(windowOf({ first, last, scale: "month", cap: 24, range: r }), { from: at("2021-03-01T00:00:00Z"), n: 24 });
  const wide = rangeOf(at("2022-01-01T00:00:00Z"), at("2024-12-01T00:00:00Z"), "month");
  assert.deepEqual(windowOf({ first, last, scale: "month", cap: 24, range: wide }), { from: at("2022-01-01T00:00:00Z"), n: 24 }, "a wider range shows from its start");
});

test("fillBuckets makes n continuous buckets with zeros, and fillMonths still runs to `until`", () => {
  const b = fillBuckets([{ start: at("2024-03-05T10:20:00Z"), commits: 2, authors: 1 }], "hour", at("2024-03-05T09:00:00Z"), 3);
  assert.deepEqual(b.map((x) => [bucketText(x.start, "hour"), x.commits]), [["2024-03-05 09:00", 0], ["2024-03-05 10:00", 2], ["2024-03-05 11:00", 0]]);
  assert.equal(fillMonths([{ start: at("2024-01-01T00:00:00Z"), commits: 1, authors: 1 }], at("2024-03-09T00:00:00Z")).length, 3);
});

test("stopsOf by the day, and Play's next stop stays within the range and ends after it", () => {
  const s = stopsOf(
    [
      { commit: "d", time: at("2024-03-07T09:00:00Z") },
      { commit: "c", time: at("2024-03-06T18:00:00Z") },
      { commit: "b", time: at("2024-03-06T08:00:00Z") },
      { commit: "a", time: at("2024-03-01T08:00:00Z") },
    ],
    "day",
  );
  assert.deepEqual(s.map((x) => `${bucketText(x.start, "day")}:${x.first}..${x.commit}`), ["2024-03-01:a..a", "2024-03-06:b..c", "2024-03-07:d..d"]);
  assert.equal(nextStop(s, -1), 0);
  assert.equal(nextStop(s, 2), 3);
  const r = rangeOf(at("2024-03-02T00:00:00Z"), at("2024-03-06T00:00:00Z"), "day");
  assert.equal(nextStop(s, -1, r), 1, "starts at the range's first stop");
  assert.equal(nextStop(s, 0, r), 1, "from outside the range, its first stop");
  assert.equal(nextStop(s, 1, r), 3, "after the range's last stop, done");
  assert.equal(nextStop(s, 0, rangeOf(at("2025-01-01T00:00:00Z"), at("2025-01-02T00:00:00Z"), "day")), 3, "an empty range is done at once");
});

test("roleCounts: the roles present in ROLES order with their counts; none from an old gateway", () => {
  const f = (path: string, role?: string) => ({ path, size: 1, lines: 1, role });
  assert.deepEqual(roleCounts([f("a.go", "code"), f("x", "zeta"), f("README.md", "docs"), f("a_test.go", "test"), f("b.go", "code")]), [
    { role: "code", files: 2 },
    { role: "test", files: 1 },
    { role: "docs", files: 1 },
    { role: "zeta", files: 1 },
  ]);
  assert.deepEqual(roleCounts([f("a.go"), f("b.go")]), []);
  assert.deepEqual([roleLabel("test"), roleLabel("ci"), roleLabel("code")], ["tests", "CI", "code"]);
});
