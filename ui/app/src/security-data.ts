// The Security posture lens's data (views/security.tsx; atlas/prd/0002-ahto-ui-code-browser.md, chunk 49):
// which files name dependencies and for which ecosystem, the people still changing a path (names only, never
// emails), and the folders' upkeep said in one line. Pure, so node --test proves it.
import { FeedState, Severity } from "./gen/ahto/security/v1/security_pb.ts";
import { dayText } from "./format.ts";
import { add, stepsBetween, UPKEEP_TEXT, type Bucket, type UpkeepState } from "./workbench-data.ts";

/** Files that name a project's dependencies, by file name, with the package ecosystem they belong to. Seen in
 *  the tree only; the versions come from ahto's dependency reader (SecurityService.ListDependencies). */
export const MANIFEST_ECOSYSTEM: Record<string, string> = {
  "go.mod": "Go modules",
  "go.sum": "Go modules",
  "package.json": "npm",
  "package-lock.json": "npm",
  "yarn.lock": "npm",
  "pnpm-lock.yaml": "npm",
  "Cargo.toml": "crates.io",
  "Cargo.lock": "crates.io",
  "requirements.txt": "PyPI",
  "pyproject.toml": "PyPI",
  "poetry.lock": "PyPI",
  Pipfile: "PyPI",
  "Pipfile.lock": "PyPI",
  Gemfile: "RubyGems",
  "Gemfile.lock": "RubyGems",
  "pom.xml": "Maven",
  "build.gradle": "Maven",
  "build.gradle.kts": "Maven",
  "composer.json": "Packagist",
  "composer.lock": "Packagist",
  "pubspec.yaml": "pub",
  "Package.swift": "SwiftPM",
  "mix.exs": "Hex",
};

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);
/** Fixtures and vendored copies: manifests there are not what the project itself depends on. The server's file
 *  role says so (filerole: "test" and "vendor"), the one rule the findings' aside tag also starts from. */
const aside = (f: Manifest) => f.role === "test" || f.role === "vendor";

export type Manifest = { path: string; lines: number; role?: string };
export type Ecosystem = { name: string; files: Manifest[]; aside: number };

/** The manifests among `files`, by ecosystem: the most files first, and in each the shallowest paths first
 *  (the root's go.mod before a tool's). Fixtures and vendored copies come last and are counted in `aside`. */
export function ecosystems(files: readonly Manifest[]): Ecosystem[] {
  const by = new Map<string, Manifest[]>();
  for (const f of files) {
    const name = MANIFEST_ECOSYSTEM[baseName(f.path)];
    if (!name) continue;
    const list = by.get(name) ?? [];
    list.push(f);
    by.set(name, list);
  }
  const depth = (p: string) => p.split("/").length;
  return [...by].map(([name, list]) => {
    const sorted = [...list].sort(
      (a, b) => Number(aside(a)) - Number(aside(b)) || depth(a.path) - depth(b.path) || a.path.localeCompare(b.path),
    );
    return { name, files: sorted, aside: sorted.filter(aside).length };
  }).sort((a, b) => b.files.length - b.aside - (a.files.length - a.aside) || a.name.localeCompare(b.name));
}

export type Person = { name: string; commits: number; last?: number };

/** The people who changed a path, merged by name: GetUpkeep counts one person once per email, and the page
 *  never shows emails, so two rows with the same name would read as a mistake. The most commits first, then
 *  the latest change. Blank names are left out. */
export function people(owners: readonly Person[]): Person[] {
  const by = new Map<string, Person>();
  for (const o of owners) {
    const name = o.name.trim();
    if (!name) continue;
    const key = name.toLowerCase();
    const was = by.get(key);
    if (!was) {
      by.set(key, { name, commits: o.commits, last: o.last });
      continue;
    }
    was.commits += o.commits;
    if (o.last !== undefined && (was.last === undefined || o.last > was.last)) was.last = o.last;
  }
  return [...by.values()].sort((a, b) => b.commits - a.commits || (b.last ?? 0) - (a.last ?? 0) || a.name.localeCompare(b.name));
}

/** How concentrated the changes are: the fewest people who made at least half of the commits (the bus
 *  factor; 0 with no commits), the commits in all, and the top person's share (0 to 1). `people` is already
 *  merged by name and sorted most commits first, as `people()` returns it. */
export function busFactor(list: readonly Person[]): { n: number; total: number; top: number } {
  const total = list.reduce((s, p) => s + p.commits, 0);
  if (!total) return { n: 0, total: 0, top: 0 };
  let n = 0;
  let sum = 0;
  while (sum * 2 < total) sum += list[n++].commits;
  return { n, total, top: list[0].commits / total };
}

/** The folders' change map: each folder's commits in each of the `span` months up to and including `now`'s
 *  month (oldest first), and the most commits in one cell. `folders` holds each folder's monthly buckets as
 *  StreamActivity gives them; months it has no bucket for count 0. */
export function changeMap(folders: readonly (readonly Bucket[])[], now: number, span = 24): { starts: number[]; rows: number[][]; max: number } {
  const first = add(now, "month", 1 - span);
  const starts = Array.from({ length: span }, (_, i) => add(first, "month", i));
  let max = 0;
  const rows = folders.map((buckets) => {
    const row = new Array<number>(span).fill(0);
    for (const b of buckets) {
      const i = stepsBetween(first, b.start, "month");
      if (i < 0 || i >= span || !(b.commits > 0)) continue;
      row[i] += b.commits;
      if (row[i] > max) max = row[i];
    }
    return row;
  });
  return { starts, rows, max };
}

/** A cell's shade, 0 (no commits) to 4, on a square-root scale so one busy month does not wash the rest out
 *  to the lowest step. */
export const heatLevel = (n: number, max: number): number => (n > 0 && max > 0 ? Math.max(1, Math.min(4, Math.ceil(4 * Math.sqrt(n / max)))) : 0);

const ORDER: UpkeepState[] =["unmaintained", "slowing", "active", "unknown"];

/** The folders' upkeep in one line: "All 11 folders are not maintained" when they agree, else the count of
 *  each, the worst first. Folders with no history are "no history yet". */
export function foldersLine(states: readonly UpkeepState[]): string {
  if (!states.length) return "";
  const n = new Map<UpkeepState, number>();
  for (const s of states) n.set(s, (n.get(s) ?? 0) + 1);
  if (n.size === 1) {
    const s = states[0];
    const what = s === "unknown" ? "have no history yet" : `are ${UPKEEP_TEXT[s].toLowerCase()}`;
    return states.length === 1 ? `The one folder ${what.replace(/^are/, "is").replace(/^have/, "has")}` : `All ${states.length} folders ${what}`;
  }
  return ORDER.filter((s) => n.has(s))
    .map((s) => `${n.get(s)} ${UPKEEP_TEXT[s].toLowerCase()}`)
    .join(" · ");
}

// ── Advisories (ahto's SecurityService, chunk 50) ─────────────────────────────────────────────────────────

/** The OSV ecosystem name for each manifest ecosystem above: what SearchAdvisories filters on. */
export const OSV_ECOSYSTEM: Record<string, string> = {
  "Go modules": "Go",
  npm: "npm",
  "crates.io": "crates.io",
  PyPI: "PyPI",
  RubyGems: "RubyGems",
  Maven: "Maven",
  Packagist: "Packagist",
  pub: "Pub",
  SwiftPM: "SwiftURL",
  Hex: "Hex",
};

/** The OSV ecosystems the project itself uses: manifest ecosystems with at least one file outside fixtures
 *  and vendored copies, the most files first, each once. */
export const osvEcosystems = (eco: readonly Ecosystem[]): string[] => [
  ...new Set(eco.filter((e) => e.files.length > e.aside).map((e) => OSV_ECOSYSTEM[e.name]).filter((n): n is string => !!n)),
];

export type SeverityKey = "critical" | "high" | "medium" | "low" | "none" | "unknown";
/** Worst first, as the facets come and as the charts stack them. */
export const SEVERITIES: readonly SeverityKey[] = ["critical", "high", "medium", "low", "none", "unknown"];
export const SEVERITY_TEXT: Record<SeverityKey, string> = {
  critical: "Critical",
  high: "High",
  medium: "Medium",
  low: "Low",
  none: "None",
  unknown: "Not rated",
};
/** Keyed by the generated enum, so a proto change shows up here instead of drifting. */
const SEVERITY_BY_NUMBER: Record<number, SeverityKey> = {
  [Severity.CRITICAL]: "critical",
  [Severity.HIGH]: "high",
  [Severity.MEDIUM]: "medium",
  [Severity.LOW]: "low",
  [Severity.NONE]: "none",
};
/** ahto.security.v1.Severity as a key; UNSPECIFIED and UNKNOWN (and any value this UI does not know) are "unknown". */
export const severityKey = (n: number): SeverityKey => SEVERITY_BY_NUMBER[n] ?? "unknown";

/** An int64 from the API (bigint after parsing, a string in JSON) as a number. */
export const int = (v: bigint | string | number | undefined | null): number => (v === undefined || v === null || v === "" ? 0 : Number(v));

/** The severity facet as counts by key, every key present (0 when the facet left it out). */
export function severityCounts(facets: readonly { value: string; count: bigint | string | number }[]): Record<SeverityKey, number> {
  const out = Object.fromEntries(SEVERITIES.map((k) => [k, 0])) as Record<SeverityKey, number>;
  for (const f of facets) {
    const k = f.value.toLowerCase() as SeverityKey;
    if (k in out) out[k] += int(f.count);
  }
  return out;
}

export type CvssMetric = { key: string; name: string; value: string; text: string; worst: boolean };
type MetricSpec = { name: string; values: Record<string, string>; worst: string };
const IMPACT = { H: "High", L: "Low", N: "None" };
const CVSS3: Record<string, MetricSpec> = {
  AV: { name: "Attack vector", values: { N: "Network", A: "Adjacent", L: "Local", P: "Physical" }, worst: "N" },
  AC: { name: "Attack complexity", values: { L: "Low", H: "High" }, worst: "L" },
  PR: { name: "Privileges required", values: { N: "None", L: "Low", H: "High" }, worst: "N" },
  UI: { name: "User interaction", values: { N: "None", R: "Required" }, worst: "N" },
  S: { name: "Scope", values: { U: "Unchanged", C: "Changed" }, worst: "C" },
  C: { name: "Confidentiality", values: IMPACT, worst: "H" },
  I: { name: "Integrity", values: IMPACT, worst: "H" },
  A: { name: "Availability", values: IMPACT, worst: "H" },
};
const CVSS4: Record<string, MetricSpec> = {
  AV: CVSS3.AV,
  AC: CVSS3.AC,
  AT: { name: "Attack requirements", values: { N: "None", P: "Present" }, worst: "N" },
  PR: CVSS3.PR,
  UI: { name: "User interaction", values: { N: "None", P: "Passive", A: "Active" }, worst: "N" },
  VC: { name: "Confidentiality", values: IMPACT, worst: "H" },
  VI: { name: "Integrity", values: IMPACT, worst: "H" },
  VA: { name: "Availability", values: IMPACT, worst: "H" },
  SC: { name: "Next systems: confidentiality", values: IMPACT, worst: "H" },
  SI: { name: "Next systems: integrity", values: IMPACT, worst: "H" },
  SA: { name: "Next systems: availability", values: IMPACT, worst: "H" },
};

/** A CVSS v3.x or v4.0 vector's base metrics in the order the vector gives them, each with its name, its
 *  value in words and whether it is the worst value (what makes the advisory easy to exploit or costly).
 *  Metrics outside the base set are left out; null when the text is not a CVSS vector. */
export function parseCvss(vector: string): { version: string; metrics: CvssMetric[] } | null {
  const m = /^CVSS:(3\.[01]|4\.0)\/(.+)$/.exec(vector.trim());
  if (!m) return null;
  const spec = m[1] === "4.0" ? CVSS4 : CVSS3;
  const metrics: CvssMetric[] = [];
  for (const part of m[2].split("/")) {
    const [key, value] = part.split(":");
    const s = spec[key];
    if (!s || !value || !(value in s.values)) continue;
    metrics.push({ key, name: s.name, value, text: s.values[value], worst: value === s.worst });
  }
  return metrics.length ? { version: m[1], metrics } : null;
}

// ── The safety level ────────────────────────────────────────────────────────────────────────────────────

export type Level = "risk" | "watch" | "good" | "unchecked";
/** Worst first. */
export const LEVELS: readonly Level[] = ["risk", "watch", "good", "unchecked"];
export const LEVEL_TEXT: Record<Level, string> = { risk: "Needs attention", watch: "Needs attention", good: "Looks safe", unchecked: "Not checked yet" };

/** A level over advisory feeds that never synced or are stale is never "good": nothing was matched (never
 *  synced: not checked) or new advisories may be missing (stale: needs attention). The one cap every verdict,
 *  tile and check uses; other levels and states pass through. */
export function underFeeds(level: Level, feeds: FeedState | undefined): Level {
  if (level !== "good") return level;
  return feeds === FeedState.NEVER_SYNCED ? "unchecked" : feeds === FeedState.STALE ? "watch" : level;
}

/** The feeds state of a set of postures (one per repository) as one: never synced beats stale beats synced,
 *  with the latest check the stale or synced ones name; undefined when no posture says (none read, or an older
 *  gateway that sends no state), so the row-based rule of `feedsCheck` applies. */
export function feedsState(list: readonly { feeds: FeedState; synced?: number }[]): { feeds: FeedState; synced?: number } | undefined {
  for (const state of [FeedState.NEVER_SYNCED, FeedState.STALE, FeedState.SYNCED]) {
    const of = list.filter((x) => x.feeds === state);
    if (!of.length) continue;
    const times = of.flatMap((x) => (x.synced === undefined ? [] : [x.synced]));
    return { feeds: state, synced: times.length ? Math.max(...times) : undefined };
  }
  return undefined;
}

/** One check behind the safety level: its answer in a few words and why. */
export type Check = { key: string; name: string; level: Level; answer: string; why: string };

/** The safety level: the worst level among the checks that ran ("unchecked" when none did), how many ran
 *  of how many there are, and how many checks are at each level. */
export function safety(checks: readonly Check[], feeds?: FeedState): { level: Level; ran: number; total: number; counts: Record<Level, number> } {
  const counts: Record<Level, number> = { risk: 0, watch: 0, good: 0, unchecked: 0 };
  for (const c of checks) counts[c.level]++;
  const level = underFeeds(LEVELS.find((l) => l !== "unchecked" && counts[l] > 0) ?? "unchecked", feeds);
  return { level, ran: checks.length - counts.unchecked, total: checks.length, counts };
}

/** What the badge names beside its word: the checks at risk or watch. `label` is the bare check name for one,
 *  "N checks" for several, empty for none (the view adds the " · " before it); `full` lists every one as "Name: answer" for the title and the aria-label. */
export function badgeCause(checks: readonly Check[]): { label: string; full: string } {
  const hot = checks.filter((c) => c.level === "risk" || c.level === "watch");
  const label = hot.length === 1 ? hot[0].name : hot.length > 1 ? `${hot.length} checks` : "";
  return { label, full: hot.map((c) => `${c.name}: ${c.answer}`).join(" · ") };
}

/** Maintenance from the path's upkeep (null while it is read). */
export function maintenanceCheck(state: UpkeepState | null, why: string): Check {
  const level: Level = state === "unmaintained" ? "risk" : state === "slowing" ? "watch" : state === "active" ? "good" : "unchecked";
  return { key: "maintenance", name: "Maintenance", level, answer: state ? UPKEEP_TEXT[state] : "Reading…", why };
}

/** Ownership from the bus factor of the people who changed the path in the last 12 months (GetUpkeep's commits are
 *  each one's in all, not those of the year): one person making half of their commits or more needs
 *  attention; nobody changing it is not judged here (maintenance says so). */
export function ownershipCheck(bus: { n: number; total: number; top: number }, active: number): Check {
  if (!bus.total) return { key: "ownership", name: "Ownership", level: "unchecked", answer: "No changes in 12 months", why: "nobody to judge: maintenance covers it" };
  const level: Level = bus.n === 1 ? "watch" : "good";
  const answer = bus.n === 1 ? (active === 1 ? "One person" : `Bus factor 1 of ${active}`) : `Bus factor ${bus.n} of ${active}`;
  const why =
    bus.n === 1
      ? `${Math.round(bus.top * 100)}% of the commits of the people still changing it come from one person`
      : `${bus.n} people make half of the commits of those still changing it`;
  return { key: "ownership", name: "Ownership", level, answer, why };
}

/** Whether a feed's last sync failed. GetSources says `ok`, `unchanged` (the feed answered 304 Not Modified:
 *  fetched fine, nothing new) or `failed`; an unchanged feed is healthy, and a row with an error is not. */
export const feedFailed = (s: { status: string; error?: string }): boolean =>
  !!s.error || (s.status !== "" && s.status !== "ok" && s.status !== "unchanged");

const DAY = 86_400_000;
/** Whether the advisory data can be trusted: every feed synced without an error and none older than 7 days
 *  (older than 30 days is at risk). `fetched` is each feed's last sync, ms. */
export function feedsCheck(
  feeds: readonly { name: string; status: string; error?: string; fetched?: number }[],
  now: number,
  state?: { feeds: FeedState; synced?: number },
): Check {
  const base = { key: "feeds", name: "Advisory data" };
  // The server's feeds state (lake.security.feed_max_age) is the rule when the gateway sends it; the rows
  // only add which feed failed. Without it (an older gateway) the row-based limits below apply.
  const n = state && feedNotice(state.feeds, state.synced);
  const failedNames = feeds.filter(feedFailed).map((f) => f.name);
  if (n) {
    const answer = state.feeds === FeedState.STALE ? "Stale" : "Never synced";
    return { ...base, level: n.level, answer, why: [n.title, `run ${n.command}`, failedNames.length ? `failed: ${failedNames.join(", ")}` : ""].filter(Boolean).join(" · ") };
  }
  if (state?.feeds === FeedState.SYNCED && feeds.length) {
    const days = Math.floor((now - Math.min(...feeds.map((f) => f.fetched ?? 0))) / DAY);
    const ago = days >= 1 ? `${days} days` : "less than a day";
    return failedNames.length
      ? { ...base, level: "watch", answer: `${failedNames.length} of ${feeds.length} feeds failed`, why: `failed: ${failedNames.join(", ")}` }
      : { ...base, level: "good", answer: days >= 1 ? `Oldest feed ${days} d old` : `${feeds.length} feeds fresh`, why: `${feeds.length} feeds synced, the oldest ${ago} ago` };
  }
  if (!feeds.length) return { ...base, level: "unchecked", answer: "No feeds synced", why: "ahto has not synced OSV, KEV or EPSS yet" };
  const failed = feeds.filter(feedFailed);
  const oldest = Math.min(...feeds.map((f) => f.fetched ?? 0));
  const age = now - oldest;
  const days = Math.floor(age / DAY);
  const level: Level = age > 30 * DAY ? "risk" : failed.length || age > 7 * DAY ? "watch" : "good";
  const answer = failed.length ? `${failed.length} of ${feeds.length} feeds failed` : days >= 1 ? `Oldest feed ${days} d old` : `${feeds.length} feeds fresh`;
  const why = failed.length
    ? `failed: ${failed.map((f) => f.name).join(", ")}`
    : `${feeds.length} feeds synced, the oldest ${days >= 1 ? `${days} days` : "less than a day"} ago`;
  return { ...base, level, answer, why };
}

/** A check ahto cannot answer yet: shown in the safety level as not checked, with what it waits for. */
export const pendingCheck = (key: string, name: string, why: string): Check => ({ key, name, level: "unchecked", answer: "Not checked yet", why });

/** What the security views say when the advisory feeds cannot back a grade: never synced is grey (unchecked),
 *  stale is amber (watch). SYNCED and UNSPECIFIED (an older gateway that does not say) show nothing. */
export type FeedNotice = { level: Level; title: string; text: string; command: string };

export function feedNotice(state: FeedState | undefined, synced?: number): FeedNotice | null {
  const command = "ahto security sync";
  switch (state) {
    case FeedState.NEVER_SYNCED:
      return {
        level: "unchecked",
        title: "Advisory feeds never synced",
        text: "ahto has no advisory data to match dependencies against, so a repository with no finding is not checked, not clean. A first sync may be running now (ahto serve starts one unless lake.security.first_sync is false, as on an air-gapped host, where none runs). To sync by hand, run",
        command,
      };
    case FeedState.STALE:
      return {
        level: "watch",
        title: "Advisory feeds are stale",
        text: `The last sync was ${synced ? `on ${dayText(synced)}` : "a while ago"}, so new advisories may be missing and a clean result is not proof. Findings shown are still real. To refresh, run`,
        command,
      };
    default:
      return null;
  }
}

/** GetPosture's grade (the proto enum's number) as its letter; "" when not graded. ahto grades F for any
 *  known-exploited finding, E for a critical, D high, C medium, B the rest, A none. */
export const gradeLetter = (n: number): string => ["", "A", "B", "C", "D", "E", "F"][n] ?? "";

/** The kinds of finding ahto reports, in the order the UI lists them. A dangerous call is listed but not
 *  graded: it is a call that is often a flaw, not a flaw found (src/query/analysis.go, Grade). */
export const FINDING_KINDS = [
  { key: "vulnerable_dependency", text: "Vulnerable dependencies", one: "vulnerable dependency", graded: true },
  { key: "vulnerable_commit", text: "Vulnerable commits", one: "vulnerable commit", graded: true },
  { key: "secret", text: "Secrets", one: "secret", graded: true },
  { key: "sensitive_file", text: "Sensitive files", one: "sensitive file", graded: true },
  { key: "dangerous_call", text: "Dangerous calls", one: "dangerous call", graded: false },
] as const;

/** The kinds the grade counts: every kind but the dangerous call. */
export const GRADED_KINDS: readonly string[] = FINDING_KINDS.filter((k) => k.graded).map((k) => k.key);

/** Kinds found in the code itself (a file and line), not in a dependency or a commit. */
export const CODE_KINDS: readonly string[] = ["secret", "dangerous_call", "sensitive_file"];

export const kindText = (key: string): string => FINDING_KINDS.find((k) => k.key === key)?.text ?? key;

/** A kind facet (GetPosture by_kind, ListFindings kinds) as a count per kind key; a missing kind is 0. */
export function kindCounts(facets: readonly { value: string; count: bigint | string | number }[]): Record<string, number> {
  const out: Record<string, number> = Object.fromEntries(FINDING_KINDS.map((k) => [k.key, 0]));
  for (const f of facets) out[f.value] = (out[f.value] ?? 0) + int(f.count);
  return out;
}

/** The findings the grade counts: all of them but the dangerous calls, as the server grades. */
export const gradedCount = (p: { findings: bigint | string | number; byKind: readonly { value: string; count: bigint | string | number }[] }): number =>
  Math.max(0, int(p.findings) - (kindCounts(p.byKind).dangerous_call ?? 0));

/** A posture's numbers for its findings check and Home's tiles (GetPosture), or null while it is read. */
export const postureNumbers = (
  p: { grade: number; gradeReason: string; findings: Count; byKind: readonly { value: string; count: Count }[]; kev: Count; fixable: Count; feeds?: FeedState } | null,
) => p && { grade: p.grade, gradeReason: p.gradeReason, findings: gradedCount(p), kev: int(p.kev), fixable: int(p.fixable), feeds: p.feeds };
type Count = bigint | string | number;

/** The repository's own flaws from its posture (null while it is read or when ahto has none): its grade's
 *  level, A and B good, C and D needing attention, E and F at risk. `findings` is the graded count. */
export function findingsCheck(p: { grade: number; gradeReason: string; findings: number; kev: number; fixable: number; feeds?: FeedState } | null): Check {
  const base = { key: "vulns", name: "Findings" };
  const g = p ? gradeLetter(p.grade) : "";
  if (!p || !g) return { ...base, level: "unchecked", answer: p ? (feedNotice(p.feeds) ? (p.feeds === FeedState.STALE ? "Feeds stale, not checked" : "Feeds never synced") : "Not checked yet") : "Reading…", why: p?.gradeReason || "ahto reads the manifests at this commit" };
  // A grade over stale or missing feeds is never shown as safe: findings are real, the absence of more is not known.
  const level: Level = underFeeds(g === "E" || g === "F" ? "risk" : g === "C" || g === "D" ? "watch" : "good", p.feeds);
  const answer = !p.findings ? "No known flaws" : p.kev ? `${p.findings.toLocaleString("en")} findings, ${p.kev} exploited` : `${p.findings.toLocaleString("en")} findings`;
  const why = [p.gradeReason, p.fixable ? `${p.fixable.toLocaleString("en")} have a known fix` : ""].filter(Boolean).join(" · ");
  return { ...base, level, answer, why };
}

const counted = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;

/** What ahto's code scan found at this commit: committed secrets put it at risk, sensitive files (keys,
 *  credential stores) or a scan that stopped at its bound need attention. Dangerous calls are counted for review
 *  but do not set the level, as they do not set the grade. Unchecked until the scan has read a file. */
export function codeCheck(
  p: {
    byKind: readonly { value: string; count: bigint | string | number }[];
    code?: { files: bigint | string | number; skipped: bigint | string | number; truncated: boolean };
  } | null,
): Check {
  const base = { key: "code", name: "Risky code" };
  if (!p) return { ...base, level: "unchecked", answer: "Reading…", why: "ahto scans the code at this commit" };
  const code = p.code;
  const files = int(code?.files);
  if (!code || !files) return { ...base, level: "unchecked", answer: "Not checked yet", why: "ahto's code scan has not read this commit" };
  const k = kindCounts(p.byKind);
  const secrets = k.secret ?? 0;
  const sensitive = k.sensitive_file ?? 0;
  const calls = k.dangerous_call ?? 0;
  const level: Level = secrets ? "risk" : sensitive || code.truncated ? "watch" : "good";
  const found = [secrets ? counted(secrets, "secret") : "", sensitive ? counted(sensitive, "sensitive file") : ""].filter(Boolean);
  const answer = found.length ? found.join(", ") : "No secrets found";
  const skipped = int(code.skipped);
  const why = [
    calls ? `${counted(calls, "dangerous call")} to review, not counted` : "",
    `${counted(files, "file")} scanned${skipped ? `, ${skipped.toLocaleString("en")} skipped` : ""}`,
    code.truncated ? "the scan stopped at its bound, so some files were not read" : "",
  ].filter(Boolean).join(" · ");
  return { ...base, level, answer, why };
}

/** A month facet (value "YYYY-MM") as the month's start, ms UTC, and its count; junk values left out. */
export function monthFacets(facets: readonly { value: string; count: bigint | string | number }[]): { start: number; count: number }[] {
  const out: { start: number; count: number }[] = [];
  for (const f of facets) {
    const m = /^(\d{4})-(\d{2})$/.exec(f.value);
    if (m) out.push({ start: Date.UTC(Number(m[1]), Number(m[2]) - 1, 1), count: int(f.count) });
  }
  return out;
}

/** The served `epss_buckets` facet (keys "0-0.01", "0.01-0.1", "0.1-0.5", "0.5-1") as rows, the likeliest
 *  first, every band present (0 when the answer left one out); unknown keys are dropped. */
export const EPSS_BUCKETS = [
  { key: "0.5-1", label: "50% or more" },
  { key: "0.1-0.5", label: "10 – 50%" },
  { key: "0.01-0.1", label: "1 – 10%" },
  { key: "0-0.01", label: "Under 1%" },
] as const;
export function epssBucketRows(facets: readonly { value: string; count: bigint | string | number }[]): { key: string; label: string; n: number }[] {
  const by = new Map(facets.map((f) => [f.value, int(f.count)]));
  return EPSS_BUCKETS.map((b) => ({ key: b.key, label: b.label, n: by.get(b.key) ?? 0 }));
}

// ── Exploit likelihood × severity ───────────────────────────────────────────────────────────────────────

/** The EPSS bands the risk matrix shows, the likeliest first: their floor as SearchAdvisories' `epss_min`. */
export const EPSS_FLOORS = [0.9, 0.5, 0.1] as const;
export const EPSS_BAND_TEXT = ["≥ 90%", "50 – 90%", "10 – 50%"] as const;

/** The matrix's rows from the severity facets of one search per floor (`cumulative[i]` answers
 *  `epss_min = EPSS_FLOORS[i]`, so each holds the ones above it): each band is its floor's counts less the
 *  floor above's, never below 0 (the feeds may move between the calls). */
export function epssBands(cumulative: readonly Record<SeverityKey, number>[]): Record<SeverityKey, number>[] {
  return cumulative.map((c, i) => {
    const above = cumulative[i - 1];
    return Object.fromEntries(SEVERITIES.map((k) => [k, Math.max(0, c[k] - (above?.[k] ?? 0))])) as Record<SeverityKey, number>;
  });
}

// ── An advisory's affected ranges ───────────────────────────────────────────────────────────────────────

/** One affected span of an OSV range: from `introduced` ("0" is from the start) to the version or commit
 *  that fixed it, or the last one known affected, or open when nothing ends it. */
export type Span = { from: string; to: string; end: "fixed" | "last_affected" | "limit" | "open" };

/** An OSV range's events (introduced, fixed, last_affected, limit, in order) as spans. An end with no
 *  introduced before it starts from the beginning. */
export function rangeSpans(events: readonly { kind: string; value: string }[]): Span[] {
  const out: Span[] = [];
  let from: string | null = null;
  for (const e of events) {
    const kind = e.kind.toLowerCase();
    if (kind === "introduced") {
      if (from !== null) out.push({ from, to: "", end: "open" });
      from = e.value;
    } else if (kind === "fixed" || kind === "last_affected" || kind === "limit") {
      out.push({ from: from ?? "0", to: e.value, end: kind });
      from = null;
    }
  }
  if (from !== null) out.push({ from, to: "", end: "open" });
  return out;
}

/** A record's range as the gateway writes it ("introduced 0, last_affected 0.20.0"; parts joined by "; ", explicit
 *  versions as "versions a, b") in words: "all versions", "up to 0.20.0", "before 1.2.3", "2.0.0 and later". */
export function rangeWords(range: string): string {
  const out: string[] = [];
  for (const part of range.split("; ")) {
    const t = part.trim();
    if (!t) continue;
    if (t.startsWith("versions ")) {
      out.push(`only ${t.slice(9)}`);
      continue;
    }
    const events = t.split(", ").map((e) => {
      const i = e.indexOf(" ");
      return { kind: i < 0 ? e : e.slice(0, i), value: i < 0 ? "" : e.slice(i + 1) };
    });
    for (const s of rangeSpans(events)) {
      const start = s.from === "0";
      if (s.end === "open") out.push(start ? "all versions" : `${s.from} and later`);
      else {
        const end = s.end === "last_affected" ? `up to ${s.to}` : `before ${s.to}`;
        out.push(start ? end : `${s.from} ${s.end === "last_affected" ? "to" : "until before"} ${s.to}`);
      }
    }
  }
  return out.join(", ") || range;
}

/** What a finding says about its advisory records (Finding.records): which one matched, and, when the records'
 *  ranges differ, each range, so a reader sees why the advisories disagree. Null when there is no matched record;
 *  just the matched id when there is one record or every range agrees. */
export function recordsNote(records: readonly { id: string; range: string; matched: boolean }[]): string | null {
  const hit = records.find((r) => r.matched);
  if (!hit) return null;
  const others = records.filter((r) => r !== hit);
  if (!others.some((r) => r.range !== hit.range)) return `Matched ${hit.id}`;
  return `Matched ${hit.id} (${rangeWords(hit.range)}). ${others.map((r) => `${r.id} says ${rangeWords(r.range)}.`).join(" ")}`;
}

/** How a set-aside finding reads, by the kind the gateway gives (Finding.aside): a reasoned linter comment in the
 *  code and an `ahto-scan: reviewed` note are the repository author's word, so each says so and is never hidden. Any
 *  other reason (tests, examples, vendored) keeps the existing "set aside · reason" form; empty is not set aside. */
export function asideLabel(aside: string): { label: string; hint: string } | null {
  if (!aside) return null;
  if (aside === "suppressed_in_code") return { label: "Set aside in code", hint: "A linter comment with a reason covers this line. Not counted as an issue." };
  if (aside === "reviewed") return { label: "Reviewed", hint: "An ahto-scan note says a person read this call and why it is safe. Not counted as an issue." };
  return { label: `Set aside · ${aside}`, hint: `Not counted as an issue: ${aside}` };
}

/** The author's reason for a set-aside finding (Finding.aside_reason), shown after the chip so a set-aside finding
 *  never reads as hiding. Whitespace is collapsed; the whole text is kept (the row wraps it, nothing is cut);
 *  empty when the finding is not set aside or gave no reason. Plain text: the caller renders it as a React child. */
export function asideReasonText(aside: string, reason: string): string {
  return aside ? (reason ?? "").replace(/\s+/g, " ").trim() : "";
}

/** What a code finding asks of the reader, by kind. A finding set aside (any `aside`) is not an issue to fix: it
 *  asks the reader to check that the author's reason holds, so a set-aside call listed by default (a high or
 *  critical one, ADR 0072) never reads as "Review it" like a counted one. */
export function codeFindingAction(kind: string, aside: string): string {
  if (aside) return aside === "suppressed_in_code" || aside === "reviewed" ? "Not counted: check the reason holds" : "Not counted";
  return kind === "dangerous_call" ? "Review it" : kind === "secret" ? "Rotate, then remove" : "Remove it";
}

/** A link only when it is http(s): an advisory's references come from the feeds, never trusted as code. */
export const safeUrl = (url: string): string | null => (/^https?:\/\/[^\s]+$/i.test(url.trim()) ? url.trim() : null);

// ── Open findings: how old, which weaknesses ────────────────────────────────────────────────────────────

/** The age bands of open flaws, by when their advisory was published (the newest band first). */
export const AGE_BANDS = [
  { key: "30d", label: "< 30 days", max: 30 },
  { key: "90d", label: "30 – 90 days", max: 90 },
  { key: "1y", label: "3 – 12 months", max: 365 },
  { key: "2y", label: "1 – 2 years", max: 730 },
  { key: "old", label: "> 2 years", max: Infinity },
] as const;

/** How many of the loaded findings fall in each age band at `now` (`published` in ms; an unknown date is
 *  counted aside as `unknown`). */
export function ageBands(published: readonly (number | undefined)[], now: number): { bands: { key: string; label: string; count: number }[]; unknown: number } {
  const bands = AGE_BANDS.map((b) => ({ key: b.key, label: b.label, count: 0 }));
  let unknown = 0;
  for (const p of published) {
    if (p === undefined || !Number.isFinite(p)) {
      unknown++;
      continue;
    }
    const days = Math.max(0, (now - p) / 86_400_000);
    bands[AGE_BANDS.findIndex((b) => days < b.max)].count++;
  }
  return { bands, unknown };
}

/** Each value and how many of the given lists name it (a weakness per advisory, a folder per finding), each
 *  list counted once per value; the most first, ties by value; empty values are left out. */
export function valueCounts(lists: readonly (readonly string[])[]): { value: string; count: number }[] {
  const n = new Map<string, number>();
  for (const list of lists) for (const c of new Set(list)) if (c) n.set(c, (n.get(c) ?? 0) + 1);
  return [...n].map(([value, count]) => ({ value, count })).sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
}

/** The folder a file is in, at most `depth` levels down from the root; a file at the root is "/". */
export function folderOf(path: string, depth = 2): string {
  const parts = path.split("/").filter(Boolean).slice(0, -1);
  return parts.length ? parts.slice(0, depth).join("/") : "/";
}

/** The paths' folders and how many of the paths are in each (a path per finding), two levels down, or deeper (up to five) while one
 *  folder holds them all, so the bars say something: thirty-eight secrets all in src/crypto are told apart
 *  by src/crypto/ecdh, src/crypto/x509 and so on. */
export function folderCounts(paths: readonly string[]): { value: string; count: number }[] {
  let got = valueCounts(paths.map((p) => [folderOf(p)]));
  for (let depth = 3; depth <= 5 && got.length === 1 && got[0].value !== "/"; depth++) {
    const deeper = valueCounts(paths.map((p) => [folderOf(p, depth)]));
    if (deeper.length === 1 && deeper[0].value === got[0].value) break;
    got = deeper;
  }
  return got;
}

/** The advisories as scatter points, the EPSS percentile across (its rank among all scored CVEs: the raw
 *  probability is under 1% for most, which would pile every dot on the left edge) and the CVSS base score up,
 *  each advisory once (several findings can carry the same one, in another package or path); `p` keeps the
 *  probability for the tooltip. `missing` counts the distinct ones without both numbers. */
export function advisoryDots(
  advisories: readonly ({ id: string; score?: number; epss?: number; epssPercentile?: number; severity: number; summary: string; kev: boolean } | undefined)[],
): { dots: { id: string; x: number; p: number; y: number; sev: SeverityKey; label: string; kev: boolean }[]; missing: number } {
  const seen = new Set<string>();
  const dots: { id: string; x: number; p: number; y: number; sev: SeverityKey; label: string; kev: boolean }[] = [];
  let missing = 0;
  for (const a of advisories) {
    if (!a || seen.has(a.id)) continue;
    seen.add(a.id);
    if (a.score === undefined || a.epss === undefined || a.epssPercentile === undefined) missing++;
    else dots.push({ id: a.id, x: a.epssPercentile, p: a.epss, y: a.score, sev: severityKey(a.severity), label: a.summary || a.id, kev: a.kev });
  }
  return { dots, missing };
}
