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

// Markdown as the lake's real files write it (0x19/goesl, golang/example; audited 2026-11-24).
const toc = (md: string, link?: (h: string) => string | null) => renderMarkdown(md, link).toc.map((t) => `h${t.level} ${t.title} ${t.line}`);

test("a setext underline makes the paragraph above it a heading; `---` after a blank line is a rule", () => {
  assert.match(html("Go ESL\n======\n\nText"), /^<h1 id="go-esl">.*Go ESL<\/h1>/);
  assert.match(html("Part two\n---"), /^<h2 id="part-two">/);
  assert.equal(html("Text\n\n---"), "<p>Text</p>\n<hr>");
  assert.deepEqual(toc("Go ESL\n====\n\nSub\n---\n"), ["h1 Go ESL 1", "h2 Sub 4"]);
});

test("`###Title` without the space is a heading, as READMEs written before CommonMark meant; `#123` is not", () => {
  assert.deepEqual(toc("##FreeSWITCH Event Socket Library Wrapper for Go\n###Introduction\n####Client Example ####\n"), [
    "h2 FreeSWITCH Event Socket Library Wrapper for Go 1",
    "h3 Introduction 2",
    "h4 Client Example 3",
  ]);
  assert.equal(html("#123 is an issue"), "<p>#123 is an issue</p>");
  assert.equal(html("#!/bin/sh"), "<p>#!/bin/sh</p>");
});

test("a link or a code span may wrap across lines of a paragraph; two trailing spaces break the line", () => {
  assert.match(html("See the [App Engine\nSDK](https://cloud.google.com/sdk) now."), /^<p>See the <a href="https:\/\/cloud.google.com\/sdk" [^>]*>App Engine\nSDK<\/a> now.<\/p>$/);
  assert.match(html("[Go](https://en.wikipedia.org/wiki/Go_(programming_language))."), /href="https:\/\/en.wikipedia.org\/wiki\/Go_\(programming_language\)"[^>]*>Go<\/a>\.<\/p>$/);
  assert.match(html("when `NumMethods() ==\n0` holds"), /<code>NumMethods\(\) == 0<\/code>/);
  assert.equal(html("one  \ntwo\\\nthree"), "<p>one\n<br>\ntwo\n<br>\nthree</p>");
});

test("an entity is kept for the browser to show; a title in the contents is decoded", () => {
  assert.equal(html("a &mdash; b &amp; c &#x41; & d <b>"), "<p>a &mdash; b &amp; c &#x41; &amp; d <b></b></p>");
  assert.deepEqual(toc("# Fish &amp; chips &mdash; &#65;"), ["h1 Fish & chips — A 1"]);
});

test("a badge with an empty link shows its text; `//host` is https; a relative link goes where `link` says", () => {
  assert.equal(html("[![Go 1.3 Ready](https://x/y.svg)]()"), "<p>Go 1.3 Ready</p>");
  assert.match(html("[log](//golang.org/pkg/log/)"), /<a href="https:\/\/golang.org\/pkg\/log\/"/);
  assert.equal(html("[hello](hello/)"), "<p>hello</p>");
  assert.equal(renderMarkdown("[hello](hello/) [x](javascript:alert(1))", (h) => `#/code/r/tree/HEAD/${h}`).html, '<p><a href="#/code/r/tree/HEAD/hello/">hello</a> x</p>');
  assert.equal(renderMarkdown("[x](y)", () => "https://evil").html, "<p>x</p>");
});

test("the contents give each heading its file line, past front matter, in lists and quotes", () => {
  assert.deepEqual(toc("---\ntitle: T\n---\n# One\n\n- item\n\n  ## In item\n\n> ### Quoted\n"), ["h1 One 4", "h2 In item 8", "h3 Quoted 10"]);
});

test("breaks keeps each line break inside a paragraph, as GitHub shows an advisory; without it lines join", () => {
  const text = "Intro.\n\n**Type:** weak RNG\n**Fix:** crypto/rand\n<kbd>x</kbd>";
  assert.equal(renderMarkdown(text, undefined, { breaks: true }).html, "<p>Intro.</p>\n<p><strong>Type:</strong> weak RNG\n<br>\n<strong>Fix:</strong> crypto/rand\n<br>\n<kbd>x</kbd></p>");
  assert.doesNotMatch(renderMarkdown(text).html, /<br>/);
});

test("reference links: [text][label], [text][] and [text] link to their definition, which is not shown", () => {
  const h = html(
    [
      "See the [C++ coding style][] and [the docs][Docs] or [N-API].",
      "A box [x] and a [missing][nope] one stay text.",
      "",
      "[C++ coding style]: https://example.com/style \"Style\"",
      "[docs]: <https://example.com/docs>",
      "[n-api]: https://example.com/napi",
      "[^1]: a footnote stays",
    ].join("\n"),
  );
  assert.match(h, /<a href="https:\/\/example\.com\/style" title="Style"[^>]*>C\+\+ coding style<\/a>/);
  assert.match(h, /<a href="https:\/\/example\.com\/docs"[^>]*>the docs<\/a>/);
  assert.match(h, /<a href="https:\/\/example\.com\/napi"[^>]*>N-API<\/a>/);
  assert.match(h, /A box \[x\] and a \[missing\]\[nope\] one stay text\./);
  assert.doesNotMatch(h, /example\.com\/style&quot;|\]: https/);
  assert.match(h, /\[\^1\]: a footnote stays/);
});

test("a definition inside fenced code is code, and headings keep their line numbers", () => {
  const r = renderMarkdown(["```", "[a]: https://example.com/a", "```", "[a]", "", "# Title"].join("\n"));
  assert.match(r.html, /\[a\]: https:\/\/example\.com\/a/);
  assert.doesNotMatch(r.html, /<a href="https:\/\/example\.com\/a"/);
  assert.equal(r.toc[0].line, 6);
});

// Raw HTML as GitHub's safe subset (markdown-render.ts `Raw`), added on 2026-11-27 after golang/go
// doc/next/1-intro.md showed its <style> block and `{#introduction}` as text.
test("raw HTML: script, style and frames go with what they hold; handlers, style and class never pass", () => {
  assert.equal(html("<script>alert(1)</script>\n\ntext"), "<p>text</p>");
  assert.equal(html("<style>\nmain ul li { margin: 0.5em 0; }\n</style>\n\n## Intro {#introduction}"), '<h2 id="introduction"><a class="md-anchor" href="#introduction" aria-hidden="true" tabindex="-1">#</a>Intro</h2>');
  assert.equal(html('<iframe src="https://evil"></iframe>\n\nafter'), "<p>after</p>");
  assert.equal(html('<span style="color:red" class="x" onmouseover="x()">s</span>'), "<p><span>s</span></p>");
  assert.equal(html('Click <a href="javascript:alert(1)" onclick="x()">me</a>'), "<p>Click <a>me</a></p>");
  assert.match(html('<a href="https://go.dev" title="Go">go</a>'), /^<p><a href="https:\/\/go.dev" title="Go" target="_blank" data-external="1" rel="noopener noreferrer nofollow">go<\/a><\/p>$/);
  assert.equal(
    html('<img src="https://x/y.png" alt="logo" onerror="x()">'),
    '<span class="md-image" data-outside-image="https://x/y.png" data-alt="logo">[image: logo] <button type="button" class="md-image-show" data-show-image title="Load https://x/y.png">Show image from x</button></span>',
  );
  assert.equal(html("<!-- note -->\nvisible"), "<p>visible</p>");
});

test("raw HTML: layout and text tags are kept, Markdown inside a block still renders, other tags are text", () => {
  assert.equal(html("<details>\n<summary>More</summary>\n\nHidden **text**.\n\n</details>"), "<details>\n<summary>More</summary>\n<p>Hidden <strong>text</strong>.</p>\n</details>");
  assert.equal(html('<p align="center">\n  <b>Centered</b>\n</p>'), '<p align="center">\n  <b>Centered</b>\n</p>');
  assert.equal(html("E = mc<sup>2</sup><br>next"), "<p>E = mc<sup>2</sup><br>next</p>");
  assert.equal(html("Use Vec<T> here and a < b."), "<p>Use Vec&lt;T&gt; here and a &lt; b.</p>");
  assert.match(html("See <https://go.dev/doc>."), /<a href="https:\/\/go.dev\/doc" [^>]*>https:\/\/go.dev\/doc<\/a>\./);
  // An id the file writes is prefixed, as on GitHub; markdown.tsx's anchor click finds it by `#top`.
  assert.equal(html('<div id="top">x</div>\n\n[up](#top)'), '<div id="user-content-top">x</div>\n<p><a href="#top">up</a></p>');
});

test("every code block's language is collected so it loads: a fence, an indented block and a <pre>", () => {
  const pre = renderMarkdown('<pre class="language-go">package main\n\nfunc main() {}\n</pre>');
  assert.match(pre.html, /<div class="md-code">[\s\S]*<code class="language-go">/);
  assert.deepEqual(pre.langs, ["go"]);
  assert.deepEqual(renderMarkdown("    package main\n    func main() {}").langs, ["go"]);
  assert.deepEqual(renderMarkdown("```rust\nfn main() {}\n```").langs, ["rust"]);
  assert.deepEqual(renderMarkdown("plain").langs, []);
});

test("a bare link autolinks, and `www.` does as on GitHub, read as https; not inside a word or an address", () => {
  assert.match(html("See https://www.rust-lang.org/community."), /<a href="https:\/\/www.rust-lang.org\/community" [^>]*>https:\/\/www.rust-lang.org\/community<\/a>\.<\/p>$/);
  assert.match(html("Visit www.example.org, then"), /<a href="https:\/\/www.example.org" [^>]*>www.example.org<\/a>, then/);
  assert.doesNotMatch(html("mail me@www.example.org or foo.www.example.org"), /<a /);
});

// Images, 2026-11-27: golang/go's README showed "[image: Gopher image]" (owner: "can we display images like in
// this case Gopher image"). The render still fetches nothing: it marks what markdown.tsx `useImages` may draw.
test("images: a file of the repository is marked for the lake, an outside one waits for a click, others are text", () => {
  const inRepo = (src: string) => (/^[a-z][a-z0-9+.-]*:|^\/\//i.test(src) ? null : src.replace(/^\.\//, "doc/"));
  const at = (md: string) => renderMarkdown(md, undefined, { images: inRepo }).html;
  // golang/go README.md line 6: an outside image.
  assert.equal(
    at("![Gopher image](https://golang.org/doc/gopher/fiveyears.jpg)"),
    '<p><span class="md-image" data-outside-image="https://golang.org/doc/gopher/fiveyears.jpg" data-alt="Gopher image">[image: Gopher image] <button type="button" class="md-image-show" data-show-image title="Load https://golang.org/doc/gopher/fiveyears.jpg">Show image from golang.org</button></span></p>',
  );
  assert.match(at("![logo](./logo.png \"Logo\")"), /^<p><span class="md-image" data-repo-image="doc\/logo\.png" data-alt="logo">\[image: logo\]<\/span><\/p>$/);
  assert.match(at('<img src="./a.svg" alt="A" width="120" height="x">'), /data-repo-image="doc\/a\.svg" data-alt="A" data-w="120">\[image: A\]/);
  // A repository file that is not an image, a script URL and a file with no repository stay text.
  assert.equal(at("![notes](./notes.txt)"), '<p><span class="md-image">[image: notes]</span></p>');
  assert.equal(at("![x](javascript:alert)"), '<p><span class="md-image">[image: x]</span></p>');
  assert.equal(html("![logo](./logo.png)"), '<p><span class="md-image">[image: logo]</span></p>');
  // A quote in the address cannot leave its attribute.
  assert.match(at('![q](https://x.test/a.png"onload="x)'), /data-outside-image="https:\/\/x\.test\/a\.png&quot;onload=&quot;x"/);
  // A reference-style image uses its definition; a badge reads as its link.
  assert.match(at("![G][g]\n\n[g]: https://go.dev/g.png"), /data-outside-image="https:\/\/go\.dev\/g\.png" data-alt="G"/);
  assert.match(at("[![CI](https://ci.test/b.svg)](https://ci.test)"), /^<p><a href="https:\/\/ci\.test"[^>]*>CI<\/a><\/p>$/);
});
