// Home reads a page of people, not all of them (study 0073, follow-up 2026-12-12: Home light). Each repository
// asks ListAuthors twice with a limit (the top, then one author in the last 90 days, only for its `total`), and
// no label adds repositories up as if it counted people once. A fake fetch; no network.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { ACTIVE_DAYS, PEOPLE_SHOWN, activeCount, loadRepoLake, peopleCount, peopleText, totalsOf, lakeLine, type RepoLake } from "../src/lake-data.ts";
import { clearSourceCache } from "../src/source.ts";

(globalThis as { WebSocket?: unknown }).WebSocket = undefined;
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
const C = "c".repeat(40);
const NOW = Date.parse("2026-12-12T10:00:00Z");
let authorCalls: URLSearchParams[] = [];
beforeEach(() => {
  clearSourceCache();
  authorCalls = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://x");
    if (url.pathname.endsWith("/resolve")) return json({ commit: C });
    if (url.pathname.endsWith("/authors")) {
      authorCalls.push(url.searchParams);
      const limit = Number(url.searchParams.get("limit") ?? 0);
      const all = Array.from({ length: 300 }, (_, i) => ({ name: `p${i}`, email: `p${i}@x.org`, commits: String(300 - i) }));
      const total = url.searchParams.has("since") ? 40 : 300;
      return json({ authors: (limit ? all.slice(0, limit) : all).slice(0, total), total: String(total) });
    }
    return json({});
  }) as typeof fetch;
});

test("a repository's people are the top page and two totals: the request carries limit, and since for the active count", async () => {
  const r = await loadRepoLake({ name: "big", defaultBranch: "refs/heads/main", objectFormat: "sha1" } as never, NOW);
  assert.equal(authorCalls.length, 2);
  const page = authorCalls.find((q) => !q.has("since"))!;
  const active = authorCalls.find((q) => q.has("since"))!;
  assert.equal(page.get("limit"), String(PEOPLE_SHOWN));
  assert.equal(active.get("limit"), "1");
  const day = 86_400_000;
  assert.equal(Date.parse(active.get("since")!), Math.floor((NOW - ACTIVE_DAYS * day) / day) * day, "a day's start, so the address is kept");
  assert.equal(r.people!.length, PEOPLE_SHOWN);
  assert.equal(r.peopleTotal, 300);
  assert.equal(r.peopleActive, 40);
});

const repo = (name: string, people: number, total: number, active: number): RepoLake =>
  ({ repo: name, branch: "", format: "", commit: C, months: [], people: Array.from({ length: people }, (_, i) => ({ name: `${name}${i}`, email: `${name}${i}@x.org`, commits: 5 - i, last: NOW })), peopleTotal: total, peopleActive: active, filesTotal: 0, bytes: 0, lines: 0, folders: 0, top: [], latest: [] }) as RepoLake;

test("two cut repositories add author entries up and say so; they never claim a lake-wide count of people", () => {
  const repos = [repo("a", 8, 300, 40), repo("b", 8, 120, 10)];
  const all = peopleCount(repos)!;
  assert.deepEqual(all, { n: 420, exact: false });
  assert.equal(peopleText(all), "420 author entries");
  assert.deepEqual(activeCount(repos, NOW), { n: 50, exact: false });
  assert.match(lakeLine(totalsOf(repos)), /by 420 author entries/);
  assert.doesNotMatch(lakeLine(totalsOf(repos)), /people/);
});

test("one cut repository is exact (its total is its people); whole lists are merged, a person once", () => {
  assert.deepEqual(peopleCount([repo("a", 8, 300, 40)]), { n: 300, exact: true });
  assert.equal(peopleText({ n: 300, exact: true }), "300 people");
  assert.deepEqual(peopleCount([repo("a", 3, 3, 3), repo("a", 3, 3, 3)]), { n: 3, exact: true }, "the same emails in two repositories are three people");
});

// Home's first screen (study 0073, follow-up 2026-12-12: Home light). Read from the sources, as
// test/lake-read-on-demand.test.ts does: a static import of one of these files drags its chunk (and the chunks
// that file imports) in front of the first paint and the lake read, on a phone's connection each is a round trip.
import { readFileSync } from "node:fs";
const view = (f: string) => readFileSync(new URL(`../src/views/${f}`, import.meta.url), "utf8");
const statics = (src: string) => [...src.matchAll(/^import\s[^;]*?from "([^"]+)";/gms)].map((m) => m[1]);

test("Home's first screen does not statically import search, the advisories, the tasks or the agent picker", () => {
  const later = ["./search.tsx", "./security-advisories.tsx", "../tasks.ts", "./agent-picker.tsx", "./home-panels-more.tsx"];
  for (const f of ["home.tsx", "home-board.tsx", "home-panels.tsx"])
    assert.deepEqual(statics(view(f)).filter((i) => later.includes(i)), [], f);
});

test("those boxes load when shown: the ask bar, the advisory, task, agent and feed boxes, and the width menu", () => {
  const panels = view("home-panels.tsx");
  for (const box of ["Ask", "KSources", "PAdvisories", "PKev", "PSources", "PTasks", "PRuns", "PAgents"])
    assert.match(panels, new RegExp(`const ${box} = later\\(\\(\\) => import\\("\\./(search|home-panels-more)\\.tsx"\\)`), box);
  assert.match(view("home-board.tsx"), /const ListPopover = lazy\(\(\) => import\("\.\/agent-picker\.tsx"\)/);
  // The boxes' own file holds what they need, and the pages that share the helpers import them from the small files.
  const more = view("home-panels-more.tsx");
  for (const i of ["./security-advisories.tsx", "../tasks.ts", "./agent-picker.tsx"]) assert.ok(statics(more).includes(i), i);
  assert.ok(!statics(view("agent-picker.tsx")).includes("./security-advisories.tsx"), "the picker no longer pulls the advisories' page for cached/abortable");
});
