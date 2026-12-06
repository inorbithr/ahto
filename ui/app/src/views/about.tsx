// About and system: what is running on this Mac, whether it is healthy, how to reach it and how to use it.
// Written for ahto on 2026-11-23 as the About page; on 2026-11-24 (atlas/prd/0002-ahto-ui-code-browser.md,
// the lake pages build) it became Settings › About and system, and the Help page (its tasks and ports) was
// folded in here. The facts come from the gateway's GET /healthz, /v1/base/info and /v1/base/services, read
// once for the whole app by notifications.tsx; the UI's version and build time are stamped by vite.config.ts.
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, RefreshCw } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { type Gateway, type Update, getUpdate, serverText } from "../api.ts";
import { agoText } from "../format.ts";
import { Card, CopyButton, Dot, Facts, GLASS, KeyHint, Note, Pill, outlineButton } from "../parts.tsx";
import { SURFACES } from "../settings-data.ts";

const mono = (v: ReactNode) => <span className="font-mono text-[12.5px]">{v}</span>;

/** The started time and how long ago, or what is known instead. */
function started(at: string | undefined, error: string | null) {
  if (at) {
    const t = Date.parse(at);
    return Number.isNaN(t) ? at : `${agoText(t)} · ${new Date(t).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}`;
  }
  return error ? "not answering" : "…";
}

/** One line on the gateway's health: down, a backend not ready, or everything working. */
function healthOf(g: Gateway | null, error: string | null): { tone: "ok" | "warn" | "bad" | "idle"; text: string } {
  if (error && !g) return { tone: "bad", text: "The gateway is not answering" };
  if (!g) return { tone: "idle", text: "Asking…" };
  const down = g.services.backends.filter((b) => !b.ready);
  if (down.length) return { tone: "warn", text: `${down.map((b) => b.name).join(", ")} not ready` };
  return { tone: "ok", text: "Everything is working" };
}

/** The facts a bug report needs, as plain text. */
function detailsOf(g: Gateway | null): string {
  const i = g?.info;
  const lines = [
    `ahto ${i?.version ?? "unknown"} (${i?.environment ?? "unknown"})`,
    `commit ${i?.commit || "not stamped"} · built ${i?.build_time || "not stamped"}`,
    `${i?.go_version ?? "go ?"} · ${i ? `${i.os}/${i.arch}` : "?"}`,
    `listen ${i?.listen ?? "?"} · tls ${i?.tls ? "on" : "off"} · allow_remote ${i?.allow_remote ? "on" : "off"}`,
    `surfaces ${i?.surfaces.map((s) => s.name).join(", ") || "none"}`,
    ...(g?.services.backends ?? []).map((b) => `backend ${b.name} ${b.ready ? "ready" : `not ready: ${b.error}`}`),
    `ui ${__UI_VERSION__} built ${__UI_BUILT_AT__}`,
  ];
  return lines.join("\n");
}

/** The update check in words: newer, up to date, or why it could not tell; the command to update when one is
 *  newer or it could not tell. Nothing is guessed: a "dev" build has no commit to compare. */
function UpdateLine({ u, error }: { u: Update | null; error: string | null }) {
  if (error) return <span className="text-destructive">The gateway could not check: {error}</span>;
  if (!u) return <span className="text-muted-foreground">Checking…</span>;
  const checked = Date.parse(u.checked_time);
  const when = Number.isNaN(checked) ? "" : ` · checked ${agoText(checked)}`;
  const made = Date.parse(u.latest_time);
  const head = u.update_available ? (
    <span className="flex items-center gap-1.5">
      <Dot tone="warn" className="size-1.5" /> A newer commit is out: {mono(u.latest)}
      {Number.isNaN(made) ? "" : `, ${agoText(made)}`}
    </span>
  ) : u.known ? (
    <span className="flex items-center gap-1.5">
      <Dot tone="ok" className="size-1.5" /> Up to date
      {when}
    </span>
  ) : (
    <span title={u.error || undefined}>
      Could not compare versions: {u.error ? "the update check could not reach GitHub. Check the connection, then press Check for updates." : (u.current === "dev" ? "this is a development build with no commit stamped in." : "the running commit is not known.")}
      {u.latest && !u.error ?<> The latest commit is {mono(u.latest)}.</> : null}
      {when}
    </span>
  );
  return (
    <div className="flex flex-col gap-1.5 break-words whitespace-normal">
      {head}
      {(u.update_available || !u.known) && u.install ? (
        <span className="flex flex-wrap items-center gap-2">
          <span className="text-muted-foreground">To update:</span>
          {mono(u.install)}
          <CopyButton text={u.install} label="Copy" className="h-6 px-2 text-[11.5px]" />
        </span>
      ) : null}
    </div>
  );
}

/** The gateway in a few lines: its health, version, start, build and environment. `g` is the shared read. */
export function AboutCard({ g, error }: { g: Gateway | null; error: string | null }) {
  const i = g?.info;
  const wait = error ? "not answering" : "…";
  const h = healthOf(g, error);
  const [update, setUpdate] = useState<Update | null>(null);
  const [checking, setChecking] = useState(false);
  const [updateError, setUpdateError] = useState<string | null>(null);
  const check = (refresh: boolean) => {
    setChecking(true);
    setUpdateError(null);
    getUpdate(refresh)
      .then(setUpdate)
      .catch((e: unknown) => setUpdateError(serverText(e)))
      .finally(() => setChecking(false));
  };
  // A public server refuses the update check (403, no GitHub call), so the page never asks it.
  const known = !!i;
  const pub = i?.public === true;
  useEffect(() => {
    if (known && !pub) check(false);
  }, [known, pub]);
  return (
    <Card
      className={GLASS}
      title={
        <span className="flex items-center gap-2">
          <span className="text-[15px] font-semibold">ahto</span>
          {i?.environment ? <Pill square>{i.environment}</Pill> : null}
          <span className="text-muted-foreground flex items-center gap-1.5 text-[12.5px] font-normal">
            <Dot tone={h.tone} /> {h.text}
          </span>
        </span>
      }
      aside={
        <span className="flex flex-wrap gap-2">
          <CopyButton text={detailsOf(g)} label="Copy details for a bug report" />
          {known && !pub ? (
            <button type="button" className={outlineButton} onClick={() => check(true)} disabled={checking} title="Ask GitHub for the latest commit now">
              <RefreshCw className={cn(checking && "animate-spin")} /> {checking ? "Checking…" : "Check for updates"}
            </button>
          ) : null}
        </span>
      }
    >
      <Facts
        rows={[
          [
            "Updates",
            !known ? (
              mono(wait)
            ) : pub ? (
              <span key="update" className="text-muted-foreground">Not checked: this is a public, read-only server.</span>
            ) : (
              <UpdateLine key="update" u={update} error={updateError} />
            ),
          ],
          ["Version", mono(i?.version || wait)],
          ["Running since", started(i?.started_at || undefined, error)],
          ["Built with", mono(i ? `${i.go_version} · ${i.os}/${i.arch}` : wait)],
          ["Commit", mono(i ? i.commit || "not stamped by this build" : wait)],
          ["Built", mono(i ? i.build_time || "not stamped by this build" : wait)],
          ["Environment", mono(i?.environment || wait)],
        ]}
      />
    </Card>
  );
}

const SHORTCUTS: [string, string][] = [
  ["⌘K or ⌘P or T", "Find a file in the repository you are in (T only when not typing)."],
  ["⌘J", "Open or close the inspector."],
  ["⌥1 to ⌥9", "Go to a tab."],
  ["/", "Search settings."],
];

const TASKS: [string, string][] = [
  ["mise run ui:setup", "Install the UI's packages (pnpm install --frozen-lockfile)."],
  ["mise run dev", "Start the gateway on 127.0.0.1:8080."],
  ["mise run ui:dev", "Start the UI on 127.0.0.1:8081; /api goes to the gateway."],
  ["mise run dev:all", "Both at once."],
  ["mise run ui:check", "Typecheck and the UI tests."],
  ["mise run ui:build", "Build ui/app/dist."],
];

function Pairs({ rows, monoKey, keys }: { rows: [string, ReactNode][]; monoKey?: boolean; keys?: boolean }) {
  return (
    <dl className="grid gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[auto_1fr]">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className={cn(monoKey && "font-mono text-[12.5px]")}>{keys ? <KeyHint combo={k} /> : k}</dt>
          <dd className="text-muted-foreground">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Settings › About and system below AboutCard: how it is reached, its services, its ways in, this UI and help. */
export function AboutSystem({ g, error }: { g: Gateway | null; error: string | null }) {
  const i = g?.info;
  const wait = error ? "not answering" : "…";
  const on = new Map((i?.surfaces ?? []).map((s) => [s.name, s.path]));
  const backends = g?.services.backends ?? [];
  return (
    <div className="mt-3 flex flex-col gap-3">
      <Card
        className={GLASS}
        title="Reachable at"
        description={
          <>
            Change these in the config (<span className="font-mono">protocol.listen</span>, <span className="font-mono">allow_remote</span>,{" "}
            <span className="font-mono">tls</span>) or with AHTO_ variables, then restart.
          </>
        }
      >
        <Facts
          rows={[
            // A public server empties listen in GetInfo (ADR 0005), so it has no address to show.
            ["Address", !i ? wait : i.listen ? mono(`${i.tls ? "https" : "http"}://${i.listen}`) : "Not shown on a public server"],
            ["Other machines", i ? (i.allow_remote ? "On · other machines can call it" : "Off · this Mac only") : wait],
            ["HTTPS", i ? (i.tls ? "On" : "Off") : wait],
          ]}
          sans
        />
      </Card>

      <Card className={GLASS} title="Services" description="What answers inside ahto (protocol.services), and whether each is ready." bodyClass="p-0">
        {backends.length ? (
          <ul className="divide-y border-t">
            {backends.map((b) => (
              <li key={b.name} className="flex items-center gap-4 px-4 py-2.5">
                <div className="min-w-0 flex-1">
                  <div className="text-[13.5px] font-medium">{b.name}</div>
                  <div className="text-muted-foreground truncate text-[12.5px]" title={b.services.join(", ")}>
                    {b.error || `${b.services.length} ${b.services.length === 1 ? "service" : "services"} · ${b.address || "in-process"}`}
                  </div>
                </div>
                <Pill tone={b.ready ? "live" : "bad"}>{b.ready ? "Ready" : "Not ready"}</Pill>
              </li>
            ))}
          </ul>
        ) : (
          <Note>{error ? "The gateway is not answering." : g ? "None configured under protocol.services." : "…"}</Note>
        )}
      </Card>

      <Card
        className={GLASS}
        title="Ways in for tools and agents"
        description={`The same API, ${SURFACES.length} ways (protocol.surfaces). The ones that are off are dimmed.`}
        aside={
          on.has("openapi") ? (
            <a href="/docs/api" className={outlineButton}>
              <BookOpen /> Open the API explorer
            </a>
          ) : null
        }
        bodyClass="p-0"
      >
        <ul className="divide-y border-t">
          {SURFACES.map((s) => (
            <li key={s.name} className={cn("flex items-center gap-4 px-4 py-2", i && !on.has(s.name) && "opacity-45")}>
              <span className="w-24 shrink-0 text-[13px] font-medium">{s.label}</span>
              <span className="text-muted-foreground min-w-0 flex-1 truncate text-[12.5px]">{s.help}</span>
              <span className="text-muted-foreground shrink-0 font-mono text-[12px]">{on.get(s.name) ?? s.path ?? ""}</span>
            </li>
          ))}
        </ul>
      </Card>

      <Card className={GLASS} title="Help" description="How the lake works, the shortcuts, and how to run ahto from the repository.">
        <div className="flex flex-col gap-4 text-[13px]">
          <p className="text-muted-foreground text-pretty">
            The <span className="text-foreground">lake</span> holds every repository ahto has read: each commit, file and person, kept in DuckDB on this
            Mac. <span className="text-foreground">Lenses</span> (History, City, Security, Canvas) are ways to look at one repository or the whole lake.{" "}
            <span className="text-foreground">Query</span> asks the lake in SQL; the questions on Home open there.
          </p>
          <div>
            <p className="mb-1.5 font-medium">Keyboard shortcuts</p>
            <Pairs rows={SHORTCUTS} keys />
          </div>
          <div>
            <p className="mb-1.5 font-medium">Running it</p>
            <Pairs rows={TASKS} monoKey />
            <p className="text-muted-foreground mt-2">
              The UI listens on 8081 and fails rather than move if the port is taken. Calls to <code className="font-mono">/api/…</code> go to{" "}
              <code className="font-mono">http://127.0.0.1:8080/…</code> with the prefix removed. AHTO_UI_PORT and AHTO_API change them.
            </p>
          </div>
        </div>
      </Card>

      <Card className={GLASS} title="This UI" description="Stamped when the UI was built (vite.config.ts).">
        <Facts
          rows={[
            ["Version", mono(__UI_VERSION__)],
            ["Built", mono(__UI_BUILT_AT__)],
            ["Gateway", mono("/api, through the dev server")],
          ]}
        />
      </Card>

      {/* The repository is private: no link to it, here or anywhere in the bundle the demo serves. */}
      <Card className={GLASS} title="Docs and licences">
        <ul className="flex flex-col gap-1.5 text-[13px]">
          <li className="inline-flex items-center gap-1.5">
            <BookOpen className="size-3.5" /> The PRDs, RFCs, ADRs and studies are in the repository's
            <span className="text-muted-foreground font-mono text-[12px]">atlas/</span> folder.
          </li>
          <li className="text-muted-foreground">
            Third-party licences are listed in the repository's <span className="font-mono text-[12px]">go.mod</span> and{" "}
            <span className="font-mono text-[12px]">ui/app/package.json</span>; the repository has no licence file yet.
          </li>
        </ul>
      </Card>
    </div>
  );
}
