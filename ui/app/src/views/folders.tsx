// The folder picker: a "Browse…" button beside a folder field, and the panel it opens, which lists the folders
// on the server's machine (ListFolders, commit b00abe2) so a folder is clicked rather than typed. The Add
// repository dialog and the Functions upload use it. A browser cannot give a folder's absolute path itself, so
// the server lists them; it refuses (403) while it accepts other machines, and the fields hide the button then.
// Written for the owner's "click to browse should be added too" on 2026-11-24 (atlas/prd/0002, chunk 39).
import { ArrowUp, Folder, FolderGit2, Home } from "lucide-react";
import { cn } from "@inorbithr/ui/frame/cn";
import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ApiError, trackRead } from "../api.ts";
import { listFolders, type ListFoldersResponse } from "../source.ts";
import { folderCrumbs, isFolder, parentPath, shortPath } from "../sync.ts";
import { outlineButton, Pill, primaryButton, Switch } from "../parts.tsx";

/** Opens and closes the panel; it sits after the folder field, with the panel below the field's row. */
export function BrowseButton({ open, onToggle, controls }: { open: boolean; onToggle: () => void; controls: string }) {
  return (
    <button type="button" onClick={onToggle} aria-expanded={open} aria-controls={controls} data-browse className={cn(outlineButton, "h-9 rounded-lg")}>
      <Folder aria-hidden />
      Browse…
    </button>
  );
}

const ICON_BTN =
  "hover:bg-accent hover:text-foreground text-muted-foreground inline-flex size-7 shrink-0 items-center justify-center rounded-md outline-none focus-visible:ring-2 ring-ring disabled:pointer-events-none disabled:opacity-40 [&>svg]:size-3.5";

/** The folders of one folder, with the path above them. It starts at `start` when that is a folder path, or the
 *  nearest folder above it that exists (a half-typed path), else at home. `need: "repository"` lets only a Git
 *  repository be chosen. `onChoose` gets the path as the field writes it ("~/…" under home). */
export function FolderBrowser({
  id,
  start,
  need,
  onChoose,
  onClose,
}: {
  id: string;
  start: string;
  need?: "repository";
  onChoose: (path: string) => void;
  onClose: () => void;
}) {
  const [at, setAt] = useState(() => (isFolder(start) ? start.trim() : ""));
  // While true, a path the server refuses (a half-typed one) steps up to its parent instead of failing.
  const [climbing, setClimbing] = useState(true);
  const [hidden, setHidden] = useState(false);
  const [filter, setFilter] = useState("");
  const [res, setRes] = useState<ListFoldersResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [refused, setRefused] = useState(false);
  const [loading, setLoading] = useState(true);
  const panel = useRef<HTMLDivElement>(null);
  const filterBox = useRef<HTMLInputElement>(null);
  const crumbs = useRef<HTMLOListElement>(null);

  useEffect(() => {
    const ctl = new AbortController();
    setLoading(true);
    trackRead(listFolders(at, hidden, ctl.signal))
      .then((r) => {
        if (ctl.signal.aborted) return;
        setRes(r);
        setError(null);
        setLoading(false);
        setClimbing(false);
      })
      .catch((e: unknown) => {
        if (ctl.signal.aborted) return;
        const status = e instanceof ApiError ? e.status : 0;
        if (status === 403) setRefused(true);
        else if (status === 400 && climbing && at.trim()) return setAt(parentPath(at));
        setError(e instanceof Error ? e.message : String(e));
        setLoading(false);
      });
    return () => ctl.abort();
    // `climbing` is read, not watched: it only changes with `at`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at, hidden]);

  // A new folder: the crumbs show their end, and focus that was on a row now gone goes to the filter.
  useEffect(() => {
    const c = crumbs.current;
    if (c) c.scrollLeft = c.scrollWidth;
    if (res && panel.current && !panel.current.contains(document.activeElement)) filterBox.current?.focus({ preventScroll: true });
  }, [res]);

  const go = (path: string) => {
    setClimbing(false);
    setFilter("");
    setAt(path);
  };
  const home = res?.home ?? "";
  const wanted = filter.trim().toLowerCase();
  const shown = (res?.folders ?? []).filter((f) => !wanted || f.name.toLowerCase().includes(wanted));
  const canChoose = !!res && (need !== "repository" || res.repository);

  /** Arrows move along the rows, Backspace goes up (outside the filter), Escape closes the panel only. */
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const t = e.target as HTMLElement;
    if (e.key === "Escape") {
      e.stopPropagation();
      e.preventDefault();
      onClose();
      return;
    }
    const inField = t.tagName === "INPUT";
    // The panel sits inside the dialog's form: Enter in the filter opens the one folder left, never submits.
    if (e.key === "Enter" && inField) {
      e.preventDefault();
      if (shown.length === 1) go(shown[0].path);
      return;
    }
    if (e.key === "Backspace" && !inField && res?.parent) {
      e.preventDefault();
      go(res.parent);
      return;
    }
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const rows = [...(panel.current?.querySelectorAll<HTMLButtonElement>("[data-folder-row]") ?? [])];
    if (!rows.length) return;
    const i = rows.indexOf(t as HTMLButtonElement);
    if (i < 0 && !(inField && e.key === "ArrowDown")) return;
    e.preventDefault();
    rows[Math.max(0, Math.min(rows.length - 1, i < 0 ? 0 : i + (e.key === "ArrowDown" ? 1 : -1)))].focus();
  };

  if (refused)
    return (
      <div id={id} className="text-muted-foreground rounded-lg border p-3 text-[12px] leading-5">
        This server accepts other machines, so it does not list its folders. Write the path instead.
      </div>
    );

  return (
    <div id={id} ref={panel} role="group" aria-label="Choose a folder" onKeyDown={onKey} data-folder-browser className="bg-background flex flex-col rounded-lg border">
      <div className="flex items-center gap-1 border-b px-1.5 py-1">
        <button type="button" onClick={() => res?.parent && go(res.parent)} disabled={!res?.parent} aria-label="Up one folder" title="Up one folder (⌫)" className={ICON_BTN}>
          <ArrowUp aria-hidden />
        </button>
        <button type="button" onClick={() => go("")} disabled={!!res && res.path === home} aria-label="Home folder" title="Home folder" className={ICON_BTN}>
          <Home aria-hidden />
        </button>
        <nav aria-label="Folder path" className="min-w-0 flex-1">
          <ol ref={crumbs} className="flex items-center overflow-x-auto font-mono text-[12px] whitespace-nowrap [scrollbar-width:none]">
            {(res ? folderCrumbs(res.path, home) : []).map((c, i, all) => (
              <li key={c.path} className="flex items-center">
                {i > 0 && all[i - 1].name !== "/" ? <span className="text-muted-foreground/60 px-0.5">/</span> : null}
                {i === all.length - 1 ? (
                  <span aria-current="location" className="px-1 font-medium">
                    {c.name}
                  </span>
                ) : (
                  <button type="button" onClick={() => go(c.path)} className="text-muted-foreground hover:text-foreground hover:bg-accent rounded px-1 py-0.5">
                    {c.name}
                  </button>
                )}
              </li>
            ))}
          </ol>
        </nav>
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b px-2.5 py-1.5">
        <input
          ref={filterBox}
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter these folders"
          aria-label="Filter these folders"
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          className="placeholder:text-muted-foreground/70 h-7 min-w-0 flex-1 basis-40 bg-transparent text-[12.5px] outline-none"
        />
        <label className="text-muted-foreground flex cursor-pointer items-center gap-2 text-[12px]">
          <Switch small on={hidden} label="Show hidden folders" onChange={setHidden} />
          <span aria-hidden>Hidden</span>
        </label>
      </div>
      <p aria-live="polite" className="sr-only">
        {loading ? "Loading folders" : res ? `${shortPath(res.path, home)}: ${shown.length} folders${res.repository ? ", a Git repository" : ""}` : ""}
      </p>
      {error ? (
        <div className="flex flex-wrap items-center gap-2 px-3 py-3">
          <p role="alert" className="text-destructive min-w-0 flex-1 text-[12px] leading-5">
            {error}
          </p>
          <button type="button" onClick={() => go("")} className={outlineButton}>
            Go home
          </button>
        </div>
      ) : (
        <ul aria-busy={loading} className={cn("max-h-64 overflow-y-auto py-1 transition-opacity", loading && res && "opacity-60")}>
          {!res && loading ? <li className="text-muted-foreground px-3 py-2 text-[12px]">Loading…</li> : null}
          {res && !shown.length ? (
            <li className="text-muted-foreground px-3 py-2 text-[12px]">{wanted ? `No folder here has “${filter.trim()}” in its name.` : "No folders here."}</li>
          ) : null}
          {shown.map((f) => (
            <li key={f.path} className="group/row hover:bg-accent/60 flex items-center gap-1 pr-1.5 focus-within:bg-accent/60">
              <button
                type="button"
                data-folder-row
                data-repository={f.repository || undefined}
                onClick={() => go(f.path)}
                title={`Open ${f.name}`}
                className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded px-3 text-left text-[13px] outline-none"
              >
                {f.repository ? <FolderGit2 aria-hidden className="text-success size-3.5 shrink-0" /> : <Folder aria-hidden className="text-muted-foreground size-3.5 shrink-0" />}
                <span className="truncate">{f.name}</span>
                {f.repository ? <Pill square>Git</Pill> : null}
              </button>
              {f.repository || need !== "repository" ? (
                <button
                  type="button"
                  onClick={() => onChoose(shortPath(f.path, home))}
                  aria-label={`Choose ${f.name}`}
                  data-choose-row
                  className="text-muted-foreground hover:text-foreground hover:bg-background h-6 shrink-0 rounded-md border px-2 text-[11.5px] opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
                >
                  Choose
                </button>
              ) : null}
            </li>
          ))}
          {res?.truncated ? (
            <li className="text-muted-foreground px-3 py-2 text-[12px]">Only the first {res.folders.length} folders are listed. Write the path in the field to reach one further down.</li>
          ) : null}
        </ul>
      )}
      <div className="flex flex-wrap items-center gap-2 border-t px-2.5 py-2">
        <p className="text-muted-foreground min-w-0 flex-1 basis-48 text-[12px] leading-5">
          {!res ? null : res.repository ? (
            <>This folder is a Git repository.</>
          ) : need === "repository" ? (
            <>Not a Git repository: open one marked Git.</>
          ) : null}
        </p>
        <button type="button" onClick={onClose} className={outlineButton}>
          Cancel
        </button>
        <button type="button" disabled={!canChoose} onClick={() => res && onChoose(shortPath(res.path, home))} data-choose-here className={primaryButton}>
          Choose this folder
        </button>
      </div>
    </div>
  );
}
