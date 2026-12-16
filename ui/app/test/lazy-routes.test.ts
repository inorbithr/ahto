// The pages load when their route opens, not with the entry (study 0073, follow-up 2026-12-12): app.tsx holds the
// shell and `lazy()` imports of the pages, the ⌘K search is lazy in both shells, and index.html carries the top
// bar's wordmark so the first paint is not a blank window. Reads the sources, as test/lake-read-on-demand.test.ts does.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { createElement } from "react";
import { prerender } from "react-dom/static";
import { lazyPage } from "../src/lazy-page.ts";
import { withBody } from "../src/seo.ts";

const read = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), "utf8");
const PAGES = ["home", "functions", "debugger", "tasks", "networks", "settings", "code"];

test("app.tsx imports no page module statically; each is a lazy() import", () => {
  const src = read("app.tsx");
  for (const p of PAGES) {
    const file = p === "code" ? "workbench" : p; // `#/code` is views/workbench.tsx (views/code.tsx is the Repositories read, which the shell uses)
    assert.doesNotMatch(src, new RegExp(`^import [^\\n]*from "\\./views/${file}\\.tsx"`, "m"), `${p}.tsx is imported statically`);
    assert.match(src, new RegExp(`import\\("\\./views/${file}\\.tsx"\\)`), `${p}.tsx is not imported on demand`);
    assert.match(src, new RegExp(`lazyPage\\(\\(\\) => load\\("${p}"\\)`), `${p}.tsx is not lazy`);
  }
  assert.match(src, /first in LOAD\)[^\n]*load\(first/, "the current route's import does not start at module evaluation");
  assert.match(src, /<Suspense fallback=/);
});

test("the search dialog is not a static import of either shell", () => {
  for (const f of ["views/lake.tsx", "views/workbench.tsx"]) assert.doesNotMatch(read(f), /^import [^\n]*from "\.\/search\.tsx"/m, f);
});

test("index.html paints the wordmark before the script, and a docs page's body still replaces it", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  assert.match(html, /<div id="root">\s*<header[^>]*>ahto<\/header>\s*<\/div>/);
  const out = withBody(html, "<p>docs</p>");
  assert.match(out, /<div id="root"><p>docs<\/p><\/div>/);
  assert.doesNotMatch(out, /<header/);
});

test("a page whose code failed to load imports again on the next render, and renders", async () => {
  let imports = 0;
  let cached: Promise<unknown> | undefined;
  const Page = lazyPage(
    () => (cached ??= (++imports === 1 ? Promise.reject(new Error("Failed to fetch dynamically imported module")) : Promise.resolve({ default: () => createElement("p", null, "loaded") }))) as Promise<{ default: () => ReturnType<typeof createElement> }>,
    () => (cached = undefined),
  );
  const html = async () => {
    try {
      const { prelude } = await prerender(createElement(Page, {}));
      return { err: undefined, text: await new Response(prelude).text() };
    } catch (err) {
      return { err, text: "" };
    }
  };
  const first = await html();
  assert.match(String((first.err as Error).message), /dynamically imported/);
  assert.equal(imports, 1);
  const second = await html(); // what the boundary's "Try again" renders
  assert.equal(imports, 2, "the retry reused the rejected import");
  assert.match(second.text, /loaded/);
});

// The entry's static import graph from main.tsx (study 0073, follow-up 2026-12-14): `import()` is not followed, and a
// type-only import or export is erased, so neither pulls a module into the entry chunk.
function entryGraph(): Set<string> {
  const seen = new Set<string>();
  const walk = (f: string) => {
    if (seen.has(f) || !/\.tsx?$/.test(f)) return;
    seen.add(f);
    const src = read(f).replace(/\/\*[\s\S]*?\*\/|^\s*\/\/.*$/gm, "");
    for (const m of src.matchAll(/^(?:import|export)\s+(type\s+)?([^;]*?)\s*from\s*"(\.[^"]+)"/gms)) {
      if (m[1]) continue; // `import type {…}` and `export type {…}` are erased
      const named = m[2]!.match(/^\{([\s\S]*)\}$/);
      if (named && named[1]!.split(",").every((n) => !n.trim() || n.trim().startsWith("type "))) continue; // every name is a type
      walk(join(dirname(f), m[3]!).replaceAll("\\", "/"));
    }
  };
  walk("main.tsx");
  return seen;
}

test("the entry chunk does not statically import the workbench, the Repositories page, debug.ts, the security reads or the function client", () => {
  const g = entryGraph();
  assert.ok(g.has("app.tsx") && g.has("views/shell.tsx") && g.has("views/lake.tsx"), "the walk did not reach the shell");
  // The workbench and the Repositories page load with `#/code` (app.tsx LOAD.code, workbench.tsx `lazy()`); the shell
  // (views/shell.tsx) and the lake shell (views/lake.tsx) are what every route needs (study 0073, follow-up 2026-12-14).
  for (const f of ["views/workbench.tsx", "views/lake-repos.tsx"]) assert.ok(!g.has(f), `${f} is in the entry's static imports`);
  assert.match(read("app.tsx"), /code: \(\) => import\("\.\/views\/workbench\.tsx"\)/, "the workbench is not a lazy route");
  assert.match(read("views/workbench.tsx"), /import\("\.\/lake-repos\.tsx"\)/, "the Repositories page is not lazy");
  assert.match(read("views/workbench.tsx"), /LakeRepos = lazyPage(<object>)?\(/, "the Repositories page is a bare lazy(): a failed chunk is not imported again");
  for (const f of ["debug.ts", "security-source.ts", "security-data.ts", "functions.ts", "views/repo-probes.tsx", "views/code-probe.tsx"]) assert.ok(!g.has(f), `${f} is in the entry's static imports`);
  for (const f of g) assert.doesNotMatch(f, /security_pb|function_pb|service_pb|debug_pb/, `${f} is generated code only a lazy page needs`);
});
