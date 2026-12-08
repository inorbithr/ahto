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

// Static markup carries no handlers, so this walks the element tree DocsCallout returns (it uses no hooks, so it can
// be called as a function) and fires each link's onClick with a fake event: a plain click must be prevented and moved
// in the page (pushState), a modified or middle click must be left to the browser.
test("Home's docs card links move in the page on a plain click and leave modified clicks to the browser", () => {
  type El = { type?: unknown; props?: { href?: string; onClick?: (e: unknown) => void; children?: unknown } };
  const links: El[] = [];
  const walk = (n: unknown) => {
    if (Array.isArray(n)) return n.forEach(walk);
    const el = n as El;
    if (!el || typeof el !== "object" || !el.props) return;
    if (el.type === "a") links.push(el);
    walk(el.props.children);
  };
  walk((panels.DocsCallout as () => unknown)());
  assert.equal(links.length, 1 + panels.DOCS_LINKS.length);
  const pushed: string[] = [];
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, dispatchEvent: g.dispatchEvent, PopStateEvent: g.PopStateEvent };
  g.location = { pathname: "/", search: "", hash: "#/home" };
  g.history = { pushState: (_s: unknown, _t: string, url: string) => pushed.push(url) };
  g.dispatchEvent = () => true;
  g.PopStateEvent = class {};
  try {
    for (const a of links) {
      const mk = (o: object) => ({ button: 0, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, preventDefault() { (this as { prevented?: boolean }).prevented = true; }, ...o });
      assert.ok(a.props?.onClick, `${a.props?.href} has a click handler`);
      for (const o of [{ metaKey: true }, { ctrlKey: true }, { shiftKey: true }, { button: 1 }]) {
        const e = mk(o) as { prevented?: boolean };
        a.props.onClick(e);
        assert.ok(!e.prevented, `${a.props.href} ${JSON.stringify(o)} is left to the browser`);
      }
      assert.equal(pushed.length, 0);
      const e = mk({}) as { prevented?: boolean };
      a.props.onClick(e);
      assert.ok(e.prevented, `${a.props.href} plain click is handled`);
      assert.equal(pushed.pop(), a.props.href);
    }
  } finally {
    Object.assign(g, saved);
  }
});
