// What search engines and link previews read on demo.ahto.dev (src/seo.ts, atlas/rfc/0025), checked on the
// repository's real docs, and on the built files when ui/app/dist is there (after `pnpm build`). Written for ahto on
// 2026-11-30.
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { test } from "node:test";
import catalog from "../src/api-catalog.json" with { type: "json" };
import { docTitle, docUrl, splitDocs } from "../src/docs-data.ts";
import { docDescription, docHead, headHtml, heads, home, missing, origin, robots, seoFiles, sitemap, withoutApp } from "../src/seo.ts";

const repo = new URL("../../../", import.meta.url);
const docsDir = new URL("docs/", repo);
// The http bindings of every rpc in proto/ahto, the routes src/protocol/apicatalog.go lists.
const protoRoutes = (dir = new URL("proto/ahto/", repo)): number =>
  readdirSync(dir, { withFileTypes: true }).reduce(
    (n, e) =>
      n +
      (e.isDirectory()
        ? protoRoutes(new URL(`${e.name}/`, dir))
        : e.name.endsWith(".proto")
          ? (readFileSync(new URL(e.name, dir), "utf8").match(/\b(get|post|put|patch|delete|custom):\s*"/g) ?? []).length
          : 0),
    0,
  );
const pages = splitDocs([
  { file: "README.md", text: readFileSync(new URL("README.md", repo), "utf8") },
  ...readdirSync(docsDir)
    .filter((f) => f.endsWith(".md"))
    .sort()
    .map((f) => ({ file: `docs/${f}`, text: readFileSync(new URL(f, docsDir), "utf8") })),
]);

// The same index.html Vite writes, as far as seo.ts reads it.
const index = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    ${headHtml(home)}
    <script type="module" crossorigin src="/assets/index-abc.js"></script>
    <link rel="modulepreload" crossorigin href="/assets/vendor-abc.js">
  </head>
  <body>
    <div id="root"></div>
  </body>
</html>`;

test("every page has a title search results show whole and a description of 70 to 160 characters", () => {
  for (const h of [...heads(pages), missing]) {
    assert.ok(h.title.length <= 60, `${h.path}: title is ${h.title.length} long: ${h.title}`);
    assert.ok(h.description.length >= 70 && h.description.length <= 160, `${h.path}: description is ${h.description.length} long: ${h.description}`);
  }
  const titles = heads(pages).map((h) => h.title);
  assert.equal(new Set(titles).size, titles.length, "two pages share a title");
});

test("a description is the page's own first sentence, filled out when short and cut at a word when long", () => {
  const long = "word ".repeat(60).trim() + ".";
  assert.equal(docDescription({ slug: "a", title: "A", summary: "x".repeat(80) }), "x".repeat(80));
  assert.match(docDescription({ slug: "a", title: "A", summary: "Short." }), /^Short\. From the ahto docs: /);
  assert.match(docDescription({ slug: "a", title: "Alpha", summary: "" }), /^Alpha\. From the ahto docs: /);
  const cut = docDescription({ slug: "a", title: "A", summary: long });
  assert.ok(cut.length <= 160 && cut.endsWith("word…"), cut);
  assert.equal(docTitle({ slug: "lake", title: "The lake" }), "The lake · ahto docs");
});

test("the head is escaped, points at itself and describes the page as part of ahto.dev's product", () => {
  const page = { ...pages[1], title: 'A "quoted" <b> & more', summary: "One & two <three> are \"here\"; this summary is long enough to stand on its own." };
  const html = headHtml(docHead(page));
  assert.match(html, /<title>A &quot;quoted&quot; &lt;b&gt; &amp; more · ahto docs<\/title>/);
  assert.ok(html.includes(`<link rel="canonical" href="${origin}${docUrl(page.slug)}" />`));
  assert.ok(html.includes('content="max-image-preview:large"'));
  const ld = JSON.parse(html.match(/<script type="application\/ld\+json">(.*)<\/script>/)![1]);
  const types = ld["@graph"].map((n: { "@type": string }) => n["@type"]);
  assert.deepEqual(types, ["WebSite", "TechArticle", "BreadcrumbList"]);
  assert.equal(ld["@graph"][1].about["@id"], "https://ahto.dev/#software");
  assert.ok(!/<\/script>.*<\/script>/s.test(html.replace(/<script type="application\/ld\+json">.*?<\/script>/, "")));
});

test("the 404 page is noindex, has no canonical, no structured data and no app", () => {
  const html = seoFiles(index, pages).get("404.html")!;
  assert.match(html, /<meta name="robots" content="noindex" \/>/);
  assert.ok(!html.includes('rel="canonical"'));
  assert.ok(!html.includes("application/ld+json"));
  assert.ok(!html.includes('type="module"') && !html.includes("modulepreload"));
  assert.ok(html.includes('href="/docs"'));
  assert.equal(withoutApp(index).includes("/assets/"), false);
});

test("each docs page is written out with its text, its links to the other pages and the app to start", () => {
  const files = seoFiles(index, pages);
  for (const page of pages) {
    const html = files.get(page.slug ? `docs/${page.slug}.html` : "docs.html")!;
    assert.ok(html, page.slug);
    assert.ok(html.includes(`<title>${docTitle(page).replaceAll("&", "&amp;")}</title>`), page.slug);
    assert.ok(html.includes('<script type="module"'), `${page.slug}: the app does not start`);
    assert.match(html, /<div id="root"><header/);
    assert.ok(html.includes('aria-current="page"'), `${page.slug}: the nav does not mark the page`);
    for (const other of pages) assert.ok(html.includes(`href="${docUrl(other.slug)}"`), `${page.slug} does not link ${other.slug}`);
  }
  // The links in the text itself (they were plain text before, atlas/rfc/0025).
  const start = files.get("docs/getting-started.html")!;
  const article = start.slice(start.indexOf("<article"), start.indexOf("</article>"));
  assert.match(article, /<a href="\/docs\/[a-z-]+(#[a-z0-9-]+)?"/);
});

test("the sitemap lists the app, every docs page and the API explorer; robots.txt names it", () => {
  const xml = sitemap(pages);
  const locs = [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]);
  assert.deepEqual(locs, [`${origin}/`, ...pages.map((p) => `${origin}${docUrl(p.slug)}`), `${origin}/docs/api`]);
  assert.ok(xml.startsWith('<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">'));
  assert.match(robots(), /^User-agent: \*\nAllow: \/\n\nSitemap: https:\/\/demo\.ahto\.dev\/sitemap\.xml\n$/);
});

test("nothing written for search names the private repository", () => {
  for (const [name, text] of seoFiles(index, pages)) assert.ok(!/inorbithr\/ahto|0x19\/|\.pages\.dev/i.test(text), name);
});

const dist = new URL("../dist/", import.meta.url);
// The newest mtime of a file, or of any file under a directory (the sources the build and seoFiles read).
const newest = (path: URL): number =>
  statSync(path).isDirectory()
    ? Math.max(0, ...readdirSync(path, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => statSync(`${e.parentPath}/${e.name}`).mtimeMs))
    : statSync(path).mtimeMs;
// "no dist" when never built, "stale dist" when a source is newer than dist/index.html: run `pnpm build` first.
const distSkip = (): string | false => {
  const index = new URL("index.html", dist);
  if (!existsSync(index)) return "no dist";
  const sources = [new URL("../src/", import.meta.url), new URL("../index.html", import.meta.url), new URL("README.md", repo), docsDir];
  return sources.some((s) => newest(s) > statSync(index).mtimeMs) && "stale dist: a source is newer than dist/index.html, run `pnpm build` in ui/app first";
};
test("the build wrote the same files, with the home head in index.html", { skip: distSkip() }, () => {
  const built = readFileSync(new URL("index.html", dist), "utf8");
  assert.ok(built.includes(`<title>${home.title}</title>`));
  assert.ok(!built.includes("<!-- seo:") || built.includes("<!-- seo:start -->"));
  for (const [name, text] of seoFiles(built, pages)) assert.equal(readFileSync(new URL(name, dist), "utf8"), text, name);
});

test("the API explorer page lists every service and method without JavaScript", () => {
  const html = seoFiles(index, pages).get("docs/api.html")!;
  const text = html.replace(/<script[\s\S]*?<\/script>/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ");
  assert.equal([...html.matchAll(/href="\/docs\/api\/[^"]+"/g)].length, catalog.length);
  // Counted from the protos the catalog is generated from (one route per http binding), not typed in: a new rpc
  // does not break this, a page or catalog that drops a method does.
  assert.equal(catalog.length, protoRoutes(), "api-catalog.json is not what proto/ahto declares: run mise run gen");
  for (const tag of new Set(catalog.map((o) => o.tag))) assert.ok(html.includes(`id="tag-${tag}"`), tag);
  for (const o of [catalog[0]!, catalog[catalog.length - 1]!]) assert.ok(text.includes(o.name), o.name);
  assert.ok(text.split(" ").length > 2000, `${text.split(" ").length} words`);
  assert.ok(html.includes("/docs/api/identity/VerifySignIn"), "an identity method, which a gateway with identity off does not serve");
});
