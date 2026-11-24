// Indented code blocks in src/markdown-render.ts (CommonMark 4.4). Written for ahto on 2026-11-24, after
// gotypes/README.md at golang/example 7f05d21 showed its tab-indented Go as prose.
import assert from "node:assert/strict";
import { test } from "node:test";
import { renderMarkdown } from "../src/markdown-render.ts";

const html = (md: string) => renderMarkdown(md).html;
const codeOf = (h: string) => [...h.matchAll(/<pre><code[^>]*>([\s\S]*?)<\/code><\/pre>/g)].map((m) => m[1].replace(/<[^>]+>/g, ""));

test("a tab-indented block after a blank line is code, one tab stripped, inner blank lines kept", () => {
  const h = html("A qualifier:\n\n\tfunc RelativeTo(pkg *Package) Qualifier\n\n\t// RelativeTo \"io\"\n\t\tnested\n\nAfter.");
  assert.deepEqual(codeOf(h), ['func RelativeTo(pkg *Package) Qualifier\n\n// RelativeTo &quot;io&quot;\n\tnested']);
  assert.match(h, /<p>A qualifier:<\/p>/);
  assert.match(h, /<p>After\.<\/p>$/);
});

test("a 4-space block is code, 4 spaces stripped and deeper indent kept; trailing blank lines dropped", () => {
  const h = html("Run:\n\n    go build\n      -o out\n\n\n");
  assert.deepEqual(codeOf(h), ["go build\n  -o out"]);
});

test("an indented line cannot interrupt a paragraph", () => {
  const h = html("one\n    two");
  assert.deepEqual(codeOf(h), []);
  assert.match(h, /<p>one\ntwo<\/p>/);
});

test("in a list item, text indented to the item is the item's own paragraph, not code", () => {
  for (const md of ["- first\n\n    more of the first", "1. first\n\n\tmore of the first"]) {
    const h = html(md);
    assert.deepEqual(codeOf(h), [], md);
    assert.match(h, /<li>first<p>more of the first<\/p><\/li>/, md);
  }
});

test("in a list item, code indented 4 past the item's text is code", () => {
  const h = html("- first\n\n      go test ./...\n");
  assert.deepEqual(codeOf(h), ["go test ./..."]);
  assert.match(h, /^<ul><li>first<div class="md-code">/);
});

test("a fence still wins over its own indent of up to 3 spaces", () => {
  assert.deepEqual(codeOf(html("   ```\n   x\n   ```")), ["   x"]);
});
