// The Security lens's Overview tab (atlas/prd/0002, chunk 50): is anything wrong at this commit, in one
// look. The grade and the safety level over every check, six headline numbers each with its status, then the
// charts a security engineer reads first (severity, which packages, how likely to be exploited, how old, which
// weaknesses, can it be fixed), then the threat landscape of the repository's ecosystem. Every number is
// ahto's (GetPosture, ListFindings, ListDependencies, SearchAdvisories, GetSources); the page only counts and
// sorts the rows it was given, in security-data.ts.
import { cn } from "../cn.ts";
import { ArrowRight, GitBranch, ShieldAlert, Wrench } from "lucide-react";
import type { ReactNode } from "react";
import { couldNot } from "../api.ts";
import { withQuery } from "../code-route.ts";
import { Note, Panel, useHashQuery } from "../parts.tsx";
import {
  flawedDependencies,
  advisoryDots,
  ageBands,
  CODE_KINDS,
  valueCounts,
  EPSS_BAND_TEXT,
  EPSS_FLOORS,
  epssBands,
  feedNotice,
  FINDING_KINDS,
  OLDER_SERVER_TEXT,
  UNKNOWN_STATUS_TEXT,
  type PostureView,
  int,
  kindCounts,
  LEVEL_TEXT,
  monthFacets,
  underFeeds,
  severityCounts,
  severityKey,
  countedRows,
  developmentNote,
  type Check,
  type Level,
  type SeverityKey,
} from "../security-data.ts";
import { ms } from "../source.ts";
import { type Finding, type GetPostureResponse, type ListFindingsResponse } from "../security-source.ts";
import { num } from "./lenses.tsx";
import { AdvisoryRows, advisoryHref, KevMark, useAdvisories } from "./security-advisories.tsx";
import { Columns, HBars, Kpi, LEVEL_COLOR, LEVEL_ICON, LEVEL_TEXT_CLASS, ShareBar, ShareRow, type HBar } from "../charts.tsx";
import { FeedsBanner, StatusMark, Epss, RiskMatrix, SafetyRing, Scatter, Scope, SevBadge, SeverityBar, SeverityLegend } from "./security-charts.tsx";
import { dependenciesHref, findingsHref, gradedQuery, useDependencies, useFindings, vulnerableBars, vulnerableQuery } from "./security-findings.tsx";
import { dayText } from "../format.ts";
import { type At } from "./shell.tsx";

const DAY = 86_400_000;
const go = (href: string) => () => {
  location.hash = href;
};

export function OverviewTab({
  here,
  posture,
  postureError,
  view,
  now,
  fallback,
}: {
  here: At;
  posture: GetPostureResponse | null;
  postureError: string | null;
  view: PostureView;
  now: number;
  /** What the lens shows when ahto cannot grade this commit (the manifests it found in the tree). */
  fallback: ReactNode;
}) {
  const { hash, set } = useHashQuery();
  // The findings the grade counts, the likeliest to be exploited first, as many as one read gives: its totals and
  // severities are the grade's numbers (the posture's own count also holds the dangerous calls, which are not graded).
  const findings = useFindings(gradedQuery(here));
  const vuln = useDependencies(vulnerableQuery(here));
  const graded = findings.data;
  const rows = countedRows(graded?.findings ?? []); // an accepted finding shown in the list is in none of these
  // The charts on advisories and dependencies read the advisory findings; a code finding has neither.
  const advised = rows.filter((f) => !CODE_KINDS.includes(f.kind));
  const depRows = rows.filter((f) => f.kind === "vulnerable_dependency");
  const loaded = rows.length;
  const total = int(graded?.total);
  const counts = severityCounts(graded?.severities ?? []);
  const kev = int(graded?.kev);
  const fixable = int(graded?.fixable);

  const p = posture;
  const vulnDeps = flawedDependencies(vuln.data);

  if (postureError && !p) {
    return (
      <div className="flex flex-col gap-3">
        <Note>{couldNot("check this commit", postureError)} What the tree shows is below.</Note>
        {fallback}
      </div>
    );
  }

  const directFindings = depRows.filter((f) => f.direct).length;
  const { dots, missing } = advisoryDots(advised.map((f) => f.advisory));
  const ages = ageBands(
    unique(advised).map((f) => ms(f.advisory?.published)),
    now,
  );
  const ageBars: HBar[] = ages.bands.map((b, i) => ({
    key: b.key,
    label: b.label,
    value: b.count,
    // Older open flaws are worse: one hue, darker with age.
    color: `color-mix(in oklab, var(--destructive) ${40 + i * 15}%, var(--muted))`,
    tip: `${num(b.count)} open ${b.count === 1 ? "advisory" : "advisories"} published ${b.label} ago`,
  }));
  const cwes = valueCounts(unique(advised).map((f) => f.advisory?.cwes ?? [])).slice(0, 8);
  const cweBars: HBar[] = cwes.map((c) => ({
    key: c.value,
    label: <span className="font-mono">{c.value}</span>,
    value: c.count,
    tip: `${num(c.count)} ${c.count === 1 ? "advisory names" : "advisories name"} ${c.value}`,
    onPick: go(findingsHref(hash, { fq: c.value })),
  }));
  const worst = vulnerableBars(vuln.data?.dependencies ?? [], hash);
  const top = unique(advised).slice(0, 6);
  const exposure = [...(p?.exposure ?? [])].sort((a, b) => int(b.advisories) - int(a.advisories));
  const partial = loaded < total ? `the first ${num(loaded)} of ${num(total)} findings` : `all ${num(loaded)} findings`;
  // What kind each graded finding is, over the posture's count of every kind; dangerous calls are a line apart, as
  // they are many, often fine, and not graded.
  const byKind = kindCounts(p?.byKind ?? []);
  const kindBars: HBar[] = FINDING_KINDS.filter((k) => k.graded && byKind[k.key]).map((k) => ({
    key: k.key,
    label: k.text,
    value: byKind[k.key] ?? 0,
    tip: `${num(byKind[k.key] ?? 0)} ${k.text.toLowerCase()}, counted`,
    onPick: go(findingsHref(hash, { fkind: k.key })),
  }));
  const calls = byKind.dangerous_call ?? 0;
  const scanned = int(p?.code?.files);
  const skipped = int(p?.code?.skipped);

  return (
    <div className="flex flex-col gap-3">
      <Verdict posture={p} view={view} base={hash} />
      <PostureKpis posture={p} graded={graded ?? null} checks={view.checks} vulnDeps={vulnDeps} now={now} base={hash} />

      {/* What, where, how likely. */}
      <div className="grid gap-3 @2xl:grid-cols-2 @6xl:grid-cols-4">
        <Panel title="Findings by severity" description={graded ? `${num(total)} counted at this commit` : "Reading…"} pad>
          <div className={cn("flex flex-col gap-3 pt-1", !graded && "opacity-60")}>
            <SeverityBar counts={counts} height={16} what="findings" />
            <SeverityLegend counts={counts} onPick={(k: SeverityKey) => (k === "none" || k === "unknown" ? undefined : (location.hash = findingsHref(hash, { fsev: k })))} />
            {counts.unknown ? <p className="text-muted-foreground text-[11.5px] text-pretty">{num(counts.unknown)} not scored by their feed yet: still flaws, read them.</p> : null}
          </div>
        </Panel>
        <Panel title="Findings by kind" description="Click for those findings" pad>
          {kindBars.length ? (
            <HBars rows={kindBars} className="pt-1" />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{p ? "No counted finding." : "Reading…"}</p>
          )}
          {calls ? (
            <a href={findingsHref(hash, { fkind: "dangerous_call" })} className="text-muted-foreground hover:text-foreground mt-2 flex items-center gap-1 text-[11.5px]">
              {num(calls)} dangerous {calls === 1 ? "call" : "calls"} to review, not counted <ArrowRight className="size-3" />
            </a>
          ) : null}
          {scanned ? (
            <Scope>
              Code: {num(scanned)} files read{skipped ? `, ${num(skipped)} skipped (binary or too big)` : ""}
              {p?.code?.truncated ? "; the scan stopped at its bound" : ""}.
            </Scope>
          ) : null}
        </Panel>
        <Panel title="Packages with the most findings" description="Click for its findings" pad>
          {worst.length ? (
            <HBars rows={worst} className="pt-1" />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{vuln.data ? "No counted finding in a dependency." : (vuln.error ?? "Reading…")}</p>
          )}
        </Panel>
        <Panel title="Can it be fixed, and by whom" description={graded ? (rows.length ? `Over ${partial}` : "No counted finding.") : "Reading…"} pad>
          <div className={cn("flex flex-col gap-2.5 pt-1", !findings.data && "opacity-60")}>
            <ShareRow label="A fixed version exists" n={fixable} of={total} color={LEVEL_COLOR.good} icon={<Wrench className="text-success size-3.5 shrink-0" />} />
            <ShareRow label="Exploited (KEV)" n={kev} of={total} color={LEVEL_COLOR.risk} icon={<ShieldAlert className="text-destructive size-3.5 shrink-0" />} />
            <ShareRow label="In a direct dependency (yours to bump)" n={directFindings} of={depRows.length} color="var(--tone-blue)" icon={<GitBranch className="text-muted-foreground size-3.5 shrink-0" />} />
            <ShareRow label="In a transitive one (bump its parent)" n={depRows.length - directFindings} of={depRows.length} color="var(--tone-blue)" />
          </div>
        </Panel>
      </div>

      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <Panel title="Likelihood × severity map" description="Top right is urgent" pad>
          <Scatter dots={dots} onPick={(id) => set({ id }, true)} height={220} />
          <p className="text-muted-foreground pt-1 text-[11.5px]">
            {num(dots.length)} advisories{missing ? `; ${num(missing)} without a CVSS score or an EPSS are not drawn` : ""}.
          </p>
        </Panel>
        <Panel title="How long flaws stay open" description="By publish date" pad>
          {loaded ? <HBars rows={ageBars} className="pt-1" /> : <p className="text-muted-foreground py-6 text-center text-[12.5px]">{findings.data ? "No open flaw." : "Reading…"}</p>}
          {ages.unknown ? <p className="text-muted-foreground pt-1 text-[11.5px]">{num(ages.unknown)} with no publish date.</p> : null}
        </Panel>
        <Panel title="Weaknesses (CWE)" description="Click for the findings" pad>
          {cweBars.length ? (
            <HBars rows={cweBars} className="pt-1" />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{findings.data ? "No advisory names a CWE." : "Reading…"}</p>
          )}
        </Panel>
      </div>

      <div className="grid gap-3 @3xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <Panel
          title="Fix these first"
          description="The likeliest to be exploited, worst first"
          aside={
            <a href={findingsHref(hash, {})} className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
              Every finding <ArrowRight className="size-3.5" />
            </a>
          }
        >
          {top.length ? (
            <ul className="divide-y">
              {top.map((f) => (
                <TopRow key={f.id} f={f} hash={hash} />
              ))}
            </ul>
          ) : (
            <Note>{findings.data ? "No counted advisory on this commit's dependencies." : findings.error ? couldNot("list the findings", findings.error) : "Reading…"}</Note>
          )}
        </Panel>
        <Panel title="Exposure by ecosystem" description="Packages this commit uses, and the advisories on them" pad>
          {exposure.length ? (
            <div className="flex flex-col gap-3 pt-1">
              {exposure.map((e) => (
                <div key={e.ecosystem} className="flex flex-col gap-1.5">
                  <span className="flex items-baseline justify-between gap-2 text-[12.5px]">
                    <span className="font-medium">{e.ecosystem}</span>
                    <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">
                      {num(int(e.packages))} packages · {num(int(e.advisories))} advisories
                      {int(e.kev) ? " · " : ""}
                    </span>
                  </span>
                  <SeverityBar counts={severityCounts(e.bySeverity)} height={8} what="advisories" />
                  {int(e.kev) ? (
                    <span className="flex items-center gap-1.5 text-[11.5px]">
                      <KevMark short /> {num(int(e.kev))} known exploited
                    </span>
                  ) : null}
                </div>
              ))}
              <Scope>Advisories on these packages at any version, not only the ones pinned here: the open ones are the findings.</Scope>
            </div>
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{p ? "No ecosystem ahto reads at this commit." : "Reading…"}</p>
          )}
        </Panel>
      </div>

      <Landscape ecosystem={exposure[0]?.ecosystem ?? ""} hash={hash} />
    </div>
  );
}

/** Each advisory once, in the order given (several findings can carry the same one). */
function unique(rows: readonly Finding[]): Finding[] {
  const seen = new Set<string>();
  return rows.filter((f) => {
    const k = f.advisory?.id ?? f.id;
    if (seen.has(k)) return false;
    seen.add(k);
    return true;
  });
}

const ageText = (d: number) => {
  const days = Math.floor(d / DAY);
  return days >= 730 ? `${Math.floor(days / 365)} years` : days >= 60 ? `${Math.floor(days / 30)} months` : `${days} days`;
};

/** Where a check's evidence is in the Security lens at `base`: the graded findings, the code scan's findings
 *  (secrets first, then sensitive files, the kinds its answer counts), the upkeep (which holds the bus
 *  factor), or the advisory sources. */
export function checkHref(base: string, key: string, byKind: Record<string, number>): string {
  switch (key) {
    case "vulns":
      return findingsHref(base, {});
    case "code":
      return findingsHref(base, { fkind: byKind.secret ? "secret" : byKind.sensitive_file ? "sensitive_file" : "all" });
    case "feeds":
      return withQuery(base, { tab: "sources", id: null });
    default:
      return withQuery(base, { tab: "maintenance", id: null });
  }
}

/** The verdict: the safety status over every check, and each check's answer, each opening its
 *  evidence in the Security lens at `base`. Shared by this tab and the code lens's Security summary. */
export function Verdict({ posture: p, view, base }: { posture: GetPostureResponse | null; view: PostureView; base: string }) {
  const { checks } = view;
  const s = { level: view.level, ran: view.ran, total: checks.length, counts: view.counts };
  const byKind = kindCounts(p?.byKind ?? []);
  return (
    <>
    <FeedsBanner posture={p} />
      <section className="bg-card grid gap-4 rounded-xl border p-4 @2xl:grid-cols-[auto_minmax(0,1fr)] @5xl:grid-cols-[auto_minmax(0,1fr)_minmax(0,1.1fr)]">
        <div className="flex items-center gap-4">
          <StatusMark level={s.level} size={84} label={view.kind === "older" || view.kind === "unknown" ? view.word : undefined} />
          {checks.length ? <SafetyRing checks={checks} level={s.level} size={118} /> : null}
        </div>
        <div className="flex min-w-0 flex-col justify-center gap-1.5">
          <span className={cn("flex items-center gap-1.5 text-[19px] leading-tight font-semibold", LEVEL_TEXT_CLASS[s.level])}>
            <LevelIcon level={s.level} className="size-5" />
            {verdict(view)}
          </span>
          <span className="text-[13px] text-pretty">
            {!p ? (view.kind === "error" ? view.cause.full : "Reading this commit's manifests…") : view.kind === "older" || view.kind === "unknown" ? view.cause.full : p.gradeReason ? `${p.gradeReason}.` : null}
          </span>
          <span className="text-muted-foreground text-[12px]">
            {view.kind === "reading" || view.kind === "error" ? null : (
              <>
                {view.kind === "older" || !s.total ? "no checks sent" : view.kind === "unknown" ? `${s.ran} of ${s.total} checks ran` : `${s.ran} of ${s.total} checks ran · the gateway's status is the worst of them`} ·{" "}
              </>
            )}
            {p?.commit ? <span className="font-mono">{p.commit.slice(0, 12)}</span> : "default branch"}
          </span>
        </div>
        {checks.length ? <ul className="flex flex-col divide-y overflow-hidden rounded-lg border @2xl:col-span-2 @5xl:col-span-1">
          {checks.map((c) => (
            <li key={c.key}>
              <a
                href={checkHref(base, c.key, byKind)}
                data-check={c.key}
                className="group hover:bg-muted/60 focus-visible:ring-ring flex items-start gap-2.5 px-3 py-2 outline-none focus-visible:ring-2 focus-visible:ring-inset"
              >
                <LevelIcon level={c.level} className={cn("mt-0.5 size-4 shrink-0", LEVEL_TEXT_CLASS[c.level])} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="flex items-baseline justify-between gap-2">
                    <span className="text-[12.5px] font-medium group-hover:underline">{c.name}</span>
                    <span className={cn("shrink-0 text-[12px] font-medium", LEVEL_TEXT_CLASS[c.level])}>{c.answer}</span>
                  </span>
                  <span className="text-muted-foreground line-clamp-2 text-[11.5px] text-pretty">{c.why}</span>
                </span>
                <ArrowRight className="text-muted-foreground mt-0.5 size-3.5 shrink-0 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100" aria-hidden />
              </a>
            </li>
          ))}
        </ul> : null}
      </section>
    </>
  );
}

/** Six headline numbers, each with its status and a small chart; each opens the Findings or Dependencies tab
 *  of the Security lens at `base` (a Security lens hash) with that number's filter. */
export function PostureKpis({
  posture: p,
  graded,
  checks,
  vulnDeps,
  now,
  base,
}: {
  posture: GetPostureResponse | null;
  /** The graded findings read (ListFindings over the graded kinds): its totals are the grade's numbers. */
  graded: ListFindingsResponse | null;
  checks: readonly Check[];
  /** Dependencies with a known flaw, or null while ListDependencies is read. */
  vulnDeps: number | null;
  now: number;
  base: string;
}) {
  // The finding numbers are the graded ones; the posture's own count also holds the dangerous calls.
  const g = graded;
  const total = int(g?.total);
  const counts = severityCounts(g?.severities ?? []);
  const kev = int(g?.kev);
  const fixable = int(g?.fixable);
  const byKind = kindCounts(p?.byKind ?? []);
  const inDeps = byKind.vulnerable_dependency ?? 0;
  const deps = int(p?.dependencies?.total);
  const direct = int(p?.dependencies?.direct);
  const oldest = ms(p?.oldestOpenPublished);
  const severe = counts.critical + counts.high;
  const severeLevel: Level | undefined = !g ? undefined : counts.critical ? "risk" : counts.high ? "watch" : "good";
  const kevLevel: Level | undefined = !g ? undefined : underFeeds(kev ? "risk" : "good", p?.feeds);
  return (
    <div className="grid gap-3 @lg:grid-cols-2 @3xl:grid-cols-3 @6xl:grid-cols-6">
      <Kpi
        label="Open findings"
        value={g ? num(total) : "…"}
        level={g && p ? checks.find((c) => c.key === "vulns")?.level : undefined}
        sub={g && p ? [`${num(inDeps)} in dependencies · ${num(Math.max(0, total - inDeps))} in the code`, developmentNote(int(g.development), severityCounts(g.developmentBySeverity))].filter(Boolean).join(" · ") : "ListFindings"}
        chart={g ? <SeverityBar counts={counts} height={8} what="findings" /> : null}
        onOpen={go(findingsHref(base, {}))}
      />
      <Kpi
        label="Critical or high"
        value={g ? num(severe) : "…"}
        level={severeLevel}
        sub={g ? `${num(counts.critical)} critical · ${num(counts.high)} high` : undefined}
        chart={g ? <ShareBar n={severe} of={total} color="var(--sev-critical)" label="Critical or high" /> : null}
        onOpen={go(findingsHref(base, { fsev: "high" }))}
      />
      <Kpi
        label="Exploited in the wild"
        value={g ? num(kev) : "…"}
        level={kevLevel}
        sub={g ? (kev ? "in CISA's KEV catalog: patch these first" : p && feedNotice(p.feeds) ? "none matched, but the advisory feeds are not current" : "none in CISA's KEV catalog") : undefined}
        chart={g ? <ShareBar n={kev} of={total} color={LEVEL_COLOR.risk} label="Exploited (KEV)" /> : null}
        onOpen={go(findingsHref(base, { fkev: "1" }))}
      />
      <Kpi
        label="Fixable by upgrading"
        value={g ? num(fixable) : "…"}
        sub={g && p ? (inDeps ? `of ${num(inDeps)} in dependencies; ${num(Math.max(0, inDeps - fixable))} have no fixed version yet` : "no flawed dependency") : undefined}
        chart={g && p ? <ShareBar n={fixable} of={inDeps} color={LEVEL_COLOR.good} label="A fixed version exists" /> : null}
        onOpen={go(findingsHref(base, { ffix: "1" }))}
      />
      <Kpi
        label="Flawed dependencies"
        value={vulnDeps === null ? "…" : num(vulnDeps)}
        sub={p ? `of ${num(deps)} · ${num(direct)} direct` : undefined}
        chart={vulnDeps !== null && deps ? <ShareBar n={vulnDeps} of={deps} color="var(--sev-high)" label="Dependencies with a known flaw" /> : null}
        onOpen={go(dependenciesHref(base, { dvuln: "1" }))}
      />
      <Kpi
        label="Oldest open flaw"
        value={oldest === undefined ? (p ? "—" : "…") : ageText(now - oldest)}
        sub={oldest === undefined ? (p && !total ? "no open flaw" : undefined) : `published ${dayText(oldest)}`}
      />
    </div>
  );
}

function verdict(view: PostureView) {
  const { level, counts } = view;
  if (view.kind === "older") return OLDER_SERVER_TEXT;
  if (view.kind === "unknown") return UNKNOWN_STATUS_TEXT;
  if (view.kind === "reading") return "Checking…";
  if (view.kind === "error") return view.word;
  if (level === "risk") return `Needs attention: ${counts.risk} ${counts.risk === 1 ? "check fails" : "checks fail"}`;
  if (level === "watch") return `Needs attention: ${counts.watch} ${counts.watch === 1 ? "check" : "checks"} to look at`;
  if (level === "good") return "Looks safe on every check that ran";
  return LEVEL_TEXT[level];
}

function LevelIcon({ level, className }: { level: Level; className?: string }) {
  const Icon = LEVEL_ICON[level];
  return <Icon className={className} />;
}

function TopRow({ f, hash }: { f: Finding; hash: string }) {
  const a = f.advisory;
  return (
    <li>
      <a href={a ? advisoryHref(hash, a.id) : findingsHref(hash, { fq: f.package })} className="hover:bg-muted/40 flex items-center gap-3 px-3.5 py-2 transition-colors">
        <span className="w-[6.5rem] shrink-0">
          <SevBadge sev={a ? severityKey(a.severity) : "unknown"} score={a?.score} />
        </span>
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="flex min-w-0 items-center gap-2">
            <span className="truncate font-mono text-[12px] font-medium">
              {f.package}
              <span className="text-muted-foreground font-normal">@{f.version}</span>
            </span>
            {a?.kev ? <KevMark short /> : null}
          </span>
          <span className="text-muted-foreground truncate text-[11.5px]">
            <span className="font-mono">{a?.id ?? f.kind}</span> · {a?.summary || "No summary"}
          </span>
        </span>
        <span className="hidden shrink-0 flex-col items-end gap-0.5 @xl:flex">
          {f.fixedVersion ? (
            <span className="text-success inline-flex items-center gap-1 font-mono text-[11px]">
              <Wrench className="size-3" />→ {f.fixedVersion}
            </span>
          ) : (
            <span className="text-muted-foreground text-[11px]">No fix yet</span>
          )}
          <span className="text-muted-foreground text-[11px]">{f.direct ? "Direct" : "Transitive"}</span>
        </span>
        <span className="flex w-16 shrink-0 justify-end">
          <Epss epss={a?.epss} percentile={a?.epssPercentile} />
        </span>
      </a>
    </li>
  );
}

/** The threat landscape of the repository's main ecosystem, from every advisory ahto keeps for it: when they
 *  were published, how many are exploited, exploit likelihood against severity, and the likeliest ones. */
function Landscape({ ecosystem, hash }: { ecosystem: string; hash: string }) {
  const on = !!ecosystem;
  const base = { ecosystem, pageSize: 6, order: "epss" };
  const all = useAdvisories(on ? base : null);
  const kevs = useAdvisories(on ? { ecosystem, kevOnly: true, pageSize: 6, order: "published" } : null);
  const b0 = useAdvisories(on ? { ecosystem, epssMin: EPSS_FLOORS[0], pageSize: 1 } : null);
  const b1 = useAdvisories(on ? { ecosystem, epssMin: EPSS_FLOORS[1], pageSize: 1 } : null);
  const b2 = useAdvisories(on ? { ecosystem, epssMin: EPSS_FLOORS[2], pageSize: 1 } : null);
  if (!on) return null;
  const d = all.data;
  const published = d ? monthFacets(d.publishedByMonth) : [];
  const exploited = d ? monthFacets(d.kevByMonth) : [];
  const bands = [b0.data, b1.data, b2.data];
  const matrix = bands.every(Boolean) ? epssBands(bands.map((r) => severityCounts(r?.severities ?? []))) : null;
  const advHref = (patch: Record<string, string>) => withQuery(hash, { tab: "advisories", id: null, q: null, sev: null, kev: null, epss: null, eco: ecosystem, ...patch });

  return (
    <section className="flex flex-col gap-3 pt-2">
      <div className="flex flex-wrap items-baseline justify-between gap-2 px-0.5">
        <h2 className="text-[14px] font-semibold">Threat landscape: {ecosystem}</h2>
        <Scope>Every {ecosystem} advisory ahto keeps, not only this repository's: the weather the code lives in.</Scope>
      </div>
      {all.error && !d ? <Note>{couldNot("search the advisories", all.error)}</Note> : null}
      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-3">
        <Panel title="Advisories published per month" description={d ? `${num(int(d.total))} ${ecosystem} advisories in all` : "Reading…"} pad>
          {published.length ? <Columns months={published} what={`${ecosystem} advisories`} /> : <p className="text-muted-foreground py-6 text-center text-[12.5px]">{d ? "No dates." : "Reading…"}</p>}
        </Panel>
        <Panel title="Exploited (KEV) per month" description={d ? `${num(int(d.kev))} known exploited` : "Reading…"} pad>
          {exploited.length ? (
            <Columns months={exploited} what={`known exploited ${ecosystem} advisories`} color={LEVEL_COLOR.risk} />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{d ? `No known exploited ${ecosystem} advisory.` : "Reading…"}</p>
          )}
        </Panel>
        <Panel title="Exploit likelihood × severity" description="How many in each EPSS band, by severity" pad>
          {matrix ? <RiskMatrix rows={matrix} labels={EPSS_BAND_TEXT} what={`${ecosystem} advisories`} /> : <p className="text-muted-foreground py-6 text-center text-[12.5px]">Reading…</p>}
        </Panel>
      </div>
      <div className="grid gap-3 @2xl:grid-cols-2">
        <Panel
          title="Likeliest to be exploited"
          aside={
            <a href={advHref({ order: "epss" })} className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
              Search <ArrowRight className="size-3.5" />
            </a>
          }
        >
          <AdvisoryRows rows={d?.advisories ?? []} hash={hash} empty={d ? "None." : "Reading…"} />
        </Panel>
        <Panel
          title="Newest known exploited"
          aside={
            <a href={advHref({ kev: "1", order: "published" })} className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
              Search <ArrowRight className="size-3.5" />
            </a>
          }
        >
          <AdvisoryRows rows={kevs.data?.advisories ?? []} hash={hash} empty={kevs.data ? `No known exploited ${ecosystem} advisory.` : "Reading…"} />
        </Panel>
      </div>
    </section>
  );
}
