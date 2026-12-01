// The workbench's derived numbers in src/workbench-data.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { initials } from "../src/format.ts";
import { axisOf, clampFrom, commitsIn, deltaText, liveMonths, periodsOf, slotCount, slotOf, slotStart, wholeMonths, yearRows } from "../src/workbench-data.ts";
import { add, baseFor, bucketStop, bucketText, childOf, churn, fillBuckets, fillMonths, fitScale, nextStop, rangeOf, rangeText, snap, startOf, stepsBetween, windowOf, groupUnder, languageMix, languageOf, monthBuckets, monthsBetween, outlineOf, roleCounts, roleLabel, startAfter, startAt, stopStarts, stopsOf, treemap, upkeep } from "../src/workbench-data.ts";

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

test("stopsOf keeps each month's newest commit, oldest month first, and startAt finds the path as it stood", () => {
  const s = stopsOf([
    { commit: "e", time: at("2024-03-02T00:00:00Z") },
    { commit: "d", time: at("2024-03-20T00:00:00Z") }, // later in time though older in the history
    { commit: "c", time: at("2024-01-31T23:00:00Z") },
    { commit: "b", time: at("2024-01-05T00:00:00Z") },
    { commit: "z", time: 0 },
  ]);
  assert.deepEqual(s.map((x) => `${new Date(x.start).toISOString().slice(0, 7)}:${x.commit}`), ["2024-01:c", "2024-03:d"]);
  // The stops' starts come from the bars (GetActivity's buckets with commits), oldest first.
  const starts = stopStarts([
    { start: at("2024-03-01T00:00:00Z"), commits: 2 },
    { start: at("2024-02-01T00:00:00Z"), commits: 0 },
    { start: at("2024-01-01T00:00:00Z"), commits: 2 },
  ]);
  assert.deepEqual(starts, s.map((x) => x.start), "the bars name the same stops the history does");
  assert.equal(startAt(starts, at("2024-02-01T00:00:00Z")), 0, "an empty month shows the path as it stood");
  assert.equal(startAt(starts, at("2024-03-01T00:00:00Z")), 1);
  assert.equal(startAt(starts, at("2023-12-01T00:00:00Z")), 0, "before the first, the first");
  assert.equal(startAt([], 0), -1);
  assert.equal(startAfter(starts, at("2024-01-20T00:00:00Z")), 1);
  assert.equal(startAfter(starts, at("2023-01-01T00:00:00Z")), 0);
  assert.equal(startAfter(starts, at("2024-03-01T00:00:00Z")), 2, "none after: done");
  // Each month's oldest commit too, and what a stop is shown against.
  assert.deepEqual(s.map((x) => x.first), ["b", "e"]);
  assert.equal(baseFor(null, s[0]), "b^");
  assert.equal(baseFor(s[0], s[1]), "c");
  const same = stopsOf([{ commit: "y", time: at("2024-05-01T00:00:00Z") }, { commit: "x", time: at("2024-05-01T00:00:00Z") }]);
  assert.deepEqual(same.map((x) => [x.commit, x.first]), [["y", "x"]], "newest first: the first seen is the newer of equals");

  // A bucket that names its stop (GetActivity's commit, author_time, first_commit) is the same stop with no read.
  const jan = at("2024-01-01T00:00:00Z");
  const own = bucketStop(jan, { commit: "c", time: at("2024-01-31T23:00:00Z"), first: "b" });
  assert.deepEqual(own && { start: own.start, commit: own.commit, time: own.time, first: own.first }, { start: s[0].start, commit: s[0].commit, time: s[0].time, first: s[0].first });
  assert.equal(own && baseFor(null, own), "b^");
  assert.equal(bucketStop(jan, { commit: "", time: 0, first: "" }), null, "an older gateway names none: the window is read");
  assert.equal(bucketStop(jan, { commit: "c", time: 0, first: "" })?.first, "c", "a one-commit bucket without first_commit");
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
  const last = at("2024-12-01T00:00:00Z"); // 60 months, every one busy: nothing folds
  const axis = axisOf(fillMonths([{ start: first, commits: 1, authors: 1 }], last).map((m) => ({ ...m, commits: 1 })), "month", last);
  assert.deepEqual(axis.gaps, []);
  assert.deepEqual(windowOf({ axis, cap: 80 }), { from: first, n: 60 });
  assert.deepEqual(windowOf({ axis, cap: 24 }), { from: at("2023-01-01T00:00:00Z"), n: 24 });
  assert.deepEqual(windowOf({ axis, cap: 24, anchor: at("2021-06-10T00:00:00Z") }), { from: at("2020-01-01T00:00:00Z"), n: 24 });
  const r = rangeOf(at("2022-01-01T00:00:00Z"), at("2022-04-01T00:00:00Z"), "month"); // 4 months
  assert.deepEqual(windowOf({ axis, cap: 24, range: r }), { from: at("2021-03-01T00:00:00Z"), n: 24 });
  const wide = rangeOf(at("2022-01-01T00:00:00Z"), at("2024-12-01T00:00:00Z"), "month");
  assert.deepEqual(windowOf({ axis, cap: 24, range: wide }), { from: at("2022-01-01T00:00:00Z"), n: 24 }, "a wider range shows from its start");
  assert.equal(clampFrom(axis, at("2024-06-01T00:00:00Z"), 24), at("2023-01-01T00:00:00Z"), "a pan past the end stops at it");
  assert.equal(clampFrom(axis, at("1999-06-01T00:00:00Z"), 24), first, "and before the start at it");
});

// golang/go's history: three commits from 1972, 1974 and 1988 (B and C ancestors), then monthly from 2008.
const GO = [
  { start: at("1972-07-01T00:00:00Z"), commits: 1, authors: 1 },
  { start: at("1974-01-01T00:00:00Z"), commits: 1, authors: 1 },
  { start: at("1988-04-01T00:00:00Z"), commits: 2, authors: 1 },
  ...fillMonths([{ start: at("2008-03-01T00:00:00Z"), commits: 9, authors: 2 }], at("2010-02-01T00:00:00Z")).map((m) => ({ ...m, commits: 5 })),
];

test("axisOf folds long empty runs into one slot each, and slots map both ways", () => {
  const now = at("2010-02-14T00:00:00Z");
  const axis = axisOf(GO, "month", now);
  assert.deepEqual(
    axis.gaps.map((g) => `${bucketText(g.from, "month")}..${bucketText(g.to, "month")}`),
    ["1972-08..1974-01", "1974-02..1988-04", "1988-05..2008-03"],
  );
  // 1972-07, gap, 1974-01, gap, 1988-04, gap, then 2008-03 … 2010-02 (24 months).
  assert.equal(slotCount(axis), 6 + 24);
  assert.equal(slotOf(axis, at("1972-07-20T00:00:00Z")), 0);
  assert.equal(slotOf(axis, at("1973-05-01T00:00:00Z")), 1, "a time inside a gap is the gap's slot");
  assert.equal(slotOf(axis, at("1988-04-01T00:00:00Z")), 4);
  assert.equal(slotOf(axis, at("2008-03-01T00:00:00Z")), 6);
  assert.equal(slotOf(axis, now), 29);
  for (let i = 0; i < slotCount(axis); i++) assert.equal(slotOf(axis, slotStart(axis, i)), i, `slot ${i} round-trips`);
  assert.equal(slotStart(axis, 1), at("1972-08-01T00:00:00Z"));
  assert.equal(slotStart(axis, 2), at("1974-01-01T00:00:00Z"), "a gap's slot ends where the next busy bucket starts");
  // A short run stays as empty bars: one empty month between two busy ones does not fold.
  assert.deepEqual(axisOf([GO[3], { ...GO[3], start: at("2008-05-01T00:00:00Z") }], "month", at("2008-05-01T00:00:00Z")).gaps, []);
  // Quiet since the last commit: the run up to now folds too, and now is the last slot.
  const quiet = axisOf(GO.slice(0, 3), "year", at("2026-11-25T00:00:00Z"));
  assert.deepEqual(quiet.gaps.map((g) => `${bucketText(g.from, "year")}..${bucketText(g.to, "year")}`), ["1975..1988", "1989..2026"]);
  assert.equal(slotCount(quiet), 3 + 1 + 1 + 1 + 1, "1972 1973 1974, gap, 1988, gap, 2026");
  assert.deepEqual(axisOf([], "month", now), { scale: "month", first: startOf(now, "month"), last: startOf(now, "month"), gaps: [] });
});

test("fillBuckets makes n slots with zeros and one slot per gap, and the window is counted in slots", () => {
  const b = fillBuckets([{ start: at("2024-03-05T10:20:00Z"), commits: 2, authors: 1 }], "hour", at("2024-03-05T09:00:00Z"), 3);
  assert.deepEqual(b.map((x) => [bucketText(x.start, "hour"), x.commits]), [["2024-03-05 09:00", 0], ["2024-03-05 10:00", 2], ["2024-03-05 11:00", 0]]);
  assert.equal(fillMonths([{ start: at("2024-01-01T00:00:00Z"), commits: 1, authors: 1 }], at("2024-03-09T00:00:00Z")).length, 3);
  const now = at("2010-02-14T00:00:00Z");
  const axis = axisOf(GO, "month", now);
  const all = fillBuckets(GO, "month", axis.first, slotCount(axis), axis.gaps);
  assert.equal(all.length, 30);
  assert.deepEqual(all.slice(0, 7).map((s) => (s.gap ? `gap ${stepsBetween(s.gap.from, s.gap.to, "month")}` : `${bucketText(s.start, "month")}:${s.commits}`)), [
    "1972-07:1",
    "gap 17",
    "1974-01:1",
    "gap 170",
    "1988-04:2",
    "gap 238",
    "2008-03:5",
  ]);
  assert.equal(all.at(-1)!.start, at("2010-02-01T00:00:00Z"));
  // Everything fits in 40 bars; in 10 the window ends at now, and a range in the 1970s centres there.
  assert.deepEqual(windowOf({ axis, cap: 40 }), { from: axis.first, n: 30 });
  assert.deepEqual(windowOf({ axis, cap: 10 }), { from: at("2009-05-01T00:00:00Z"), n: 10 });
  assert.deepEqual(windowOf({ axis, cap: 10, range: rangeOf(at("1974-01-01T00:00:00Z"), at("1974-01-01T00:00:00Z"), "month") }), { from: axis.first, n: 10 });
  assert.equal(clampFrom(axis, at("1980-01-01T00:00:00Z"), 10), at("1974-02-01T00:00:00Z"), "a pan into a gap starts at the gap");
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

test("yearRows folds runs of empty years into one row, keeps a lone empty year, and is empty for no months", () => {
  const m = fillMonths([
    { start: at("1972-01-01T00:00:00Z"), commits: 1, authors: 1 },
    { start: at("1974-01-01T00:00:00Z"), commits: 1, authors: 1 },
    { start: at("1988-04-01T00:00:00Z"), commits: 2, authors: 1 },
    { start: at("2008-03-01T00:00:00Z"), commits: 9, authors: 2 },
    { start: at("2009-11-01T00:00:00Z"), commits: 40, authors: 5 },
  ]);
  assert.deepEqual(yearRows(m), [
    { year: 1972 },
    { year: 1973 },
    { year: 1974 },
    { from: 1975, to: 1987 },
    { year: 1988 },
    { from: 1989, to: 2007 },
    { year: 2008 },
    { year: 2009 },
  ]);
  assert.deepEqual(yearRows([]), []);
});

test("liveMonths leaves out a stray early start, keeps a project that really slept", () => {
  const go = fillMonths([
    { start: at("1972-07-01T00:00:00Z"), commits: 1, authors: 1 },
    { start: at("1988-04-01T00:00:00Z"), commits: 1, authors: 1 },
    { start: at("2008-03-01T00:00:00Z"), commits: 300, authors: 3 },
    { start: at("2008-05-01T00:00:00Z"), commits: 200, authors: 3 },
  ]);
  const g = liveMonths(go);
  assert.equal(new Date(g.months[0].start).toISOString().slice(0, 7), "2008-03");
  assert.deepEqual(g.before, { commits: 2, from: at("1972-07-01T00:00:00Z"), to: at("1988-04-01T00:00:00Z") });
  const slept = fillMonths([
    { start: at("2010-01-01T00:00:00Z"), commits: 50, authors: 2 },
    { start: at("2015-01-01T00:00:00Z"), commits: 60, authors: 2 },
  ]);
  assert.equal(liveMonths(slept).months.length, slept.length);
  assert.equal(liveMonths(slept).before, null);
  assert.deepEqual(liveMonths([]), { months: [], before: null });
});

test("periodsOf compares whole months only", () => {
  const now = at("2026-11-25T12:00:00Z");
  const iso = (p: [number, number]) => p.map((x) => new Date(x).toISOString().slice(0, 7)).join("..");
  const all = periodsOf(null, null, now)!;
  assert.equal(iso(all.cur), "2025-11..2026-11");
  assert.equal(iso(all.prev), "2024-11..2025-11");
  const y = periodsOf(2026, null, now)!;
  assert.equal(iso(y.cur), "2026-01..2026-11");
  assert.equal(iso(y.prev), "2025-01..2025-11");
  assert.equal(y.label, "Jan–Oct vs Jan–Oct 2025");
  assert.equal(periodsOf(2025, null, now)!.label, "vs 2024");
  assert.equal(periodsOf(2026, null, at("2026-01-10T00:00:00Z")), null);
  assert.equal(periodsOf(2026, null, at("2026-02-10T00:00:00Z"))!.label, "Jan vs Jan 2025");
  assert.equal(periodsOf(null, at("2026-11-01T00:00:00Z"), now), null);
  const m = periodsOf(null, at("2026-03-01T00:00:00Z"), now)!;
  assert.equal(iso(m.prev), "2026-02..2026-03");
  assert.equal(m.label, "vs Feb 2026");
  const months = fillMonths([{ start: at("2026-01-01T00:00:00Z"), commits: 3, authors: 1 }, { start: at("2026-03-01T00:00:00Z"), commits: 4, authors: 1 }]);
  assert.equal(commitsIn(months, at("2026-01-01T00:00:00Z"), at("2026-03-01T00:00:00Z")), 3);
  assert.deepEqual([deltaText(12, 10), deltaText(9, 10), deltaText(5, 5), deltaText(3, 0), deltaText(0, 0)], ["↑ 20%", "↓ 10%", "no change", "new", ""]);
});

test("wholeMonths plots the months before the running one, or marks the running one partial", () => {
  const m = (y: number, mo: number) => ({ start: Date.UTC(y, mo - 1, 1), commits: 1 });
  const asOf = Date.UTC(2026, 11, 1, 2);
  assert.deepEqual(wholeMonths([m(2026, 10), m(2026, 11), m(2026, 12)], asOf), { months: [m(2026, 10), m(2026, 11)], partial: false });
  assert.deepEqual(wholeMonths([m(2026, 11), m(2026, 12)], asOf), { months: [m(2026, 11), m(2026, 12)], partial: true });
  assert.deepEqual(wholeMonths([m(2026, 10), m(2026, 11)], asOf), { months: [m(2026, 10), m(2026, 11)], partial: false });
  assert.deepEqual(wholeMonths([], asOf), { months: [], partial: false });
});
