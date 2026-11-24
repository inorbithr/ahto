// The code browser's file page (atlas/prd/0002-ahto-ui-code-browser.md, "A file page"), laid out as the
// design's File screen: a strip of the files opened in this repository, a row with where the file is and its
// size, then the text full height, highlighted read-only with eye's highlighter (code.tsx). Line numbers
// select `#L10` or `#L10-L20`. The file's facts, life and co-changes are in the workbench's Inspector, its
// outline in the left panel. Written for ahto on 2026-11-23.
//
// A binary file, or one too large to read in the tab, shows its size and a download link. A long text
// shows its first CUT_LINES lines and a "Show all" button; the selected lines are always shown.
import { cn } from "@inorbithr/ui/frame/cn";
import { Download, History, Link2, X } from "lucide-react";
import { Fragment, useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { useLoad } from "../api.ts";
import { codeLines, fileLang } from "../code-highlight.ts";
import { formatCode, parentsOf, pickLines, type Lines } from "../code-route.ts";
import { Pieces, useLanguage } from "../code.tsx";
import { bytesText, textLines } from "../format.ts";
import { Markdown } from "../markdown.tsx";
import { Note } from "../parts.tsx";
import { commitOf, getFile, getText, listHistory, rawHref, type GetFileResponse } from "../source.ts";
import { langTone, languageOf, outlineOf } from "../workbench-data.ts";
import { linesText, useCodeReload, useSourceLoad } from "./code.tsx";

/** Above this the text is not fetched into the tab: download it instead. */
const READ_MAX = 4 << 20;
/** Above this the text is drawn plain: colouring it would hold the tab too long. */
const COLOUR_MAX = 1 << 20;
/** A longer text shows this many lines until "Show all". */
const CUT_LINES = 2000;
/** The tab strip keeps this many files per repository. */
const TABS = 8;

export type Loaded = { commit: string; file: GetFileResponse; text: string | null };

/** A file at a ref and its text when it is text and small enough. GetFile and the raw text are kept, so the
 *  page, the outline and the inspector share one read. */
export async function readFile(repo: string, at: string, path: string): Promise<Loaded> {
  const commit = await commitOf(repo, at);
  const file = await getFile(repo, commit, path);
  const e = file.entry;
  const readable = !!file.rawUrl && !e?.binary && e?.kind !== "gitlink" && Number(e?.size ?? 0) <= READ_MAX;
  return { commit, file, text: readable ? await getText(file.rawUrl) : null };
}

/** The design's small language mark on a tab. */
const BADGE: Record<string, string> = {
  markdown: "md", javascript: "js", typescript: "ts", python: "py", shell: "sh", makefile: "mk",
  gomod: "mod", gosum: "sum", text: "txt", yaml: "yml", gotmpl: "tmpl", html: "html", css: "css", go: "go",
};
export const langBadge = (lang: string) => BADGE[lang] ?? lang.slice(0, 4);

/** The files opened in each repository, in the order they were opened, for this tab's life. */
const opened = new Map<string, string[]>();

const BTN =
  "inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-[12.5px] whitespace-nowrap transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-45 disabled:hover:bg-transparent [&>svg]:size-3.5";

export function FileView({ repo, rev, path, lines }: { repo: string; rev: string; path: string; lines?: Lines }) {
  const at = rev || "HEAD";
  const load = useSourceLoad(() => readFile(repo, at, path), `${repo}\u0000${at}\u0000${path}`);
  useCodeReload(repo);
  const d = load.data;
  const md = /\.(md|markdown|mdown)$/i.test(path);
  const [rendered, setRendered] = useState(true);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Tabs repo={repo} at={at} path={path}>
        <Controls repo={repo} at={at} path={path} d={d} md={md && d?.text != null} rendered={rendered} flip={() => setRendered((r) => !r)} />
      </Tabs>
      <Meta repo={repo} at={at} path={path} d={d} />
      <div className="bg-background min-h-0 flex-1 overflow-auto">
        {load.error ? (
          <Note>{load.error}</Note>
        ) : !d ? (
          <Note>Reading the file…</Note>
        ) : (
          <Body repo={repo} at={at} path={path} d={d} lines={lines} rendered={md && rendered} />
        )}
      </div>
    </div>
  );
}

/** The files opened in this repository; × closes one and, if it is this file, opens its neighbour. */
function Tabs({ repo, at, path, children }: { repo: string; at: string; path: string; children: ReactNode }) {
  const [list, setList] = useState(() => {
    const l = opened.get(repo) ?? [];
    const n = l.includes(path) ? l : [...l, path].slice(-TABS);
    opened.set(repo, n);
    return n;
  });
  const href = (p: string) => formatCode({ view: "blob", repo, ref: at, path: p });
  const close = (p: string) => (ev: MouseEvent) => {
    ev.preventDefault();
    const n = list.filter((x) => x !== p);
    opened.set(repo, n);
    setList(n);
    if (p !== path) return;
    const next = n[Math.min(list.indexOf(p), n.length - 1)];
    location.hash = next ? href(next) : formatCode({ view: "tree", repo, ref: at, path: parentsOf(p).at(-1) ?? "" });
  };
  return (
    <div className="bg-card flex h-10 shrink-0 items-stretch border-b">
      <div role="tablist" aria-label="Open files" className="flex min-w-0 flex-1 items-stretch overflow-x-auto">
        {list.map((p) => {
          const on = p === path;
          const lang = languageOf(p);
          return (
            <a
              key={p}
              role="tab"
              aria-selected={on}
              href={href(p)}
              title={p}
              className={cn(
                "group relative flex shrink-0 items-center gap-2 border-r pr-2 pl-3.5 font-mono text-[12.5px]",
                on ? "bg-background text-foreground font-semibold" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {on ? <span className="bg-foreground/80 absolute inset-x-0 top-0 h-[2px]" /> : null}
              <span className="text-[11px] font-semibold" style={{ color: langTone(lang) }}>
                {langBadge(lang)}
              </span>
              {p.split("/").pop()}
              <button
                type="button"
                onClick={close(p)}
                aria-label={`Close ${p}`}
                className={cn("hover:bg-accent flex size-5 items-center justify-center rounded", on ? "opacity-70" : "opacity-0 group-hover:opacity-70")}
              >
                <X className="size-3" />
              </button>
            </a>
          );
        })}
      </div>
      <div className="flex shrink-0 items-center gap-1.5 px-3">{children}</div>
    </div>
  );
}

/** Blame, Heat, Diff to previous, History, Source or Rendered, Download. Blame and Heat wait for GetBlame;
 *  Diff waits for the file's history. */
function Controls(p: { repo: string; at: string; path: string; d?: Loaded | null; md: boolean; rendered: boolean; flip: () => void }) {
  const { repo, at, path, d } = p;
  const h = useLoad(
    () => (d ? listHistory(repo, d.commit, path, "", 1) : Promise.resolve(null)),
    `${repo}\u0000${d?.commit ?? ""}\u0000${path}\u0000last`,
  );
  const last = h.data?.commits[0];
  const blame = "Blame needs GetBlame, which this gateway does not serve yet";
  return (
    <>
      <button type="button" className={BTN} disabled title={blame}>
        Blame
      </button>
      <button type="button" className={BTN} disabled title={`Heat ${blame.slice(6)}`}>
        Heat
      </button>
      {last ? (
        <a className={BTN} href={formatCode({ view: "commit", repo, id: last.commit })} title={`The last change to this file: ${last.subject}`}>
          Diff to previous
        </a>
      ) : (
        <button type="button" className={BTN} disabled title={h.data ? "This file's history is not in the lake yet" : "Reading the history…"}>
          Diff to previous
        </button>
      )}
      <a className={BTN} href={formatCode({ view: "commits", repo, ref: at, path })} title="Every commit that changed this file">
        <History />
        History
      </a>
      {p.md ? (
        <button type="button" className={BTN} onClick={p.flip} aria-pressed={!p.rendered}>
          {p.rendered ? "Source" : "Rendered"}
        </button>
      ) : null}
      {d?.file.rawUrl ? (
        <a className={BTN} href={rawHref(d.file.rawUrl)} download={d.file.entry?.name || undefined} title="Download the bytes from /raw" aria-label="Download">
          <Download />
        </a>
      ) : null}
    </>
  );
}

/** Where the file is (each folder a link), its lines, size and what it declares; who changed it most. */
function Meta({ repo, at, path, d }: { repo: string; at: string; path: string; d?: Loaded | null }) {
  const parts = path.split("/");
  const e = d?.file.entry;
  const lang = languageOf(path, e?.language);
  const pkg = useMemo(() => (d?.text != null && lang === "go" ? outlineOf(d.text.slice(0, 20000), "go").find((s) => s.kind === "pkg") : undefined), [d, lang]);
  const facts = [
    e?.lines !== undefined && !e.binary ? linesText(e.lines) : "",
    e?.size !== undefined ? bytesText(Number(e.size)) : "",
    pkg ? `package ${pkg.name}` : e?.language || "",
  ].filter(Boolean);
  const tree = (p: string) => formatCode({ view: "tree", repo, ref: at, path: p });
  return (
    <div className="bg-background flex h-9 shrink-0 items-center gap-4 border-b px-4 text-[12.5px]">
      <nav aria-label="Path" className="flex min-w-0 items-center gap-1.5 truncate">
        <a className="text-muted-foreground hover:text-foreground" href={tree("")}>
          {repo.replace(/^github\.com\//, "")}
        </a>
        {parts.map((name, i) => (
          <Fragment key={i}>
            <span className="text-muted-foreground/50">/</span>
            {i < parts.length - 1 ? (
              <a className="text-muted-foreground hover:text-foreground" href={tree(parts.slice(0, i + 1).join("/"))}>
                {name}
              </a>
            ) : (
              <span className="font-mono font-semibold">{name}</span>
            )}
          </Fragment>
        ))}
      </nav>
      {facts.length ? <span className="text-muted-foreground shrink-0">{facts.join(" · ")}</span> : null}
      {d?.file.owners.length ? (
        <span className="ml-auto flex min-w-0 items-center gap-3 truncate">
          {d.file.owners.slice(0, 2).map((o, i) => (
            <span key={o.email || o.name} className="flex items-center gap-1.5" title={o.email}>
              <span className="size-2 rounded-full" style={{ background: i ? "var(--tone-red)" : "var(--tone-teal)" }} />
              {o.name || o.email} <span className="text-muted-foreground">{Number(o.commits)} commits</span>
            </span>
          ))}
        </span>
      ) : null}
    </div>
  );
}

/** Why there is no text to draw, or the text: rendered Markdown, or the lines. */
function Body({ repo, at, path, d, lines, rendered }: { repo: string; at: string; path: string; d: Loaded; lines?: Lines; rendered: boolean }) {
  const e = d.file.entry;
  if (e?.kind === "gitlink") return <Note>A submodule at commit {e.oid}. Its files are not in this repository.</Note>;
  if (d.text == null)
    return (
      <Note>
        {e?.binary ? "A binary file" : "A file too large to show here"}
        {e?.size !== undefined ? `, ${bytesText(Number(e.size))}` : ""}.{" "}
        {d.file.rawUrl ? (
          <a className="underline underline-offset-2" href={rawHref(d.file.rawUrl)} download={e?.name || undefined}>
            Download it
          </a>
        ) : null}
      </Note>
    );
  if (rendered)
    return (
      <div className="mx-auto max-w-[860px] px-8 py-6">
        <Markdown text={d.text} at={{ repo, ref: at, path }} line={lines?.from} />
      </div>
    );
  return (
    <>
      {e?.kind === "symlink" && e.symlinkTarget ? (
        <p className="text-muted-foreground flex items-center gap-1.5 border-b px-4 py-2 text-[12.5px]">
          <Link2 className="size-3.5" />A symbolic link to <span className="font-mono">{e.symlinkTarget}</span>
        </p>
      ) : null}
      <Code key={d.commit} repo={repo} at={at} path={path} text={d.text} lines={lines} />
    </>
  );
}

/** The lines with their numbers. A number is a link to its `#L`; shift extends the selection. */
function Code({ repo, at, path, text, lines }: { repo: string; at: string; path: string; text: string; lines?: Lines }) {
  const all = useMemo(() => textLines(text), [text]);
  const [full, setFull] = useState(false);
  const shown = full || all.length <= CUT_LINES ? all.length : Math.max(CUT_LINES, lines ? Math.min(lines.to, all.length) : 0);
  const lang = text.length <= COLOUR_MAX ? fileLang(path) : null;
  const ready = useLanguage(lang);
  const pieces = useMemo(() => codeLines(all.slice(0, shown).join("\n"), lang), [all, shown, lang, ready]);
  const box = useRef<HTMLDivElement>(null);
  // A selection that came with the address (not from a click here) scrolls into view.
  const clicked = useRef(false);
  useEffect(() => {
    if (!lines) return;
    if (clicked.current) {
      clicked.current = false;
      return;
    }
    box.current?.querySelector(`[data-line="${lines.from}"]`)?.scrollIntoView({ block: "center" });
  }, [lines?.from, lines?.to]);
  const pick = (n: number) => (ev: MouseEvent<HTMLAnchorElement>) => {
    if (ev.metaKey || ev.ctrlKey || ev.altKey) return;
    ev.preventDefault();
    clicked.current = true;
    location.hash = formatCode({ view: "blob", repo, ref: at, path, lines: pickLines(lines, n, ev.shiftKey) });
  };
  const width = `${String(all.length).length + 1}ch`;
  return (
    <div ref={box} className="py-2.5">
      <pre className="min-w-max font-mono text-[13px] leading-[19px]">
        {pieces.map((line, i) => {
          const n = i + 1;
          const on = !!lines && n >= lines.from && n <= lines.to;
          return (
            <div key={n} data-line={n} id={`L${n}`} className={cn("flex", on ? "bg-accent" : "bg-background")}>
              <a
                href={formatCode({ view: "blob", repo, ref: at, path, lines: { from: n, to: n } })}
                onClick={pick(n)}
                aria-label={`Line ${n}`}
                className={cn("sticky left-0 shrink-0 bg-inherit pr-4 pl-4 text-right select-none hover:text-foreground", on ? "text-foreground" : "text-muted-foreground/55")}
                style={{ minWidth: `calc(${width} + 2rem)` }}
              >
                {n}
              </a>
              <span className="pr-6 whitespace-pre">
                <Pieces line={line} />
                {line.length ? null : " "}
              </span>
            </div>
          );
        })}
      </pre>
      {shown < all.length ? (
        <div className="flex items-center justify-between gap-3 border-t px-4 pt-2.5 text-[12.5px]">
          <span className="text-muted-foreground">
            Showing {shown.toLocaleString("en")} of {all.length.toLocaleString("en")} lines.
          </span>
          <button type="button" className={BTN} onClick={() => setFull(true)}>
            Show all
          </button>
        </div>
      ) : null}
    </div>
  );
}
