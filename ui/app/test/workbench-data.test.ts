// The workbench's derived numbers in src/workbench-data.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { childOf, fillMonths, groupUnder, languageMix, languageOf, monthsBetween, upkeep } from "../src/workbench-data.ts";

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
  assert.equal(languageOf("a/b/Makefile"), "Makefile");
  assert.equal(languageOf("x.weird"), "weird");
  assert.equal(languageMix(files)[0].lines, 45);
  // ListFileStats carries the lake's language (go-enry); it wins over the extension.
  assert.equal(languageOf("x.weird", "Go Module"), "go module");
  assert.deepEqual(
    languageMix([{ path: "go.mod", size: 1, lines: 3, language: "Go Module" }, { path: "a.go", size: 1, lines: 9 }]).map((l) => l.lang),
    ["go", "go module"],
  );
});
