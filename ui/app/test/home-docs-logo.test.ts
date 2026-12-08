// The top bar's logo and docs link, and Home's docs card (issues 1213 and 1214): the logo and the name are one
// real link to /#/home with an accessible name, the Docs link is a real link to /docs, and Home's card links to
// /docs and the pages a first visitor wants. Renders each component to HTML with react-dom/server through Vite's
// SSR loader, as test/networks-screens.test.ts does. No browser and no gateway. Written for ahto on 2026-12-08.
import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import react from "@vitejs/plugin-react";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer, type ViteDevServer } from "vite";

let vite: ViteDevServer;
let brand: typeof import("../src/brand.tsx");
let menu: typeof import("../src/top-menu.tsx");
let panels: typeof import("../src/views/home-panels.tsx");

before(async () => {
  vite = await createServer({ configFile: false, plugins: [react()], server: { middlewareMode: true }, appType: "custom", logLevel: "silent", optimizeDeps: { noDiscovery: true } });
  brand = (await vite.ssrLoadModule("/src/brand.tsx")) as typeof brand;
  menu = (await vite.ssrLoadModule("/src/top-menu.tsx")) as typeof menu;
  panels = (await vite.ssrLoadModule("/src/views/home-panels.tsx")) as typeof panels;
});
after(async () => {
  await vite.close();
});

test("the logo is one real link home with an accessible name", () => {
  const html = renderToStaticMarkup(createElement(brand.HomeLink, null, createElement(brand.AhtoLogo)));
  assert.match(html, /^<a href="#\/home" aria-label="ahto home"/);
  assert.match(html, /ahto<\/span><\/a>$/, "the name is inside the link");
});

test("the Docs link is a real link to /docs, marked when you are there", () => {
  const off = renderToStaticMarkup(createElement(menu.DocsLink, { inDocs: false }));
  assert.match(off, /<a href="\/docs"[^>]*aria-label="Docs"/);
  assert.doesNotMatch(off, /aria-current/);
  assert.match(renderToStaticMarkup(createElement(menu.DocsLink, { inDocs: true })), /aria-current="page"/);
});

test("Home's docs card links to /docs and the pages a first visitor wants", () => {
  const html = renderToStaticMarkup(createElement(panels.DocsCallout));
  for (const href of ["/docs", ...panels.DOCS_LINKS.map(([h]) => h)]) assert.ok(html.includes(`href="${href}"`), href);
});
