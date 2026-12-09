import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { DiagramError, parseSequence } from "../src/diagram.ts";
import { renderMarkdown } from "../src/markdown-render.ts";
import { docBody } from "../src/seo.ts";
import { splitDocs } from "../src/docs-data.ts";

const repo = new URL("../../../", import.meta.url);
const read = (f: string) => readFileSync(new URL(f, repo), "utf8");

const SRC = "sequenceDiagram\n  participant A as Agent\n  A->>B: call <it>\n  B-->>A: answer\n  Note over A,B: both";

test("a sequence diagram is drawn as inline SVG with real text and a text alternative", () => {
  const r = renderMarkdown("```mermaid\n" + SRC + "\n```");
  assert.deepEqual(r.undrawn, []);
  assert.match(r.html, /<figure class="md-diagram"><svg [^>]*role="img"/);
  assert.match(r.html, /<text class="dg-name"[^>]*>Agent<\/text>/);
  assert.match(r.html, /call &lt;it&gt;/); // escaped, still text
  assert.match(r.html, /<desc [^>]*>Agent to B: call &lt;it&gt;\. B to Agent \(reply\): answer\./);
  assert.doesNotMatch(r.html, /<script|<foreignObject/);
  assert.match(r.html, /var\(--foreground\)|class="dg-line/); // coloured by the page's tokens, not hard-coded
});

test("a broken or unsupported diagram stays code and is reported", () => {
  const bad = renderMarkdown("```mermaid\nsequenceDiagram\nA->>B: ok\nloop forever\n```");
  assert.match(bad.undrawn[0], /line 3/);
  assert.match(bad.html, /md-code/);
  const flow = renderMarkdown("```mermaid\nflowchart LR\nA-->B\n```");
  assert.equal(flow.undrawn.length, 1);
  assert.throws(() => parseSequence("sequenceDiagram\nA->>A: me"), DiagramError);
});

test("the docs build fails on a page with a diagram it cannot draw", () => {
  const pages = splitDocs([{ file: "docs/x.md", text: "# X\n\n```mermaid\nsequenceDiagram\nA->>B: ok\nwhat\n```\n" }]);
  assert.throws(() => docBody(pages, pages[0]), /Mermaid diagram is not drawn/);
});

test("the MCP page's prerendered body holds the diagram and no ASCII-arrow block", () => {
  const md = read("docs/mcp.md");
  assert.match(md, /```mermaid\nsequenceDiagram/); // the source stays a readable fence on GitHub
  assert.doesNotMatch(md, /-->\s+gateway|--MCP-->/);
  const pages = splitDocs([{ file: "docs/mcp.md", text: md }]);
  const html = docBody(pages, pages[0]);
  assert.match(html, /<figure class="md-diagram"><svg/);
  assert.match(html, /<text class="dg-name"[^>]*>Gateway<\/text>/);
  assert.match(html, /MCP tool call/);
});

test("the p2p, identity and getting-started pages each prerender a diagram", () => {
  const want: [string, RegExp][] = [
    ["docs/p2p.md", /Sequence diagram: New node, Admin, Bootstrap peers/],
    ["docs/identity.md", /Sequence diagram: You, ahto ui, Gateway, Web UI/],
    ["docs/getting-started.md", /Sequence diagram: You, ahto, Lake, Coding agent/],
  ];
  for (const [file, title] of want) {
    const pages = splitDocs([{ file, text: read(file) }]);
    const html = docBody(pages, pages[0]); // throws on an undrawn diagram
    assert.match(html, /<figure class="md-diagram"><svg/, file);
    assert.match(html, title, file);
  }
});

test("a quote in a diagram label is escaped by the one HTML escaper, the apostrophe too", () => {
  const r = renderMarkdown("```mermaid\nsequenceDiagram\n  A->>B: it's \"x\" & <y>\n```");
  assert.deepEqual(r.undrawn, []);
  assert.match(r.html, /it&#39;s &quot;x&quot; &amp; &lt;y&gt;/);
  assert.doesNotMatch(r.html, /it's/);
});
