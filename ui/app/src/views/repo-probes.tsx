// "Probes in this repository" under the tree: the open probes whose line is in the repository. Split from
// workbench.tsx so debug.ts loads with it, not with the entry (study 0073, follow-up 2026-12-14).
import { cn } from "@inorbithr/ui/frame/cn";
import { useLoad } from "../api.ts";
import { listProbes, LIVE_EVERY, repoProbes } from "../debug.ts";
import { EYEBROW } from "../parts.tsx";

export default function RepoProbeList({ repo }: { repo: readonly (string | undefined)[] }) {
  const list = useLoad((s) => listProbes({ page_size: 500 }, s), "repo-probes", LIVE_EVERY);
  const rows = list.data ? repoProbes(list.data.probes, repo) : [];
  if (!rows.length) return null;
  return (
    <section aria-label="Probes in this repository" className="border-border mt-3 border-t pt-3 pb-1">
      <div className="mb-1.5 flex items-center justify-between gap-2 px-3.5">
        <span className={EYEBROW}>Probes in this repository</span>
        <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{rows.length}</span>
      </div>
      {rows.map((r) => (
        <a key={r.id} href={r.href} title={r.title} className="hover:bg-accent/60 flex items-center gap-2.5 px-3.5 py-1.5">
          <span aria-hidden className="flex w-3.5 shrink-0 justify-center">
            <span
              className={cn(
                "block bg-[var(--brand-amber)]",
                r.kind === "logpoint" ? "size-[7px] rotate-45 rounded-[2px]" : r.kind === "record" ? "size-[8px] rounded-[1.5px]" : "size-[9px] rounded-full",
              )}
            />
          </span>
          <span className="flex min-w-0 flex-col">
            <span className="truncate font-mono text-[12.5px]">{r.where}</span>
            <span className="text-muted-foreground truncate text-[11px]">{r.meta}</span>
          </span>
        </a>
      ))}
    </section>
  );
}
