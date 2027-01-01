// The source client and its cache in src/source.ts, against a fake fetch that counts requests. The
// bodies are the live gateway's answers on 2026-11-23 (github.com/golang/example), cut short.
// Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { callText } from "../src/api.ts";
import { addPage } from "../src/paging.ts";
import { findingsAddress } from "../src/security-source.ts";
import {
  fileRows,
  runQuery,
  search,
  SearchKind,
  unserved,
  clearSourceCache,
  commitOf,
  forgetRefs,
  getFile,
  getText,
  refreshSource,
  KEPT_MAX,
  keptCount,
  getTree,
  historyPath,
  listHistory,
  listRepositories,
  rawHref,
  readmeOf,
  sharedRead,
  sortEntries,
  walkCommits,
  type TreeEntry,
} from "../src/source.ts";


const REPO = "github.com/golang/example";
const C = "7f05d217867b2af52b0a28c6d1c91df97e1b5b39";
const RAW = `/raw/v1/01a208de-36ca-7b94-ab0f-c29bf892a857/blob/ce2a42343d32d1622aa36ee67b9c31bf873e655e?path=hello%2Fhello.go`;

const entry = (name: string, kind: string, extra: object = {}) => ({
  name,
  path: `hello/${name}`,
  kind,
  mode: kind === "tree" ? "040000" : "100644",
  oid: "eb0dea621b98040b06f3f5ff22b073cf4709e3f9",
  language: "",
  vendored: false,
  generated: false,
  test: false,
  documentation: false,
  symlink_target: "",
  last_change: null,
  commits: "0",
  authors: "0",
  ...extra,
});

const BODIES: Record<string, unknown> = {
  "/api/v1/source/repositories": {
    repositories: [
      {
        id: "01a208de-36ca-7b94-ab0f-c29bf892a857",
        name: REPO,
        identity_key: REPO,
        object_format: "sha1",
        default_branch: "refs/heads/master",
        last_snapshot: "480ac9e41e154291bcec44aa290c33fa2c20d6300e34182699add889b88c3771",
        added_later: "a field this UI does not know",
      },
    ],
  },
  "/api/v1/source/resolve": { repo: "01a208de-36ca-7b94-ab0f-c29bf892a857", commit: C, object: "941d9c", kind: "tree", mode: "040000", path: "", snapshot: "480ac9" },
  "/api/v1/source/tree": {
    commit: C,
    path: "hello",
    tree: "313131ebf8c34d961142376dfd5ad1544eb37e0a",
    entries: [entry("go.mod", "file", { size: "44", lines: "4", binary: false }), entry("reverse", "tree")],
  },
  "/api/v1/source/file": {
    commit: C,
    entry: entry("hello.go", "file", { size: "1425", lines: "72", binary: false }),
    owners: [{ name: "Rob Findley", email: "rfindley@google.com", commits: "3" }],
    co_changes: [],
    raw_url: RAW,
  },
};

const sum = (n: number) => ({ commit: `${n}`.padStart(40, "c"), author_time: "2026-11-20T10:00:00Z", author: "Gopher", subject: `change ${n}` });
/** ListHistory: two pages of two at hello/hello.go, the second overlapping the first by one; nothing elsewhere. */
function history(url: string) {
  const q = new URL(url, "http://x").searchParams;
  if (q.get("path") !== "hello/hello.go") return { commits: [], next_page_token: "" };
  return q.get("page_token") === "p2" ? { commits: [sum(2), sum(3)], next_page_token: "" } : { commits: [sum(1), sum(2)], next_page_token: "p2" };
}

let asked: string[] = [];
beforeEach(() => {
  asked = [];
  clearSourceCache();
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(url);
    if (url.startsWith("/api/raw/")) return new Response("package main\n", { status: 200 });
    const body = url.includes("path=missing") ? undefined : url.startsWith("/api/v1/source/history?") ? history(url) : BODIES[url.split("?")[0]];
    if (!body) return new Response(JSON.stringify({ code: "not_found", message: `no ${url}` }), { status: 404 });
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
});

test("answers are typed by the generated schema: int64 as bigint, null message unset, unknown fields skipped", async () => {
  const [repo] = await listRepositories();
  assert.equal(repo.name, REPO);
  assert.equal(repo.defaultBranch, "refs/heads/master");
  const tree = await getTree(REPO, C, "hello");
  assert.equal(tree.entries[0].size, 44n);
  assert.equal(tree.entries[0].lines, 4n);
  assert.equal(tree.entries[0].lastChange, undefined);
  assert.equal(tree.entries[1].size, undefined);
  const file = await getFile(REPO, C, "hello/hello.go");
  assert.equal(file.owners[0].commits, 3n);
  assert.equal(file.rawUrl, RAW);
  assert.equal(rawHref(file.rawUrl), `/api${RAW}`);
});

test("kept answers are capped: the oldest makes room, and an evicted text is read again", async () => {
  await getText(RAW);
  for (let i = 0; i < KEPT_MAX; i++) await getText(`/raw/v1/x/blob/${i}`);
  assert.equal(keptCount(), KEPT_MAX);
  const before = asked.length;
  await getText(RAW);
  assert.equal(asked.length, before + 1);
});

test("when the lake moves, the answers of a repository with a cut history are asked for again, and no others", async () => {
  const CUT = "example.com/cut/repo";
  const answer = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    const res = await answer(input, init);
    const of = new URL(url, "http://x").searchParams.get("repo");
    if (url.startsWith("/api/v1/source/commit?")) return new Response(JSON.stringify({ commit: C, parents: [] }), { status: 200, headers: of === CUT ? { "cache-control": "no-cache" } : {} });
    // The gateway sends every event stream with this header, whatever it is about.
    if (url.startsWith("/api/v1/source/activity/stream?")) return new Response("event: done\ndata: {}\n\n", { status: 200, headers: { "content-type": "text/event-stream", "cache-control": "no-cache" } });
    if (of === CUT) res.headers.set("cache-control", "private, no-cache");
    return res;
  }) as typeof fetch;
  const visit = async () => {
    await getTree(CUT, C, "hello");
    await getTree(REPO, C, "hello");
    await getText(RAW);
    await walkCommits(CUT, C);
    await walkCommits(REPO, C);
  };
  await callText("/v1/source/activity/stream?repo=" + encodeURIComponent(REPO));
  asked = [];
  await visit();
  await visit();
  assert.equal(asked.length, 5, "nothing is asked twice while the lake stays");
  asked = [];
  refreshSource();
  await visit();
  assert.equal(asked.length, 2, "the tree and the walk");
  for (const url of asked) assert.match(url, /cut/);
});

test("a folder, a file in it and the folder again: the second visit costs no request", async () => {
  const commit = await commitOf(REPO, "master");
  await getTree(REPO, commit, "hello");
  await getFile(REPO, commit, "hello/hello.go");
  await getText(RAW);
  assert.equal(asked.length, 4);
  // Back to the folder, the file and its text, through the same ref: nothing new is asked.
  await getTree(REPO, await commitOf(REPO, "master"), "hello");
  await getFile(REPO, await commitOf(REPO, "master"), "hello/hello.go");
  await getText(RAW);
  assert.equal(asked.length, 4, asked.join("\n"));
  assert.deepEqual(
    asked.map((u) => u.split("?")[0]),
    ["/api/v1/source/resolve", "/api/v1/source/tree", "/api/v1/source/file", `/api/raw/v1/01a208de-36ca-7b94-ab0f-c29bf892a857/blob/ce2a42343d32d1622aa36ee67b9c31bf873e655e`],
  );
});

test("two callers at once share one request; a full commit id needs no Resolve", async () => {
  await Promise.all([getTree(REPO, C, "hello"), getTree(REPO, C, "hello"), commitOf(REPO, C)]);
  assert.equal(asked.length, 1);
  // The sidebar, Home and the code page all list the repositories: one request.
  await Promise.all([listRepositories(), listRepositories()]);
  await listRepositories();
  assert.equal(asked.length, 2);
});

test("forgetRefs asks the ref again but keeps the immutable answers", async () => {
  await getTree(REPO, await commitOf(REPO, "master"), "hello");
  await listRepositories();
  forgetRefs(REPO);
  await getTree(REPO, await commitOf(REPO, "master"), "hello");
  await listRepositories();
  assert.deepEqual(
    asked.map((u) => u.split("?")[0]),
    ["/api/v1/source/resolve", "/api/v1/source/tree", "/api/v1/source/repositories", "/api/v1/source/resolve", "/api/v1/source/repositories"],
  );
});

test("a ref read that fails after forgetRefs leaves the newer read kept", async () => {
  const served = globalThis.fetch;
  let fail!: (e: Error) => void;
  let first = true;
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    if (first && String(input).startsWith("/api/v1/source/resolve?")) {
      first = false;
      asked.push(String(input));
      return new Promise<Response>((_, rej) => (fail = rej));
    }
    return served(input, init);
  }) as typeof fetch;
  const old = commitOf(REPO, "master");
  forgetRefs(REPO);
  assert.equal(await commitOf(REPO, "master"), C);
  fail(new Error("late"));
  await old.catch(() => {});
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(await commitOf(REPO, "master"), C);
  assert.equal(asked.filter((u) => u.startsWith("/api/v1/source/resolve?")).length, 2, asked.join("\n"));
});

test("a failed request is not kept, and the server's message is the error", async () => {
  await assert.rejects(getFile(REPO, C, "missing"), /no \/api\/v1\/source\/file/);
  await assert.rejects(getFile(REPO, C, "missing"));
  // The second call asked again rather than reuse the failure.
  assert.equal(asked.filter((u) => u.includes("path=missing")).length, 2);
});

test("sortEntries puts folders first, then names ignoring case; readmeOf prefers Markdown", () => {
  const e = (name: string, kind = "file") => ({ name, kind }) as TreeEntry;
  const names = sortEntries([e("b.go"), e("Zed", "tree"), e("A.md"), e("alpha", "tree"), e("README")]).map((x) => x.name);
  assert.deepEqual(names, ["alpha", "Zed", "A.md", "b.go", "README"]);
  assert.equal(readmeOf([e("README"), e("readme.md"), e("docs", "tree")])?.name, "readme.md");
  assert.equal(readmeOf([e("README.txt")])?.name, "README.txt");
  assert.equal(readmeOf([e("README.md", "tree"), e("READMEX")]), undefined);
});

test("history: the root is asked as '.', a page by its token, a page with commits is kept, an empty one is not", async () => {
  assert.equal(historyPath(""), ".");
  assert.equal(historyPath("/hello/"), "hello");
  const first = await listHistory(REPO, C, "hello/hello.go");
  assert.equal(first.nextPageToken, "p2");
  assert.equal(asked[0], `/api/v1/source/history?repo=${encodeURIComponent(REPO)}&commit=${C}&path=hello%2Fhello.go&limit=50`);
  const second = await listHistory(REPO, C, "hello/hello.go", first.nextPageToken);
  assert.match(asked[1], /page_token=p2/);
  await listHistory(REPO, C, "hello/hello.go");
  assert.equal(asked.length, 2, "a page with commits is kept");
  await listHistory(REPO, C, "");
  await listHistory(REPO, C, "");
  assert.match(asked[2], /path=\.&/);
  assert.equal(asked.length, 4, "an empty page is asked again: the lake may fill it later");
  const page = (r: typeof first) => ({ rows: r.commits, next: r.nextPageToken });
  const pages = addPage(addPage([], page(first), (c) => c.commit).rows, page(second), (c) => c.commit);
  assert.deepEqual(
    pages.rows.map((c) => c.subject),
    ["change 1", "change 2", "change 3"],
    "a commit on both pages is shown once",
  );
  assert.equal(pages.next, "");
});

test("fileRows reads ListFileStats when served and walks GetTree when the route is not there; runQuery gives rows as JSON", async () => {
  const notServed = () => new Response(JSON.stringify({ code: "not_found", message: "no route matches the path" }), { status: 404 });
  // The Arrow stats and then StreamFileStats are asked first, over SSE here (test/file-stats-stream.test.ts covers both
  // served); this lake has neither.
  const socket = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = undefined;
  const walk = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url.startsWith("/api/arrow/") || url.startsWith("/api/v1/source/files/stats") || url === "/api/v1/source/query") return notServed();
    return walk(input, init);
  }) as typeof fetch;
  const walked = await fileRows(REPO, C, "hello");
  assert.equal(walked.from, "walk");
  assert.deepEqual(walked.files[0], { path: "hello/go.mod", size: 44, lines: 4 });
  await assert.rejects(runQuery("SELECT 1"), (e: Error) => unserved(e));
  assert.equal(unserved(new Error("no hello/x")), false);
  // A missing rpc over the tab's socket (src/protocol/ws.go) is unserved too; a refused call is not.
  assert.equal(unserved(new Error("no rpc has the name source_stream_time_lapse")), true);
  assert.equal(unserved(new Error('commit "" is not a full commit id')), false);

  clearSourceCache();
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    if (url.startsWith("/api/arrow/") || url.startsWith("/api/v1/source/files/stats/stream")) return notServed();
    const body = url.startsWith("/api/v1/source/files/stats")
      ? { files: [{ path: "hello/go.mod", kind: "file", size: "44", lines: "4", language: "Go Module", commits: "2", authors: "1", last_time: "2026-11-20T10:00:00Z" }], total: "3" }
      : { columns: ["n", "who"], rows: [[3, "Gopher"], [null, { a: 1 }]], truncated: true };
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  const stats = await fileRows(REPO, C, "hello");
  assert.equal(stats.from, "stats");
  assert.equal(stats.cut, true);
  assert.deepEqual(stats.files[0], { path: "hello/go.mod", size: 44, lines: 4, language: "Go Module", commits: 2, authors: 1, last: Date.UTC(2026, 10, 20, 10) });
  const q = await runQuery("SELECT 1");
  assert.deepEqual(q, { columns: ["n", "who"], rows: [[3, "Gopher"], [null, { a: 1 }]], truncated: true });
  (globalThis as { WebSocket?: unknown }).WebSocket = socket;
});

test("search: kinds go as repeated enum names, hits parse by kind, nothing is kept", async () => {
  const asked: string[] = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    asked.push(String(input));
    const body = {
      groups: [
        { kind: "SEARCH_KIND_SYMBOL", total: "2", hits: [{ repo: REPO, commit: C, symbol: { name: "Reverse", kind: "function", container: "reverse", path: "hello/reverse/reverse.go", start_line: 6 } }] },
        { kind: "SEARCH_KIND_COMMIT", total: "1", hits: [{ repo: REPO, commit: C, commit_hit: { oid: C, subject: "hello: reverse", author_name: "Gopher", author_time: "2026-11-20T10:00:00Z" } }] },
        { kind: "SEARCH_KIND_CODE", total: "40", more: true, hits: [{ repo: REPO, commit: C, code: { path: "hello/hello.go", line: 9, text: "\treverse.String(s)", ranges: [{ start: 1, end: 8 }] } }] },
      ],
    };
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  const r = await search("reverse", REPO, [SearchKind.SYMBOL, SearchKind.COMMIT, SearchKind.CODE]);
  assert.equal(asked[0], `/api/v1/source/search?text=reverse&repo=${encodeURIComponent(REPO)}&kinds=SEARCH_KIND_SYMBOL&kinds=SEARCH_KIND_COMMIT&kinds=SEARCH_KIND_CODE&limit=8&timeout=0.150s`);
  const [sym, com, code] = r.groups;
  assert.equal(sym!.kind, SearchKind.SYMBOL);
  assert.equal(sym!.hits[0]!.hit.case, "symbol");
  assert.equal(sym!.hits[0]!.hit.case === "symbol" && sym!.hits[0]!.hit.value.startLine, 6);
  assert.equal(com!.hits[0]!.hit.case === "commitHit" && com!.hits[0]!.hit.value.authorName, "Gopher");
  assert.equal(code!.more, true);
  assert.equal(Number(code!.total), 40);
  assert.deepEqual(code!.hits[0]!.hit.case === "code" && code!.hits[0]!.hit.value.ranges.map((x) => [x.start, x.end]), [[1, 8]]);
  // A crawl changes the answer: the same words are asked again.
  await search("reverse", REPO, [SearchKind.SYMBOL, SearchKind.COMMIT, SearchKind.CODE]);
  assert.equal(asked.length, 2);
  // Every kind when none is named, the whole lake when no repository is.
  await search("x");
  assert.equal(asked[2], "/api/v1/source/search?text=x&limit=8&timeout=0.150s");

  globalThis.fetch = (async () =>
    new Response(JSON.stringify({ code: "not_found", message: "no route matches the path" }), { status: 404, headers: { "content-type": "application/json" } })) as typeof fetch;
  const before = asked.length;
  await assert.rejects(search("x"), (e: Error) => unserved(e));
  // A lake without Search is not asked on every key: the next words fail at once, as unserved.
  let again = 0;
  globalThis.fetch = (async () => (again++, new Response("{}", { status: 200 }))) as typeof fetch;
  await assert.rejects(search("xy"), (e: Error) => unserved(e));
  assert.equal(again, 0);
  assert.equal(asked.length, before);
  clearSourceCache();
  await search("xy");
  assert.equal(again, 1);
});

test("sharedRead shares one read, reads again after a failure or a refused answer, and never drops a newer entry", async () => {
  const settle = () => new Promise((r) => setTimeout(r, 0));
  const cache = new Map<string, Promise<{ ok: boolean }>>();
  let reads = 0;
  const good = () => (reads++, Promise.resolve({ ok: true }));
  await Promise.all([sharedRead(cache, "a", good), sharedRead(cache, "a", good)]);
  assert.equal(reads, 1, "two callers share one read");

  await sharedRead(cache, "b", () => Promise.reject(new Error("down"))).catch(() => {});
  await settle();
  assert.equal(cache.has("b"), false, "a failed read is dropped");

  const keep = (v: { ok: boolean }) => v.ok;
  await sharedRead(cache, "c", () => Promise.resolve({ ok: false }), { keep });
  await settle();
  assert.equal(cache.has("c"), false, "an answer that failed in part is dropped");
  await sharedRead(cache, "c", () => Promise.resolve({ ok: true }), { keep });
  await settle();
  assert.equal(cache.has("c"), true, "a whole answer is kept");

  let fail!: (e: Error) => void;
  const old = sharedRead(cache, "d", () => new Promise((_, rej) => (fail = rej)));
  cache.clear();
  const fresh = sharedRead(cache, "d", () => Promise.resolve({ ok: true }));
  fail(new Error("late"));
  await old.catch(() => {});
  await settle();
  assert.equal(cache.get("d"), fresh, "the old read's failure leaves the newer entry");

  const small = new Map<string, Promise<{ ok: boolean }>>();
  for (const k of ["x", "y", "z"]) await sharedRead(small, k, good, { max: 2 });
  assert.deepEqual([...small.keys()], ["y", "z"], "the oldest makes room");
});

test("findingsAddress: aside is sent only when asked for", () => {
  const base = { repo: "r" };
  assert.ok(!findingsAddress(base).includes("aside"));
  assert.ok(findingsAddress({ ...base, aside: true }).includes("aside=true"));
});
