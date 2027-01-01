// The search box on a partial answer: when a kind of search did not get through every repository
// (SearchGroup.partial), the box names them, and "Nothing in the lake matches" is said only of a whole
// answer. The box is run with test/fixtures/mini-react.ts against a fake fetch. No browser and no gateway.
// Written for ahto on 2027-01-01.
import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { createServer, type ViteDevServer } from "vite";
import { partialNote } from "../src/search.ts";

const root = fileURLToPath(new URL("..", import.meta.url));
let vite: ViteDevServer;
let views: typeof import("../src/views/search.tsx");
let mini: typeof import("./fixtures/mini-react.ts");

let groups: object[] = [];
before(async () => {
  Object.assign(globalThis, {
    location: { hash: "" },
    addEventListener: () => {},
    removeEventListener: () => {},
    matchMedia: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }),
    fetch: async (url: string) => new Response(JSON.stringify(String(url).includes("/source/search") ? { groups } : {}), { headers: { "content-type": "application/json" } }),
  });
  vite = await createServer({
    root,
    // Its own cache: test files run side by side, and two servers must not write one folder.
    cacheDir: `${root}/node_modules/.vite-search-partial`,
    configFile: false,
    server: { middlewareMode: true },
    appType: "custom",
    logLevel: "silent",
    optimizeDeps: { noDiscovery: true },
    resolve: { alias: [{ find: /^react$/, replacement: `${root}/test/fixtures/mini-react.ts` }] },
    plugins: [
      // The docs' pages are made by vite.config.ts; the box needs none here.
      { name: "no-docs", resolveId: (id) => (id === "virtual:ahto-docs" ? "\0no-docs" : undefined), load: (id) => (id === "\0no-docs" ? "export const pages = [];" : undefined) },
      // Asking an agent is another side of the card, with the whole app under it.
      { name: "no-agent", enforce: "pre", resolveId: (id) => (id === "./agent-picker.tsx" ? "\0no-agent" : undefined), load: (id) => (id === "\0no-agent" ? "export const useAgentAvailability = () => ({ canAsk: false }); export const AgentAsk = () => null;" : undefined) },
      (await import("@vitejs/plugin-react")).default(),
    ],
  });
  views = (await vite.ssrLoadModule("/src/views/search.tsx")) as typeof views;
  mini = (await vite.ssrLoadModule("/test/fixtures/mini-react.ts")) as typeof mini;
});
after(async () => {
  await vite?.close();
});

type El = { props?: Record<string, unknown> & { children?: unknown } };
const walk = (n: unknown, see: (e: El) => void): string => {
  if (Array.isArray(n)) return n.map((c) => walk(c, see)).join("");
  if (typeof n === "string" || typeof n === "number") return String(n);
  const e = n as El | null;
  if (!e?.props) return "";
  see(e);
  return walk(e.props.children, see);
};

/** What the box says once `words` are typed and answered. */
async function typed(words: string) {
  const box = mini.mount(views.LakeSearch, { lake: [] });
  let input: El | undefined;
  walk(box.out, (e) => void (e.props?.role === "combobox" && (input = e)));
  (input!.props!.onFocus as () => void)();
  (input!.props!.onChange as (e: object) => void)({ target: { value: words } });
  await new Promise((r) => setTimeout(r, 600));
  const said = walk(box.out, () => {});
  box.unmount();
  return said;
}

const code = (repos: string[]) => [{ kind: "SEARCH_KIND_CODE", partial: repos.length > 0, partialRepos: repos }];

test("a partial answer is named in the box, and only a whole one says nothing matches", async () => {
  // Two letters: no question is offered for them, so there is no hit at all.
  groups = code(["github.com/acme/one"]);
  const cut = await typed("qz");
  assert.match(cut, /The search of code did not get through: acme\/one/);
  assert.doesNotMatch(cut, /Nothing in the lake matches|Nothing matches/);
  groups = code([]);
  const whole = await typed("qz");
  assert.match(whole, /Nothing in the lake matches “qz”\./);
  assert.doesNotMatch(whole, /did not get through/);
  // With hits beside it, the line is there too.
  groups = code(["github.com/acme/one"]);
  assert.match(await typed("zzqx"), /did not get through: acme\/one/);
});

test("a long list of repositories is the first three and a count", () => {
  const g = (kind: number, partialRepos: string[]) => ({ kind, partial: true, partialRepos });
  assert.equal(partialNote([g(5, ["e", "a", "d", "b", "c"])], 5), "The search of code did not get through: a, b, c and 2 more");
  assert.equal(partialNote([g(1, ["a"]), g(5, ["a"])], 5), "The search did not get through: a");
  assert.equal(partialNote([{ kind: 5, partial: false, partialRepos: [] }], 5), "");
});
