// The Home boxes that need code the rest of Home does not (the advisory feeds, the tasks): views/home-panels.tsx
// loads this file when one of them is shown, so Home's first screen does not wait for security-advisories.tsx
// and tasks.ts (study 0073, follow-up 2026-12-12: Home light).
import { MANAGE_AGENTS, providerOf, stateOf } from "../agents.ts";
import { useLoad, abortable, cached } from "../api.ts";
import { HBars, Kpi } from "../charts.tsx";
import { debuggerAt, listRuns, runPageAt, runStateText } from "../debug.ts";
import { Settings2 } from "lucide-react";
import { agoText, num } from "../format.ts";
import { withQuery } from "../code-route.ts";
import { type RepoLake } from "../lake-data.ts";
import { useNotifications, usePublic } from "../notifications.tsx";
import { useNow } from "../pages.tsx";
import { Dot, Panel, Pill } from "../parts.tsx";
import { feedsTile, feedsTileText, feedFailed } from "../security-data.ts";
import { ms } from "../source.ts";
import { closed, listTree, STATES, stateKey } from "../tasks.ts";
import { AgentMark, useAgentAvailability } from "./agent-picker.tsx";
import { More, Quiet, advisoriesAt, go, tsMs, useDebugOn, usePostures } from "./home-panels.tsx";
import { AdvisoryRows, useAdvisories, useSources } from "./security-advisories.tsx";

/** The tasks, read once GetInfo says the server is not public (a public server refuses them). */
const useTasks = (on: boolean) => useLoad((s) => (on ? abortable(cached("home:tasks", () => listTree("", 2)), s) : Promise.resolve(null)), `home:tasks:${on}`);

function useFeeds() {
  const sources = useSources();
  return { feeds: sources.data ? sources.data.sources.map((s) => ({ name: s.name, status: s.status, error: s.error, fetched: ms(s.fetched), records: Number(s.records) })) : null, error: sources.error };
}

/** The gateway's feeds check for the lake's advisory feeds, read from the postures the other tiles read (cached,
 *  so no new request): the tile and panel show its level and answer as they are. */
function useFeedsTile(repos: RepoLake[]) {
  const all = usePostures(repos);
  return feedsTile(all.data ? all.data.map((x) => x.p) : null);
}

export function KSources({ repos }: { repos: RepoLake[] }) {
  const { feeds, error } = useFeeds();
  const tile = useFeedsTile(repos);
  const check = tile.kind === "check" ? tile.check : null;
  const ok = feeds?.filter((f) => f.status !== "failed").length ?? 0;
  return (
    <Kpi
      label="Advisory feeds"
      value={feeds ? `${ok}/${feeds.length}` : error ? "—" : "…"}
      level={check?.level}
      sub={feedsTileText(tile, !!error && !feeds)}
      onOpen={go(advisoriesAt(repos))}
    />
  );
}

export function PAdvisories({ repos }: { repos: RepoLake[] }) {
  const r = useAdvisories({ pageSize: 6, order: "epss" });
  const shown = r.data ?? r.last;
  return (
    <Panel title="Most likely to be exploited" description="by EPSS, every ecosystem" aside={<More href={advisoriesAt(repos)}>Advisories</More>}>
      {r.error && !shown ? <Quiet>Could not read the advisory feeds. Reload the page to try again.</Quiet> : <AdvisoryRows rows={shown?.advisories ?? []} hash={advisoriesAt(repos)} empty={shown ? "No advisories synced yet." : "Reading the advisories…"} />}
    </Panel>
  );
}

export function PKev({ repos }: { repos: RepoLake[] }) {
  const r = useAdvisories({ kevOnly: true, pageSize: 6, order: "published" });
  const shown = r.data ?? r.last;
  return (
    <Panel title="Known exploited, newest" aside={<More href={withQuery(advisoriesAt(repos), { kev: "1" })}>All</More>}>
      {r.error && !shown ? <Quiet>Could not read the advisory feeds. Reload the page to try again.</Quiet> : <AdvisoryRows rows={shown?.advisories ?? []} hash={advisoriesAt(repos)} empty={shown ? "No known-exploited advisories synced yet." : "Reading the advisories…"} />}
    </Panel>
  );
}

export function PSources({ repos }: { repos: RepoLake[] }) {
  const now = useNow(60_000);
  const { feeds, error } = useFeeds();
  const tile = useFeedsTile(repos);
  return (
    <Panel title="Advisory feeds" description={tile.kind === "check" || tile.kind === "older" ? feedsTileText(tile, false) : undefined} aside={<More href={advisoriesAt(repos)}>Advisories</More>} pad>
      {error && !feeds ? (
        <Quiet>Could not read the feeds. Reload the page to try again.</Quiet>
      ) : !feeds ? (
        <Quiet>Reading the feeds…</Quiet>
      ) : !feeds.length ? (
        <Quiet>No feed synced yet. Security syncs OSV, KEV and EPSS when you ask it to.</Quiet>
      ) : (
        <ul className="divide-y">
          {feeds.map((f) => (
            <li key={f.name} className="flex items-center gap-2.5 py-1.5 text-[12.5px]">
              <Dot tone={feedFailed(f) ? "bad" : "ok"} title={f.status} />
              <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{f.name}</span>
              <span className="text-muted-foreground shrink-0 font-mono text-[11.5px]">{num(f.records)}</span>
              <span className="text-muted-foreground w-20 shrink-0 text-right text-[11.5px]">{f.fetched ? agoText(f.fetched, now) : "never"}</span>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

export function PTasks() {
  const pub = usePublic();
  const r = useTasks(pub === false);
  const tasks = r.data ?? [];
  const open = tasks.filter((t) => !closed(t.state)).sort((a, b) => b.updated_at.localeCompare(a.updated_at));
  return (
    <Panel title="Tasks" description={r.data ? `${num(open.length)} open of ${num(tasks.length)}` : undefined} aside={<More href="#/tasks">Tasks</More>} pad>
      {pub ? (
        <Quiet>Tasks are off on this public server.</Quiet>
      ) : r.error ? (
        <Quiet>Could not read the tasks. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the tasks…</Quiet>
      ) : !tasks.length ? (
        <Quiet>No tasks yet.</Quiet>
      ) : (
        <div className="flex flex-col gap-3">
          <HBars rows={STATES.map((s) => ({ key: s.k, label: s.name, value: tasks.filter((t) => stateKey(t.state) === s.k).length }))} />
          <ul className="flex flex-col gap-1">
            {open.slice(0, 3).map((t) => (
              <li key={t.id}>
                <a href={`#/tasks/${encodeURIComponent(t.id)}`} className="hover:text-foreground text-muted-foreground block truncate text-[12px]">
                  {t.title}
                </a>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Panel>
  );
}

/** The agent runs are the Debugger's: read only where it is on (not before GetInfo, not on a public server). */
const useRuns = (on: boolean) => useLoad((s) => (on ? abortable(cached("home:runs", () => listRuns({ page_size: 20 })), s) : Promise.resolve(null)), `home:runs:${on}`);

export function PRuns() {
  const now = useNow();
  const debug = useDebugOn();
  const known = !!useNotifications().gateway.data?.info;
  const r = useRuns(debug);
  const runs = r.data?.runs ?? [];
  return (
    <Panel title="Agent runs" description={runs.length ? `the latest ${runs.length}` : undefined} aside={debug ? <More href={debuggerAt("runs")}>Debugger</More> : null} pad>
      {known && !debug ? (
        <Quiet>The Debugger is off on this gateway, so its agent runs are not shown here.</Quiet>
      ) : r.error ? (
        <Quiet>Could not read the agent runs. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the runs…</Quiet>
      ) : !runs.length ? (
        <Quiet>No agent has run yet. Ask one from the bar at the top; each answer is a run you can open here.</Quiet>
      ) : (
        <ul className="divide-y">
          {runs.slice(0, 8).map((run) => {
            const [label, tone] = runStateText(run.state);
            const at = tsMs(run.ended_at) || tsMs(run.started_at) || tsMs(run.created_at);
            const row = (
              <>
                <AgentMark name={run.agent} size={20} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[12.5px] font-medium">{run.agent}</span>
                  <span className="text-muted-foreground truncate text-[11.5px]">
                    <span className="font-mono">{run.id.slice(0, 8)}</span>
                    {run.error ? ` · ${run.error}` : ""}
                  </span>
                </span>
                <Pill tone={tone}>{label}</Pill>
                <span className="text-muted-foreground w-16 shrink-0 text-right text-[11.5px]">{at ? agoText(at, now) : ""}</span>
              </>
            );
            return (
              <li key={run.id}>
                {debug ? (
                  <a href={runPageAt(run.id)} className="hover:bg-accent/60 -mx-1.5 flex items-center gap-2.5 rounded-lg px-1.5 py-2">
                    {row}
                  </a>
                ) : (
                  <div className="flex items-center gap-2.5 py-2">{row}</div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}

export function PAgents() {
  const { list, ready: readyAgents } = useAgentAvailability();
  const pub = usePublic();
  const agents = list.data?.agents ?? [];
  const ready = readyAgents.length;
  return (
    <Panel
      title="Agents"
      description={agents.length ? `${ready} of ${agents.length} ready` : undefined}
      aside={
        <a href={MANAGE_AGENTS} className="hit hover:text-foreground inline-flex shrink-0 items-center gap-1 whitespace-nowrap" title="Settings › Agents turns agents on, keys and tests them">
          <Settings2 className="size-3.5" /> Manage
        </a>
      }
      pad
    >
      {pub ? (
        <Quiet>Agents are off on this public server.</Quiet>
      ) : list.error ? (
        <Quiet>Could not read the agents. Reload the page to try again.</Quiet>
      ) : !list.data ? (
        <Quiet>Reading the agents…</Quiet>
      ) : !agents.length ? (
        <Quiet>No agents in ahto's config file.</Quiet>
      ) : (
        <ul className="grid gap-x-6 @xl:grid-cols-2">
          {agents.map((a) => {
            const s = stateOf(a);
            return (
              <li key={a.name} className="flex items-center gap-2.5 py-1.5">
                <AgentMark name={a.name} size={26} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[12.5px] font-medium">
                    {a.name}
                    {a.name === list.data?.default_agent ? <span className="text-muted-foreground font-normal"> · default</span> : null}
                  </span>
                  <span className="text-muted-foreground truncate text-[11.5px]">{providerOf(a.name)}</span>
                </span>
                <span className="text-muted-foreground flex max-w-[45%] min-w-0 items-center gap-1.5 text-[11.5px]" title={s.text}>
                  <Dot tone={s.ready ? "ok" : "idle"} />
                  <span className="truncate">{s.ready ? "Ready" : s.text}</span>
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}
