// The code browser's file page (atlas/prd/0002-ahto-ui-code-browser.md, "A file page"): the text
// highlighted read-only with eye's highlighter (code.tsx), line numbers that select `#L10` or `#L10-L20`,
// and a side panel with the file's facts, owners and co-changes. Written for ahto on 2026-11-23.
//
// A binary file, or one too large to read in the tab, shows its size and a download link. A long text
// shows its first CUT_LINES lines and a "Show all" button; the selected lines are always shown.
import { cn } from "@inorbithr/ui/frame/cn";
import { Download, FileText, FolderGit2, Link2, Users } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { codeLang, codeLines } from "../code-highlight.ts";
import { formatCode, parentsOf, pickLines, type Lines } from "../code-route.ts";
import { Pieces, useLanguage } from "../code.tsx";
import { bytesText, textLines } from "../format.ts";
import { Markdown } from "../markdown.tsx";
import { Card, Facts, Note, outlineButton, Pill } from "../parts.tsx";
import { commitOf, getFile, getText, rawHref, type GetFileResponse } from "../source.ts";
import { CodeHead, linesText, useCodeReload, useSourceLoad } from "./code.tsx";

/** Above this the text is not fetched into the tab: download it instead. */
const READ_MAX = 4 << 20;
/** Above this the text is drawn plain: colouring it would hold the tab too long. */
const COLOUR_MAX = 1 << 20;
/** A longer text shows this many lines until "Show all". */
const CUT_LINES = 2000;

type Loaded = { commit: string; file: GetFileResponse; text: string | null };

export function FileView({ repo, rev, path, lines }: { repo: string; rev: string; path: string; lines?: Lines }) {
  const at = rev || "HEAD";
  const load = useSourceLoad(async (): Promise<Loaded> => {
    const commit = await commitOf(repo, at);
    const file = await getFile(repo, commit, path);
    const e = file.entry;
    const readable = !!file.rawUrl && !e?.binary && e?.kind !== "gitlink" && Number(e?.size ?? 0) <= READ_MAX;
    return { commit, file, text: readable ? await getText(file.rawUrl) : null };
  }, `${repo}\u0000${at}\u0000${path}`);
  useCodeReload(repo);
  const d = load.data;
  const md = /\.(md|markdown|mdown)$/i.test(path);
  const [rendered, setRendered] = useState(true);
  return (
    <div className="flex flex-col gap-4">
      <CodeHead repo={repo} rev={rev} path={path} view="blob" commit={d?.commit} />
      {load.error ? (
        <Card>
          <Note>{load.error}</Note>
        </Card>
      ) : !d ? (
        <Card>
          <Note>Reading the file…</Note>
        </Card>
      ) : (
        <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_17rem]">
          <Card
            title={
              <span className="flex items-center gap-2">
                <FileText className="text-muted-foreground size-3.5" />
                {d.file.entry?.name ?? path}
              </span>
            }
            description={[d.file.entry?.size !== undefined ? bytesText(Number(d.file.entry.size)) : "", d.text != null ? linesText(BigInt(textLines(d.text).length)) : ""]
              .filter(Boolean)
              .join(", ")}
            aside={
              <div className="flex items-center gap-1.5">
                {md && d.text != null ? (
                  <button type="button" className={outlineButton} onClick={() => setRendered((r) => !r)} aria-pressed={!rendered}>
                    {rendered ? "Source" : "Rendered"}
                  </button>
                ) : null}
                {d.file.rawUrl ? (
                  <a className={outlineButton} href={rawHref(d.file.rawUrl)} download={d.file.entry?.name || undefined} title="Download the bytes from /raw">
                    <Download />
                    Download
                  </a>
                ) : null}
              </div>
            }
            bodyClass="p-0"
          >
            <Body repo={repo} at={at} path={path} d={d} lines={lines} rendered={md && rendered} />
          </Card>
          <Side repo={repo} at={at} path={path} d={d} />
        </div>
      )}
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
      <div className="px-5 py-4">
        <Markdown text={d.text} />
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
  const lang = text.length <= COLOUR_MAX ? codeLang(path.split("/").pop()) : null;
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
    <div ref={box} className="overflow-x-auto py-2">
      <pre className="min-w-max font-mono text-[12.5px] leading-[1.6]">
        {pieces.map((line, i) => {
          const n = i + 1;
          const on = !!lines && n >= lines.from && n <= lines.to;
          return (
            <div key={n} data-line={n} id={`L${n}`} className={cn("flex", on && "bg-[color-mix(in_oklab,var(--brand-amber)_16%,transparent)]")}>
              <a
                href={formatCode({ view: "blob", repo, ref: at, path, lines: { from: n, to: n } })}
                onClick={pick(n)}
                aria-label={`Line ${n}`}
                className={cn(
                  "sticky left-0 shrink-0 bg-inherit pr-3 pl-4 text-right select-none hover:text-foreground",
                  on ? "text-foreground" : "text-muted-foreground/60",
                )}
                style={{ minWidth: `calc(${width} + 1.75rem)` }}
              >
                {n}
              </a>
              <span className="pr-4 whitespace-pre">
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
          <button type="button" className={outlineButton} onClick={() => setFull(true)}>
            Show all
          </button>
        </div>
      ) : null}
    </div>
  );
}

/** The side panel: the file's facts, who changed it most, and what changes with it. */
function Side({ repo, at, path, d }: { repo: string; at: string; path: string; d: Loaded }) {
  const e = d.file.entry;
  const rows: [string, ReactNode][] = [];
  if (e?.size !== undefined) rows.push(["Size", `${bytesText(Number(e.size))} (${Number(e.size).toLocaleString("en")} bytes)`]);
  if (e?.lines !== undefined && !e.binary) rows.push(["Lines", Number(e.lines).toLocaleString("en")]);
  if (e) rows.push(["Mode", <span className="font-mono">{e.mode}</span>]);
  if (e) rows.push(["Object", <span className="font-mono break-all">{e.oid}</span>]);
  if (e?.language) rows.push(["Language", e.language]);
  rows.push([
    "Commit",
    <a className="font-mono break-all hover:underline underline-offset-2" href={formatCode({ view: "commit", repo, id: d.commit })} title="Open the commit">
      {d.commit}
    </a>,
  ]);
  const folder = parentsOf(path).at(-1) ?? "";
  return (
    <div className="flex flex-col gap-4">
      <Card title="File" aside={e?.generated ? <Pill>generated</Pill> : e?.vendored ? <Pill>vendored</Pill> : null}>
        <Facts rows={rows} wrap />
        <a className="text-muted-foreground mt-2 inline-flex items-center gap-1.5 text-[12.5px] hover:underline" href={formatCode({ view: "tree", repo, ref: at, path: folder })}>
          <FolderGit2 className="size-3.5" />
          {folder ? `In ${folder}` : "In the root folder"}
        </a>
      </Card>
      <Card
        title={
          <span className="flex items-center gap-2">
            <Users className="text-muted-foreground size-3.5" />
            Owners
          </span>
        }
        description="Who changed it most, by first-parent commits"
      >
        {d.file.owners.length ? (
          <ul className="flex flex-col gap-1 text-[13px]">
            {d.file.owners.map((o) => (
              <li key={`${o.name} ${o.email}`} className="flex items-baseline justify-between gap-2" title={o.email}>
                <span className="truncate">{o.name || o.email}</span>
                <span className="text-muted-foreground shrink-0 font-mono text-[11.5px] tabular-nums">{Number(o.commits)}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground text-[12.5px]">None recorded.</p>
        )}
      </Card>
      <Card title="Changes with" description="Files changed in the same commits">
        {d.file.coChanges.length ? (
          <ul className="flex flex-col gap-1 text-[13px]">
            {d.file.coChanges.map((c) => (
              <li key={c.path} className="flex items-baseline justify-between gap-2">
                <a className="truncate hover:underline underline-offset-2" title={c.path} href={formatCode({ view: "blob", repo, ref: at, path: c.path })}>
                  {c.path}
                </a>
                <span className="text-muted-foreground shrink-0 font-mono text-[11.5px] tabular-nums">{Number(c.commits)}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground text-[12.5px]">None recorded.</p>
        )}
      </Card>
    </div>
  );
}
