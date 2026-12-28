// The Security posture lens's data (security-data.ts): manifests by ecosystem, people merged by name, the
// folders' upkeep in one line; and the one idle-months rule (workbench-data.ts upkeepState).
import assert from "node:assert/strict";
import { test } from "node:test";
import { FeedState, Severity } from "../src/gen/ahto/security/v1/security_pb.ts";
import {
  sumGraded,
  flawedDependencies,
  sevLabel,
  unreadNote,
  advisoryDots,
  asideLabel,
  countedDependencies,
  worstDependencies,
  countedRows,
  developmentNote,
  developmentOnly,
  asideNote,
  vexNotes,
  asideFilterApplied,
  asideReasonWords,
  asideNoteText,
  asideHref,
  codeFindingAction,
  asideReasonText,
  gradedCount,
  kindCounts,
  rangeWords,
  recordsNote,
  ageBands,
  busFactor,
  valueCounts,
  folderCounts,
  folderOf,
  changeMap,
  ecosystems,
  epssBands,
  feedFailed,
  feedNotice,
  feedsState,
  underFeeds,
  foldersLine,
  gradeLetter,
  monthFacets,
  epssBucketRows,
  heatLevel,
  int,
  osvEcosystems,
  parseCvss,
  rangeSpans,
  safeUrl,
  people,
  severityCounts,
  severityKey,
  badgeCause,
} from "../src/security-data.ts";
import { upkeepState } from "../src/workbench-data.ts";

test("ecosystems: manifests by ecosystem, the project's own first, fixtures and vendored copies counted aside", () => {
  const got = ecosystems([
    { path: "src/cmd/go/testdata/mod/go.mod", lines: 3, role: "test" },
    { path: "README.md", lines: 10 },
    { path: "tools/go.mod", lines: 8 },
    { path: "go.mod", lines: 20 },
    { path: "go.sum", lines: 90 },
    { path: "web/package.json", lines: 30 },
    { path: "web/node_modules/x/package.json", lines: 5, role: "vendor" },
    { path: "web/node_modules/y/package.json", lines: 5, role: "vendor" },
  ]);
  assert.deepEqual(got.map((e) => [e.name, e.files.length, e.aside]), [["Go modules", 4, 1], ["npm", 3, 2]]);
  assert.deepEqual(got[0].files.map((f) => f.path), ["go.mod", "go.sum", "tools/go.mod", "src/cmd/go/testdata/mod/go.mod"]);
  assert.deepEqual(ecosystems([{ path: "main.c", lines: 1 }]), []);
});

test("people: one row per name (emails are never shown), commits summed, the latest change kept", () => {
  const got = people([
    { name: "Eli B", commits: 3, last: 100 },
    { name: "Rob", commits: 5, last: 50 },
    { name: "eli b ", commits: 1, last: 300 },
    { name: "  ", commits: 9, last: 1 },
    { name: "Ann", commits: 4 },
  ]);
  assert.deepEqual(got, [
    { name: "Rob", commits: 5, last: 50 },
    { name: "Eli B", commits: 4, last: 300 },
    { name: "Ann", commits: 4, last: undefined },
  ]);
});

test("foldersLine: agreement in one sentence, else the count of each, the worst first", () => {
  assert.equal(foldersLine([]), "");
  assert.equal(foldersLine(["unmaintained", "unmaintained", "unmaintained"]), "All 3 folders are not maintained");
  assert.equal(foldersLine(["active"]), "The one folder is maintained");
  assert.equal(foldersLine(["unknown", "unknown"]), "All 2 folders have no history yet");
  assert.equal(foldersLine(["active", "unmaintained", "slowing", "active", "unknown"]), "1 not maintained · 1 slowing down · 2 maintained · 1 no history yet");
});

test("busFactor: the fewest people making at least half of the commits, and the top person's share", () => {
  assert.deepEqual(busFactor([]), { n: 0, total: 0, top: 0 });
  assert.deepEqual(busFactor([{ name: "A", commits: 6 }, { name: "B", commits: 4 }]), { n: 1, total: 10, top: 0.6 });
  assert.deepEqual(busFactor([{ name: "A", commits: 5 }, { name: "B", commits: 5 }]), { n: 1, total: 10, top: 0.5 });
  assert.deepEqual(
    busFactor([{ name: "A", commits: 3 }, { name: "B", commits: 3 }, { name: "C", commits: 2 }, { name: "D", commits: 2 }]),
    { n: 2, total: 10, top: 0.3 },
  );
});

test("changeMap: each folder's commits per month over the span ending this month, older months left out", () => {
  const m = (y: number, mo: number) => Date.UTC(y, mo, 1);
  const now = Date.UTC(2026, 10, 25, 12);
  const got = changeMap(
    [
      [{ start: m(2026, 10), commits: 3, authors: 1 }, { start: m(2026, 8), commits: 1, authors: 1 }, { start: m(2025, 0), commits: 9, authors: 2 }],
      [],
      [{ start: m(2026, 9), commits: 0, authors: 0 }, { start: m(2026, 9), commits: 2, authors: 1 }],
    ],
    now,
    3,
  );
  assert.deepEqual(got.starts, [m(2026, 8), m(2026, 9), m(2026, 10)]);
  assert.deepEqual(got.rows, [[1, 0, 3], [0, 0, 0], [0, 2, 0]]);
  assert.equal(got.max, 3);
  assert.deepEqual([0, 1, 2, 9, 16].map((n) => heatLevel(n, 16)), [0, 1, 2, 3, 4]);
  assert.equal(heatLevel(5, 0), 0);
});

test("upkeepState:under 6 months maintained, 6 to 18 slowing, 18 and more not maintained", () => {
  assert.deepEqual([0, 5, 6, 17, 18, 24].map(upkeepState), ["active", "active", "slowing", "slowing", "unmaintained", "unmaintained"]);
});

test("osvEcosystems: the OSV names of the project's own manifest ecosystems, fixtures-only ones left out", () => {
  const got = osvEcosystems(
    ecosystems([
      { path: "go.mod", lines: 20 },
      { path: "web/node_modules/x/package.json", lines: 5, role: "vendor" },
      { path: "Cargo.toml", lines: 9 },
      { path: "Package.swift", lines: 9 },
    ]),
  );
  assert.deepEqual(got, ["crates.io", "Go", "SwiftURL"]); // ecosystems() order: most own files, then by name
});

test("severity: every generated Severity value maps to its key", () => {
  const want: Record<keyof typeof Severity, string> = {
    UNSPECIFIED: "unknown", UNKNOWN: "unknown", NONE: "none", LOW: "low", MEDIUM: "medium", HIGH: "high", CRITICAL: "critical",
  };
  assert.deepEqual(Object.keys(Severity).sort(), Object.keys(want).sort()); // a new enum value must be added here and in security-data.ts
  for (const [name, n] of Object.entries(Severity)) assert.equal(severityKey(n), want[name as keyof typeof Severity], name);
});

test("severity: the enum as a key, the facet as counts with every key, int64 strings as numbers", () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 9].map(severityKey), ["unknown", "unknown", "none", "low", "medium", "high", "critical", "unknown"]);
  assert.deepEqual(severityCounts([{ value: "critical", count: "555" }, { value: "HIGH", count: 18n }, { value: "bogus", count: 3 }]), {
    critical: 555, high: 18, medium: 0, low: 0, none: 0, unknown: 0,
  });
  assert.deepEqual([int("310209"), int(15n), int(undefined), int("")], [310209, 15, 0, 0]);
});

test("parseCvss: v3.1 and v4.0 base metrics in words, the worst values flagged, junk refused", () => {
  const v3 = parseCvss("CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:U/C:H/I:L/A:N");
  assert.equal(v3?.version, "3.1");
  assert.deepEqual(v3?.metrics.map((m) => [m.key, m.text, m.worst]), [
    ["AV", "Network", true], ["AC", "Low", true], ["PR", "None", true], ["UI", "Required", false],
    ["S", "Unchanged", false], ["C", "High", true], ["I", "Low", false], ["A", "None", false],
  ]);
  const v4 = parseCvss("CVSS:4.0/AV:L/AC:L/AT:N/PR:L/UI:P/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N/E:A");
  assert.equal(v4?.metrics.length, 11);
  assert.deepEqual(v4?.metrics.find((m) => m.key === "UI"), { key: "UI", name: "User interaction", value: "P", text: "Passive", worst: false });
  assert.equal(parseCvss(""), null);
  assert.equal(parseCvss("AV:N/AC:L"), null);
  assert.equal(parseCvss("CVSS:3.1/XX:Q"), null);
});

test("epssBands: each EPSS band is its floor's counts less the floor above's, never below 0", () => {
  const z = { critical: 0, high: 0, medium: 0, low: 0, none: 0, unknown: 0 };
  const got = epssBands([
    { ...z, critical: 4, high: 4, unknown: 7 },
    { ...z, critical: 20, high: 3, unknown: 30 },
    { ...z, critical: 33, high: 39, unknown: 78 },
  ]);
  assert.deepEqual(got.map((r) => [r.critical, r.high, r.unknown]), [[4, 4, 7], [16, 0, 23], [13, 36, 48]]);
});

test("gradeLetter and monthFacets: the grade number as its letter, month facets as month starts", () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 9].map(gradeLetter), ["", "A", "B", "C", "D", "E", "F", ""]);
  assert.deepEqual(monthFacets([{ value: "2023-12", count: "38" }, { value: "junk", count: 1 }, { value: "2024-01", count: 2n }]), [
    { start: Date.UTC(2023, 11, 1), count: 38 },
    { start: Date.UTC(2024, 0, 1), count: 2 },
  ]);
});

test("epssBucketRows: likeliest first, every band present, unknown keys dropped", () => {
  const rows = epssBucketRows([{ value: "0-0.01", count: "7447" }, { value: "0.5-1", count: 77n }, { value: "junk", count: 3 }]);
  assert.deepEqual(rows.map((r) => [r.key, r.n]), [["0.5-1", 77], ["0.1-0.5", 0], ["0.01-0.1", 0], ["0-0.01", 7447]]);
});

test("rangeSpans: introduced to fixed, last affected or open; an end with no start starts at 0", () => {
  const ev = (kind: string, value: string) => ({ kind, value });
  assert.deepEqual(rangeSpans([ev("introduced", "0"), ev("fixed", "1.2.3"), ev("introduced", "2.0.0"), ev("last_affected", "2.1.0"), ev("introduced", "3.0.0")]), [
    { from: "0", to: "1.2.3", end: "fixed" },
    { from: "2.0.0", to: "2.1.0", end: "last_affected" },
    { from: "3.0.0", to: "", end: "open" },
  ]);
  assert.deepEqual(rangeSpans([ev("FIXED", "abc")]), [{ from: "0", to: "abc", end: "fixed" }]);
  assert.deepEqual(rangeSpans([]), []);
  assert.deepEqual([safeUrl(" https://osv.dev/x "), safeUrl("javascript:alert(1)"), safeUrl("http://a b")], ["https://osv.dev/x", null, null]);
});

test("ageBands and valueCounts: open flaws by age band at now, unknown dates aside; weaknesses counted once per advisory", () => {
  const now = Date.UTC(2026, 10, 25);
  const d = (days: number) => now - days * 86_400_000;
  const got = ageBands([d(1), d(29), d(30), d(200), d(400), d(800), d(3000), undefined, Number.NaN, now + 5_000], now);
  assert.deepEqual(got.bands.map((b) => b.count), [3, 1, 1, 1, 2]);
  assert.equal(got.unknown, 2);
  assert.deepEqual(valueCounts([["CWE-79", "CWE-79", "CWE-20"], ["CWE-20"], [], ["CWE-400", ""]]), [
    { value: "CWE-20", count: 2 },
    { value: "CWE-400", count: 1 },
    { value: "CWE-79", count: 1 },
  ]);
  assert.deepEqual(
    ["src/crypto/x509/key.pem", "src/a.go", "go.mod", "/x/y/z/w.go", ""].map((p) => folderOf(p)),
    ["src/crypto", "src", "/", "x/y", "/"],
  );
  // All in src/crypto: one level deeper tells them apart; a lone deep file stops where the path ends.
  assert.deepEqual(folderCounts(["src/crypto/ecdh/a_test.go", "src/crypto/ecdh/b.go", "src/crypto/x509/k.pem"]), [
    { value: "src/crypto/ecdh", count: 2 },
    { value: "src/crypto/x509", count: 1 },
  ]);
  assert.deepEqual(folderCounts(["a/b/c.go", "a/b/d.go"]), [{ value: "a/b", count: 2 }]);
  assert.deepEqual(folderCounts(["src/a.go", "misc/b.go"]), [
    { value: "misc", count: 1 },
    { value: "src", count: 1 },
  ]);
});

test("advisoryDots: each advisory once, those without a score or an EPSS counted aside", () => {
  const a = (id: string, score?: number, epss?: number, epssPercentile?: number) => ({ id, score, epss, epssPercentile, severity: 6, summary: "", kev: id === "B" });
  const got = advisoryDots([a("A", 9.1, 0.07, 0.93), a("A", 9.1, 0.07, 0.93), a("B", 7, 0.5, 0.99), a("C", undefined, 0.1, 0.9), a("C"), a("D", 5, 0.01), undefined]);
  assert.deepEqual(got.dots.map((d) => [d.id, d.x, d.p, d.y, d.sev, d.label, d.kev]), [["A", 0.93, 0.07, 9.1, "critical", "A", false], ["B", 0.99, 0.5, 7, "critical", "B", true]]);
  assert.equal(got.missing, 2, "C has no score, D no percentile");
});

test("kindCounts and gradedCount: every kind present, dangerous calls left out of the graded count", () => {
  const byKind = [{ value: "secret", count: "38" }, { value: "dangerous_call", count: 7706n }, { value: "vulnerable_dependency", count: 10 }, { value: "sensitive_file", count: 31 }];
  const k = kindCounts(byKind);
  assert.deepEqual([k.secret, k.dangerous_call, k.vulnerable_dependency, k.sensitive_file, k.vulnerable_commit], [38, 7706, 10, 31, 0]);
  assert.equal(gradedCount({ findings: 7785n, byKind }), 79);
  assert.equal(gradedCount({ findings: 3, byKind: [{ value: "dangerous_call", count: 9 }] }), 0);
});

test("feedNotice: never synced is grey, stale is amber, synced and unspecified say nothing", () => {
  const never = feedNotice(FeedState.NEVER_SYNCED);
  assert.equal(never?.level, "unchecked");
  assert.equal(never?.command, "ahto security sync");
  assert.match(never?.text ?? "", /first sync may be running/);
  const stale = feedNotice(FeedState.STALE, Date.UTC(2026, 10, 20));
  assert.equal(stale?.level, "watch");
  assert.equal(stale?.command, "ahto security sync");
  assert.match(stale?.text ?? "", /Nov 20, 2026/);
  assert.equal(feedNotice(FeedState.SYNCED), null);
  assert.equal(feedNotice(FeedState.UNSPECIFIED), null);
  assert.equal(feedNotice(undefined), null);
});

test("underFeeds: never green under never-synced or stale feeds", () => {
  assert.deepEqual([FeedState.NEVER_SYNCED, FeedState.STALE, FeedState.SYNCED, FeedState.UNSPECIFIED].map((f) => underFeeds("good", f)), ["unchecked", "watch", "good", "good"]);
  assert.equal(underFeeds("risk", FeedState.NEVER_SYNCED), "risk");
});

test("feedsState: one state for many postures, never synced first, none when no posture says", () => {
  const S = FeedState;
  assert.equal(feedsState([]), undefined);
  assert.equal(feedsState([{ feeds: S.UNSPECIFIED }]), undefined);
  assert.equal(feedsState([{ feeds: S.SYNCED }, { feeds: S.NEVER_SYNCED }, { feeds: S.STALE }])?.feeds, S.NEVER_SYNCED);
  assert.deepEqual(feedsState([{ feeds: S.SYNCED, synced: 5 }, { feeds: S.STALE, synced: 2 }, { feeds: S.STALE, synced: 3 }]), { feeds: S.STALE, synced: 3 });
  assert.deepEqual(feedsState([{ feeds: S.SYNCED, synced: 7 }, { feeds: S.UNSPECIFIED }]), { feeds: S.SYNCED, synced: 7 });
});

test("feedFailed: ok and unchanged (a 304) are healthy, failed or an error is not", () => {
  assert.deepEqual(
    [{ status: "ok" }, { status: "unchanged", error: "" }, { status: "failed" }, { status: "unchanged", error: "boom" }, { status: "ok", error: "late" }, { status: "" }].map(feedFailed),
    [false, false, true, true, true, false],
  );
});

// ── Finding.records: the matched advisory record and a disagreeing range (issue 1390) ──
const GHSA = { id: "GHSA-mqr9-hjr8-2m9w", range: "introduced 0, last_affected 0.20.0", matched: false };
const GO = { id: "GO-2024-3218", range: "introduced 0", matched: true };

test("recordsNote names only the matched record when it is the only one", () => {
  assert.equal(recordsNote([GO]), "Matched GO-2024-3218");
});

test("recordsNote shows both ranges when they differ", () => {
  assert.equal(recordsNote([GHSA, GO]), "Matched GO-2024-3218 (all versions). GHSA-mqr9-hjr8-2m9w says up to 0.20.0.");
});

test("recordsNote adds nothing when the ranges agree", () => {
  assert.equal(recordsNote([{ ...GHSA, range: GO.range }, GO]), "Matched GO-2024-3218");
});

test("recordsNote is null with no records or no matched one", () => {
  assert.equal(recordsNote([]), null);
  assert.equal(recordsNote([GHSA]), null);
});

test("rangeWords reads fixed, limit, a later start and listed versions", () => {
  assert.equal(rangeWords("introduced 0, fixed 1.2.3"), "before 1.2.3");
  assert.equal(rangeWords("introduced 2.0.0"), "2.0.0 and later");
  assert.equal(rangeWords("introduced 1.0.0, last_affected 1.5.0; versions 3.0.0, 3.1.0"), "1.0.0 to 1.5.0, only 3.0.0, 3.1.0");
});

test("asideLabel names each kind of set-aside code finding, and says nothing for none", () => {
  assert.equal(asideLabel("suppressed_in_code")?.label, "Set aside in code");
  assert.equal(asideLabel("reviewed")?.label, "Reviewed");
  assert.match(asideLabel("reviewed")?.hint ?? "", /ahto-scan/);
  assert.match(asideLabel("suppressed_in_code")?.hint ?? "", /linter comment/);
  assert.equal(asideLabel("tests")?.label, "Set aside · tests");
  assert.equal(asideLabel("something_new")?.label, "Set aside · something_new");
  assert.equal(asideLabel(""), null);
});

test("asideReasonText gives the author's reason for a set-aside finding, whole, and nothing when there is none", () => {
  assert.equal(asideReasonText("suppressed_in_code", "G204: the command is a constant"), "G204: the command is a constant");
  assert.equal(asideReasonText("reviewed", "  sanitised\n by allowlist "), "sanitised by allowlist");
  assert.equal(asideReasonText("reviewed", ""), "");
  assert.equal(asideReasonText("", "a reason on a finding that is not set aside"), "");
  const long = "the input is checked against a fixed list of names before it reaches the shell ".repeat(8).trim();
  assert.equal(asideReasonText("suppressed_in_code", long), long);
  assert.match(asideReasonText("suppressed_in_code", "<img src=x onerror=1>"), /^<img/);
});

test("badgeCause names the checks at risk or watch", () => {
  const c = (name: string, level: "risk" | "watch" | "good" | "unchecked", answer: string) => ({ key: name, name, level, answer, why: "" });
  const good = c("Licences", "good", "All permissive");
  assert.deepEqual(badgeCause([good]), { label: "", full: "" });
  const own = c("Ownership", "watch", "Bus factor 1 of 4");
  assert.deepEqual(badgeCause([good, own]), { label: "Ownership", full: "Ownership: Bus factor 1 of 4" });
  const mnt = c("Maintenance", "risk", "Unmaintained");
  assert.deepEqual(badgeCause([mnt, good, own]), { label: "2 checks", full: "Maintenance: Unmaintained · Ownership: Bus factor 1 of 4" });
});

test("codeFindingAction asks a counted finding to be fixed and a set-aside one (also in the default list) to have its reason checked", () => {
  assert.equal(codeFindingAction("dangerous_call", ""), "Review it");
  assert.equal(codeFindingAction("secret", ""), "Rotate, then remove");
  assert.equal(codeFindingAction("sensitive_file", ""), "Remove it");
  for (const a of ["suppressed_in_code", "reviewed"]) assert.equal(codeFindingAction("dangerous_call", a), "Not counted: check the reason holds");
  assert.equal(codeFindingAction("secret", "tests"), "Not counted");
});

test("asideHref: each count opens its own list: every kind, aside on, that reason, other filters and an open advisory cleared", () => {
  const at = "#/code/inorbithr/ahto?tab=overview&fq=x&fsev=high&id=GHSA-1&fasider=tests";
  for (const reason of ["tests", "examples", "tooling", "vendored", "suppressed_in_code", "reviewed"]) {
    const q = new URLSearchParams(asideHref(at, reason).split("?")[1]);
    assert.deepEqual(Object.fromEntries(q), { tab: "findings", fkind: "all", faside: "1", fasider: reason });
  }
});

test("asideNote: the total and each reason's count, the plural agreeing, in asideLabel's words", () => {
  const f = (value: string, count: number) => ({ value, count: BigInt(count) });
  const mix = asideNote(60, [f("suppressed_in_code", 46), f("tests", 9), f("reviewed", 5)])!;
  assert.equal(asideNoteText(mix), "60 findings are set aside, not counted: 46 in code with a reason, 9 in tests, 5 reviewed.");
  assert.deepEqual(mix.parts.map((p) => p.reason), ["suppressed_in_code", "tests", "reviewed"]);
  for (const p of mix.parts) assert.equal(p.words, asideLabel(p.reason)?.words); // one mapping
  assert.equal(asideNoteText(asideNote(1, [f("reviewed", 1)])!), "1 finding is set aside, not counted: 1 reviewed.");
  assert.equal(asideNoteText(asideNote(1234, [f("examples", 1000), f("tooling", 200), f("vendored", 34)])!), "1,234 findings are set aside, not counted: 1,000 in examples, 200 in generator folders, 34 in vendored code.");
});

test("asideNote: an older gateway (no breakdown) or nothing set aside gives no note, so the caller keeps its own", () => {
  assert.equal(asideNote(60, []), null);
  assert.equal(asideNote(0, [{ value: "tests", count: 0n }]), null);
});

test("asideLabel words: one per reason", () => {
  assert.equal(asideLabel("tests")?.words, "in tests");
  assert.equal(asideLabel("odd")?.words, "as odd");
  assert.equal(asideLabel(""), null);
});

test("asideFilterApplied: names a reason only when the gateway filtered by it", () => {
  const by = [{ value: "tests", count: 2n }, { value: "reviewed", count: 1n }];
  const t = { aside: "tests" };
  assert.equal(asideFilterApplied("tests", [t, t], 2, by), true);
  assert.equal(asideFilterApplied("tests", [t, { aside: "reviewed" }], 3, by), false, "a row of another reason");
  assert.equal(asideFilterApplied("tests", [t], 3, by), false, "total differs from the posture count, rows match");
  assert.equal(asideFilterApplied("tests", [], 0, by), false, "zero rows, but the posture counts 2");
  assert.equal(asideFilterApplied("nothing", [], 0, by), true, "zero rows, total 0, no count for it");
  assert.equal(asideFilterApplied("tests", [t], 5, undefined), true, "no posture: the row check only");
  assert.equal(asideFilterApplied("tests", [], 0, []), true);
});

test("asideReasonWords: an unknown value in the address is never printed", () => {
  assert.equal(asideReasonWords("tests", undefined), "in tests");
  assert.equal(asideReasonWords("<b>x</b>", [{ value: "tests" }]), "for a reason this page does not know");
  assert.equal(asideReasonWords("secret-token", undefined).includes("secret-token"), false);
  assert.equal(asideReasonWords("newthing", [{ value: "newthing" }]), "as newthing");
});

test("sumGraded: the headline, fixable and the severity bar are the same graded findings (Home's severity card)", () => {
  // Per-repository ListFindings over the graded kinds, as the demo served them: the facets add up to the total.
  const rs = [
    { total: 19n, kev: 0n, fixable: 19n, severities: [{ value: "high", count: 2n }, { value: "medium", count: 3n }, { value: "unknown", count: 14n }] },
    { total: 130n, kev: 0n, fixable: 128n, severities: [{ value: "critical", count: 5n }, { value: "high", count: 57n }, { value: "medium", count: 56n }, { value: "low", count: 12n }] },
    { total: 0n, kev: 0n, fixable: 0n, severities: [] },
  ];
  const s = sumGraded(rs);
  assert.equal(s.findings, 149);
  assert.equal(s.fixable, 147);
  assert.equal(Object.values(s.counts).reduce((a, b) => a + b, 0), s.findings);
  assert.deepEqual([s.counts.critical, s.counts.high, s.counts.medium, s.counts.low, s.counts.unknown], [5, 59, 59, 12, 14]);
  assert.deepEqual(sumGraded([]).findings, 0);
});

test("unreadNote: a repository whose graded read failed is counted and named, never dropped silently", () => {
  assert.equal(unreadNote(3, 3, 0, ""), "");
  assert.equal(
    unreadNote(2, 3, 1, "ahto could not read this right now."),
    "2 of 3 repositories read. ahto could not read the findings of 1 repository right now. Their findings are not in these counts.",
  );
  assert.match(unreadNote(1, 4, 3, "rate limited."), /1 of 4 repositories read\. ahto could not read the findings of 3 repositories: rate limited\./);
  // The sums cover only the read ones.
  const read = { total: 5n, kev: 0n, fixable: 4n, severities: [{ value: "high", count: 5n }] };
  assert.equal(sumGraded([read]).findings, 5);
});

test("sevLabel: the word gives way on a phone only to a score", () => {
  // A score with `short`: the word is not shown on a phone (still in the text for a screen reader).
  assert.deepEqual(sevLabel("high", 7.5, true), { text: "High", phoneHidden: true });
  // No score with `short`: the word stays visible.
  assert.deepEqual(sevLabel("critical", undefined, true), { text: "Critical", phoneHidden: false });
  // No score and no severity: "Not rated", visible.
  assert.deepEqual(sevLabel("unknown", undefined, true), { text: "Not rated", phoneHidden: false });
  // Without `short`: unchanged, scored or not.
  assert.deepEqual(sevLabel("high", 7.5), { text: "High", phoneHidden: false });
  assert.deepEqual(sevLabel("low", undefined), { text: "Low", phoneHidden: false });
});

test("the package boxes leave out a dependency whose findings are all set aside", () => {
  const deps = [{ name: "a", aside: "" }, { name: "b", aside: "unsound" }, { name: "c", aside: "accepted_by_project" }];
  assert.deepEqual(countedDependencies(deps).map((d) => d.name), ["a"]);
  assert.deepEqual(countedDependencies(deps.slice(1)), [], "all set aside");
  assert.equal(countedDependencies(deps.slice(0, 1)).length, 1, "none set aside");
});

test("flawedDependencies counts the dependencies the page counts, not those with only set-aside findings (#1288)", () => {
  // golang/go: 42 packages, 5 match vulnerable_only, all 5 have only set-aside findings; the grade says no known
  // vulnerable version, so the tile must say 0 (it said 5).
  const fixture = { total: 5n, aside: 5n };
  assert.equal(flawedDependencies(fixture), 0);
  assert.equal(flawedDependencies({ total: 5n, aside: 2n }), 3);
  assert.equal(flawedDependencies({ total: 5n }), 5, "an older gateway sends no aside");
  assert.equal(flawedDependencies({ total: "7", aside: "9" }), 0, "never negative");
  assert.equal(flawedDependencies(undefined), null, "null while it is read");
  assert.equal(flawedDependencies({ total: 0n, aside: 0n }), 0);
});

test("vexNotes: the refused VEX file first, then every warning; nothing without any", () => {
  assert.deepEqual(vexNotes(undefined), []);
  assert.deepEqual(vexNotes({ source: "", error: "", warnings: [] }), []);
  assert.deepEqual(vexNotes({ source: ".ahto/security.vex.yaml", error: "line 3: no status", warnings: ["deny.toml: not read: line 2"] }), [
    ".ahto/security.vex.yaml refused: line 3: no status",
    "Warning: deny.toml: not read: line 2",
  ]);
});

test("an accepted finding shown in the default list is left out of what the page counts", () => {
  const rows = [{ aside: "" }, { aside: "accepted_by_project" }, { aside: "reviewed" }];
  assert.deepEqual(countedRows(rows), [{ aside: "" }, { aside: "reviewed" }]);
  assert.equal(countedRows(rows, true).length, 3);
});

// RFC 0009: findings in packages the project marks as development only are counted apart, and named beside.
test("development-only findings are named beside the counts, never inside them", () => {
  assert.equal(developmentNote(12, { critical: 3, high: 9 }), "12 more in development tools (3 critical, 9 high)");
  assert.equal(developmentNote(0, {}), "");
  const dev = { name: "d", aside: "", findings: 2n, developmentFindings: 2n };
  const both = { name: "m", aside: "", findings: 2n, developmentFindings: 1n };
  const aside = { name: "a", aside: "unsound", findings: 1n, developmentFindings: 1n };
  assert.deepEqual([dev, both, aside].map(developmentOnly), [true, false, false]);
  assert.deepEqual(countedDependencies([dev, both, aside]).map((d) => d.name), ["m"]);
  assert.equal(flawedDependencies({ total: 3n, aside: 1n, development: 1n }), 1);
  const s = sumGraded([
    { total: 1n, kev: 0n, fixable: 1n, severities: [{ value: "high", count: 1n }], development: 2n, developmentBySeverity: [{ value: "critical", count: 2n }] },
    { total: 0n, kev: 0n, fixable: 0n, severities: [] },
  ]);
  assert.deepEqual([s.findings, s.counts.high, s.counts.critical, s.development, s.devCounts.critical], [1, 1, 0, 2, 2]);
});

test("the bars go by the findings that count, not by those in development tools", () => {
  const dep = (name: string, findings: number, developmentFindings = 0) => ({ name, aside: "", maxSeverity: 3, findings, developmentFindings });
  const deps = [dep("tools", 10, 9), ...["a", "b", "c", "d", "e", "f", "g"].map((n) => dep(n, 7)), dep("five", 5)];
  assert.deepEqual(worstDependencies(deps, 8).map((d) => d.name), ["a", "b", "c", "d", "e", "f", "g", "five"]);
});

test("the default list's counted rows leave out development-only ones", () => {
  const rows = [{ aside: "", development: false }, { aside: "", development: true }];
  assert.deepEqual(countedRows(rows), rows.slice(0, 1));
});
