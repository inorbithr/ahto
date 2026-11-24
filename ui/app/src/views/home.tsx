// Home: the lake at a glance (atlas/prd/0002-ahto-ui-code-browser.md, "The lake pages"; design canvas boards
// Welcome and Home). An empty lake shows Welcome: what ahto does and how to add the first repository. A
// lake with repositories shows its totals, questions that open in Query, each repository as a card, the
// lenses, the files changed most, the latest changes and the people. Every number comes from the lake
// (lake-data.ts, read once by useLake). Rewritten on 2026-11-24; it was the gateway's health page, which
// is now Settings › About and system.
import { cn } from "@inorbithr/ui/frame/cn";
import { Building2, Database, GitBranch, Lock, Play, Plus, Shapes, ShieldCheck, TerminalSquare } from "lucide-react";
import { type FormEvent, type ReactNode, useState } from "react";
import { formatCode, overviewOf, sqlHref } from "../code-route.ts";
import { bytesText } from "../format.ts";
import { commitsIn, hotSpotsOf, latestOf, peopleOf, sizeOf, totalsOf, type RepoLake } from "../lake-data.ts";
import { Avatar, EYEBROW, Note } from "../parts.tsx";
import { refreshSource } from "../source.ts";
import { useReload } from "../pages.tsx";
import { BTN, BTN_PRI, CHIP, Faces, RepoState, Seg, Spark, kindOf, openAdd, plural, useLake } from "./lake.tsx";
import { dayText, shortName } from "./workbench.tsx";

/** A small public repository to try ahto on. */
const EXAMPLE = "https://github.com/golang/example.git";
const monthShort = (ms: number) => new Date(ms).toLocaleDateString("en", { month: "short", year: "numeric", timeZone: "UTC" });
const CARD = "bg-card rounded-xl border";

export function HomePage() {
  const lake = useLake();
  useReload(refreshSource, "Read the lake again");
  if (lake.error) return <Note>The lake did not answer: {lake.error}</Note>;
  if (!lake.data) return <Note>Reading the lake…</Note>;
  return lake.data.length ? <Filled repos={lake.data} /> : <Welcome />;
}

// ── Welcome: the empty lake ─────────────────────────────────────────────────

const STEPS: [string, string][] = [
  ["Add a repository", "A Git URL or a folder. Private repositories use the Git sign-in you already have."],
  ["ahto reads its history", "Every commit, file and author goes into the lake, kept in DuckDB on this machine."],
  ["Look and ask", "History, City, Query, Security and Canvas all read the same lake."],
];

function Welcome() {
  const [kind, setKind] = useState<"url" | "folder">("url");
  const [source, setSource] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    openAdd(source.trim());
  };
  return (
    <div className="min-h-full bg-[radial-gradient(900px_420px_at_50%_-80px,color-mix(in_oklab,var(--tone-blue)_22%,transparent)_0%,transparent_70%)]">
      <div className="mx-auto flex max-w-[860px] flex-col items-center gap-[22px] px-6 pt-16 pb-8 text-center">
        <Logo />
        <div>
          <h1 className="text-[30px] leading-[1.15] font-semibold tracking-[-0.025em] text-balance sm:text-[34px]">See everything your code went through</h1>
          <p className="text-muted-foreground mx-auto mt-3 max-w-[620px] text-[15px] leading-[1.55] text-pretty">
            ahto reads a Git repository from its first commit and keeps every change, file and person in a lake on this machine. Then you can travel its
            history, walk it as a city and ask it questions.
          </p>
        </div>

        <form onSubmit={submit} className={cn(CARD, "flex w-full flex-col gap-3.5 p-[18px] text-left")}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[14px] font-semibold">Add your first repository</span>
            <Seg
              value={kind}
              onChange={setKind}
              label="Where the repository is"
              options={[
                ["url", "Git URL"],
                ["folder", "Folder on this Mac"],
              ]}
            />
          </div>
          <div className="flex flex-col gap-2.5 sm:flex-row">
            <input
              value={source}
              onChange={(e) => {
                setSource(e.target.value);
                if (e.target.value.trim()) setKind(kindOf(e.target.value));
              }}
              placeholder={kind === "url" ? "https://github.com/owner/repository.git" : "/Users/you/code/repository"}
              aria-label={kind === "url" ? "Repository URL" : "Folder"}
              autoFocus
              className="bg-background focus:border-foreground/40 focus:ring-ring/30 h-[42px] min-w-0 flex-1 rounded-lg border px-3.5 font-mono text-[13.5px] outline-none focus:ring-3"
            />
            <button type="submit" className={cn(BTN_PRI, "h-[42px] px-[18px]")}>
              Add repository
            </button>
          </div>
          <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
            <span className="text-muted-foreground">No repository at hand?</span>
            <button type="button" onClick={() => openAdd(EXAMPLE)} className={CHIP}>
              <Play className="size-3" /> Try golang/example
            </button>
            <span className="text-muted-foreground">a small public repository</span>
          </div>
        </form>

        <ol className="grid w-full gap-3 sm:grid-cols-3">
          {STEPS.map(([title, text], i) => (
            <li key={title} className="bg-muted/30 flex flex-col gap-1.5 rounded-xl border p-4 text-left">
              <span className="grid size-6 place-items-center rounded-full border font-mono text-[11px]">{i + 1}</span>
              <b className="font-semibold">{title}</b>
              <span className="text-muted-foreground text-[12.5px] leading-normal">{text}</span>
            </li>
          ))}
        </ol>

        <p className="text-muted-foreground flex items-center gap-2 text-[12px]">
          <Lock className="size-3.5 text-[var(--tone-green)]" /> The lake lives on this machine. Nothing is sent anywhere unless you connect it.
        </p>
      </div>
    </div>
  );
}

/** The ahto mark, as the top bar draws it. */
function Logo() {
  return (
    <svg width="56" height="56" viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <circle cx="18.8" cy="17.3" r="8.7" stroke="currentColor" strokeWidth="2.2" />
      <rect x="3.7" y="9.8" width="2.8" height="17.5" rx="1.4" fill="currentColor" />
      <circle cx="5.1" cy="6.8" r="1.9" fill="#FF9E1B" />
    </svg>
  );
}

// ── Home: a lake with repositories ──────────────────────────────────────────

/** A heading over a column, with a link at its end: the design's `.h`. */
function Head({ children, href, link }: { children: ReactNode; href?: string; link?: string }) {
  return (
    <p className={cn(EYEBROW, "flex items-center justify-between")}>
      <span>{children}</span>
      {href ? (
        <a href={href} className="hover:text-foreground normal-case tracking-normal">
          {link}
        </a>
      ) : null}
    </p>
  );
}

const quote = (s: string) => `'${s.replace(/'/g, "''")}'`;

/** Questions that open in Query, written from this lake: the year of its last change, its busiest file. */
function questionsOf(repos: RepoLake[], last?: number): [string, string][] {
  const year = new Date(last ?? Date.now()).getUTCFullYear();
  const hot = hotSpotsOf(repos, 1)[0]?.path;
  const out: [string, string][] = [
    [
      `Who changed the most files in ${year}?`,
      `SELECT author_name AS person, count(DISTINCT path) AS files FROM path_changes WHERE year(to_timestamp(author_ts)) = ${year} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`,
    ],
  ];
  if (hot)
    out.push([
      `Which files change together with ${hot.split("/").pop()}?`,
      `WITH c AS (SELECT DISTINCT commit_oid FROM changes WHERE path = ${quote(hot)}) SELECT path, count(DISTINCT commit_oid) AS together FROM changes WHERE commit_oid IN (SELECT commit_oid FROM c) AND path <> ${quote(hot)} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`,
    ]);
  out.push(
    [
      "Which files have been quiet longest?",
      "SELECT path, max(to_timestamp(author_ts))::DATE AS last_change FROM path_changes GROUP BY path HAVING arg_max(status, author_ts) <> 'D' ORDER BY last_change, path LIMIT 30",
    ],
    [
      "Busiest month ever",
      "SELECT strftime(to_timestamp(author_ts), '%Y-%m') AS month, count(*) AS changes, count(DISTINCT author_email) AS people FROM commits GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 12",
    ],
  );
  return out;
}

function Filled({ repos }: { repos: RepoLake[] }) {
  const t = totalsOf(repos);
  const people = peopleOf(repos);
  const latest = latestOf(repos, 6);
  const hot = hotSpotsOf(repos, 5);
  // Query reads the whole lake; it opens at the repository changed last.
  const at = latest[0]?.repo ?? repos[0].repo;
  const [sql, setSql] = useState("");
  const ask = (e: FormEvent) => {
    e.preventDefault();
    if (sql.trim()) location.hash = sqlHref(at, sql.trim()).replace(/^#/, "");
  };
  const line = [
    plural(t.repos, "repository", "repositories"),
    `${plural(t.changes, "change")}${t.people !== null ? ` by ${plural(t.people, "person", "people")}` : ""}${t.first ? ` since ${dayText(t.first)}` : ""}`,
    t.last ? `last change ${dayText(t.last)}${t.lastBy ? ` by ${t.lastBy}` : ""}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const top = people?.[0]?.commits ?? 1;
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="min-w-0">
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1.5 text-[24px] font-semibold tracking-[-0.02em] text-balance">Everything your code went through, in one place you can ask</h1>
          <p className="text-muted-foreground mt-1.5 text-[13.5px]">{line}</p>
        </div>
        <div className="flex shrink-0 gap-2">
          <a href="#/code" className={BTN}>
            All repositories
          </a>
          <button type="button" onClick={() => openAdd()} className={BTN_PRI}>
            <Plus /> Add repository
          </button>
        </div>
      </div>

      <form onSubmit={ask} className={cn(CARD, "flex flex-col gap-3 px-[18px] py-4")}>
        <label className="bg-background focus-within:border-foreground/40 flex h-[46px] items-center gap-2.5 rounded-lg border px-3.5">
          <TerminalSquare className="size-[18px] shrink-0 text-[var(--brand-amber)]" />
          <input
            value={sql}
            onChange={(e) => setSql(e.target.value)}
            placeholder="Ask the lake in SQL: SELECT author_name, count(*) FROM commits GROUP BY 1 …"
            aria-label="Ask the lake in SQL"
            className="min-w-0 flex-1 bg-transparent font-mono text-[13px] outline-none"
          />
          <kbd className="text-muted-foreground rounded border px-1.5 font-mono text-[11px]">↵</kbd>
        </label>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-muted-foreground mr-0.5 text-[12px]">Try</span>
          {questionsOf(repos, t.last).map(([q, s]) => (
            <a key={q} href={sqlHref(at, s)} className={CHIP}>
              {q}
            </a>
          ))}
        </div>
      </form>

      <div className="grid gap-4 lg:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-2.5">
          <Head href="#/code" link="See all">
            Repositories
          </Head>
          <div className="grid gap-3 sm:grid-cols-2">
            {repos.slice(0, 3).map((r) => (
              <RepoCard key={r.repo} r={r} />
            ))}
            <button
              type="button"
              onClick={() => openAdd()}
              className="text-muted-foreground hover:border-foreground/30 flex flex-col justify-center gap-2 rounded-xl border border-dashed px-4 py-3.5 text-left transition-colors"
            >
              <span className="text-foreground grid size-8 place-items-center rounded-lg border">
                <Plus className="size-4" />
              </span>
              <span className="text-foreground font-semibold">Add a repository</span>
              <span className="text-[12px] leading-normal">A Git URL or a folder on this machine. ahto reads its whole history into the lake.</span>
            </button>
          </div>

          <Head>Look at it another way</Head>
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 xl:grid-cols-5">
            {LENS_TILES.map(([id, name, text, icon]) => (
              <a key={id} href={`#/${id}`} className={cn(CARD, "hover:border-foreground/25 flex flex-col gap-1.5 p-3 transition-colors")}>
                <span className="bg-muted/50 grid size-7 place-items-center rounded-md border">{icon}</span>
                <b className="font-semibold">{name}</b>
                <span className="text-muted-foreground text-[12px] leading-[1.45]">{text}</span>
              </a>
            ))}
          </div>

          {hot.length ? (
            <div className={cn(CARD, "mt-2 px-4 py-3.5")}>
              <div className="mb-2.5">
                <Head>{repos.length > 1 ? "Hot spots across the lake" : "Hot spots"}</Head>
              </div>
              <ul className="flex flex-col gap-2">
                {hot.map((f) => {
                  const cut = f.path.lastIndexOf("/") + 1;
                  return (
                    <li key={f.repo + f.path}>
                      <a
                        href={formatCode({ view: "blob", repo: f.repo, ref: "HEAD", path: f.path })}
                        title={`${f.path} in ${shortName(f.repo)}: ${plural(f.commits, "change")}${f.authors ? ` by ${plural(f.authors, "person", "people")}` : ""}`}
                        className="group flex items-center gap-3"
                      >
                        <span className="w-[42%] truncate font-mono text-[12px] group-hover:underline">
                          <span className="text-muted-foreground">{f.path.slice(0, cut)}</span>
                          {f.path.slice(cut)}
                        </span>
                        <Bar value={f.commits / hot[0].commits} />
                        <span className="w-7 text-right font-mono text-[12px]">{f.commits}</span>
                        <span className="text-muted-foreground w-16 text-right font-mono text-[11px]">{f.authors ? plural(f.authors, "person", "people") : ""}</span>
                      </a>
                    </li>
                  );
                })}
              </ul>
            </div>
          ) : null}
        </div>

        <div className="flex min-w-0 flex-col gap-2.5">
          <Head href={`#/history`} link="History">
            Lately
          </Head>
          <div className={cn(CARD, "px-4 py-3.5")}>
            {latest.length ? (
              <ul className="flex flex-col gap-3">
                {latest.map((c) => (
                  <li key={c.repo + c.commit}>
                    <a href={formatCode({ view: "commit", repo: c.repo, id: c.commit })} className="group flex gap-2.5">
                      <Avatar name={c.author} />
                      <span className="flex min-w-0 flex-col gap-px">
                        <span className="leading-[1.4] group-hover:underline">{c.subject}</span>
                        <span className="text-muted-foreground text-[11.5px]">
                          {c.author} · <span className="font-mono">{c.commit.slice(0, 7)}</span> · {dayText(c.time)}
                          {repos.length > 1 ? ` · ${shortName(c.repo)}` : ""}
                        </span>
                      </span>
                    </a>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-muted-foreground text-[12.5px]">No changes in the lake yet.</p>
            )}
          </div>

          <div className="mt-2">
            <Head>
              People{" "}
              {people ? <span className="ml-1 tracking-normal normal-case">{people.length.toLocaleString("en")} in all</span> : null}
            </Head>
          </div>
          <div className={cn(CARD, "px-4 py-3.5")}>
            {people?.length ? (
              <ul className="flex flex-col gap-2">
                {people.slice(0, 6).map((p) => (
                  <li key={p.email || p.name} className="flex items-center gap-2.5" title={`${p.name}: ${plural(p.commits, "change")}`}>
                    <Avatar name={p.name} />
                    <span className="w-36 truncate">{p.name}</span>
                    <Bar value={p.commits / top} />
                    <span className="text-muted-foreground w-8 text-right font-mono text-[12px]">{p.commits}</span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-muted-foreground text-[12.5px]">The lake has not listed its people yet.</p>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

const LENS_TILES: [string, string, string, ReactNode][] = [
  ["history", "History", "Every change as a graph, with its diff.", <GitBranch className="size-4 text-[var(--tone-blue)]" />],
  ["query", "Query", "Ask the lake in SQL and see the rows.", <Database className="size-4 text-[var(--brand-amber)]" />],
  ["city", "City", "The code as a city you travel through time.", <Building2 className="size-4 text-[var(--tone-violet)]" />],
  ["security", "Security", "Known vulnerabilities and upkeep.", <ShieldCheck className="size-4 text-[var(--tone-green)]" />],
  ["canvas", "Canvas", "Pin files, people and commits on a board.", <Shapes className="size-4" />],
];

/** A share of the largest, as the design's thin bar. */
function Bar({ value }: { value: number }) {
  return (
    <span className="bg-muted h-1.5 flex-1 overflow-hidden rounded-full">
      <span className="block h-full rounded-full bg-[var(--tone-blue)]" style={{ width: `${Math.max(2, Math.min(1, value) * 100)}%` }} />
    </span>
  );
}

/** A repository as the design's card: its changes over the last 36 months, its people and what it holds. */
function RepoCard({ r }: { r: RepoLake }) {
  const months = r.months.slice(-36);
  const people = r.people ?? [];
  return (
    <a href={overviewOf(r.repo)} className={cn(CARD, "hover:border-foreground/25 flex min-w-0 flex-col gap-2.5 px-4 py-3.5 transition-colors")}>
      <span className="flex items-center gap-2">
        <span className="truncate text-[14px] font-semibold">{shortName(r.repo)}</span>
        <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11.5px]">{r.error ? "" : plural(commitsIn(r.months), "change")}</span>
      </span>
      {months.length ? (
        <>
          <Spark values={months.map((m) => m.commits)} className="h-8" />
          <span className="text-muted-foreground flex justify-between font-mono text-[11px]">
            <span>{monthShort(months[0].start)}</span>
            <span>last {months.length} months</span>
            <span>{monthShort(months[months.length - 1].start)}</span>
          </span>
        </>
      ) : null}
      <span className="flex items-center gap-2.5 text-[12px]">
        {r.people ? <Faces names={people.slice(0, 4).map((p) => p.name)} total={people.length} /> : null}
        <RepoState r={r} />
        <span className="text-muted-foreground ml-auto truncate font-mono text-[11px]">
          {r.error ? "" : `${plural(r.filesTotal, "file")} · ${r.cut ? "≥ " : ""}${bytesText(sizeOf(r.files))}`}
        </span>
      </span>
    </a>
  );
}
