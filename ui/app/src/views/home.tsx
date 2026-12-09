// Home: the lake at a glance (atlas/prd/0002-ahto-ui-code-browser.md, "The lake pages"; design canvas boards
// Welcome and Home). An empty lake shows Welcome: what ahto does and how to add the first repository. A
// lake with repositories shows three tabs, Command center, Fleet, and Security and health, each a board of
// boxes a person can arrange (views/home-board.tsx and views/home-panels.tsx; atlas/studies/0033). Every
// number comes from ahto's own API. Rewritten on 2026-11-24 (it was the gateway's health page, now
// Settings › About and system) and on 2026-12-01 (the tabs).
import { cn } from "@inorbithr/ui/frame/cn";
import { Lock, Play } from "lucide-react";
import { type FormEvent, useState } from "react";
import { AhtoMark } from "../brand.tsx";
import { ReadFailed, Seg } from "../parts.tsx";
import { RPC } from "../api.ts";
import { ReadOnly, useAllowed } from "../notifications.tsx";
import { kindOf } from "../sync.ts";
import { HomeBoard } from "./home-board.tsx";
import { DocsCallout } from "./home-panels.tsx";
import { homeGate, listedLake } from "../lake-data.ts";
import { BTN_PRI, CARD, CHIP, LakeLoading, openAdd, useLake, useLakeLoad } from "./lake.tsx";

/** A small public repository to try ahto on. */
const EXAMPLE = "https://github.com/golang/example.git";

export function HomePage() {
  const lake = useLake();
  const load = useLakeLoad();
  // The search card needs only the list of repositories, so it shows as soon as ListRepositories answers, while
  // the per-repository reads (files, history, authors) still run; the numbers fill in when they are done (#1260).
  const gate = homeGate({ failed: !!lake.error, listed: load?.listed !== undefined ? load.repos.length : null, read: lake.data ? lake.data.length : null });
  if (gate === "failed")
    return (
      <div className="mx-auto w-full max-w-3xl px-6 py-10 max-sm:px-4">
        <ReadFailed title="Could not read the lake" error={lake.error ?? ""} retry={lake.reload} />
      </div>
    );
  if (gate === "loading" || !load) return <LakeLoading />;
  if (gate === "welcome") return <Welcome />;
  return lake.data ? <HomeBoard repos={lake.data} /> : <HomeBoard repos={listedLake(load.repos)} early />;
}

// ── Welcome: the empty lake ─────────────────────────────────────────────────

const STEPS: [string, string][] = [
  ["Add a repository", "A Git URL or a folder. Private repositories use the Git sign-in you already have."],
  ["ahto reads its history", "Every commit, file and author goes into the lake, kept in DuckDB on this machine."],
  ["Look and ask", "History, City, Query, Security and Canvas all read the same lake."],
];

function Welcome() {
  const canAdd = useAllowed(RPC.addRepository);
  const [kind, setKind] = useState<"url" | "folder">("url");
  const [source, setSource] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    openAdd(source.trim());
  };
  return (
    <div className="min-h-full bg-[radial-gradient(900px_420px_at_50%_-80px,color-mix(in_oklab,var(--tone-blue)_22%,transparent)_0%,transparent_70%)]">
      <div className="mx-auto flex max-w-[860px] flex-col items-center gap-[22px] px-6 pt-16 pb-8 text-center">
        <AhtoMark className="size-14" />
        <div>
          <h1 className="text-[30px] leading-[1.15] font-semibold tracking-[-0.025em] text-balance sm:text-[34px]">Read a Git repository into a local data lake you can query with SQL</h1>
          <p className="text-muted-foreground mx-auto mt-3 max-w-[620px] text-[15px] leading-[1.55] text-pretty">
            ahto reads a Git repository from its first commit and keeps every change, file and person in a lake on this machine. Then you can travel its
            history, walk it as a city and ask it questions.
          </p>
        </div>

        <div className="w-full text-left">
          <DocsCallout />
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
            <ReadOnly off={!canAdd}>
              <button type="submit" disabled={!canAdd} className={cn(BTN_PRI, "h-[42px] px-[18px]")}>
                Add repository
              </button>
            </ReadOnly>
          </div>
          <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
            <span className="text-muted-foreground">No repository at hand?</span>
            <ReadOnly off={!canAdd}>
              <button type="button" disabled={!canAdd} onClick={() => openAdd(EXAMPLE)} className={cn(CHIP, "disabled:opacity-50")}>
                <Play className="size-3" /> Try golang/example
              </button>
            </ReadOnly>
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
