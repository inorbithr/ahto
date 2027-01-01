import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync, realpathSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig, type Plugin } from "vite";
import { docMdUrl, llmsFull, llmsTxt, splitDocs, type DocPage } from "./src/docs-data.ts";
import { headHtml, home, seoFiles } from "./src/seo.ts";

// The ahto gateway (`mise run dev`) listens on
// 127.0.0.1:8080 and has no /api prefix: REST owns "/". The dev server forwards /api to it with the
// prefix taken off, so /api/healthz reaches /healthz. WebSocket too (/api/ws reaches /ws).
const api = process.env.AHTO_API ?? "http://127.0.0.1:8080";
const port = Number(process.env.AHTO_UI_PORT ?? 8081);
// A loopback gateway with identity off takes a write only with its write token in the Ahto-Write header
// (atlas/studies/0036). `mise run dev:all` exports it as $AHTO_WRITE_TOKEN. The dev server adds it to the calls it
// forwards, so it never enters the app's code or a build. It adds it only to a call from its own page: a call
// from another site, whose Origin names that site, goes on without it. Vite's allowed hosts already refuse a
// DNS-rebinding page.
const writeToken = process.env.AHTO_WRITE_TOKEN ?? "";
const ownOrigins = new Set([`http://127.0.0.1:${port}`, `http://localhost:${port}`]);
// A WebSocket upgrade is only taken from the gateway's own origin (src/protocol/config.go, OwnOrigin), so for a call
// from its own page the dev server also sends the gateway's origin as the Origin. A call from another origin goes on
// as it came and the gateway refuses it.
const forward = (out: { setHeader(name: string, value: string): void }, req: { headers: Record<string, string | string[] | undefined> }) => {
  const origin = req.headers.origin;
  if (typeof origin !== "string" || !ownOrigins.has(origin)) return;
  out.setHeader("Origin", new URL(api).origin);
  if (writeToken) out.setHeader("Ahto-Write", writeToken);
};
// The About page shows the UI's own version and the time of its commit (src/env.d.ts declares them).
const pkg = JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf8")) as { version?: string };

// The docs at /docs (atlas/prd/0003): the repository's README and docs/*.md, split into pages at build time with
// the private blocks left out. The app imports them as `virtual:ahto-docs`; agents read the same pages as plain
// Markdown at /docs/<slug>.md, listed in /llms.txt and joined in /llms-full.txt. The dev server answers those
// addresses itself; a build writes them as files next to index.html.
const repo = fileURLToPath(new URL("../../", import.meta.url));

// The time shown as "Built" is the commit's, never the clock's, so that one commit gives one bundle:
// SOURCE_DATE_EPOCH (seconds) when it is set, else the commit time of HEAD, else "unknown" (the image build has
// no .git, deploy/docker/Dockerfile.dockerignore).
function builtAt(): string {
  let epoch = process.env.SOURCE_DATE_EPOCH;
  try {
    epoch ||= execFileSync("git", ["log", "-1", "--format=%ct"], { cwd: repo, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
  } catch {
    // no git, or not a checkout
  }
  return epoch ? new Date(Number(epoch) * 1000).toISOString() : "unknown";
}
const docsDir = `${repo}docs/`;
const docSources = () => [
  { file: "README.md", text: readFileSync(`${repo}README.md`, "utf8") },
  ...readdirSync(docsDir)
    .filter((f) => f.endsWith(".md"))
    .sort()
    .map((f) => ({ file: `docs/${f}`, text: readFileSync(docsDir + f, "utf8") })),
];

function ahtoDocs(): Plugin {
  const id = "virtual:ahto-docs";
  let cache: DocPage[] | undefined;
  const pages = () => (cache ??= splitDocs(docSources()));
  // Every file the docs serve as text, by its address.
  const files = () => {
    const p = pages();
    const out = new Map<string, string>([
      ["/llms.txt", llmsTxt(p)],
      ["/llms-full.txt", llmsFull(p)],
    ]);
    for (const page of p) out.set(docMdUrl(page.slug), page.text);
    return out;
  };
  const isSource = (f: string) => f === `${repo}README.md` || (f.startsWith(docsDir) && f.endsWith(".md"));
  return {
    name: "ahto-docs",
    resolveId: (s) => (s === id ? `\0${id}` : undefined),
    load(s) {
      if (s !== `\0${id}`) return;
      this.addWatchFile(`${repo}README.md`);
      for (const f of readdirSync(docsDir)) if (f.endsWith(".md")) this.addWatchFile(docsDir + f);
      return `export const pages = ${JSON.stringify(pages())};`;
    },
    configureServer(server) {
      server.watcher.add([`${repo}README.md`, docsDir]);
      const changed = (f: string) => {
        if (!isSource(f)) return;
        cache = undefined;
        const mod = server.moduleGraph.getModuleById(`\0${id}`);
        if (mod) void server.reloadModule(mod);
      };
      server.watcher.on("change", changed);
      server.watcher.on("add", changed);
      server.watcher.on("unlink", changed);
      server.middlewares.use((req, res, next) => {
        const path = (req.url ?? "").split("?")[0];
        const text = path === "/llms.txt" || path === "/llms-full.txt" || /^\/docs\/[a-z0-9-]+\.md$/.test(path) ? files().get(path) : undefined;
        if (text === undefined) return next();
        res.setHeader("content-type", `${path.endsWith(".md") ? "text/markdown" : "text/plain"}; charset=utf-8`);
        res.end(text);
      });
    },
    // Every page's head comes from src/seo.ts (atlas/rfc/0025); index.html is the app's own page, the home.
    transformIndexHtml: (html) => {
      const mark = /<!-- seo:[^>]*-->/;
      if (!mark.test(html)) throw new Error("index.html: no <!-- seo: … --> placeholder");
      return html.replace(mark, headHtml(home));
    },
    // After Vite wrote index.html: each docs page, the API explorer and the 404 page as their own HTML file built
    // from it, with sitemap.xml and robots.txt (src/seo.ts). Caddy serves /docs/<slug> from docs/<slug>.html.
    generateBundle: {
      order: "post",
      handler(_, bundle) {
        for (const [path, text] of files()) this.emitFile({ type: "asset", fileName: path.slice(1), source: text });
        const index = bundle["index.html"];
        if (index?.type !== "asset") throw new Error("ahto-docs: no index.html in the bundle");
        for (const [fileName, source] of seoFiles(String(index.source), pages())) this.emitFile({ type: "asset", fileName, source });
      },
    },
  };
}

// The npm packages whose code, styles or fonts end up in the built app, with their licence and notice files:
// npm-licences.json. A release puts the texts in THIRD_PARTY_LICENSES.txt and stops on a package without one
// (src/licences). Code is taken from the chunks, fonts from the emitted files, a CSS `@import "package"` from the
// stylesheet that makes it (Tailwind inlines it, so no module is left), and the bundler's own helpers from their ids.
function npmLicences(): Plugin {
  const root = fileURLToPath(new URL("./", import.meta.url));
  return {
    name: "ahto-npm-licences",
    generateBundle: {
      order: "post",
      handler(_, bundle) {
        const ids = new Set<string>();
        for (const out of Object.values(bundle)) {
          if (out.type === "chunk") for (const id of Object.keys(out.modules)) ids.add(id);
          else for (const file of out.originalFileNames) ids.add(resolve(root, file));
        }
        const dirs = new Set<string>();
        for (const id of ids) {
          const helper = /^\0(vite|rolldown)\//.exec(id)?.[1];
          if (helper === "vite") dirs.add(realpathSync(`${root}node_modules/vite`));
          if (helper === "rolldown") dirs.add(realpathSync(`${realpathSync(`${root}node_modules/vite`)}/../rolldown`));
          const dir = /^\/.*\/node_modules\/(@[^/]+\/[^/]+|[^@/][^/]*)(?=\/)/.exec(id)?.[0];
          if (dir) dirs.add(dir);
          if (!id.startsWith(`${root}src/`) || !id.endsWith(".css")) continue;
          for (const [, name] of readFileSync(id, "utf8").matchAll(/@import\s+["']((?:@[^/"']+\/)?[^./"'][^/"']*)/g))
            dirs.add(realpathSync(`${root}node_modules/${name}`));
        }
        const packages = new Map<string, unknown>();
        for (const dir of [...dirs].sort()) {
          const { name, version } = JSON.parse(readFileSync(`${dir}/package.json`, "utf8")) as { name: string; version: string };
          const files = readdirSync(dir)
            .filter((f) => /^(licen[cs]e|copying|notice)([-._].*)?$/i.test(f))
            .sort()
            // Vite's LICENSE.md goes on to list what Vite itself bundles; none of that is in the app.
            .map((f) => ({ name: f, text: readFileSync(`${dir}/${f}`, "utf8").split("# Licenses of bundled dependencies")[0] }));
          packages.set(`${name}@${version}`, { name, version, files });
        }
        this.emitFile({ type: "asset", fileName: "npm-licences.json", source: JSON.stringify([...packages.values()]) });
      },
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), ahtoDocs(), npmLicences()],
  define: {
    __UI_VERSION__: JSON.stringify(pkg.version ?? "0.0.0"),
    __UI_BUILT_AT__: JSON.stringify(builtAt()),
  },
  build: { assetsInlineLimit: 0 },
  server: {
    host: "127.0.0.1",
    port,
    strictPort: true,
    proxy: {
      "/api": { target: api, changeOrigin: true, ws: true, rewrite: (path) => path.replace(/^\/api(?=\/|$)/, "") || "/",
        configure: (proxy) => {
          proxy.on("proxyReq", forward);
          proxy.on("proxyReqWs", forward);
        },
      },
    },
  },
});
