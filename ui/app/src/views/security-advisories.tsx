// The Security lens's advisories (atlas/prd/0002, chunk 50): the feeds ahto keeps in the lake (OSV, CISA KEV,
// EPSS) searched through SecurityService, with filters in the address, charts over what the search found, the
// table, and one advisory in a drawer (its CVSS vector in words, the KEV entry, the affected ranges, references
// and the commits of it that are in the lake). Every number is ahto's; the page only lays it out.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import { ExternalLink, Search, ShieldAlert, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useLoad } from "../api.ts";
import { Markdown } from "../markdown.tsx";
import { formatCode, withQuery } from "../code-route.ts";
import { CopyButton, FIELD, Facts, GRID, Note, Panel, Seg, SwitchField } from "../parts.tsx";
import { epssBucketRows, int, monthFacets, parseCvss, rangeSpans, safeUrl, severityCounts, severityKey, type SeverityKey, type Span } from "../security-data.ts";
import {
  advisoriesAddress,
  getAdvisory,
  getSources,
  searchAdvisories,
  type Advisory,
  type AdvisoryQuery,
  type GetAdvisoryResponse,
  type GetSourcesResponse,
  type SearchAdvisoriesResponse,
} from "../source.ts";
import { num } from "./lenses.tsx";
import { Columns, Epss, HBars, LEVEL_COLOR, Meter, SevBadge, SeverityBar, SeverityLegend, pctText, type HBar } from "./security-charts.tsx";
import { dayText } from "./workbench.tsx";

// ── The address ─────────────────────────────────────────────────────────────────────────────────────────

/** Fired after a filter rewrites the address in place (replaceState fires no hashchange). */
const QUERY_EVENT = "ahto:query";

/** The lens's query (`?tab=…&q=…&id=…`) and a way to change it. `push` adds a history entry (a tab, an opened
 *  advisory); without it a filter rewrites the address in place, so Back leaves the page rather than undoing
 *  each keystroke. */
export function useHashQuery() {
  const [hash, setHash] = useState(() => location.hash);
  useEffect(() => {
    const on = () => setHash(location.hash);
    addEventListener("hashchange", on);
    addEventListener(QUERY_EVENT, on);
    return () => {
      removeEventListener("hashchange", on);
      removeEventListener(QUERY_EVENT, on);
    };
  }, []);
  const set = useCallback((patch: Record<string, string | null>, push = false) => {
    const next = withQuery(location.hash, patch);
    if (next === location.hash) return;
    if (push) location.hash = next;
    else {
      history.replaceState(history.state, "", next);
      dispatchEvent(new Event(QUERY_EVENT));
    }
  }, []);
  const params = useMemo(() => new URLSearchParams(hash.split("?")[1] ?? ""), [hash]);
  return { hash, params, set };
}

/** A search box's text, written to the address parameter `name` 300 ms after the last key. */
export function useSearchText(name: string, params: URLSearchParams, set: (patch: Record<string, string | null>) => void) {
  const [text, setText] = useState(() => params.get(name) ?? "");
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    const t = setTimeout(() => set({ [name]: text.trim() || null }), 300);
    return () => clearTimeout(t);
  }, [text, set, name]);
  return [text, setText] as const;
}

/** The address of one advisory opened in the drawer over the tab it was picked on (`?…&id=…`). */
export const advisoryHref = (hash: string, id: string) => withQuery(hash, { id });

// ── Reads ───────────────────────────────────────────────────────────────────────────────────────────────

/** One read shared by every part of the page that asks the same thing within a minute (the Overview asks
 *  for the same searches as its tiles); a failed read is forgotten so the next ask tries again. */
const CACHE = new Map<string, { at: number; p: Promise<unknown> }>();
export function cached<T>(key: string, load: () => Promise<T>): Promise<T> {
  const hit = CACHE.get(key);
  if (hit && Date.now() - hit.at < 60_000) return hit.p as Promise<T>;
  const p = load();
  CACHE.set(key, { at: Date.now(), p });
  p.catch(() => {
    if (CACHE.get(key)?.p === p) CACHE.delete(key);
  });
  while (CACHE.size > 120) CACHE.delete(CACHE.keys().next().value as string);
  return p;
}

/** `p`, but rejected with an AbortError as soon as `signal` stops (the shared read goes on for the others). */
export function abortable<T>(p: Promise<T>, signal: AbortSignal): Promise<T> {
  if (signal.aborted) return Promise.reject(new DOMException("The operation was aborted.", "AbortError"));
  return new Promise<T>((ok, fail) => {
    const stop = () => fail(new DOMException("The operation was aborted.", "AbortError"));
    signal.addEventListener("abort", stop, { once: true });
    p.then(ok, fail).finally(() => signal.removeEventListener("abort", stop));
  });
}

/** One SecurityService read named by its address `key` (null `load` asks nothing), shared through `cached`.
 *  `data` is the answer to this very key or null while it loads; `last` keeps the previous answer meanwhile,
 *  so a table can stay in place, dimmed. */
export function useRead<T>(key: string, load: (() => Promise<T>) | null) {
  const r = useLoad((s) => (load ? abortable(cached(key, load), s).then((d) => ({ key, d })) : Promise.resolve(null)), key || "none");
  const fresh = !!r.data && r.data.key === key;
  return { data: fresh && r.data ? r.data.d : null, last: r.data ? r.data.d : null, error: r.error, loading: !fresh };
}

/** SearchAdvisories for `q` (null asks nothing). */
export const useAdvisories = (q: AdvisoryQuery | null) => useRead(q ? advisoriesAddress(q) : "", q ? () => searchAdvisories(q) : null);

/** GetSources: the feeds, their state and size. */
export function useSources() {
  const r = useLoad((s) => abortable(cached("sources", () => getSources()), s), "sources");
  return { data: r.data as GetSourcesResponse | null, error: r.error };
}

/** A table's further pages after the first answer (`first`, `firstNext`) for the question `key`: `rows` is
 *  every row so far, `more()` reads the next page. A new question starts again from its own first page. */
export function useMore<T>(key: string, first: readonly T[] | undefined, firstNext: string, page: (token: string) => Promise<{ rows: T[]; next: string }>) {
  const [m, setM] = useState<{ key: string; rows: T[]; next: string; busy: boolean; error: string | null } | null>(null);
  const extra = m?.key === key ? m : null;
  const rows = useMemo(() => [...(first ?? []), ...(extra?.rows ?? [])], [first, extra]);
  const next = extra ? extra.next : firstNext;
  const more = () => {
    if (!next || extra?.busy) return;
    const base = extra ?? { key, rows: [] as T[], next, busy: false, error: null };
    setM({ ...base, busy: true });
    page(next).then(
      (r) => setM((x) => (x && x.key !== key ? x : { key, rows: [...base.rows, ...r.rows], next: r.next, busy: false, error: null })),
      (e: unknown) => setM((x) => (x && x.key !== key ? x : { ...base, busy: false, error: e instanceof Error ? e.message : "failed" })),
    );
  };
  return { rows, next, busy: !!extra?.busy, error: extra?.error ?? null, more };
}

/** A table's footer: the next page's button and why the last one failed. */
export function MoreFooter({ m, size }: { m: ReturnType<typeof useMore<unknown>>; size: number }) {
  if (!m.next && !m.error) return null;
  return (
    <div className="flex items-center justify-center gap-3 border-t px-3.5 py-2.5">
      {m.error ? <span className="text-destructive text-[12px]">Could not load more: {m.error}</span> : null}
      {m.next ? (
        <button type="button" disabled={m.busy} onClick={m.more} className="hover:bg-muted/50 rounded-md border px-3 py-1 text-[12.5px] disabled:opacity-50">
          {m.busy ? "Loading…" : `Load ${size} more`}
        </button>
      ) : null}
    </div>
  );
}

function useAdvisory(id: string) {
  const r = useLoad((s) => abortable(cached(`advisory:${id}`, () => getAdvisory(id)), s).then((d) => ({ id, d })), `advisory:${id}`);
  return { data: r.data?.id === id ? r.data.d : null, error: r.data?.id === id ? null : r.error };
}

// ── Pieces ──────────────────────────────────────────────────────────────────────────────────────────────

export const ms = (t: Parameters<typeof timestampMs>[0] | undefined) => (t ? timestampMs(t) : undefined);

/** The KEV mark: an icon and the words, never colour alone. */
export function KevMark({ short }: { short?: boolean }) {
  return (
    <span
      title="In CISA's Known Exploited Vulnerabilities catalog: exploited in the wild"
      className="inline-flex items-center gap-1 rounded-md border border-[var(--sev-high)]/40 px-1.5 py-px text-[11px] font-medium whitespace-nowrap text-[var(--sev-high)]"
    >
      <ShieldAlert className="size-3" />
      {short ? "KEV" : "Exploited (KEV)"}
    </span>
  );
}

/** An advisory's id and, when it has another, its CVE. */
export function Ids({ a, href }: { a: Advisory; href: string }) {
  return (
    <span className="flex min-w-0 flex-col gap-1">
      <a href={href} className="truncate font-mono text-[12px] font-medium hover:underline">
        {a.id}
      </a>
      {a.cve && a.cve !== a.id ? <span className="text-muted-foreground truncate font-mono text-[11px]">{a.cve}</span> : null}
    </span>
  );
}

const what = (a: Advisory) => a.packages.slice(0, 3).join(", ") + (a.packages.length > 3 ? ` +${a.packages.length - 3}` : "");

/** A few advisories in a compact list (the Overview's top EPSS and KEV lists): each opens in the drawer. */
export function AdvisoryRows({ rows, hash, empty }: { rows: readonly Advisory[]; hash: string; empty: ReactNode }) {
  if (!rows.length) return <div className="text-muted-foreground px-3.5 py-6 text-center text-[12.5px]">{empty}</div>;
  return (
    <ul className="divide-y">
      {rows.map((a) => {
        const sev = severityKey(a.severity);
        return (
          <li key={a.id}>
            <a href={advisoryHref(hash, a.id)} className="hover:bg-muted/40 flex items-center gap-3 px-3.5 py-2 transition-colors">
              <SevBadge sev={sev} score={a.score} />
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="truncate font-mono text-[12px] font-medium">{a.id}</span>
                  {a.kev ? <KevMark short /> : null}
                </span>
                <span className="text-muted-foreground truncate text-[11.5px]">{a.summary || what(a) || "No summary"}</span>
              </span>
              <span className="flex w-16 shrink-0 justify-end">
                <Epss epss={a.epss} percentile={a.epssPercentile} />
              </span>
            </a>
          </li>
        );
      })}
    </ul>
  );
}

// ── The Advisories tab ──────────────────────────────────────────────────────────────────────────────────

export const SEV_OPTIONS: [string, string, { title?: string }?][] = [
  ["", "Any"],
  ["low", "Low+", { title: "Low or worse" }],
  ["medium", "Medium+", { title: "Medium or worse" }],
  ["high", "High+", { title: "High or critical" }],
  ["critical", "Critical"],
];
const EPSS_OPTIONS: [string, string, { title?: string }?][] = [
  ["", "Any"],
  ["0.1", "≥ 10%", { title: "EPSS 10% or more: likely to be exploited in the next 30 days" }],
  ["0.5", "≥ 50%"],
  ["0.9", "≥ 90%"],
];
/** Whether any filter narrows the search. */
function filtered0(q: { query?: string; ecosystem?: string; severityMin?: string; kevOnly?: boolean; epssMin?: number }): boolean {
  return !!(q.query || q.ecosystem || q.severityMin || q.kevOnly || q.epssMin);
}
const ORDER_OPTIONS: [string, string, { title?: string }?][] = [
  ["epss", "Exploit likelihood", { title: "Highest EPSS first" }],
  ["score", "CVSS", { title: "Highest CVSS base score first" }],
  ["published", "Newest"],
  ["modified", "Updated"],
];
const PAGE = 50;

/** The search the address asks for. */
export function queryFrom(p: URLSearchParams): AdvisoryQuery {
  const epss = Number(p.get("epss") ?? "");
  return {
    query: p.get("q") ?? undefined,
    ecosystem: p.get("eco") ?? undefined,
    severityMin: p.get("sev") ?? undefined,
    kevOnly: p.get("kev") === "1",
    epssMin: epss > 0 && epss < 1 ? epss : undefined,
    order: p.get("order") || "epss",
    pageSize: PAGE,
  };
}

/** The feeds' ecosystems: the repository's own first (`own`, OSV names), then every other feed ahto keeps. */
function ecosystemChoices(own: readonly string[], sources: GetSourcesResponse | null, facets: readonly { value: string }[]) {
  const all = new Set<string>();
  for (const s of sources?.sources ?? []) if (s.name.startsWith("osv:")) all.add(s.name.slice(4));
  for (const f of facets) all.add(f.value);
  const rest = [...all].filter((e) => !own.includes(e)).sort((a, b) => a.localeCompare(b));
  return { own: own.filter((e) => all.has(e) || !all.size), rest };
}

export function AdvisoriesTab({ own }: { own: readonly string[] }) {
  const { hash, params, set } = useHashQuery();
  const q = queryFrom(params);
  const res = useAdvisories(q);
  const shown = res.data ?? res.last;
  const sources = useSources();
  const m = useMore(advisoriesAddress(q), shown?.advisories, res.data?.nextPageToken ?? "", (t) =>
    searchAdvisories({ ...q, pageToken: t }).then((r) => ({ rows: r.advisories, next: r.nextPageToken })),
  );
  const rows = m.rows;

  const [text, setText] = useSearchText("q", params, set);

  const counts = severityCounts(shown?.severities ?? []);
  const total = int(shown?.total);
  const kev = int(shown?.kev);
  const choices = ecosystemChoices(own, sources.data, shown?.ecosystems ?? []);
  const ecoBars: HBar[] = (shown?.ecosystems ?? [])
    .map((f) => ({ name: f.value, n: int(f.count) }))
    .sort((a, b) => b.n - a.n)
    .slice(0, 8)
    .map(({ name, n }) => ({
      key: name,
      label: own.includes(name) ? `${name} · yours` : name,
      value: n,
      strong: own.includes(name),
      tip: `${num(n)} ${n === 1 ? "advisory" : "advisories"} in ${name}${q.ecosystem ? "" : " (click to keep only these)"}`,
      onPick: q.ecosystem ? undefined : () => set({ eco: name }),
    }));
  const noun = filtered0(q) ? "matching advisories" : "advisories";
  const published = monthFacets(shown?.publishedByMonth ?? []);
  const exploited = monthFacets(shown?.kevByMonth ?? []);
  const scored = epssBucketRows(shown?.epssBuckets ?? []);
  const scoredTotal = scored.reduce((s, b) => s + b.n, 0);
  const bandBars: HBar[] = scored.map((b, i) => ({
    key: b.key,
    label: b.label,
    value: b.n,
    strong: i < 2,
    color: i < 2 ? LEVEL_COLOR.risk : undefined,
    tip: `${num(b.n)} ${noun} whose CVE has an EPSS of ${b.label.toLowerCase()} (the chance of exploitation in the next 30 days)`,
  }));
  const filtered = filtered0(q);

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <label className="relative min-w-[14rem] flex-1 @xl:max-w-sm">
          <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <input
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder="CVE, GHSA, package or words"
            aria-label="Search advisories"
            className={cn(FIELD, "h-8 w-full pl-8")}
          />
        </label>
        <select
          aria-label="Ecosystem"
          value={q.ecosystem ?? ""}
          onChange={(e) => set({ eco: e.target.value || null })}
          className={cn(FIELD, "h-8 w-auto max-w-[14rem] pr-7")}
        >
          <option value="">Every ecosystem</option>
          {choices.own.length ? (
            <optgroup label="This repository's">
              {choices.own.map((e) => (
                <option key={e} value={e}>
                  {e}
                </option>
              ))}
            </optgroup>
          ) : null}
          <optgroup label="Other feeds">
            {choices.rest.map((e) => (
              <option key={e} value={e}>
                {e}
              </option>
            ))}
          </optgroup>
        </select>
        <Seg label="Lowest severity" value={q.severityMin ?? ""} options={SEV_OPTIONS} onChange={(v) => set({ sev: v || null })} />
        <Seg label="Lowest EPSS" value={params.get("epss") ?? ""} options={EPSS_OPTIONS} onChange={(v) => set({ epss: v || null })} />
        <SwitchField on={!!q.kevOnly} label="Exploited only (KEV)" onChange={(v) => set({ kev: v ? "1" : null })} />
        {filtered ? (
          <button
            type="button"
            onClick={() => {
              setText("");
              set({ q: null, eco: null, sev: null, kev: null, epss: null });
            }}
            className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[12px]"
          >
            <X className="size-3.5" /> Clear filters
          </button>
        ) : null}
      </div>

      {res.error && !shown ? (
        <Panel title="Advisories" pad>
          <p className="text-[13px]">ahto could not search the advisory feeds: {res.error}</p>
        </Panel>
      ) : null}

      <div className="grid gap-3 @2xl:grid-cols-2 @2xl:[&>:nth-child(3)]:col-span-2 @5xl:[&>:nth-child(3)]:col-span-1 @5xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1.25fr)]">
        <Panel title="Severity" description={shown ? `${num(total)} ${filtered ? "match" : "advisories"}` : "Reading…"} pad>
          <div className={cn("flex flex-col gap-3 pt-1", !res.data && "opacity-60")}>
            <SeverityBar counts={counts} height={14} what={noun} />
            <SeverityLegend counts={counts} onPick={(k: SeverityKey) => (k === "none" || k === "unknown" ? undefined : set({ sev: k }))} />
            <button
              type="button"
              onClick={() => set({ kev: q.kevOnly ? null : "1" })}
              className="hover:bg-muted/50 flex items-center justify-between gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors"
            >
              <span className="flex items-center gap-2 text-[12.5px]">
                <KevMark short />
                {q.kevOnly ? "Showing only exploited" : "Known exploited in the wild"}
              </span>
              <span className="font-mono text-[13px] font-semibold tabular-nums">{num(kev)}</span>
            </button>
          </div>
        </Panel>
        <Panel title="By ecosystem" description={q.ecosystem ? `Only ${q.ecosystem}` : "Top 8"} pad>
          <div className={cn("pt-1", !res.data && "opacity-60")}>
            {ecoBars.length ? <HBars rows={ecoBars} /> : <p className="text-muted-foreground py-4 text-[12.5px]">No ecosystem facet in this answer.</p>}
          </div>
        </Panel>
        <Panel title="Exploit likelihood (EPSS)" description={shown ? `${num(scoredTotal)} of ${num(total)} scored` : "Reading…"} pad>
          <div className={cn("pt-1", !res.data && "opacity-60")}>
            {scoredTotal ? <HBars rows={bandBars} /> : <p className="text-muted-foreground py-4 text-[12.5px]">{shown ? "None of these has an EPSS score." : "Reading…"}</p>}
            {scoredTotal ? <p className="text-muted-foreground pt-2 text-[11.5px]">The chance each CVE is exploited in the next 30 days, from FIRST's EPSS.</p> : null}
          </div>
        </Panel>
      </div>
      <div className="grid gap-3 @2xl:grid-cols-2">
        <Panel title="Published per month" description={shown ? `Last 36 months, ${noun}` : "Reading…"} pad>
          {published.length ? <Columns months={published} what={noun} /> : <p className="text-muted-foreground py-6 text-center text-[12.5px]">{shown ? "No dates in this answer." : "Reading…"}</p>}
        </Panel>
        <Panel title="Added to CISA KEV per month" description={shown ? `${num(kev)} known exploited` : "Reading…"} pad>
          {exploited.length ? (
            <Columns months={exploited} what={`known exploited ${noun}`} color={LEVEL_COLOR.risk} />
          ) : (
            <p className="text-muted-foreground py-6 text-center text-[12.5px]">{shown ? "None known exploited." : "Reading…"}</p>
          )}
        </Panel>
      </div>

      <Panel
        title="Advisories"
        description={shown ? `${num(rows.length)} of ${num(total)} shown` : undefined}
        aside={<Seg small={false} label="Order" value={q.order ?? "epss"} options={ORDER_OPTIONS} onChange={(v) => set({ order: v === "epss" ? null : v })} />}
      >
        {!shown && !res.error ? <Note>Searching the feeds…</Note> : null}
        {shown && !rows.length ? <Note>No advisory matches these filters.</Note> : null}
        {rows.length ? (
          <div className={cn("overflow-x-auto", !res.data && "opacity-60 transition-opacity")}>
            <table className={GRID.table}>
              <thead>
                <tr>
                  <th className={GRID.th}>Severity</th>
                  <th className={GRID.th}>Advisory</th>
                  <th className={cn(GRID.th, "w-full")}>Summary</th>
                  <th className={cn(GRID.th, "hidden text-right @2xl:table-cell")}>EPSS</th>
                  <th className={cn(GRID.th, "hidden @2xl:table-cell")}>Exploited</th>
                  <th className={cn(GRID.th, "hidden text-right @4xl:table-cell")}>Published</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((a) => (
                  <tr key={a.id} className={GRID.row2}>
                    <td className={GRID.td}>
                      <SevBadge sev={severityKey(a.severity)} score={a.score} />
                    </td>
                    <td className={cn(GRID.td, "max-w-[13rem]")}>
                      <Ids a={a} href={advisoryHref(hash, a.id)} />
                    </td>
                    <td className={cn(GRID.td, "max-w-0 whitespace-normal")}>
                      <span className="line-clamp-1 text-[12.5px]">{a.summary || "No summary"}</span>
                      <span className="text-muted-foreground mt-1 line-clamp-1 font-mono text-[11px]">
                        {[a.ecosystems.join(", "), what(a)].filter(Boolean).join(" · ")}
                      </span>
                    </td>
                    <td className={cn(GRID.td, "hidden text-right @2xl:table-cell")}>
                      <Epss epss={a.epss} percentile={a.epssPercentile} />
                    </td>
                    <td className={cn(GRID.td, "hidden @2xl:table-cell")}>{a.kev ? <KevMark short /> : <span className="text-muted-foreground">—</span>}</td>
                    <td className={cn(GRID.td, "text-muted-foreground hidden text-right font-mono text-[11.5px] @4xl:table-cell")}>
                      {ms(a.published) !== undefined ? dayText(ms(a.published) as number) : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}
        <MoreFooter m={m} size={PAGE} />
      </Panel>
    </div>
  );
}

// ── One advisory ────────────────────────────────────────────────────────────────────────────────────────

/** The advisory the address names (`id`), over the page; Esc, the cross or the shade closes it. */
export function AdvisoryDrawer() {
  const { hash, params, set } = useHashQuery();
  const id = params.get("id");
  const close = useCallback(() => set({ id: null }), [set]);
  useEffect(() => {
    if (!id) return;
    const key = (e: KeyboardEvent) => e.key === "Escape" && close();
    addEventListener("keydown", key);
    return () => removeEventListener("keydown", key);
  }, [id, close]);
  if (!id) return null;
  return createPortal(
    <div className="fixed inset-0 z-40 flex justify-end">
      <button type="button" aria-label="Close" onClick={close} className="absolute inset-0 bg-black/30" />
      <aside
        role="dialog"
        aria-label={`Advisory ${id}`}
        className="bg-background step-in relative flex h-full w-full flex-col border-l shadow-2xl sm:w-[min(44rem,94vw)]"
      >
        <header className="flex items-center gap-2 border-b px-4 py-2.5">
          <span className="min-w-0 flex-1 truncate font-mono text-[13px] font-semibold">{id}</span>
          <CopyButton text={id} label="Copy id" />
          <button type="button" autoFocus onClick={close} aria-label="Close" className="hover:bg-muted rounded-md p-1.5">
            <X className="size-4" />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-y-auto">
          <AdvisoryBody id={id} hash={hash} />
        </div>
      </aside>
    </div>,
    document.body,
  );
}

const SECTION = "flex flex-col gap-2 border-b px-4 py-4";
const H = "text-[12px] font-semibold tracking-[0.04em] uppercase text-muted-foreground";

function AdvisoryBody({ id, hash }: { id: string; hash: string }) {
  const r = useAdvisory(id);
  if (r.error) return <Note>ahto could not read {id}: {r.error}</Note>;
  if (!r.data) return <Note>Reading {id}…</Note>;
  const d = r.data;
  const a = d.advisory;
  if (!a) return <Note>ahto has no advisory {id}.</Note>;
  const sev = severityKey(a.severity);
  const cvss = parseCvss(a.vector);
  const published = ms(a.published);
  const modified = ms(a.modified);
  const withdrawn = ms(a.withdrawn);
  return (
    <>
      <section className={SECTION}>
        <div className="flex flex-wrap items-center gap-2">
          <SevBadge sev={sev} score={a.score} />
          {a.kev ? <KevMark /> : null}
          {withdrawn !== undefined ? <span className="text-muted-foreground rounded-md border px-1.5 py-px text-[11px]">Withdrawn {dayText(withdrawn)}</span> : null}
        </div>
        <h2 className="text-[15px] leading-snug font-semibold text-pretty">{a.summary || "No summary"}</h2>
        <Facts
          rows={[
            ["Exploit chance", a.epss !== undefined ? <span className="inline-flex items-center gap-2"><Meter value={a.epss} width={60} /> in 30 days{a.epssPercentile !== undefined ? <span className="text-muted-foreground">· higher than {pctText(a.epssPercentile)} of all scored CVEs</span> : null}</span> : "No EPSS score"],
            ["CVE", a.cve || "—"],
            ["Aliases", a.aliases.length ? a.aliases.join(", ") : "—"],
            ["Ecosystems", a.ecosystems.join(", ") || "—"],
            ["Weakness", a.cwes.length ? a.cwes.join(", ") : "—"],
            ["Published", published !== undefined ? dayText(published) : "—"],
            ["Updated", modified !== undefined ? dayText(modified) : "—"],
            ["Feed", a.feed || "—"],
          ]}
        />
      </section>

      {cvss ? (
        <section className={SECTION}>
          <h3 className={H}>CVSS {cvss.version} vector</h3>
          <div className="grid grid-cols-1 gap-1.5 @xl:grid-cols-2">
            {cvss.metrics.map((m) => (
              <div key={m.key} className={cn("flex items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-[12.5px]", m.worst && "border-[var(--sev-high)]/40")}>
                <span className="text-muted-foreground truncate">{m.name}</span>
                <span className={cn("flex shrink-0 items-center gap-1.5 font-medium", m.worst && "text-[var(--sev-high)]")}>
                  {m.worst ? <span className="size-1.5 rounded-full bg-[var(--sev-high)]" aria-hidden /> : null}
                  {m.text}
                  {m.worst ? <span className="sr-only">(the worst value)</span> : null}
                </span>
              </div>
            ))}
          </div>
          <p className="text-muted-foreground font-mono text-[11px] break-all">{a.vector}</p>
        </section>
      ) : a.vector ? (
        <section className={SECTION}>
          <h3 className={H}>Severity vector</h3>
          <p className="font-mono text-[12px] break-all">{a.vector}</p>
        </section>
      ) : null}

      {d.kevEntry ? (
        <section className={SECTION}>
          <h3 className={H}>CISA KEV entry</h3>
          <Facts
            wrap
            rows={[
              ["Product", [d.kevEntry.vendor, d.kevEntry.product].filter(Boolean).join(" ") || "—"],
              ["Name", d.kevEntry.name || "—"],
              ["Added", d.kevEntry.dateAdded || "—"],
              ["Due", d.kevEntry.dueDate || "—"],
              ["Ransomware", d.kevEntry.ransomware || "—"],
              ["Required action", <span className="font-sans text-[12.5px]">{d.kevEntry.requiredAction || "—"}</span>],
            ]}
          />
          {d.kevEntry.description ? <p className="text-[12.5px] text-pretty">{d.kevEntry.description}</p> : null}
        </section>
      ) : null}

      <Affected rows={d.affected} />
      <References refs={d.references} />
      <Details text={d.details} />

      {d.related.length ? (
        <section className={SECTION}>
          <h3 className={H}>Related</h3>
          <div className="flex flex-wrap gap-1.5">
            {d.related.map((x) => (
              <a key={x} href={advisoryHref(hash, x)} className="hover:bg-muted rounded-md border px-2 py-0.5 font-mono text-[11.5px]">
                {x}
              </a>
            ))}
          </div>
        </section>
      ) : null}

      {d.commits.length ? (
        <section className={SECTION}>
          <h3 className={H}>Commits in the lake</h3>
          <ul className="flex flex-col gap-1">
            {d.commits.map((c) => (
              <li key={`${c.repo}@${c.commit}`} className="flex items-center gap-2 text-[12.5px]">
                <span className="text-muted-foreground w-24 shrink-0 truncate">{c.role || "commit"}</span>
                <a href={formatCode({ view: "commit", repo: c.repo, id: c.commit })} className="min-w-0 truncate font-mono text-[12px] hover:underline">
                  {c.repo} @ {c.commit.slice(0, 12)}
                </a>
              </li>
            ))}
          </ul>
        </section>
      ) : null}
    </>
  );
}

const cut = (type: string, v: string) => (type.toUpperCase() === "GIT" && v.length > 12 ? v.slice(0, 12) : v);

/** A range's span in words: "all < 1.2.3", "≥ 2.0.0 ≤ 2.1.0", "≥ 3.0.0, no fix yet". */
function SpanChip({ s, type }: { s: Span; type: string }) {
  const from = s.from === "0" ? "all" : `≥ ${cut(type, s.from)}`;
  const text =
    s.end === "fixed" ? `${from} · fixed in ${cut(type, s.to)}` : s.end === "last_affected" ? `${from} ≤ ${cut(type, s.to)}` : s.end === "limit" ? `${from} < ${cut(type, s.to)}` : `${from} · no fix`;
  return (
    <span className={cn("rounded-md border px-1.5 py-px font-mono text-[11.5px] whitespace-nowrap", s.end === "open" && "border-[var(--sev-high)]/40 text-[var(--sev-high)]")}>
      {text}
    </span>
  );
}

function Affected({ rows }: { rows: GetAdvisoryResponse["affected"] }) {
  const [all, setAll] = useState(false);
  if (!rows.length) return null;
  const shown = all ? rows : rows.slice(0, 12);
  return (
    <section className={SECTION}>
      <h3 className={H}>Affected ({rows.length})</h3>
      <ul className="flex flex-col gap-2.5">
        {shown.map((x, i) => (
          <li key={`${x.ecosystem}/${x.package}/${i}`} className="flex flex-col gap-1">
            <span className="flex min-w-0 items-baseline gap-2">
              <span className="truncate font-mono text-[12.5px] font-medium">{x.package || x.purl || "—"}</span>
              <span className="text-muted-foreground shrink-0 text-[11.5px]">{x.ecosystem}</span>
              {x.versions.length ? <span className="text-muted-foreground shrink-0 text-[11.5px]">· {num(x.versions.length)} versions listed</span> : null}
            </span>
            {x.ranges.map((r, j) => {
              const spans = rangeSpans(r.events);
              return spans.length ? (
                <span key={j} className="flex flex-wrap items-center gap-1.5">
                  <span className="text-muted-foreground text-[11px] uppercase">{r.type}</span>
                  {spans.map((s, k) => (
                    <SpanChip key={k} s={s} type={r.type} />
                  ))}
                </span>
              ) : null;
            })}
          </li>
        ))}
      </ul>
      {rows.length > shown.length ? (
        <button type="button" onClick={() => setAll(true)} className="text-muted-foreground hover:text-foreground self-start text-[12px]">
          Show {rows.length - shown.length} more
        </button>
      ) : null}
    </section>
  );
}

function References({ refs }: { refs: GetAdvisoryResponse["references"] }) {
  const [open, setOpen] = useState<Record<string, boolean>>({});
  const groups = useMemo(() => {
    const m = new Map<string, { url: string; commit: string }[]>();
    for (const r of refs) {
      const url = safeUrl(r.url);
      if (!url) continue;
      const k = (r.type || "web").toLowerCase();
      m.set(k, [...(m.get(k) ?? []), { url, commit: r.commit }]);
    }
    return [...m.entries()];
  }, [refs]);
  if (!groups.length) return null;
  return (
    <section className={SECTION}>
      <h3 className={H}>References</h3>
      {groups.map(([type, list]) => {
        const shown = open[type] ? list : list.slice(0, 8);
        return (
          <div key={type} className="flex flex-col gap-1">
            <span className="text-muted-foreground text-[11.5px] capitalize">
              {type} · {list.length}
            </span>
            <ul className="flex flex-col gap-0.5">
              {shown.map((r) => (
                <li key={r.url} className="min-w-0">
                  <a href={r.url} target="_blank" rel="noopener noreferrer" className="inline-flex max-w-full items-center gap-1.5 text-[12px] hover:underline">
                    <ExternalLink className="size-3 shrink-0" />
                    <span className="truncate">{r.url.replace(/^https?:\/\//, "")}</span>
                  </a>
                </li>
              ))}
            </ul>
            {list.length > shown.length ? (
              <button type="button" onClick={() => setOpen((o) => ({ ...o, [type]: true }))} className="text-muted-foreground hover:text-foreground self-start text-[12px]">
                +{list.length - shown.length} more
              </button>
            ) : null}
          </div>
        );
      })}
    </section>
  );
}

/** The advisory text up to about `max` characters, cut at the last paragraph break so a list or a fence is not split. */
function cutAt(text: string, max: number): string {
  if (text.length <= max) return text;
  const head = text.slice(0, max);
  const at = head.lastIndexOf("\n\n");
  return `${(at > max / 2 ? head.slice(0, at) : head).trimEnd()} …`;
}

function Details({ text }: { text: string }) {
  const [all, setAll] = useState(false);
  if (!text.trim()) return null;
  const long = text.length > 1400;
  return (
    <section className={SECTION}>
      <h3 className={H}>Details</h3>
      <Markdown text={long && !all ? cutAt(text, 1400) : text} front="hide" breaks className="md-compact" />
      {long ? (
        <button type="button" onClick={() => setAll((v) => !v)} className="text-muted-foreground hover:text-foreground self-start text-[12px]">
          {all ? "Show less" : "Show all"}
        </button>
      ) : null}
    </section>
  );
}

export type { SearchAdvisoriesResponse };
