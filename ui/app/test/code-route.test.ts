// The code browser's routes in src/code-route.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { OVERVIEW_TABS, overviewTabAt, overviewTabHref, formatCode, isCommitId, monthHref,
  withMonth, monthOf, parentsOf, parseCode, queryOf, withQuery, parseLines, pickLines, renamedHref, repoLinkOf, repoPathOf, shortRef, splitCommitIds, switchRepoHref, type CodeRoute } from "../src/code-route.ts";

const REPO = "github.com/golang/example";
const R = "github.com%2Fgolang%2Fexample";

test("parseCode: the repositories, a repository, a folder, a file, history, a commit", () => {
  assert.deepEqual(parseCode(""), { view: "repos" });
  assert.deepEqual(parseCode(R), { view: "overview", repo: REPO, ref: "", path: "" });
  assert.deepEqual(parseCode(`${R}/city/master/hello`), { view: "city", repo: REPO, ref: "master", path: "hello" });
  assert.deepEqual(parseCode(`${R}/security/HEAD`), { view: "security", repo: REPO, ref: "HEAD", path: "" });
  assert.deepEqual(parseCode(`${R}/tree/master`), { view: "tree", repo: REPO, ref: "master", path: "" });
  assert.deepEqual(parseCode(`${R}/tree/master/hello/reverse`), { view: "tree", repo: REPO, ref: "master", path: "hello/reverse" });
  assert.deepEqual(parseCode(`${R}/blob/feature%2Fx/hello/hello.go`), { view: "blob", repo: REPO, ref: "feature/x", path: "hello/hello.go" });
  assert.deepEqual(parseCode(`${R}/commits/master/hello`), { view: "commits", repo: REPO, ref: "master", path: "hello" });
  assert.deepEqual(parseCode(`${R}/commit/7f05d217`), { view: "commit", repo: REPO, id: "7f05d217" });
});

test("history at the root and at a ref with a slash, and a commit, as History and commit links make them", () => {
  assert.equal(formatCode({ view: "commits", repo: REPO, ref: "HEAD", path: "" }), `#/code/${R}/commits/HEAD`);
  assert.deepEqual(parseCode(`${R}/commits/HEAD`), { view: "commits", repo: REPO, ref: "HEAD", path: "" });
  const deep = { view: "commits", repo: REPO, ref: "feature/x", path: "hello/hello.go" } as const;
  assert.equal(formatCode(deep), `#/code/${R}/commits/feature%2Fx/hello/hello.go`);
  assert.deepEqual(parseCode(formatCode(deep).slice("#/code/".length)), deep);
  assert.deepEqual(parseCode(`${R}/commits/master/hello/#L3`), { view: "commits", repo: REPO, ref: "master", path: "hello" }, "no line anchor on history");
  assert.deepEqual(parseCode(`${R}/commit/7f05d217867b2af52b0a28c6d1c91df97e1b5b39/`), { view: "commit", repo: REPO, id: "7f05d217867b2af52b0a28c6d1c91df97e1b5b39" });
});

test("parseCode: line anchors on a file only", () => {
  assert.deepEqual(parseCode(`${R}/blob/master/a.go#L10`), { view: "blob", repo: REPO, ref: "master", path: "a.go", lines: { from: 10, to: 10 } });
  assert.deepEqual(parseCode(`${R}/blob/master/a.go#L20-L10`), { view: "blob", repo: REPO, ref: "master", path: "a.go", lines: { from: 10, to: 20 } });
  assert.deepEqual(parseCode(`${R}/blob/master/a.go#nope`), { view: "blob", repo: REPO, ref: "master", path: "a.go" });
  assert.deepEqual(parseCode(`${R}/tree/master/a#L3`), { view: "tree", repo: REPO, ref: "master", path: "a" });
});

test("a file's vs: the commit its changes are shown against, kept beside the line anchor", () => {
  const id = "7f05d217867b2af52b0a28c6d1c91df97e1b5b39";
  const r = { view: "blob", repo: REPO, ref: id, path: "a.go", lines: { from: 3, to: 3 }, vs: `${id}^` } as const;
  const h = formatCode(r);
  assert.equal(h, `#/code/${R}/blob/${id}/a.go?vs=${id}%5E#L3`);
  // As app.tsx's useRoute splits it: the query apart, the anchor on the rest.
  const [path, query] = h.slice("#/code/".length).split("#")[0].split("?");
  assert.deepEqual(parseCode(`${path}#L3`, query), r);
  assert.deepEqual(parseCode(`${R}/blob/master/a.go`, `vs=${id}`), { view: "blob", repo: REPO, ref: "master", path: "a.go", vs: id });
  // Not a full commit id, or not on a file: no vs.
  assert.deepEqual(parseCode(`${R}/blob/master/a.go`, "vs=main"), { view: "blob", repo: REPO, ref: "master", path: "a.go" });
  assert.deepEqual(parseCode(`${R}/blob/master/a.go`, "vs=7f05d21^"), { view: "blob", repo: REPO, ref: "master", path: "a.go" });
  assert.deepEqual(parseCode(`${R}/tree/master/a`, `vs=${id}`), { view: "tree", repo: REPO, ref: "master", path: "a" });
  assert.equal(formatCode({ view: "tree", repo: REPO, ref: "master", path: "a", vs: id }), `#/code/${R}/tree/master/a`);
});

test("parseCode: what is not a code route", () => {
  assert.equal(parseCode(`${R}/wat/master`), null);
  assert.equal(parseCode(`${R}/tree`), null);
  assert.equal(parseCode(`${R}/blob/master`), null);
  assert.equal(parseCode(`${R}/commit/abc/extra`), null);
  assert.equal(parseCode(`%E0%A4%A/tree/x`), null);
});

test("formatCode and parseCode round-trip, odd names included", () => {
  const routes: CodeRoute[] = [
    { view: "repos" },
    { view: "overview", repo: REPO, ref: "", path: "" },
    { view: "city", repo: REPO, ref: "main", path: "a/b" },
    { view: "tree", repo: REPO, ref: "refs/heads/main", path: "a b/c#d" },
    { view: "blob", repo: REPO, ref: "v1.0", path: "src/100%.go", lines: { from: 3, to: 9 } },
    { view: "blob", repo: REPO, ref: "main", path: "x?.md", lines: { from: 7, to: 7 } },
    { view: "commits", repo: REPO, ref: "main", path: "" },
    { view: "commit", repo: REPO, id: "7f05d217867b2af52b0a28c6d1c91df97e1b5b39" },
  ];
  for (const r of routes) {
    const h = formatCode(r);
    assert.ok(h.startsWith("#/code"), h);
    assert.deepEqual(parseCode(h.replace(/^#\/code\/?/, "")), r, h);
  }
  assert.equal(formatCode({ view: "overview", repo: REPO, ref: "", path: "" }), `#/code/${R}`);
  assert.equal(formatCode({ view: "tree", repo: REPO, ref: "", path: "" }), `#/code/${R}/tree/HEAD`);
  assert.equal(formatCode({ view: "query", repo: REPO, ref: "", path: "" }), `#/code/${R}/query/HEAD`);
  assert.equal(formatCode({ view: "blob", repo: REPO, ref: "master", path: "a/b.go", lines: { from: 1, to: 2 } }), `#/code/${R}/blob/master/a/b.go#L1-L2`);
});

test("parseLines, shortRef, isCommitId, parentsOf", () => {
  assert.deepEqual(parseLines("L5-7"), { from: 5, to: 7 });
  assert.equal(parseLines("L0"), undefined);
  assert.equal(parseLines(""), undefined);
  assert.equal(shortRef("refs/heads/master"), "master");
  assert.equal(shortRef("refs/tags/v1"), "v1");
  assert.equal(shortRef("7f05d217867b2af52b0a28c6d1c91df97e1b5b39"), "7f05d217867b");
  assert.ok(isCommitId("7f05d217867b2af52b0a28c6d1c91df97e1b5b39"));
  assert.ok(!isCommitId("7f05d21"));
  assert.ok(!isCommitId("master"));
  assert.deepEqual(parentsOf("a/b/c"), ["", "a", "a/b"]);
  assert.deepEqual(parentsOf(""), [""]);
});

test("pickLines: a click selects one line, a shift-click extends from the selection's start", () => {
  assert.deepEqual(pickLines(undefined, 7, true), { from: 7, to: 7 });
  assert.deepEqual(pickLines({ from: 3, to: 9 }, 12, false), { from: 12, to: 12 });
  assert.deepEqual(pickLines({ from: 10, to: 10 }, 4, true), { from: 4, to: 10 });
  assert.deepEqual(pickLines({ from: 10, to: 14 }, 20, true), { from: 10, to: 20 });
});

test("repoLinkOf: a relative link in a Markdown file opens that file or folder at the same ref", () => {
  const at = repoLinkOf(REPO, "abc", "gotypes/README.md");
  assert.equal(at("hello/"), `#/code/${R}/tree/abc/gotypes/hello`);
  assert.equal(at("go-types.md"), `#/code/${R}/blob/abc/gotypes/go-types.md`);
  assert.equal(at("./go-types.md#L3-L5"), `#/code/${R}/blob/abc/gotypes/go-types.md#L3-L5`);
  assert.equal(at("../go.mod?raw=1"), `#/code/${R}/blob/abc/go.mod`);
  assert.equal(at("/LICENSE"), `#/code/${R}/blob/abc/LICENSE`);
  assert.equal(at(".."), `#/code/${R}/tree/abc`);
  assert.equal(at("my%20file.md"), `#/code/${R}/blob/abc/gotypes/my%20file.md`);
  for (const no of ["", "#intro", "https://x", "//golang.org/x", "javascript:alert(1)", "mailto:a@b", "../../x", "%E0%A4%A"]) assert.equal(at(no), null, no);
  assert.equal(repoLinkOf(REPO, "abc", "README.md")("hello/"), `#/code/${R}/tree/abc/hello`);
});

test("monthHref and monthOf: a picked month travels in the Overview's address", () => {
  const R = "github.com%2Fgolang%2Fexample";
  const march = Date.UTC(2024, 2, 1);
  assert.equal(monthHref("github.com/golang/example", "", "", march), `#/code/${R}?month=2024-03`);
  assert.equal(monthHref("github.com/golang/example", "", "hello", null), `#/code/${R}/overview/HEAD/hello`);
  assert.equal(monthHref("github.com/golang/example", "main", "", Date.UTC(2015, 11, 1)), `#/code/${R}/overview/main?month=2015-12`);
  assert.equal(monthOf(monthHref("r", "", "", march)), march);
  assert.equal(parseCode(monthHref("r", "", "a/b", march).slice("#/code/".length).split("?")[0])?.view, "overview");
  // The grid keeps whatever address it is on and swaps only the month.
  assert.equal(withMonth(`#/code/${R}/overview/HEAD/a?month=2015-12`, march), `#/code/${R}/overview/HEAD/a?month=2024-03`);
  assert.equal(withMonth(`#/code/${R}?month=2015-12`, null), `#/code/${R}`);
  for (const no of ["#/code/r", "#/code/r?month=", "#/code/r?month=2024-13", "#/code/r?month=2024-00", "#/code/r?month=24-03", "#/code/r?sql=x"]) assert.equal(monthOf(no), null, no);
});

test("withQuery and queryOf: a lens's tab and open record travel in its address, other values kept", () => {
  const h = "#/code/r/security/HEAD";
  const tab = withQuery(h, { tab: "advisories" });
  assert.equal(tab, "#/code/r/security/HEAD?tab=advisories");
  const open = withQuery(tab, { id: "GO-2025-4272", q: "temporal gin" });
  assert.equal(queryOf(open, "id"), "GO-2025-4272");
  assert.equal(queryOf(open, "q"), "temporal gin");
  assert.equal(withQuery(open, { id: null, q: "" }), tab);
  assert.equal(withQuery(withQuery(h, { month: "2024-03" }), { tab: "overview" }), "#/code/r/security/HEAD?month=2024-03&tab=overview");
  assert.equal(withQuery(tab, { tab: null }), h);
  assert.equal(queryOf(h, "tab"), null);
});

test("renamedHref: a repository named by its id goes to its name with the tab, filters, vs and lines kept", () => {
  const id = "0123456789abcdef";
  const at = (hash: string) => {
    const [rest, query = ""] = hash.replace(/^#\/code\//, "").split("?");
    const [q, lines = ""] = query.split("#");
    return renamedHref(parseCode(lines ? `${rest}#${lines}` : rest, q)!, "shop", q);
  };
  assert.equal(at(`#/code/${id}/security/HEAD?tab=findings&fq=pion`), "#/code/shop/security/HEAD?tab=findings&fq=pion");
  assert.equal(at(`#/code/${id}/blob/abc/cart.go#L51`), "#/code/shop/blob/abc/cart.go#L51");
  assert.equal(at(`#/code/${id}/blob/abc/cart.go?vs=main#L5-L9`), "#/code/shop/blob/abc/cart.go?vs=main#L5-L9");
  assert.equal(at(`#/code/${id}`), "#/code/shop");
});

test("switchRepoHref: picking another repository keeps the lens and its tab, drops what belongs to the old one", () => {
  const O = "github.com%2Fo%2Fother";
  assert.equal(switchRepoHref(`#/code/${R}/security/HEAD?tab=findings&fq=pion&id=GO-1`, "github.com/o/other"), `#/code/${O}/security/HEAD?tab=findings`);
  assert.equal(switchRepoHref(`#/code/${R}/city/main/src`, "github.com/o/other"), `#/code/${O}/city/HEAD`);
  assert.equal(switchRepoHref(`#/code/${R}/query/HEAD?sql=select%201`, "github.com/o/other"), `#/code/${O}/query/HEAD`);
  assert.equal(switchRepoHref(`#/code/${R}/blob/main/a/b.go#L3`, "github.com/o/other"), `#/code/${O}/tree/HEAD`);
  assert.equal(switchRepoHref(`#/code/${R}/commit/${"a".repeat(40)}`, "github.com/o/other"), `#/code/${O}/commits/HEAD`);
  assert.equal(switchRepoHref(`#/code/${R}/overview/main/src?month=2024-03`, "github.com/o/other"), `#/code/${O}`);
  assert.equal(switchRepoHref(`#/code/${R}`, "github.com/o/other"), `#/code/${O}`);
  assert.equal(switchRepoHref("#/home", "github.com/o/other"), `#/code/${O}`);
});

test("repoPathOf: where a relative href sits in the repository, a folder marked", () => {
  assert.deepEqual(repoPathOf("doc/README.md", "./gopher.png"), { path: "doc/gopher.png", dir: false, frag: "" });
  assert.deepEqual(repoPathOf("doc/README.md", "/LICENSE#L3"), { path: "LICENSE", dir: false, frag: "L3" });
  assert.deepEqual(repoPathOf("doc/README.md", "../"), { path: "", dir: true, frag: "" });
  assert.equal(repoPathOf("README.md", "../x"), null);
  assert.equal(repoPathOf("README.md", "https://golang.org/a.jpg"), null);
  assert.equal(repoPathOf("README.md", "//host/a.png"), null);
});

test("overview tabs: each tab is its own ?tab= address, Overview is none, an unknown one reads as Overview", () => {
  const at = "#/code/github.com%2Fgolang%2Fgo";
  assert.deepEqual(OVERVIEW_TABS.map((t) => overviewTabHref(at, t)), [at, `${at}?tab=activity`, `${at}?tab=hotspots`, `${at}?tab=people`, `${at}?tab=security`]);
  for (const t of OVERVIEW_TABS) assert.equal(overviewTabAt(overviewTabHref(at, t)), t);
  assert.equal(overviewTabAt(`${at}?tab=nonesuch`), "Overview");
  assert.equal(overviewTabAt(`${at}?tab=`), "Overview");
  assert.equal(overviewTabAt(at), "Overview");
  // the other query values stay, in their order, and a tab replaces the one before
  assert.equal(overviewTabHref(`${at}?month=2026-11&tab=people`, "Hot spots"), `${at}?month=2026-11&tab=hotspots`);
  assert.equal(overviewTabHref(`${at}?month=2026-11&tab=people`, "Overview"), `${at}?month=2026-11`);
  // the route itself ignores the query, so the tab survives parse and format
  assert.deepEqual(parseCode("github.com%2Fgolang%2Fgo", "tab=hotspots"), { view: "overview", repo: "github.com/golang/go", ref: "", path: "" });
});

test("security tabs: the same ?tab= scheme, a tab change drops the open advisory and keeps the lens address", () => {
  const at = "#/code/github.com%2Fgolang%2Fgo/security/HEAD";
  for (const k of ["findings", "dependencies", "advisories", "maintenance", "sources"]) {
    const h = withQuery(`${at}?tab=overview&id=GHSA-1`, { tab: k, id: null });
    assert.equal(h, `${at}?tab=${k}`);
    assert.equal(new URLSearchParams(h.split("?")[1]).get("tab"), k);
  }
  assert.equal(withQuery(`${at}?tab=findings&fsev=high`, { tab: null, id: null }), `${at}?fsev=high`);
  assert.deepEqual(parseCode("github.com%2Fgolang%2Fgo/security/HEAD", "tab=sources"), { view: "security", repo: "github.com/golang/go", ref: "HEAD", path: "" });
});

test("splitCommitIds: a full commit id in an error shows as 12 characters, with the whole id kept", () => {
  const id = "54a60f0fa1774d24244e19096c3f41b1d258f452";
  assert.deepEqual(splitCommitIds(`path "src/main.go" is not in the tree of ${id}`), [
    { text: 'path "src/main.go" is not in the tree of ' },
    { text: "54a60f0fa177", id },
  ]);
  assert.deepEqual(splitCommitIds("no ids here"), [{ text: "no ids here" }]);
  assert.deepEqual(splitCommitIds(`${id}.`), [{ text: "54a60f0fa177", id }, { text: "." }]);
  // A 41-character run of hex is not an object id and is left alone.
  assert.deepEqual(splitCommitIds(`${id}0`), [{ text: `${id}0` }]);
  assert.deepEqual(splitCommitIds(""), []);
});
