// The Security lens's Overview tab (atlas/prd/0002, chunk 50): is anything wrong at this commit, in one
// look. The grade and the safety level over every check, six headline numbers each with its status, then the
// charts a security engineer reads first (severity, which packages, how likely to be exploited, how old, which
// weaknesses, can it be fixed), then the threat landscape of the repository's ecosystem. Every number is
// ahto's (GetPosture, ListFindings, ListDependencies, SearchAdvisories, GetSources); the page only counts and
// sorts the rows it was given, in security-data.ts.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowRight, GitBranch, ShieldAlert, Wrench } from "lucide-react";
import type { ReactNode } from "react";
import { withQuery } from "../code-route.ts";
import { Note, Panel } from "../parts.tsx";
import {
  advisoryDots,
  ageBands,
  cweCounts,
  EPSS_BAND_TEXT,
  EPSS_FLOORS,
  epssBands,
  feedsCheck,
  findingsCheck,
  gradeLetter,
  int,
  LEVEL_TEXT,
  monthFacets,
  safety,
  severityCounts,
  severityKey,
  type Check,
  type Level,
  type SeverityKey,
} from "../security-data.ts";
import type { Finding, GetPostureResponse } from "../source.ts";
import { num } from "./lenses.tsx";
import { AdvisoryRows, advisoryHref, KevMark, ms, useAdvisories, useHashQuery, useSources } from "./security-advisories.tsx";
import {
  Columns,
  GradeMark,
  HBars,
  Kpi,
  LEVEL_COLOR,
  LEVEL_ICON,
  LEVEL_TEXT_CLASS,
  Epss,
  RiskMatrix,
  SafetyRing,
  Scatter,
  Scope,
  SevBadge,
  SeverityBar,
  SeverityLegend,
  ShareBar,
  ShareRow,
  type HBar,
} from "./security-charts.tsx";
import { dependenciesHref, findingsHref, repoAt, useDependencies, useFindings, vulnerableBars, vulnerableQuery } from "./security-findings.tsx";
import { dayText, type At } from "./workbench.tsx";

const DAY = 86_400_000;
const go = (href: string) => () => {
  location.hash = href;
};

/** The posture's numbers for the checks, or null while it is read. */
const postureNumbers = (p: GetPostureResponse | null) =>
  p && { grade: p.grade, gradeReason: p.gradeReason, findings: int(p.findings), kev: int(p.kev), fixable: int(p.fixable) };

/** The safety level's checks this tab answers itself (the repository's flaws, the advisory data), after the
 *  ones the lens passes in (maintenance, ownership, the code scan). */
export function useChecks(posture: GetPostureResponse | null, more: readonly Check[], now: number): Check[] {
  const sources = useSources();
  const feeds = (sources.data?.sources ?? []).map((s) => ({ name: s.name, status: s.status, fetched: ms(s.fetched) }));
  const feedCheck: Check = sources.data
    ? feedsCheck(feeds, now)
    : { key: "feeds", name: "Advisory data", level: "unchecked", answer: sources.error ? "Could not ask" : "Reading…", why: sources.error ?? "GetSources" };
  return [findingsCheck(postureNumbers(posture)), ...more, feedCheck];
}

export function OverviewTab({
  here,
  posture,
  postureError,
  checks,
  now,
  fallback,
}: {
  here: At;
  posture: GetPostureResponse | null;
  postureError: string | null;
  checks: readonly Check[];
  now: number;
  /** What the lens shows when ahto cannot grade this commit (the manifests it found in the tree). */
  fallback: ReactNode;
}) {
  const { hash, set } = useHashQuery();
  // The findings behind the charts: the likeliest to be exploited first, as many as one read gives.
  const fq = { ...repoAt(here), order: "epss", pageSize: 200 };
  const findings = useFindings(fq);
  const vuln = useDependencies(vulnerableQuery(here));
  const rows = findings.data?.findings ?? [];
  const loaded = rows.length;
  const fTotal = int(findings.data?.total);

  const p = posture;
  const total = int(p?.findings);
  const counts = severityCounts(p?.bySeverity ?? []);
  const kev = int(p?.kev);
  const fixable = int(p?.fixable);
  const vulnDeps = vuln.data ? int(vuln.data.total) : null;

  if (postureError && !p) {
    return (
      <div className="flex flex-col gap-3">
        <Note>ahto could not grade this commit: {postureError}. What the tree shows is below.</Note>
        {fallback}
      </div>
    );
  }

  const directFindings = rows.filter((f) => f.direct).length;
  const { dots, missing } = advisoryDots(rows.map((f) => f.advisory));
  const ages = ageBands(
    unique(rows).map((f) => ms(f.advisory?.published)),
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
  const cwes = cweCounts(unique(rows).map((f) => f.advisory?.cwes ?? [])).slice(0, 8);
  const cweBars: HBar[] = cwes.map((c) => ({
    key: c.value,
    label: <span className="font-mono">{c.value}</span>,
    value: c.count,
    tip: `${num(c.count)} ${c.count === 1 ? "advisory names" : "advisories name"} ${c.value}`,
    onPick: go(findingsHref(hash, { fq: c.value })),
  }));
  const worst = vulnerableBars(vuln.data?.dependencies ?? [], hash);
  const top = unique(rows).slice(0, 6);
  const exposure = [...(p?.exposure ?? [])].sort((a, b) => int(b.advisories) - int(a.advisories));
  const partial = loaded < fTotal ? `the first ${num(loaded)} of ${num(fTotal)} findings` : `all ${num(loaded)} findings`;

  return (
    <div className="flex flex-col gap-3">
      <Verdict posture={p} checks={checks} />
      <PostureKpis posture={p} checks={checks} vulnDeps={vulnDeps} now={now} base={hash} />

      {/* What, where, how likely. */}
      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-3">
        <Panel title="Findings by severity" description={p ? `${num(total)} open at this commit` : "Reading…"} pad>
          <div className={cn("flex flex-col gap-3 pt-1", !p && "opacity-60")}>
            <SeverityBar counts={counts} height={16} what="findings" />
            <SeverityLegend counts={counts} onPick={(k: SeverityKey) => (k === "none" || k === "unknown" ? undefined : (location.hash = findingsHref(hash, { fsev: k })))} />
            {counts.unknown ? <p className="text-muted-foreground text-[11.5px] text-pretty">{num(counts.unknown)} not scored by their feed yet: still flaws, read them.</p> : null}
          </div>
        </Panel>
        <Panel title="Packages with the most findings" description="Click for its findings" pad>
          {worst.length ? (
            <HBars rows={worst} className="pt-1" />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{vuln.data ? "No dependency has a known flaw." : (vuln.error ?? "Reading…")}</p>
          )}
        </Panel>
        <Panel title="Can it be fixed, and by whom" description={rows.length ? `Over ${partial}` : "Reading…"} pad>
          <div className={cn("flex flex-col gap-2.5 pt-1", !findings.data && "opacity-60")}>
            <ShareRow label="A fixed version exists" n={fixable} of={total} color={LEVEL_COLOR.good} icon={<Wrench className="text-success size-3.5 shrink-0" />} />
            <ShareRow label="Exploited (KEV)" n={kev} of={total} color={LEVEL_COLOR.risk} icon={<ShieldAlert className="text-destructive size-3.5 shrink-0" />} />
            <ShareRow label="In a direct dependency (yours to bump)" n={directFindings} of={loaded} color="var(--tone-blue)" icon={<GitBranch className="text-muted-foreground size-3.5 shrink-0" />} />
            <ShareRow label="In a transitive one (bump its parent)" n={loaded - directFindings} of={loaded} color="var(--tone-blue)" />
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
            <a href={findingsHref(hash, {})} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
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
            <Note>{findings.data ? "No known flaw in this commit's dependencies." : findings.error ? `ahto could not list the findings: ${findings.error}` : "Reading…"}</Note>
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

/** The verdict: the grade, the safety level over every check, and each check's answer. Shared by this tab and
 *  the code lens's Security summary. */
export function Verdict({ posture: p, checks }: { posture: GetPostureResponse | null; checks: readonly Check[] }) {
  const s = safety(checks);
  const letter = p ? gradeLetter(p.grade) : "";
  return (
    <section className="bg-card grid gap-4 rounded-xl border p-4 @2xl:grid-cols-[auto_minmax(0,1fr)] @5xl:grid-cols-[auto_minmax(0,1fr)_minmax(0,1.1fr)]">
      <div className="flex items-center gap-4">
        <GradeMark letter={letter} level={checks[0]?.level ?? "unchecked"} size={84} />
        <SafetyRing checks={checks} level={s.level} size={118} />
      </div>
      <div className="flex min-w-0 flex-col justify-center gap-1.5">
        <span className={cn("flex items-center gap-1.5 text-[19px] leading-tight font-semibold", LEVEL_TEXT_CLASS[s.level])}>
          <LevelIcon level={s.level} className="size-5" />
          {verdict(s.level, s.counts)}
        </span>
        <span className="text-[13px] text-pretty">
          {!p ? "Reading this commit's manifests…" : p.gradeReason ? `Grade ${letter || "–"}: ${p.gradeReason}.` : `Grade ${letter || "–"}.`}
        </span>
        <span className="text-muted-foreground text-[12px]">
          {s.ran} of {s.total} checks ran · the level is the worst of them · {p?.commit ? <span className="font-mono">{p.commit.slice(0, 12)}</span> : "default branch"}
        </span>
      </div>
      <ul className="flex flex-col divide-y rounded-lg border @2xl:col-span-2 @5xl:col-span-1">
        {checks.map((c) => (
          <li key={c.key} className="flex items-start gap-2.5 px-3 py-2">
            <LevelIcon level={c.level} className={cn("mt-0.5 size-4 shrink-0", LEVEL_TEXT_CLASS[c.level])} />
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="flex items-baseline justify-between gap-2">
                <span className="text-[12.5px] font-medium">{c.name}</span>
                <span className={cn("shrink-0 text-[12px] font-medium", LEVEL_TEXT_CLASS[c.level])}>{c.answer}</span>
              </span>
              <span className="text-muted-foreground line-clamp-2 text-[11.5px] text-pretty">{c.why}</span>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** Six headline numbers, each with its status and a small chart; each opens the Findings or Dependencies tab
 *  of the Security lens at `base` (a Security lens hash) with that number's filter. */
export function PostureKpis({
  posture: p,
  checks,
  vulnDeps,
  now,
  base,
}: {
  posture: GetPostureResponse | null;
  checks: readonly Check[];
  /** Dependencies with a known flaw, or null while ListDependencies is read. */
  vulnDeps: number | null;
  now: number;
  base: string;
}) {
  const total = int(p?.findings);
  const counts = severityCounts(p?.bySeverity ?? []);
  const kev = int(p?.kev);
  const fixable = int(p?.fixable);
  const deps = int(p?.dependencies?.total);
  const direct = int(p?.dependencies?.direct);
  const oldest = ms(p?.oldestOpenPublished);
  const severe = counts.critical + counts.high;
  const severeLevel: Level | undefined = !p ? undefined : counts.critical ? "risk" : counts.high ? "watch" : "good";
  const kevLevel: Level | undefined = !p ? undefined : kev ? "risk" : "good";
  return (
    <div className="grid gap-3 @lg:grid-cols-2 @3xl:grid-cols-3 @6xl:grid-cols-6">
      <Kpi
        label="Open findings"
        value={p ? num(total) : "…"}
        level={p ? (checks[0]?.level ?? "unchecked") : undefined}
        sub={p ? `in ${num(int(p.advisories))} advisories` : "GetPosture"}
        chart={p ? <SeverityBar counts={counts} height={8} what="findings" /> : null}
        onOpen={go(findingsHref(base, {}))}
      />
      <Kpi
        label="Critical or high"
        value={p ? num(severe) : "…"}
        level={severeLevel}
        sub={p ? `${num(counts.critical)} critical · ${num(counts.high)} high` : undefined}
        chart={p ? <ShareBar n={severe} of={total} color="var(--sev-critical)" label="Critical or high" /> : null}
        onOpen={go(findingsHref(base, { fsev: "high" }))}
      />
      <Kpi
        label="Exploited in the wild"
        value={p ? num(kev) : "…"}
        level={kevLevel}
        sub={p ? (kev ? "in CISA's KEV catalog: patch these first" : "none in CISA's KEV catalog") : undefined}
        chart={p ? <ShareBar n={kev} of={total} color={LEVEL_COLOR.risk} label="Exploited (KEV)" /> : null}
        onOpen={go(findingsHref(base, { fkev: "1" }))}
      />
      <Kpi
        label="Fixable by upgrading"
        value={p ? num(fixable) : "…"}
        sub={p ? (total ? `${num(total - fixable)} have no fixed version yet` : "nothing to fix") : undefined}
        chart={p ? <ShareBar n={fixable} of={total} color={LEVEL_COLOR.good} label="A fixed version exists" /> : null}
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

function verdict(level: Level, counts: Record<Level, number>) {
  if (level === "risk") return `At risk: ${counts.risk} ${counts.risk === 1 ? "check fails" : "checks fail"}`;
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
      {all.error && !d ? <Note>ahto could not search the advisories: {all.error}</Note> : null}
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
            <a href={advHref({ order: "epss" })} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
              Search <ArrowRight className="size-3.5" />
            </a>
          }
        >
          <AdvisoryRows rows={d?.advisories ?? []} hash={hash} empty={d ? "None." : "Reading…"} />
        </Panel>
        <Panel
          title="Newest known exploited"
          aside={
            <a href={advHref({ kev: "1", order: "published" })} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]">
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
