// The lake read starts where the lake is shown, not on every route (study 0073, follow-up 2026-12-12): the
// shell's status bar and the lens pickers (History, Query, City, Security, Canvas) call useLake(false), so they
// show what Home or the Lake read and start nothing. Reads the sources, as test/debug.test.ts does.
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { test } from "node:test";

const dir = new URL("../src/views/", import.meta.url);
const calls = readdirSync(dir)
  .filter((f) => f.endsWith(".tsx"))
  .flatMap((f) => [...readFileSync(new URL(f, dir), "utf8").matchAll(/\buseLake\(([^)]*)\)/g)].map((m) => ({ f, arg: m[1] })));

test("only Home, Settings' lake pane and Search start the lake read; the shell and the lens pickers do not", () => {
  const starters = calls.filter((c) => c.arg !== "false" && c.arg !== "start = true").map((c) => c.f).sort();
  assert.deepEqual(starters, ["home.tsx", "search.tsx", "settings.tsx"]);
  assert.deepEqual(calls.filter((c) => c.arg === "false").map((c) => c.f), ["lake.tsx", "lake.tsx"]);
});

test("the read waits for a page that shows the lake: useLake reads on `start` or once a read has begun", () => {
  const src = readFileSync(new URL("lake.tsx", dir), "utf8");
  assert.match(src, /export function useLake\(start = true\)/);
  assert.match(src, /const on = start \|\| read;/);
});
