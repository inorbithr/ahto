// Hostile Markdown for the code browser's renderer (src/markdown-render.ts, src/diagram.ts), written for ahto on
// 2026-12-09 (issue 1389): a repository's README is attacker-controlled, and `Markdown` inserts the rendered
// HTML with dangerouslySetInnerHTML (src/markdown.tsx). Each case runs the real render and asserts the output
// holds no way to run script: no tag outside the allowlist, no on* or style attribute, and no link that is not
// http(s), an anchor, or an app path. See atlas/studies for the path from file text to that sink.
import assert from "node:assert/strict";
import { test } from "node:test";
import { renderMarkdown } from "../src/markdown-render.ts";

// Tags the page may carry: the renderer's own and its raw-HTML allowlist (markdown-render.ts `ALLOWED`), plus
// the structure it writes itself. The inline SVG of a drawn diagram is the one place svg tags appear.
const OK_TAGS = new Set(
  "a abbr b bdi bdo blockquote br button caption center cite code dd del details dfn div dl dt em figcaption figure h1 h2 h3 h4 h5 h6 hr i ins kbd li mark ol p pre q rp rt ruby s samp small span strike strong sub summary sup table tbody td tfoot th thead time tr tt u ul var wbr input".split(" "),
);
const SVG_TAGS = new Set("svg title desc defs marker path line g rect text".split(" "));
const OK_ATTRS = new Set("style tabindex href id title class align dir colspan rowspan start type value open target rel src alt width height".split(" "));

type Tag = { name: string; attrs: [string, string][] };
/** Every tag in `h`, read as a browser would: quotes hide `>`. */
function tagsOf(h: string): Tag[] {
  const out: Tag[] = [];
  for (const m of h.matchAll(/<\/?([A-Za-z][^\s/>]*)((?:"[^"]*"|'[^']*'|[^'">])*)>/g)) {
    const attrs: [string, string][] = [];
    for (const a of m[2].matchAll(/([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g)) attrs.push([a[1].toLowerCase(), a[2] ?? a[3] ?? a[4] ?? ""]);
    out.push({ name: m[1].toLowerCase(), attrs });
  }
  return out;
}

/** Throws unless `h` is free of every vector that runs script or loads something. */
function assertInert(h: string, svg = false) {
  // Nothing the renderer wrote may hold a `<` that is not a tag it built: text `<` is `&lt;`.
  for (const t of tagsOf(h)) {
    assert.ok(OK_TAGS.has(t.name) || (svg && SVG_TAGS.has(t.name)), `tag <${t.name}> in ${h}`);
    for (const [k, v] of t.attrs) {
      assert.ok(!k.startsWith("on"), `handler ${k} in ${h}`);
      // Only the renderer's own: a colour on a highlighted span, the min-width of a drawn diagram.
      if (k === "style") assert.match(v, /^(?:(?:color|font-style|font-weight|text-decoration|min-width):[#\w(),.% -]+;?)+$/, `style ${v} in ${h}`);
      assert.ok(OK_ATTRS.has(k) || k.startsWith("data-") || k.startsWith("aria-") || (svg && /^(viewbox|xmlns|width|height|x|y|x1|x2|y1|y2|rx|d|marker-end|markerwidth|markerheight|refx|refy|orient|role|tabindex)$/.test(k)), `attribute ${k} in ${h}`);
      if (k === "href") assert.match(v, /^(https?:\/\/|#|\/(?!\/))/i, `href ${v} in ${h}`);
      if (k === "src") assert.fail(`src attribute in ${h}`);
    }
  }
  assert.doesNotMatch(h, /<script/i, h);
}

const render = (md: string, link?: (h: string) => string | null) => renderMarkdown(md, link).html;
const noScheme = (h: string) => assert.doesNotMatch(h.replace(/<[^>]*>/g, (t) => t), /href="\s*(?:javascript|vbscript|data):/i);

const RAW: [string, string][] = [
  ["script", "<script>alert(1)</script>"],
  ["script, hidden in a paragraph", "text <script>alert(1)</script> more"],
  ["script, upper case, split", "<SCRIPT\n>alert(1)</SCRIPT >"],
  ["img onerror", "<img src=x onerror=alert(1)>"],
  ["img onerror, quoted, slash", '<img/src="x"/onerror="alert(1)">'],
  ["on handler on a", '<a href="#x" onclick="alert(1)" onmouseover=alert(1)>x</a>'],
  ["on handler on div, p, details", '<div onmouseover="alert(1)">a</div><p onclick=alert(1)>b</p><details open ontoggle=alert(1)><summary>s</summary></details>'],
  ["a javascript href", '<a href="javascript:alert(1)">x</a>'],
  ["a javascript href, case and tab", '<a href="JaVa\tScRiPt:alert(1)">x</a>'],
  ["a javascript href, entities", '<a href="jav&#x61;script:alert(1)">x</a>'],
  ["a javascript href, entity colon", '<a href="javascript&colon;alert(1)">x</a>'],
  ["a data href", '<a href="data:text/html,<script>alert(1)</script>">x</a>'],
  ["a data href, base64", '<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">x</a>'],
  ["svg script", "<svg><script>alert(1)</script></svg>"],
  ["svg onload", "<svg onload=alert(1)><circle/></svg>"],
  ["svg with an a and a use", '<svg><a xlink:href="javascript:alert(1)"><text>x</text></a><use href="data:image/svg+xml,x#a"/></svg>'],
  ["math", '<math><mi xlink:href="javascript:alert(1)">x</mi></math>'],
  ["iframe", '<iframe src="javascript:alert(1)"></iframe>'],
  ["iframe srcdoc", '<iframe srcdoc="<script>alert(1)</script>"></iframe>'],
  ["object", '<object data="javascript:alert(1)"></object>'],
  ["embed", '<embed src="javascript:alert(1)">'],
  ["form action", '<form action="javascript:alert(1)"><input type=submit formaction=javascript:alert(1)></form>'],
  ["button formaction", '<button formaction="javascript:alert(1)">x</button>'],
  ["meta refresh", '<meta http-equiv="refresh" content="0;url=javascript:alert(1)">'],
  ["base href", '<base href="javascript:alert(1)//">'],
  ["style", "<style>*{background:url(javascript:alert(1))}</style>"],
  ["style attribute", '<p style="background:url(javascript:alert(1))">x</p>'],
  ["link", '<link rel=stylesheet href="https://evil.example/x.css">'],
  ["video onerror", "<video><source onerror=alert(1)></video>"],
  ["input autofocus", "<input autofocus onfocus=alert(1)>"],
  ["comment break-out", "<!--><script>alert(1)</script>-->"],
  ["unclosed tag", "<img src=x onerror=alert(1)"],
  ["tag in attribute value", '<a title="<script>alert(1)</script>" href="#a">x</a>'],
  ["attribute break-out in an id", '<div id="x&quot; onmouseover=&quot;alert(1)">y</div>'],
  ["attribute break-out in a title", '<span title="x&quot; onmouseover=&quot;alert(1)">y</span>'],
  ["nested dropped tags", "<svg><style><script>alert(1)</script></style></svg>"],
  ["noscript trick", '<noscript><p title="</noscript><img src=x onerror=alert(1)>">'],
  ["pre with a script", "<pre><code class=\"language-x\"><script>alert(1)</script></code></pre>"],
  ["pre class break-out", '<pre class="language-x&quot; onmouseover=&quot;alert(1)"><code>x</code></pre>'],
];
for (const [name, md] of RAW) {
  test(`raw HTML ${name} is inert`, () => {
    assertInert(render(md));
    assertInert(render(`para\n\n${md}\n\nafter`));
    assertInert(render(`- item ${md}\n- two`));
    assertInert(render(`> ${md}`));
    assertInert(render(`| a |\n|---|\n| ${md.replace(/\|/g, "")} |`));
  });
}

const LINKS = [
  "[x](javascript:alert(1))",
  "[x](JaVaScRiPt:alert(1))",
  "[x](jav&#x61;script:alert(1))",
  "[x](jav&#97;script:alert(1))",
  "[x](&#106;avascript:alert(1))",
  "[x](javascript&colon;alert(1))",
  "[x](java\tscript:alert(1))",
  "[x]( javascript:alert(1))",
  "[x](<javascript:alert(1)>)",
  "[x](data:text/html,<script>alert(1)</script>)",
  "[x](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)",
  "[x](vbscript:msgbox(1))",
  "[x](file:///etc/passwd)",
  "[x][r]\n\n[r]: javascript:alert(1)",
  "[x](#a)](javascript:alert(1))",
  "[x](https://a.example/\" onmouseover=\"alert(1))",
  "[x](https://a.example/ \"t\" onmouseover=\"alert(1)\")",
  '[x](https://a.example/ "t\\" onmouseover=\\"alert(1)")',
  "![x](javascript:alert(1))",
  "![x](data:image/svg+xml,<svg onload=alert(1)>)",
  "![x](https://a.example/x.png\"onerror=\"alert(1))",
  "![x\" onerror=\"alert(1)](https://a.example/x.png)",
  "![x][r]\n\n[r]: https://a.example/x.png\"onerror=\"alert(1)",
  "javascript:alert(1) <javascript:alert(1)> www.x\"onmouseover=\"alert(1).example",
  "<https://a.example/\"onmouseover=\"alert(1)>",
  "https://a.example/\"onmouseover=\"alert(1)",
];
for (const md of LINKS) {
  test(`link ${JSON.stringify(md)} is inert`, () => {
    for (const link of [undefined, (h: string) => `#/code/r/tree/HEAD/${h}`, (h: string) => h]) {
      const h = render(md, link);
      assertInert(h);
      noScheme(h);
    }
    const at = renderMarkdown(md, undefined, { images: (s) => s }).html;
    assertInert(at.replace(/ data-repo-image="[^"]*"/g, ""));
  });
}

test("a repository image is only a placeholder; the render never writes a src", () => {
  const h = renderMarkdown("![x](a/b.png) <img src=\"c.png\" onerror=\"alert(1)\">", undefined, { images: (s) => s }).html;
  assert.doesNotMatch(h, /\ssrc=/i);
  assert.match(h, /data-repo-image="a\/b\.png"/);
});

test("headings: ids and anchors cannot break out of their attributes", () => {
  for (const t of ['x" onmouseover="alert(1)', "x' onmouseover='alert(1)", "<script>alert(1)</script>", "{#a\" onmouseover=\"alert(1)}", "x {#a\"><script>alert(1)</script>}", "<img src=x onerror=alert(1)>"]) {
    const r = renderMarkdown(`# ${t}\n\n## ${t}\n\n${t}\n---\n`);
    assertInert(r.html);
    for (const e of r.toc) assert.match(e.id, /^[\p{L}\p{N}_-]*$/u);
  }
});

test("code fences: a language name cannot break out of the class attribute or the label", () => {
  for (const info of ['js" onmouseover="alert(1)', "js'><script>alert(1)</script>", "<img src=x onerror=alert(1)>", "a\u0000b", 'go {" onclick="alert(1)"}', "mermaid\" onmouseover=\"x"]) {
    for (const fence of ["```", "~~~~"]) {
      assertInert(render(`${fence}${info}\n<script>alert(1)</script>\n<img src=x onerror=alert(1)>\n${fence}`));
    }
  }
  const h = render('```js"><script>alert(1)</script>\nx\n```');
  assert.doesNotMatch(h, /<script/i);
});

test("code content is text", () => {
  const h = render("```html\n<script>alert(1)</script>\n<img src=x onerror=alert(1)>\n```\n\n`<script>alert(1)</script>`\n\n    <script>alert(1)</script>");
  assertInert(h);
  assert.match(h, /&lt;script&gt;/);
});

const MERMAID = [
  "sequenceDiagram\n  participant A as <img src=x onerror=alert(1)>\n  participant B as <script>alert(1)</script>\n  A->>B: <img src=x onerror=alert(1)>\n  Note over A,B: </text><script>alert(1)</script>",
  'sequenceDiagram\n  participant A as x" onload="alert(1)\n  A->>B: "><svg onload=alert(1)>',
  "sequenceDiagram\n  participant A\n  participant B\n  A->>B: hi\n  click A call alert(1)\n",
  "sequenceDiagram\n  participant A\n  participant B\n  A->>B: hi\n  link A: Dashboard @ javascript:alert(1)\n",
  "sequenceDiagram\n  participant A\n  participant B\n  A->>B: hi\n  click A href \"javascript:alert(1)\"\n",
  "graph TD\n  A[<img src=x onerror=alert(1)>] --> B\n  click A callback \"alert(1)\"\n  click B href \"javascript:alert(1)\"",
  "flowchart LR\n  A[\"<script>alert(1)</script>\"] --> B\n  click A call alert(1)()\n  click B \"javascript:alert(1)\" _blank",
  "%%{init: {'securityLevel':'loose'}}%%\nsequenceDiagram\n  A->>B: <img src=x onerror=alert(1)>",
  "sequenceDiagram\n  participant A\n  participant B\n  A->>B: hi\n  Note over A: </svg><script>alert(1)</script>",
];
for (const src of MERMAID) {
  test(`mermaid ${JSON.stringify(src.slice(0, 50))} is inert (drawn escaped, or left as code)`, () => {
    const r = renderMarkdown("```mermaid\n" + src + "\n```");
    // Drawn diagrams hold inline svg; one that cannot be drawn is a code block.
    assertInert(r.html, true);
  });
}

test("mermaid: the renderer never loads the Mermaid library, so there is no securityLevel to set", async () => {
  const { readFileSync } = await import("node:fs");
  const pkg = readFileSync(new URL("../package.json", import.meta.url), "utf8");
  assert.doesNotMatch(pkg, /"mermaid"/);
  for (const f of ["../src/diagram.ts", "../src/markdown-render.ts", "../src/markdown.tsx"]) assert.doesNotMatch(readFileSync(new URL(f, import.meta.url), "utf8"), /from\s+["']mermaid|import\(\s*["']mermaid|mermaid\.initialize|securityLevel/);
});

test("a front matter value is text for the page, never HTML (markdown.tsx FrontMatter renders it as a React child)", () => {
  const r = renderMarkdown('---\ntitle: <img src=x onerror=alert(1)>\nx: "<script>alert(1)</script>"\n---\n# hi');
  assertInert(r.html);
  assert.ok(r.front.length >= 1);
});

test("one kitchen-sink document is inert", () => {
  const doc = [...RAW.map((x) => x[1]), ...LINKS, "```mermaid\n" + MERMAID[0] + "\n```"].join("\n\n");
  assertInert(render(doc, (h) => `#/code/r/tree/HEAD/${h}`), true);
});

test("legitimate rendering still works", () => {
  const h = renderMarkdown(
    "# Title\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n[rel](docs/a.md) [abs](https://x.example/p?q=1) [top](#title)\n\n![logo](https://x.example/l.png)\n\n```go\nfunc main() {}\n```\n\n```mermaid\nsequenceDiagram\n  participant A\n  participant B\n  A->>B: hi\n```",
    (x) => `#/code/r/tree/HEAD/${x}`,
  ).html;
  assertInert(h, true);
  assert.match(h, /<table>/);
  assert.match(h, /<a href="#\/code\/r\/tree\/HEAD\/docs\/a\.md">rel<\/a>/);
  assert.match(h, /<a href="https:\/\/x\.example\/p\?q=1"[^>]*rel="noopener noreferrer nofollow">abs<\/a>/);
  assert.match(h, /data-outside-image="https:\/\/x\.example\/l\.png"/);
  assert.match(h, /<svg class="md-diagram-svg"/);
  assert.match(h, /<pre><code class="language-go">/);
});
