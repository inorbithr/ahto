// The pages load when their route opens, not with the entry (study 0073, follow-up 2026-12-12): app.tsx holds the
// shell and `lazy()` imports of the pages, the ⌘K search is lazy in both shells, and index.html carries the top
// bar's wordmark so the first paint is not a blank window. Reads the sources, as test/lake-read-on-demand.test.ts does.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { createElement } from "react";
import { prerender } from "react-dom/static";
import { lazyPage } from "../src/lazy-page.ts";
import { withBody } from "../src/seo.ts";

const read = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), "utf8");
const PAGES = ["home", "functions", "debugger", "tasks", "networks", "settings"];

test("app.tsx imports no page module statically; each is a lazy() import", () => {
  const src = read("app.tsx");
  for (const p of PAGES) {
    assert.doesNotMatch(src, new RegExp(`^import [^\\n]*from "\\./views/${p}\\.tsx"`, "m"), `${p}.tsx is imported statically`);
    assert.match(src, new RegExp(`import\\("\\./views/${p}\\.tsx"\\)`), `${p}.tsx is not imported on demand`);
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
