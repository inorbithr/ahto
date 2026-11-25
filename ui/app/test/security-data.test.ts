// The Security posture lens's data (security-data.ts): manifests by ecosystem, people merged by name, the
// folders' upkeep in one line; and the one idle-months rule (workbench-data.ts upkeepState).
import assert from "node:assert/strict";
import { test } from "node:test";
import { busFactor, changeMap, ecosystems, foldersLine, heatLevel, people } from "../src/security-data.ts";
import { upkeepState } from "../src/workbench-data.ts";

test("ecosystems: manifests by ecosystem, the project's own first, fixtures and vendored copies counted aside", () => {
  const got = ecosystems([
    { path: "src/cmd/go/testdata/mod/go.mod", lines: 3 },
    { path: "README.md", lines: 10 },
    { path: "tools/go.mod", lines: 8 },
    { path: "go.mod", lines: 20 },
    { path: "go.sum", lines: 90 },
    { path: "web/package.json", lines: 30 },
    { path: "web/node_modules/x/package.json", lines: 5 },
    { path: "web/node_modules/y/package.json", lines: 5 },
  ]);
  assert.deepEqual(got.map((e) => [e.name, e.files.length, e.aside]), [["Go modules", 4, 1], ["npm", 3, 2]]);
  assert.deepEqual(got[0].files.map((f) => f.path), ["go.mod", "go.sum", "tools/go.mod", "src/cmd/go/testdata/mod/go.mod"]);
  assert.deepEqual(ecosystems([{ path: "main.c", lines: 1 }]), []);
});

test("people: one row per name (emails are never shown), commits summed, the latest change kept", () => {
  const got = people([
    { name: "Eli B", commits: 3, last: 100 },
    { name: "Rob", commits: 5, last: 50 },
    { name: "eli b ", commits: 1, last: 300 },
    { name: "  ", commits: 9, last: 1 },
    { name: "Ann", commits: 4 },
  ]);
  assert.deepEqual(got, [
    { name: "Rob", commits: 5, last: 50 },
    { name: "Eli B", commits: 4, last: 300 },
    { name: "Ann", commits: 4, last: undefined },
  ]);
});

test("foldersLine: agreement in one sentence, else the count of each, the worst first", () => {
  assert.equal(foldersLine([]), "");
  assert.equal(foldersLine(["unmaintained", "unmaintained", "unmaintained"]), "All 3 folders are not maintained");
  assert.equal(foldersLine(["active"]), "The one folder is maintained");
  assert.equal(foldersLine(["unknown", "unknown"]), "All 2 folders have no history yet");
  assert.equal(foldersLine(["active", "unmaintained", "slowing", "active", "unknown"]), "1 not maintained · 1 slowing down · 2 maintained · 1 no history yet");
});

test("busFactor: the fewest people making at least half of the commits, and the top person's share", () => {
  assert.deepEqual(busFactor([]), { n: 0, total: 0, top: 0 });
  assert.deepEqual(busFactor([{ name: "A", commits: 6 }, { name: "B", commits: 4 }]), { n: 1, total: 10, top: 0.6 });
  assert.deepEqual(busFactor([{ name: "A", commits: 5 }, { name: "B", commits: 5 }]), { n: 1, total: 10, top: 0.5 });
  assert.deepEqual(
    busFactor([{ name: "A", commits: 3 }, { name: "B", commits: 3 }, { name: "C", commits: 2 }, { name: "D", commits: 2 }]),
    { n: 2, total: 10, top: 0.3 },
  );
});

test("changeMap: each folder's commits per month over the span ending this month, older months left out", () => {
  const m = (y: number, mo: number) => Date.UTC(y, mo, 1);
  const now = Date.UTC(2026, 10, 25, 12);
  const got = changeMap(
    [
      [{ start: m(2026, 10), commits: 3, authors: 1 }, { start: m(2026, 8), commits: 1, authors: 1 }, { start: m(2025, 0), commits: 9, authors: 2 }],
      [],
      [{ start: m(2026, 9), commits: 0, authors: 0 }, { start: m(2026, 9), commits: 2, authors: 1 }],
    ],
    now,
    3,
  );
  assert.deepEqual(got.starts, [m(2026, 8), m(2026, 9), m(2026, 10)]);
  assert.deepEqual(got.rows, [[1, 0, 3], [0, 0, 0], [0, 2, 0]]);
  assert.equal(got.max, 3);
  assert.deepEqual([0, 1, 2, 9, 16].map((n) => heatLevel(n, 16)), [0, 1, 2, 3, 4]);
  assert.equal(heatLevel(5, 0), 0);
});

test("upkeepState:under 6 months maintained, 6 to 18 slowing, 18 and more not maintained", () => {
  assert.deepEqual([0, 5, 6, 17, 18, 24].map(upkeepState), ["active", "active", "slowing", "slowing", "unmaintained", "unmaintained"]);
});
