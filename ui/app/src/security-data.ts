// The Security posture lens's data (views/security.tsx; atlas/prd/0002-ahto-ui-code-browser.md, chunk 49):
// which files name dependencies and for which ecosystem, the people still changing a path (names only, never
// emails), and the folders' upkeep said in one line. Pure, so node --test proves it.
import { CheckLevel, FeedState, PostureStatus, Severity, type GetPostureResponse } from "./gen/ahto/security/v1/security_pb.ts";
import { LEVEL_TEXT, type Level } from "./security-level.ts";
import { withQuery } from "./code-route.ts";
import { couldNot } from "./api.ts";
import { dayText, num, plural } from "./format.ts";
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
/** A severity badge's word: always its text (a screen reader reads it), and `phoneHidden` when `short` lets it
 *  give way below 640 px. It gives way only to a score: with no score the word is the only sign of the severity
 *  besides the swatch colour, so it stays visible at every width ("Not rated" when there is no severity either). */
export const sevLabel = (sev: SeverityKey, score: number | undefined, short = false): { text: string; phoneHidden: boolean } => ({
  text: SEVERITY_TEXT[sev],
  phoneHidden: short && score !== undefined,
});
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

export { LEVELS, LEVEL_TEXT, type Level } from "./security-level.ts";

/** A level over advisory feeds that never synced or are stale is never "good": nothing was matched (never
 *  synced: not checked) or new advisories may be missing (stale: needs attention). The one cap every verdict,
 *  tile and check uses; other levels and states pass through. */
export function underFeeds(level: Level, feeds: FeedState | undefined): Level {
  if (level !== "good") return level;
  return feeds === FeedState.NEVER_SYNCED ? "unchecked" : feeds === FeedState.STALE ? "watch" : level;
}

/** The count phrases under the Home Security status tile, worst first, from the gateway's status per repository
 *  (a level is its colour: risk and watch are both "needs attention"). One for each status that has repositories:
 *  "4 need attention", "1 looks safe", "3 not checked yet". The verb agrees with the count. */
export function statusPhrases(levels: readonly Level[]): string[] {
  const n = (...of: Level[]) => levels.filter((l) => of.includes(l)).length;
  const attention = n("risk", "watch");
  const safe = n("good");
  const unchecked = n("unchecked");
  return [
    attention ? `${attention} ${attention === 1 ? "needs" : "need"} attention` : "",
    safe ? `${safe} ${safe === 1 ? "looks" : "look"} safe` : "",
    unchecked ? `${unchecked} not checked yet` : "",
  ].filter(Boolean);
}

/** The feeds state of a set of postures (one per repository) as one: never synced beats stale beats synced,
 *  with the latest check the stale or synced ones name; undefined when no posture says (none read, or an older
 *  gateway that sends no state), so the tile reads it as an older server (`feedsTile`). */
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

/** What the badge names beside its word: the checks at risk or watch. `label` is the bare check name for one,
 *  "N checks" for several, empty for none (the view adds the " · " before it); `full` lists every one as "Name: answer" for the title and the aria-label. */
export function badgeCause(checks: readonly Check[]): { label: string; full: string } {
  const hot = checks.filter((c) => c.level === "risk" || c.level === "watch");
  const label = hot.length === 1 ? hot[0].name : hot.length > 1 ? `${hot.length} checks` : "";
  return { label, full: hot.map((c) => `${c.name}: ${c.answer}`).join(" · ") };
}

/** GetPosture's checks (the gateway's rule, src/query/posture_status.go) as the page's rows. The level is the
 *  gateway's: nothing here decides or recomputes one. */
export function gatewayChecks(p: { checks: readonly { key: string; name: string; level: CheckLevel; answer: string; why: string }[] } | null): Check[] {
  const level = (l: CheckLevel): Level => (l === CheckLevel.RISK ? "risk" : l === CheckLevel.WATCH ? "watch" : l === CheckLevel.GOOD ? "good" : "unchecked");
  return (p?.checks ?? []).map((c) => ({ key: c.key, name: c.name, level: level(c.level), answer: c.answer, why: c.why }));
}

/** What the page says about GetPosture's status. `kind` tells four states apart:
 *  - reading: no answer yet; error: the read failed;
 *  - older: the gateway answered but sends no status (absent, or POSTURE_STATUS_UNSPECIFIED, the zero value): never read as "Not checked yet";
 *  - unknown: a status value this page does not know (a newer gateway): neutral, never "Looks safe";
 *  - status: the gateway's own status (looks safe, needs attention, or its own "not checked"). */
export type PostureView = {
  kind: "reading" | "error" | "older" | "unknown" | "status";
  level: Level;
  word: string;
  /** The bare name of the check behind a needs-attention status ("Ownership", "2 checks"), and the title and aria text. */
  cause: { label: string; full: string };
  checks: Check[];
  ran: number;
  counts: Record<Level, number>;
};

export const OLDER_SERVER_TEXT = "Status not available";
const OLDER_SERVER_CAUSE = {
  label: "older server",
  full: "This server is older than the page: it does not send the security status. Update the gateway to see it.",
};

export const UNKNOWN_STATUS_TEXT = "Status not recognised";
const UNKNOWN_STATUS_CAUSE = { label: "", full: "This page does not know this status yet; update the page." };

/** The badge's text: the word, then " · " and the cause when there is one. */
export const badgeText = (v: Pick<PostureView, "word" | "cause">): string => (v.cause.label ? `${v.word} · ${v.cause.label}` : v.word);

export function postureView(p: GetPostureResponse | null, error?: string | null): PostureView {
  const checks = gatewayChecks(p);
  const counts: Record<Level, number> = { risk: 0, watch: 0, good: 0, unchecked: 0 };
  for (const c of checks) counts[c.level]++;
  const base = { checks, ran: checks.length - counts.unchecked, counts };
  const none = { label: "", full: "" };
  if (!p) return error ? { ...base, kind: "error", level: "unchecked", word: "Not read", cause: { label: "", full: error } } : { ...base, kind: "reading", level: "unchecked", word: "Checking…", cause: none };
  switch (p.status) {
    case PostureStatus.LOOKS_SAFE:
      return { ...base, kind: "status", level: "good", word: LEVEL_TEXT.good, cause: none };
    case PostureStatus.NEEDS_ATTENTION: {
      // The colour is the level of the check the gateway names; risk when the gateway names none that we hold.
      const driver = checks.find((c) => c.key === p.statusCheck);
      return { ...base, kind: "status", level: driver?.level === "risk" ? "risk" : "watch", word: LEVEL_TEXT.watch, cause: badgeCause(checks) };
    }
    case PostureStatus.NOT_CHECKED:
      return { ...base, kind: "status", level: "unchecked", word: LEVEL_TEXT.unchecked, cause: none };
    case PostureStatus.UNSPECIFIED:
      return { ...base, kind: "older", level: "unchecked", word: OLDER_SERVER_TEXT, cause: OLDER_SERVER_CAUSE };
    default:
      return { ...base, kind: "unknown", level: "unchecked", word: UNKNOWN_STATUS_TEXT, cause: UNKNOWN_STATUS_CAUSE };
  }
}

/** What Home says when the gateway has no repository: not a failure, not a level. */
export const NO_REPOSITORIES_TEXT = "No repositories yet";

/** The words under the feeds tile: the gateway's answer, or why there is none. `feedsUnread` is the feed rows' own read failing. */
export const feedsTileText = (t: FeedsTile, feedsUnread: boolean): string =>
  t.kind === "check" ? t.check.answer : t.kind === "none" ? NO_REPOSITORIES_TEXT : t.kind === "older" ? OLDER_SERVER_TEXT : t.kind === "error" ? "Could not read the security checks" : feedsUnread ? "Could not read the feeds" : "Reading the feeds";

/** Whether a feed's last sync failed. GetSources says `ok`, `unchanged` (the feed answered 304 Not Modified:
 *  fetched fine, nothing new) or `failed`; an unchanged feed is healthy, and a row with an error is not. */
export const feedFailed = (s: { status: string; error?: string }): boolean =>
  !!s.error || (s.status !== "" && s.status !== "ok" && s.status !== "unchanged");

/** What Home's Advisory feeds tile says about the advisory data, from the postures read for the repositories
 *  (null while they are read). The feeds check is lake-wide: the gateway builds it from the lake's feed
 *  table (src/source/posture.go, feedInfo), so every repository's posture carries the same one and the first
 *  that has it is used. The level, answer and words are the gateway's, never recomputed:
 *  - reading: the postures are not read yet; error: none could be read;
 *  - none: the gateway has no repository, so there is nothing to read (never an error, never a level);
 *  - older: a posture was read but has no feeds check (a gateway older than the page): the state `postureView` calls older;
 *  - check: the gateway's feeds check. */
export type FeedsTile = { kind: "reading" | "error" | "older" | "none" } | { kind: "check"; check: Check };

export function feedsTile(postures: readonly (GetPostureResponse | null)[] | null): FeedsTile {
  if (!postures) return { kind: "reading" };
  if (!postures.length) return { kind: "none" };
  const read = postures.filter((p): p is GetPostureResponse => !!p);
  if (!read.length) return { kind: "error" };
  for (const p of read) {
    const check = gatewayChecks(p).find((c) => c.key === "feeds");
    if (check) return { kind: "check", check };
  }
  return { kind: "older" };
}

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

/** Dependencies with a known flaw that counts: ListDependencies vulnerable_only matches every package with a finding,
 *  and `aside` is how many of those have only findings set aside (tests, examples, generated), which the findings,
 *  the grade and "no known vulnerable version" leave out. So the overview's tile, the Dependencies tab and the
 *  verdict count the same thing. A gateway that sends no `aside` is read as none set aside. */
export const flawedDependencies = (r: { total: Count; aside?: Count; development?: Count } | null | undefined): number | null =>
  r ? Math.max(0, int(r.total) - int(r.aside) - int(r.development)) : null;

/** Whether every finding of a dependency is in development-only use (Dependency.development_findings), so it is
 *  counted apart; one set aside is already counted as that. */
export const developmentOnly = (d: { aside: string; findings?: Count; developmentFindings?: Count }): boolean =>
  !d.aside && int(d.developmentFindings) > 0 && int(d.developmentFindings) >= int(d.findings);

/** "12 more in development tools (3 critical, 9 high)": the findings in packages the project itself marks as
 *  development only, which its counts and grade leave out. Empty when there is none. */
export function developmentNote(n: number, counts: Partial<Record<SeverityKey, number>>): string {
  if (!n) return "";
  const parts = SEVERITIES.flatMap((k) => (counts[k] ? [`${num(counts[k]!)} ${k}`] : []));
  return `${num(n)} more in development tools${parts.length ? ` (${parts.join(", ")})` : ""}`;
}

/** The dependencies with a finding that counts. `aside` is set when every finding of one is set aside, so the boxes
 *  that name the packages with the most findings leave it out, as the counts beside them do. */
export const countedDependencies = <T extends { aside: string; findings?: Count; developmentFindings?: Count }>(deps: readonly T[]): T[] =>
  deps.filter((d) => !d.aside && !developmentOnly(d));

/** The number of findings of a dependency that counts: all of them less those in development tools. */
export const shippedFindings = (d: { findings?: Count; developmentFindings?: Count }): number => int(d.findings) - int(d.developmentFindings);

/** The n dependencies with the most findings that count, for the bars. */
export const worstDependencies = <T extends { name: string; aside: string; maxSeverity: number; findings?: Count; developmentFindings?: Count }>(deps: readonly T[], n: number): T[] =>
  countedDependencies(deps)
    .sort((a, b) => shippedFindings(b) - shippedFindings(a) || b.maxSeverity - a.maxSeverity || a.name.localeCompare(b.name))
    .slice(0, n);

/** The findings the grade counts: all of them but the dangerous calls, as the server grades. */
export const gradedCount = (p: { findings: bigint | string | number; byKind: readonly { value: string; count: bigint | string | number }[] }): number =>
  Math.max(0, int(p.findings) - (kindCounts(p.byKind).dangerous_call ?? 0));

/** A posture's numbers for its findings check and Home's tiles (GetPosture), or null while it is read. */
export const postureNumbers = (
  p: { grade: number; gradeReason: string; findings: Count; byKind: readonly { value: string; count: Count }[]; kev: Count; fixable: Count; feeds?: FeedState } | null,
) => p && { grade: p.grade, gradeReason: p.gradeReason, findings: gradedCount(p), kev: int(p.kev), fixable: int(p.fixable), feeds: p.feeds };
type Count = bigint | string | number;

/** Graded findings (ListFindings over GRADED_KINDS, one per repository) added up: their total, known-exploited and
 *  fixable counts, and findings by severity. The headline, "fixable" and the severity bar all come from these, so
 *  they count the same thing (GetPosture's own by_severity also holds the dangerous calls the grade leaves out). */
export function sumGraded(
  rs: readonly { total: Count; kev: Count; fixable: Count; severities: readonly { value: string; count: Count }[]; development?: Count; developmentBySeverity?: readonly { value: string; count: Count }[] }[],
) {
  const devCounts = severityCounts([]);
  let development = 0;
  const counts = severityCounts([]);
  let findings = 0;
  let kev = 0;
  let fixable = 0;
  for (const r of rs) {
    findings += int(r.total);
    kev += int(r.kev);
    fixable += int(r.fixable);
    const c = severityCounts(r.severities);
    const dev = severityCounts(r.developmentBySeverity ?? []);
    development += int(r.development);
    for (const k of SEVERITIES) {
      counts[k] += c[k];
      devCounts[k] += dev[k];
    }
  }
  return { findings, kev, fixable, counts, development, devCounts };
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
export function asideLabel(aside: string): { label: string; hint: string; words: string } | null {
  if (!aside) return null;
  if (aside === "suppressed_in_code") return { label: "Set aside in code", hint: "A linter comment with a reason covers this line. Not counted as an issue.", words: "in code with a reason" };
  if (aside === "reviewed") return { label: "Reviewed", hint: "An ahto-scan note says a person read this call and why it is safe. Not counted as an issue.", words: "reviewed" };
  const reasons: Record<string, { label: string; hint: string; words: string }> = {
    unmaintained: { label: "Unmaintained", hint: "RustSec marks this crate unmaintained, which is no vulnerability. Not counted as an issue.", words: "unmaintained crates" },
    unsound: { label: "Unsound", hint: "RustSec marks this as unsound code, not as a vulnerability. Not counted as an issue.", words: "unsound notices" },
    notice: { label: "Notice", hint: "RustSec publishes this as a notice, not as a vulnerability. Not counted as an issue.", words: "notices" },
    accepted_by_project: { label: "Accepted by the project", hint: "The repository's own cargo audit or cargo deny ignore list names this advisory. Not counted as an issue.", words: "accepted by the project" },
  };
  if (Object.hasOwn(reasons, aside)) return reasons[aside]!;
  const where: Record<string, string> = { tests: "in tests", examples: "in examples", tooling: "in generator folders", vendored: "in vendored code" };
  return { label: `Set aside · ${aside}`, hint: `Not counted as an issue: ${aside}`, words: where[aside] ?? `as ${aside}` };
}

/** The rows of a findings list that its total and facets count. The default list also carries, shown and marked but
 *  in no count, the high and critical findings the project's own ignore list accepts, and the findings in packages
 *  used for development only. In the set-aside list every row is counted. */
export function countedRows<T extends { aside: string; development?: boolean }>(rows: readonly T[], asideList = false): T[] {
  return rows.filter((r) => asideList || (r.aside !== "accepted_by_project" && !(r.development && !r.aside)));
}

/** The set-aside note of the default Findings view, from GetPosture's total and `aside_by_reason` (the largest
 *  first): "60 findings are set aside, not counted: 9 in tests, 46 in code with a reason, 5 reviewed." Each reason's
 *  words are `asideLabel`'s, and its count links to its own list, so the parts keep the reason. Null when the
 *  gateway sent no breakdown (an older one: the caller keeps its note) or nothing is set aside. */
export function asideNote(total: number, byReason: readonly { value: string; count: bigint | string | number }[]): { lead: string; parts: { reason: string; count: number; words: string }[] } | null {
  const parts = byReason.flatMap((f) => (int(f.count) > 0 && asideLabel(f.value) ? [{ reason: f.value, count: int(f.count), words: asideLabel(f.value)!.words }] : []));
  if (total <= 0 || !parts.length) return null;
  return { lead: `${num(total)} ${total === 1 ? "finding is" : "findings are"} set aside, not counted:`, parts };
}

/** What GetPosture's VexSummary could not use, one line each: the refused VEX file, then every warning (a VEX
 *  record that matches nothing; a deny.toml, audit.toml or CI script whose ignore list was not read, or names what
 *  matches nothing). The same lines `ahto security posture` prints. */
export function vexNotes(vex: { source: string; error: string; warnings: readonly string[] } | null | undefined): string[] {
  if (!vex) return [];
  return [...(vex.error ? [`${vex.source} refused: ${vex.error}`] : []), ...vex.warnings.map((w) => `Warning: ${w}`)];
}

/** The words for a reason named in the address, never the raw value: the reasons the gateway counts (or the ten it
 *  has) read as `asideLabel` says; any other value, which anyone can type into the address, reads neutrally. */
export function asideReasonWords(reason: string, byReason: readonly { value: string }[] | undefined): string {
  const known = ["tests", "examples", "tooling", "vendored", "suppressed_in_code", "reviewed", "unmaintained", "unsound", "notice", "accepted_by_project"].includes(reason) || !!byReason?.some((f) => f.value === reason);
  return (known && asideLabel(reason)?.words) || "for a reason this page does not know";
}

/** Whether a list asked for one set-aside reason was really filtered by it. A gateway that sends `aside_by_reason`
 *  but ignores `aside_reason` returns every set-aside finding, so the filter counts as applied only when every row
 *  returned is set aside for `reason` and, when the posture counts that reason, the list's total equals the count.
 *  The caller names the reason only when this is true; it never filters a page itself to fake a count. */
export function asideFilterApplied(
  reason: string,
  rows: readonly { aside: string }[],
  total: number,
  byReason: readonly { value: string; count: bigint | string | number }[] | undefined,
): boolean {
  if (rows.some((r) => r.aside !== reason)) return false;
  const known = byReason?.find((f) => f.value === reason);
  return !known || int(known.count) === total;
}

/** The note as one sentence (the parts joined by commas, ending with a stop). */
export const asideNoteText = (n: NonNullable<ReturnType<typeof asideNote>>): string => `${n.lead} ${n.parts.map((p) => `${num(p.count)} ${p.words}`).join(", ")}.`;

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

// ── Findings addresses ─────────────────────────────────────────────────────────────────────────────────

export const FINDING_KEYS = ["fq", "fsev", "fkev", "ffix", "fdirect", "feco", "forder", "fkind", "faside", "fasider"] as const;
export const DEP_KEYS = ["dq", "deco", "ddirect", "dvuln"] as const;
export const none = (keys: readonly string[]) => Object.fromEntries(keys.map((k) => [k, null])) as Record<string, null>;

/** The Findings tab with only `patch`'s filters (the other findings filters cleared, no advisory open). */
export const findingsHref = (hash: string, patch: Record<string, string>) => withQuery(hash, { tab: "findings", id: null, ...none(FINDING_KEYS), ...patch });
/** The Findings tab at the findings set aside for one reason, of every kind: what a count of the set-aside note opens. */
export const asideHref = (hash: string, reason: string) => findingsHref(hash, { fkind: "all", faside: "1", fasider: reason });
/** The Dependencies tab with only `patch`'s filters. */
export const dependenciesHref = (hash: string, patch: Record<string, string>) => withQuery(hash, { tab: "dependencies", id: null, ...none(DEP_KEYS), ...patch });

/** The line under Home's "Findings by severity" card when some repositories' graded reads failed: how many were read, and
 *  why the others were not (the status tile's wording: `couldNot` over the read-error text). "" when all were read. */
export function unreadNote(read: number, total: number, unread: number, error: string): string {
  if (!unread) return "";
  return `${read} of ${total} repositories read. ${couldNot(`read the findings of ${plural(unread, "repository", "repositories")}`, error)} Their findings are not in these counts.`;
}
