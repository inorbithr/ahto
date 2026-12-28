// The Security lens's own-repository tabs (atlas/prd/0002, chunk 50): the findings (a known flaw in a package
// version this commit's manifests pin) and the dependencies, both read by ahto through SecurityService at one
// commit. Filters live in the address with their own names (f… for findings, d… for dependencies), so a link
// opens the same view; the charts are over what ahto answered, and every number is ahto's.
import { Fragment } from "react";
import { cn } from "../cn.ts";
import { CircleCheck, GitBranch, Search, ShieldAlert, Wrench, X } from "lucide-react";
import { FIELD, GRID, MoreFooter, Note, Panel, ReadFailed, ScrollStrip, Seg, SwitchField, useHashQuery } from "../parts.tsx";
import {
  flawedDependencies,
  CODE_KINDS,
  FINDING_KINDS,
  GRADED_KINDS,
  advisoryDots,
  folderCounts,
  int,
  kindCounts,
  asideLabel,
  countedDependencies,
  countedRows,
  asideNote,
  developmentNote,
  developmentOnly,
  vexNotes,
  asideFilterApplied,
  asideReasonWords,
  asideHref,
  dependenciesHref,
  DEP_KEYS,
  FINDING_KEYS,
  findingsHref,
  none,
  codeFindingAction,
  asideReasonText,
  recordsNote,
  severityCounts,
  severityKey,
  valueCounts,
  type SeverityKey,
} from "../security-data.ts";
import { ms } from "../source.ts";
import { dependenciesAddress, findingsAddress, getPosture, listDependencies, listFindings, postureAddress, type Dependency, type DependencyQuery, type Finding, type FindingQuery, type GetPostureResponse, type RepoAt } from "../security-source.ts";
import { blobHref, num } from "./lenses.tsx";
import { Ids, KevMark, SEV_OPTIONS, advisoryHref, useRead, useSearchText } from "./security-advisories.tsx";
import { useMore } from "../paging.ts";
import { HBars, LEVEL_COLOR, ShareRow, TipRow, type HBar } from "../charts.tsx";
import { Epss, SEV_COLOR, Scatter, SevBadge, SeverityBar, SeverityLegend } from "./security-charts.tsx";
import { dayText, plural } from "../format.ts";
import { type At } from "./shell.tsx";

const PAGE = 50;

// ── Reads ───────────────────────────────────────────────────────────────────────────────────────────────

/** The repository and commit the lens is at; no commit is the default branch head. */
export const repoAt = (here: At): RepoAt => ({ repo: here.repo, commit: here.commit || undefined });

/** GetPosture at `here`. */
export function usePosture(here: At) {
  const q = repoAt(here);
  return useRead<GetPostureResponse>(postureAddress(q), () => getPosture(q));
}

/** ListFindings for `q` (null asks nothing). */
export const useFindings = (q: FindingQuery | null) => useRead(q ? findingsAddress(q) : "", q ? () => listFindings(q) : null);

/** ListDependencies for `q` (null asks nothing). */
export const useDependencies = (q: DependencyQuery | null) => useRead(q ? dependenciesAddress(q) : "", q ? () => listDependencies(q) : null);

/** Every dependency with a known flaw (ahto counts them; a repository has a handful, so one page of 200). */
export const vulnerableQuery = (here: At): DependencyQuery => ({ ...repoAt(here), vulnerableOnly: true, pageSize: 200 });

/** The findings the grade counts (every kind but the dangerous call), the likeliest exploited first: the Overview
 *  and the summary read this one page, so their numbers are the grade's. */
export const gradedQuery = (here: At): FindingQuery => ({ ...repoAt(here), kinds: GRADED_KINDS, order: "epss", pageSize: 200 });

/** The kinds the address asks for: none given is the graded ones, "all" every kind, else that one kind. */
export const kindsFrom = (fkind: string | null): readonly string[] | undefined =>
  !fkind ? GRADED_KINDS : fkind === "all" ? undefined : [fkind];

/** Whether the kinds include a dependency finding, the only kind that is direct or transitive. */
export const hasDependencies = (kinds: readonly string[] | undefined) => !kinds || kinds.includes("vulnerable_dependency");

export { asideHref, dependenciesHref, findingsHref } from "../security-data.ts";

// ── Findings ────────────────────────────────────────────────────────────────────────────────────────────

const ORDER_OPTIONS: [string, string, { title?: string }?][] = [
  ["epss", "Exploit likelihood", { title: "Highest EPSS first" }],
  ["newest", "Newest", { title: "The newest advisory first; a finding with no date last" }],
  ["published", "Oldest", { title: "The oldest advisory first: left open the longest; a finding with no date last" }],
  ["package", "Package", { title: "By package name" }],
];

/** The findings question the address asks for at `here`. */
export function findingQueryFrom(here: At, p: URLSearchParams): FindingQuery {
  const kinds = kindsFrom(p.get("fkind"));
  // Direct only keeps dependency findings: a code finding is in the repository itself, not in a dependency.
  const directOnly = p.get("fdirect") === "1" && hasDependencies(kinds);
  return {
    ...repoAt(here),
    kinds: directOnly ? ["vulnerable_dependency"] : kinds,
    query: p.get("fq") ?? undefined,
    severityMin: p.get("fsev") ?? undefined,
    kevOnly: p.get("fkev") === "1",
    fixableOnly: p.get("ffix") === "1",
    directOnly,
    aside: p.get("faside") === "1",
    asideReason: p.get("faside") === "1" ? (p.get("fasider") ?? undefined) : undefined,
    ecosystem: p.get("feco") ?? undefined,
    order: p.get("forder") || "epss",
    pageSize: PAGE,
  };
}

/** A part of the findings that toggles its filter when clicked. */
function ShareButton({ on, onClick, children }: { on: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={on}
      onClick={onClick}
      className={cn("hover:bg-muted/50 rounded-lg border px-2.5 py-2 text-left transition-colors", on && "border-foreground/30 bg-muted/40")}
    >
      {children}
    </button>
  );
}

/** Folders or files and how many findings each holds; a click searches for it, which keeps only those. */
function TreeBars({ rows, empty, file, onPick }: { rows: readonly { value: string; count: number }[]; empty: boolean; file?: boolean; onPick: (v: string) => void }) {
  if (empty) return <p className="text-muted-foreground pt-1 text-[12.5px]">Reading…</p>;
  if (!rows.length) return <p className="text-muted-foreground pt-1 text-[12.5px]">None.</p>;
  const bars: HBar[] = rows.map((r) => ({
    key: r.value,
    label: (
      <span className="font-mono text-[11.5px]" title={r.value}>
        {file ? r.value.split("/").pop() : r.value}
      </span>
    ),
    value: r.count,
    tip: <TipRow label={r.value} value={`${num(r.count)} ${r.count === 1 ? "finding" : "findings"}`} />,
    onPick: () => onPick(r.value === "/" ? "" : r.value),
  }));
  return <HBars rows={bars} className="pt-1" />;
}

export function FindingsTab({ here }: { here: At }) {
  const { hash, params, set } = useHashQuery();
  const q = findingQueryFrom(here, params);
  const res = useFindings(q);
  const shown = res.data ?? res.last;
  const fkind = params.get("fkind") ?? "";
  const deps = hasDependencies(q.kinds);
  // How many of the same findings are in direct dependencies: ahto counts it when asked for direct only.
  const direct = useFindings(q.directOnly || !deps ? null : { ...q, kinds: ["vulnerable_dependency"], directOnly: true, order: undefined, pageSize: 1 });
  const m = useMore(findingsAddress(q), shown?.findings, res.data?.nextPageToken ?? "", (t) =>
    listFindings({ ...q, pageToken: t }).then((r) => ({ rows: r.findings, next: r.nextPageToken })),
  );
  const rows = m.rows;
  // What the total and the facets count: not the accepted findings the default list shows beside them.
  const counting = countedRows(rows, !!q.aside);
  const accepted = q.aside ? 0 : rows.filter((r) => r.aside === "accepted_by_project").length;
  const devShown = rows.length - counting.length - accepted;
  const devNote = q.aside ? "" : developmentNote(int(shown?.development), severityCounts(shown?.developmentBySeverity ?? []));
  const [text, setText] = useSearchText("fq", params, set);

  const total = int(shown?.total);
  const counts = severityCounts(shown?.severities ?? []);
  const kev = int(shown?.kev);
  const fixable = int(shown?.fixable);
  const { dots, missing } = advisoryDots(counting.map((f) => f.advisory));
  const filtered = !!(q.query || q.severityMin || q.kevOnly || q.fixableOnly || q.directOnly || q.ecosystem || q.aside || fkind);
  const ecos = (shown?.ecosystems ?? []).map((f) => f.value);
  if (q.ecosystem && !ecos.includes(q.ecosystem)) ecos.push(q.ecosystem);
  // The kinds facet counts every kind whatever kind is picked, so the select can say what each holds.
  const byKind = kindCounts(shown?.kinds ?? []);
  const sum = (keys: readonly string[]) => keys.reduce((n, k) => n + (byKind[k] ?? 0), 0);
  // Findings in tests, examples and generator folders are not counted as issues; the server says how many it set aside.
  // The default view's own count covers the kinds it shows; the posture's total and its split by reason cover every kind.
  const posture = usePosture(here).data;
  const note = posture ? asideNote(int(posture.aside), posture.asideByReason) : null;
  const aside = note ? int(posture?.aside) : int(shown?.aside);
  // A reason in the address names the list only when the gateway applied it (an older one ignores aside_reason).
  const reasonWords = asideReasonWords(q.asideReason ?? "", posture?.asideByReason);
  const reasonApplied = !!q.asideReason && !!shown && asideFilterApplied(q.asideReason, rows, total, posture?.asideByReason);
  const counted = (n: number) => (shown ? ` (${num(n)})` : "");
  // Exploited, fixed and direct are facts about a dependency's advisory, so they are shares of the dependency
  // findings (the kinds facet keeps the other filters); a secret, a risky call or a sensitive file has none of
  // them, and those views show where in the tree the findings are instead.
  const depN = byKind.vulnerable_dependency ?? 0;
  const advised = deps && (!shown || depN > 0 || !!(q.kevOnly || q.fixableOnly || q.directOnly));
  const directN = q.directOnly ? depN : direct.data ? int(direct.data.total) : null;
  const folders = advised ? [] : folderCounts(rows.map((f) => f.path)).slice(0, 8);
  const files = advised ? [] : valueCounts(rows.map((f) => [f.path])).slice(0, 8);
  const loaded = counting.length < total ? `in the ${num(counting.length)} loaded of ${num(total)}` : `in all ${num(total)}`;

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <label className="relative min-w-[14rem] flex-1 @xl:max-w-sm">
          <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <input
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder="Package, CVE, GHSA, file or words"
            aria-label="Search findings"
            className={cn(FIELD, "h-8 w-full pl-8")}
          />
        </label>
        <select aria-label="Kind" value={fkind} onChange={(e) => set({ fkind: e.target.value || null })} className={cn(FIELD, "h-8 w-auto max-w-[16rem] pr-7")}>
          <option value="">Findings{counted(sum(GRADED_KINDS))}</option>
          {FINDING_KINDS.filter((k) => byKind[k.key] || fkind === k.key).map((k) => (
            <option key={k.key} value={k.key}>
              {k.text}
              {k.graded ? "" : ", not counted"}
              {counted(byKind[k.key] ?? 0)}
            </option>
          ))}
          <option value="all">Every kind{counted(sum(Object.keys(byKind)))}</option>
        </select>
        {ecos.length > 1 || q.ecosystem ? (
          <select aria-label="Ecosystem" value={q.ecosystem ?? ""} onChange={(e) => set({ feco: e.target.value || null })} className={cn(FIELD, "h-8 w-auto max-w-[14rem] pr-7")}>
            <option value="">Every ecosystem</option>
            {ecos.map((e) => (
              <option key={e} value={e}>
                {e}
              </option>
            ))}
          </select>
        ) : null}
        <Seg label="Lowest severity" value={q.severityMin ?? ""} options={SEV_OPTIONS} onChange={(v) => set({ fsev: v || null })} />
        {advised || q.kevOnly ? <SwitchField on={!!q.kevOnly} label="Exploited (KEV)" onChange={(v) => set({ fkev: v ? "1" : null })} /> : null}
        {advised || q.fixableOnly ? <SwitchField on={!!q.fixableOnly} label="Has a fix" onChange={(v) => set({ ffix: v ? "1" : null })} /> : null}
        {aside || q.aside ? (
          <SwitchField
            on={!!q.aside}
            label={`Set aside${counted(aside)}`}
            onChange={(v) => set({ faside: v ? "1" : null, fasider: null })}
          />
        ) : null}
        {deps ? <SwitchField on={!!q.directOnly} label="Direct only" onChange={(v) => set({ fdirect: v ? "1" : null })} /> : null}
        {filtered ? (
          <button
            type="button"
            onClick={() => {
              setText("");
              set({ ...none(FINDING_KEYS), forder: params.get("forder") });
            }}
            className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]"
          >
            <X className="size-3.5" /> Clear filters
          </button>
        ) : null}
      </div>

      {aside > 0 ? (
        <p className="text-muted-foreground text-[12.5px]">
          {q.aside ? (
            q.asideReason && reasonApplied ? (
              `These ${num(total)} findings are set aside (${reasonWords}): not counted as issues of what the project ships.`
            ) : q.asideReason ? (
              `These ${num(total)} findings are set aside, not counted as issues of what the project ships. This server cannot list one reason yet; showing every set-aside finding. Update the gateway to filter by reason.`
            ) : (
              `These ${num(total)} findings are in tests, examples or generator folders, or are calls the code sets aside or marks reviewed: real in the file, not issues of what the project ships, so they are not counted.`
            )
          ) : note ? (
            <>
              {note.lead}{" "}
              {note.parts.map((p, i) => (
                <Fragment key={p.reason}>
                  {i ? ", " : null}
                  <a href={asideHref(hash, p.reason)} className="text-foreground underline underline-offset-2">
                    {num(p.count)}
                  </a>{" "}
                  {p.words}
                </Fragment>
              ))}
              .
            </>
          ) : (
            `${num(aside)} ${aside === 1 ? "finding is" : "findings are"} set aside, not counted: in tests, examples or generator folders, not what the project ships.`
          )}
        </p>
      ) : null}

      {devNote ? (
        <p className="text-muted-foreground text-[12.5px]">
          {devNote}: in packages the project marks as development only. Listed below and marked, not in the counts.
        </p>
      ) : null}

      {vexNotes(posture?.vex).map((line) => (
        <p key={line} className="text-warning text-[12.5px] break-words">
          {line}
        </p>
      ))}

      {res.error ? <ReadFailed title="Could not read this commit's findings" error={res.error} retry={res.reload} /> : null}

      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1.25fr)]">
        <Panel title="Severity" description={shown ? `${num(total)} ${filtered ? "matching" : ""} findings`.replace("  ", " ") : "Reading…"} pad>
          <div className={cn("flex flex-col gap-3 pt-1", !res.data && "opacity-60")}>
            <SeverityBar counts={counts} height={14} what="findings" />
            <SeverityLegend counts={counts} onPick={(k: SeverityKey) => (k === "none" || k === "unknown" ? undefined : set({ fsev: k }))} />
            {counts.unknown ? (
              <p className="text-muted-foreground text-[11.5px] text-pretty">
                {num(counts.unknown)} have no severity in their advisory yet (the feed has not scored them); they are still flaws.
              </p>
            ) : null}
          </div>
        </Panel>
        {advised ? (
          <Panel title="Exploited, fixable, direct" description={shown ? `Of the ${num(depN)} in dependencies; click one to keep only those` : "Click one to keep only those"} pad>
            <div className={cn("flex flex-col gap-2 pt-1", !res.data && "opacity-60")}>
              <ShareButton on={!!q.kevOnly} onClick={() => set({ fkev: q.kevOnly ? null : "1" })}>
                <ShareRow label="Exploited in the wild (KEV)" n={kev} of={depN} color={LEVEL_COLOR.risk} icon={<ShieldAlert className="text-destructive size-3.5 shrink-0" />} />
              </ShareButton>
              <ShareButton on={!!q.fixableOnly} onClick={() => set({ ffix: q.fixableOnly ? null : "1" })}>
                <ShareRow label="A fixed version exists" n={fixable} of={depN} color={LEVEL_COLOR.good} icon={<Wrench className="text-success size-3.5 shrink-0" />} />
              </ShareButton>
              <ShareButton on={!!q.directOnly} onClick={() => set({ fdirect: q.directOnly ? null : "1" })}>
                {directN === null ? (
                  <span className="text-muted-foreground text-[12.5px]">Direct dependencies: reading…</span>
                ) : (
                  <ShareRow label="In a direct dependency" n={directN} of={depN} color="var(--tone-blue)" icon={<GitBranch className="text-muted-foreground size-3.5 shrink-0" />} />
                )}
              </ShareButton>
            </div>
          </Panel>
        ) : (
          <Panel title="Folders" description={`Where they are, ${loaded}`} pad>
            <TreeBars rows={folders} empty={!shown} onPick={setText} />
          </Panel>
        )}
        {advised ? (
          <Panel title="Likelihood × severity map" description={`${dots.length} of ${dots.length + missing} advisories drawn, from the ${num(counting.length)} findings loaded`} pad>
            <Scatter dots={dots} onPick={(id) => set({ id }, true)} height={200} />
            {missing ? <p className="text-muted-foreground pt-1 text-[11.5px]">{num(missing)} without a CVSS score or an EPSS are not drawn.</p> : null}
          </Panel>
        ) : (
          <Panel title="Files" description={`The files with the most, ${loaded}`} pad>
            <TreeBars rows={files} empty={!shown} file onPick={setText} />
          </Panel>
        )}
      </div>

      <Panel
        title="Findings"
        description={res.loading && !res.error ? "Reading…" : shown ? `${num(counting.length)} of ${num(total)} shown${accepted ? `, and ${num(accepted)} accepted by the project, not counted` : ""}${devShown ? `, and ${num(devShown)} in development tools, counted apart` : ""}` : undefined}
        aside={<Seg small={false} label="Order" value={q.order ?? "epss"} options={ORDER_OPTIONS} onChange={(v) => set({ forder: v === "epss" ? null : v })} />}
      >
        {!shown && !res.error ? <Note>Reading this commit's manifests and code…</Note> : null}
        {shown && !rows.length ? <Note>{filtered ? "No finding matches these filters." : "ahto found no flaw that counts at this commit."}</Note> : null}
        {rows.length ? (
          <ScrollStrip className={cn(!res.data && "opacity-60 transition-opacity")}>
            <table className={GRID.table}>
              <thead>
                <tr>
                  <th className={GRID.th}>Severity</th>
                  <th className={GRID.th}>Finding</th>
                  <th className={cn(GRID.th, "w-full")}>Where</th>
                  <th className={GRID.th}>Fix</th>
                  <th className={cn(GRID.th, "hidden @2xl:table-cell")}>Found in</th>
                  <th className={cn(GRID.th, "hidden text-right @2xl:table-cell")}>EPSS</th>
                  <th className={cn(GRID.th, "hidden @4xl:table-cell")}>Exploited</th>
                  <th className={cn(GRID.th, "hidden text-right @5xl:table-cell")}>Published</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((f) => (
                  <FindingRow key={f.id} f={f} here={here} hash={hash} />
                ))}
              </tbody>
            </table>
          </ScrollStrip>
        ) : null}
        <MoreFooter m={m} shown={counting.length} total={total} size={PAGE} unit="findings" />
      </Panel>
    </div>
  );
}

/** A package the project's own manifest marks as development only: listed, counted apart. */
function DevelopmentMark() {
  return (
    <span className="mt-1 block text-[11.5px]">
      <span className="text-muted-foreground border-border inline-block rounded border px-1 text-[10.5px]" title="The project marks this package as used for development only. Counted apart, not graded.">
        Development tools
      </span>
    </span>
  );
}

/** Why a listed finding is not counted: its set-aside kind and the reason given. Nothing for a counted one. */
function AsideMark({ aside, reason }: { aside: string; reason: string }) {
  const tag = asideLabel(aside);
  if (!tag) return null;
  const why = asideReasonText(aside, reason);
  return (
    <span className="mt-1 block text-[11.5px] whitespace-normal [overflow-wrap:anywhere]">
      <span className="text-muted-foreground border-border inline-block rounded border px-1 text-[10.5px]" title={tag.hint}>
        {tag.label}
      </span>
      {why ? <span className="text-muted-foreground ml-1.5">{why}</span> : null}
    </span>
  );
}

function FindingRow({ f, here, hash }: { f: Finding; here: At; hash: string }) {
  if (CODE_KINDS.includes(f.kind)) return <CodeFindingRow f={f} here={here} />;
  const a = f.advisory;
  const published = ms(a?.published);
  const note = recordsNote(f.records);
  return (
    <tr className={GRID.row2}>
      <td className={GRID.td}>{a ? <SevBadge sev={severityKey(a.severity)} score={a.score} notCounted={!!f.aside || f.development} /> : <SevBadge sev="unknown" notCounted={!!f.aside || f.development} />}</td>
      <td className={cn(GRID.td, "max-w-[13rem]")}>
        {a ? <Ids a={a} href={advisoryHref(hash, a.id)} /> : <span className="font-mono text-[12px]">{f.kind}</span>}
      </td>
      <td className={cn(GRID.td, "max-w-0 min-w-[11rem]")}>
        <span className="flex min-w-0 flex-wrap items-baseline gap-x-1 font-mono text-[12px] whitespace-normal">
          <a href={dependenciesHref(hash, { dq: f.package })} className="hit font-medium [overflow-wrap:anywhere] hover:underline" title={`${f.package} in Dependencies`}>
            {f.package}
          </a>
          <span className="text-muted-foreground shrink-0">@{f.version}</span>
        </span>
        <span className="text-muted-foreground mt-1 line-clamp-1 text-[11.5px] whitespace-normal">{a?.summary || "No summary"}</span>
        {note ? <span className="text-muted-foreground mt-0.5 block text-[11.5px] whitespace-normal">{note}</span> : null}
        {f.development ? <DevelopmentMark /> : null}
        <AsideMark aside={f.aside} reason={f.asideReason} />
      </td>
      <td className={GRID.td}>
        {f.fixedVersion || f.fixedCommit ? (
          <span className="text-success inline-flex items-center gap-1 font-mono text-[11.5px]" title="Upgrade to this version or later">
            <Wrench className="size-3" />→ {f.fixedVersion || f.fixedCommit.slice(0, 12)}
          </span>
        ) : (
          <span className="text-muted-foreground text-[11.5px]">No fix yet</span>
        )}
      </td>
      <td className={cn(GRID.td, "hidden @2xl:table-cell")}>
        <span className="flex flex-col gap-1">
          <span className="text-[12px]">{f.direct ? "Direct" : "Transitive"}</span>
          <span className="text-muted-foreground flex gap-1.5 font-mono text-[11px]">
            {f.paths.slice(0, 2).map((p) => (
              <a key={p} href={blobHref(here, p)} className="hover:text-foreground truncate hover:underline">
                {p}
              </a>
            ))}
            {f.paths.length > 2 ? <span>+{f.paths.length - 2}</span> : null}
          </span>
        </span>
      </td>
      <td className={cn(GRID.td, "hidden text-right @2xl:table-cell")}>
        <Epss epss={a?.epss} percentile={a?.epssPercentile} />
      </td>
      <td className={cn(GRID.td, "hidden @4xl:table-cell")}>{a?.kev ? <KevMark short /> : <span className="text-muted-foreground">—</span>}</td>
      <td className={cn(GRID.td, "text-muted-foreground hidden text-right font-mono text-[11.5px] @5xl:table-cell")}>{published !== undefined ? dayText(published) : "—"}</td>
    </tr>
  );
}

/** A finding in the repository's own code (a secret, a sensitive file, a dangerous call): the rule's severity and
 *  title, and the file and line it is on. Its fingerprint is ahto's to tell findings apart and is not shown. */
function CodeFindingRow({ f, here }: { f: Finding; here: At }) {
  const kind = FINDING_KINDS.find((k) => k.key === f.kind);
  const where = f.line > 0 ? `${f.path}:${f.line}` : f.path;
  return (
    <tr className={GRID.row2}>
      <td className={GRID.td}>
        <SevBadge sev={severityKey(f.severity)} notCounted={!!f.aside} />
      </td>
      <td className={cn(GRID.td, "max-w-[13rem]")}>
        <span className="flex flex-col gap-0.5 whitespace-normal">
          <span className="text-[12.5px] font-medium">{f.title || kind?.text || f.kind}</span>
          <span className="text-muted-foreground font-mono text-[11px]">{[f.ruleId, f.cwe].filter(Boolean).join(" · ")}</span>
        </span>
      </td>
      <td className={cn(GRID.td, "max-w-0 min-w-[11rem]")}>
        <a href={blobHref(here, f.path, f.line)} className="font-mono text-[12px] [overflow-wrap:anywhere] whitespace-normal hover:underline" title={`Open ${where}`}>
          {where}
        </a>
        <span className="text-muted-foreground mt-1 block text-[11.5px] whitespace-normal">
          {kind ? `A ${kind.one}` : f.kind}
          {kind && !kind.graded ? ", to review; not counted" : ""}
        </span>
        <AsideMark aside={f.aside} reason={f.asideReason} />
      </td>
      <td className={cn(GRID.td, "text-muted-foreground min-w-[7.5rem] text-[11.5px]")}>
        <span className="block whitespace-normal">{codeFindingAction(f.kind, f.aside)}</span>
      </td>
      <td className={cn(GRID.td, "hidden text-[12px] @2xl:table-cell")}>The code</td>
      <td className={cn(GRID.td, "text-muted-foreground hidden text-right @2xl:table-cell")}>—</td>
      <td className={cn(GRID.td, "text-muted-foreground hidden @4xl:table-cell")}>—</td>
      <td className={cn(GRID.td, "text-muted-foreground hidden text-right @5xl:table-cell")}>—</td>
    </tr>
  );
}

// ── Dependencies ────────────────────────────────────────────────────────────────────────────────────────

/** The dependencies question the address asks for at `here`. */
export function dependencyQueryFrom(here: At, p: URLSearchParams): DependencyQuery {
  return {
    ...repoAt(here),
    query: p.get("dq") ?? undefined,
    ecosystem: p.get("deco") ?? undefined,
    directOnly: p.get("ddirect") === "1",
    vulnerableOnly: p.get("dvuln") === "1",
    pageSize: PAGE,
  };
}

/** The dependencies with the most counted findings as bars, the colour their worst finding's severity. */
export function vulnerableBars(deps: readonly Dependency[], hash: string, n = 8): HBar[] {
  const top = countedDependencies(deps)
    .sort((a, b) => int(b.findings) - int(a.findings) || b.maxSeverity - a.maxSeverity || a.name.localeCompare(b.name))
    .slice(0, n);
  // One package can be pinned at two versions (two manifests): name the version then, so the bars differ. The label
  // column is narrow, so the name is cut to its last two path segments ("x/mod@0.14.0"); the tip has it whole.
  const twice = new Set(top.filter((d, i) => top.findIndex((e) => e.ecosystem === d.ecosystem && e.name === d.name) !== i).map((d) => `${d.ecosystem}:${d.name}`));
  return top.map((d, i) => {
      const sev = severityKey(d.maxSeverity);
      const k = int(d.findings) - int(d.developmentFindings); // what counts; the rest is development only
      return {
        key: `${d.ecosystem}:${d.name}@${d.version}:${i}`,
        label: (
          <span className="font-mono">
            {twice.has(`${d.ecosystem}:${d.name}`) ? d.name.split("/").slice(-2).join("/") : d.name}
            {twice.has(`${d.ecosystem}:${d.name}`) ? <span className="text-muted-foreground">@{d.version}</span> : null}
          </span>
        ),
        value: k,
        color: SEV_COLOR[sev],
        tip: `${d.name}@${d.version}: ${num(k)} ${k === 1 ? "finding" : "findings"}, the worst ${sev}${d.kev ? ", exploited (KEV)" : ""}`,
        onPick: () => {
          location.hash = findingsHref(hash, { fq: d.name });
        },
      };
    });
}

export function DependenciesTab({ here, posture }: { here: At; posture: GetPostureResponse | null }) {
  const { hash, params, set } = useHashQuery();
  const q = dependencyQueryFrom(here, params);
  const res = useDependencies(q);
  const shown = res.data ?? res.last;
  const vuln = useDependencies(vulnerableQuery(here));
  const m = useMore(dependenciesAddress(q), shown?.dependencies, res.data?.nextPageToken ?? "", (t) =>
    listDependencies({ ...q, pageToken: t }).then((r) => ({ rows: r.dependencies, next: r.nextPageToken })),
  );
  const rows = m.rows;
  const [text, setText] = useSearchText("dq", params, set);

  const all = posture?.dependencies;
  const total = int(all?.total);
  const directN = int(all?.direct);
  const vulnN = flawedDependencies(vuln.data);
  const devDeps = int(vuln.data?.development);
  const ecoFacets = all?.byEcosystem ?? [];
  const ecoBars: HBar[] = ecoFacets
    .map((f) => ({ name: f.value, n: int(f.count) }))
    .sort((a, b) => b.n - a.n)
    .slice(0, 8)
    .map(({ name, n }) => ({
      key: name,
      label: name,
      value: n,
      strong: q.ecosystem === name,
      tip: `${num(n)} ${n === 1 ? "dependency" : "dependencies"} in ${name}${q.ecosystem ? "" : " (click to keep only these)"}`,
      onPick: () => set({ deco: q.ecosystem === name ? null : name }),
    }));
  const worst = vulnerableBars(vuln.data?.dependencies ?? [], hash);
  const filtered = !!(q.query || q.ecosystem || q.directOnly || q.vulnerableOnly);
  const ecos = ecoFacets.map((f) => f.value);
  if (q.ecosystem && !ecos.includes(q.ecosystem)) ecos.push(q.ecosystem);
  const manifests = posture?.manifests ?? [];

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <label className="relative min-w-[14rem] flex-1 @xl:max-w-sm">
          <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <input value={text} onChange={(e) => setText(e.target.value)} placeholder="Package name" aria-label="Search dependencies" className={cn(FIELD, "h-8 w-full pl-8")} />
        </label>
        {ecos.length > 1 || q.ecosystem ? (
          <select aria-label="Ecosystem" value={q.ecosystem ?? ""} onChange={(e) => set({ deco: e.target.value || null })} className={cn(FIELD, "h-8 w-auto max-w-[14rem] pr-7")}>
            <option value="">Every ecosystem</option>
            {ecos.map((e) => (
              <option key={e} value={e}>
                {e}
              </option>
            ))}
          </select>
        ) : null}
        <SwitchField on={!!q.directOnly} label="Direct only" onChange={(v) => set({ ddirect: v ? "1" : null })} />
        <SwitchField on={!!q.vulnerableOnly} label="With known flaws" onChange={(v) => set({ dvuln: v ? "1" : null })} />
        {filtered ? (
          <button
            type="button"
            onClick={() => {
              setText("");
              set(none(DEP_KEYS));
            }}
            className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]"
          >
            <X className="size-3.5" /> Clear filters
          </button>
        ) : null}
      </div>

      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-3">
        <Panel title="What this commit pulls in" description={all ? `${num(total)} dependencies` : "Reading…"} pad>
          <div className="flex flex-col gap-2.5 pt-1">
            <ShareRow label="Direct (named in a manifest)" n={directN} of={total} color="var(--tone-blue)" icon={<GitBranch className="text-muted-foreground size-3.5 shrink-0" />} />
            <ShareRow label="Transitive (pulled in by others)" n={Math.max(0, total - directN)} of={total} color="var(--tone-blue)" />
            {vulnN === null ? (
              <span className="text-muted-foreground text-[12px]">{vuln.error ? `Flawed dependencies: ${vuln.error}` : "Counting flawed dependencies…"}</span>
            ) : (
              <ShareRow label="With a known flaw" n={vulnN} of={total} color={vulnN ? LEVEL_COLOR.risk : LEVEL_COLOR.good} icon={vulnN ? <ShieldAlert className="text-destructive size-3.5 shrink-0" /> : <CircleCheck className="text-success size-3.5 shrink-0" />} />
            )}
            {devDeps ? <span className="text-muted-foreground text-[12px]">{plural(devDeps, "more dependency has", "more dependencies have")} findings in development tools only, counted apart.</span> : null}
          </div>
        </Panel>
        <Panel title="By ecosystem" description={q.ecosystem ? `Only ${q.ecosystem}` : "Click one to keep only it"} pad>
          {ecoBars.length ? <HBars rows={ecoBars} className="pt-1" /> : <p className="text-muted-foreground py-4 text-[12.5px]">{all ? "No dependencies read." : "Reading…"}</p>}
        </Panel>
        <Panel title="Most findings" description="Click for its findings" pad>
          {worst.length ? (
            <HBars rows={worst} className="pt-1" />
          ) : (
            <p className="text-muted-foreground py-4 text-[12.5px]">{vuln.data ? "No counted finding in a dependency." : vuln.error ? vuln.error : "Reading…"}</p>
          )}
        </Panel>
      </div>

      <Panel title="Dependencies" description={res.loading && !res.error ? "Reading…" : shown ? `${num(rows.length)} of ${num(int(shown.total))} shown` : undefined}>
        {res.error ? <ReadFailed title="Could not list the dependencies" error={res.error} retry={res.reload} className="rounded-none border-0" /> : null}
        {!shown && !res.error ? <Note>Reading the manifests at this commit…</Note> : null}
        {shown && !rows.length ? <Note>{filtered ? "No dependency matches these filters." : "No dependency in this commit's manifests."}</Note> : null}
        {rows.length ? (
          <ScrollStrip className={cn(!res.data && "opacity-60 transition-opacity")}>
            <table className={GRID.table}>
              <thead>
                <tr>
                  <th className={cn(GRID.th, "w-full")}>Package</th>
                  <th className={GRID.th}>Version</th>
                  <th className={cn(GRID.th, "hidden @xl:table-cell")}>Kind</th>
                  <th className={GRID.th}>Findings</th>
                  <th className={cn(GRID.th, "hidden @2xl:table-cell")}>Ecosystem</th>
                  <th className={cn(GRID.th, "hidden @4xl:table-cell")}>Manifest</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((d) => {
                  const k = int(d.findings);
                  return (
                    <tr key={`${d.ecosystem}:${d.name}@${d.version}`} className="hover:bg-muted/30">
                      <td className={cn(GRID.td, "font-mono text-[12px]")}>
                        <span className="block min-w-[12rem] whitespace-normal [overflow-wrap:anywhere]">{d.name}</span>
                      </td>
                      <td className={cn(GRID.td, "text-muted-foreground max-w-[11rem] font-mono text-[11.5px]")}>
                        <span className="block min-w-[9rem] whitespace-normal [overflow-wrap:anywhere]">{d.version || "—"}</span>
                      </td>
                      <td className={cn(GRID.td, "hidden text-[12px] @xl:table-cell")}>{d.direct ? "Direct" : "Transitive"}</td>
                      <td className={GRID.td}>
                        {k ? (
                          <a href={findingsHref(hash, { fq: d.name })} className="inline-flex max-w-[11rem] flex-wrap items-center gap-x-1.5 gap-y-1 py-1 hover:underline">
                            <SevBadge sev={severityKey(d.maxSeverity)} />
                            <span className="font-mono text-[12px] tabular-nums">{num(k)}</span>
                            {d.kev ? <KevMark short /> : null}
                            {d.aside ? null : developmentOnly(d) ? (
                              <span className="text-muted-foreground border-border rounded border px-1 text-[10.5px]">development tools</span>
                            ) : int(d.developmentFindings) ? (
                              <span className="text-muted-foreground text-[10.5px]">{num(int(d.developmentFindings))} in development tools</span>
                            ) : null}
                            {d.aside ? (
                              <span className="text-muted-foreground border-border rounded border px-1 text-[10.5px]" title={`Not counted as an issue: ${d.aside}`}>
                                set aside · {d.aside}
                              </span>
                            ) : null}
                          </a>
                        ) : (
                          <span className="text-muted-foreground inline-flex items-center gap-1 text-[11.5px]">
                            <CircleCheck className="size-3" /> None known
                          </span>
                        )}
                      </td>
                      <td className={cn(GRID.td, "hidden text-[12px] @2xl:table-cell")}>{d.ecosystem}</td>
                      <td className={cn(GRID.td, "text-muted-foreground hidden font-mono text-[11px] @4xl:table-cell")}>
                        {d.paths.slice(0, 2).map((p) => (
                          <a key={p} href={blobHref(here, p)} className="hover:text-foreground mr-1.5 hover:underline">
                            {p}
                          </a>
                        ))}
                        {d.paths.length > 2 ? `+${d.paths.length - 2}` : null}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </ScrollStrip>
        ) : null}
        <MoreFooter m={m} shown={rows.length} total={shown ? int(shown.total) : undefined} size={PAGE} unit="dependencies" />
      </Panel>

      <Panel title="Manifests" description={posture ? `${num(manifests.length)} read at this commit${posture.manifestsTruncated ? " (more not read)" : ""}` : "Reading…"}>
        {manifests.length ? (
          <ScrollStrip>
            <table className={GRID.table}>
              <thead>
                <tr>
                  <th className={cn(GRID.th, "w-full")}>File</th>
                  <th className={GRID.th}>Ecosystem</th>
                  <th className={cn(GRID.th, "text-right")}>Dependencies</th>
                  <th className={cn(GRID.th, "hidden @2xl:table-cell")}>Read</th>
                </tr>
              </thead>
              <tbody>
                {manifests.map((mf) => (
                  <tr key={mf.path} className="hover:bg-muted/30">
                    <td className={cn(GRID.td, "max-w-0 truncate font-mono text-[12px]")}>
                      <a href={blobHref(here, mf.path)} className="hit-lg hover:underline">
                        {mf.path}
                      </a>
                    </td>
                    <td className={cn(GRID.td, "text-[12px]")}>{mf.ecosystem}</td>
                    <td className={cn(GRID.td, "text-right font-mono text-[12px] tabular-nums")}>{num(int(mf.dependencies))}</td>
                    <td className={cn(GRID.td, "hidden text-[12px] @2xl:table-cell")}>
                      {mf.error ? <span className="text-destructive">{mf.error}</span> : <span className="text-success inline-flex items-center gap-1"><CircleCheck className="size-3" /> Parsed</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </ScrollStrip>
        ) : (
          <Note>{posture ? "ahto found no manifest it reads at this commit (go.mod, package-lock.json, Cargo.lock and the like)." : "Reading…"}</Note>
        )}
      </Panel>
    </div>
  );
}
