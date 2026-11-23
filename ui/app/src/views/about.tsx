// About: what this ahto is, where it runs and what it was built from. Written for ahto on 2026-11-23
// (owner: "add about page too that shows information about the system"). The facts come from the
// gateway's GET /v1/base/info and GET /v1/base/services, read once for the whole app by
// notifications.tsx; the UI's own version and build time are stamped by vite.config.ts (define).
// AboutCard follows eye's (ui/app/src/views/settings.tsx, 2026-11-23) and is shared with the
// Settings About pane.
import { BookOpen, ExternalLink } from "lucide-react";
import type { ReactNode } from "react";
import type { Gateway } from "../api.ts";
import { agoText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { Card, Facts, GLASS, Note, PageHead, Pill } from "../parts.tsx";

export const REPO = "https://github.com/0x19/ahto";

const mono = (v: ReactNode) => <span className="font-mono text-[12.5px]">{v}</span>;

/** The started time and how long ago, or what is known instead. */
function started(at: string | undefined, error: string | null) {
  if (at) {
    const t = Date.parse(at);
    return Number.isNaN(t) ? at : `${agoText(t)} · ${at}`;
  }
  return error ? "not answering" : "…";
}

/** The gateway in a few lines. `g` is the shared read; null while it loads or when it is down. */
export function AboutCard({ g, error }: { g: Gateway | null; error: string | null }) {
  const i = g?.info;
  const wait = error ? "not answering" : "…";
  return (
    <Card
      className={GLASS}
      title="ahto"
      description="One gateway in front of gRPC services: REST, MCP, JSON-RPC, WebSocket, GraphQL, MQTT and gRPC on one port, with storage adapters for PostgreSQL, ClickHouse, DuckDB and Parquet."
    >
      <Facts
        rows={[
          ["Version", mono(i?.version || wait)],
          ["Environment", mono(i?.environment || wait)],
          ["Started", started(i?.started_at || undefined, error)],
          ["Commit", mono(i ? i.commit || "not stamped by this build" : wait)],
          ["Built", mono(i ? i.build_time || "not stamped by this build" : wait)],
          ["Go", mono(i?.go_version || wait)],
          ["Host", mono(i ? `${i.os}/${i.arch}` : wait)],
          ["Listens on", mono(i ? `${i.tls ? "https" : "http"}://${i.listen}` : wait)],
          ["Reachable from", i ? (i.allow_remote ? "other machines too (allow_remote)" : "this machine only (loopback)") : wait],
        ]}
      />
    </Card>
  );
}

export function AboutPage() {
  const { gateway } = useNotifications();
  const g = gateway.data;
  const surfaces = g?.info.surfaces ?? [];
  const backends = g?.services.backends ?? [];
  return (
    <div className="flex flex-col gap-5">
      <PageHead eyebrow="System · about" title="About" lede="The gateway and this UI: version, build, host, what is on and what it forwards to." />
      <AboutCard g={g} error={gateway.error} />
      <Card className={GLASS} title="Surfaces" description="The ways in that are on, and where each is mounted (protocol.surfaces).">
        {surfaces.length ? (
          <div className="flex flex-wrap gap-1.5">
            {surfaces.map((s) => (
              <Pill key={s.name} tone="info" title={s.path ? `Mounted at ${s.path}` : "Told by its content type"}>
                {s.name}
                <span className="font-mono opacity-70">{s.path || "content type"}</span>
              </Pill>
            ))}
          </div>
        ) : (
          <Note>{gateway.error ? "The gateway is not answering." : "…"}</Note>
        )}
      </Card>
      <Card className={GLASS} title="Backends" description="The gRPC servers it forwards to (protocol.services), and whether their descriptors are loaded.">
        {backends.length ? (
          <Facts
            rows={backends.map((b): [string, ReactNode] => [
              b.name,
              <span className="flex min-w-0 items-center gap-2">
                <Pill tone={b.ready ? "live" : "bad"} title={b.error || undefined}>
                  {b.ready ? "ready" : "not ready"}
                </Pill>
                <span className="truncate">{b.address || "built in"}</span>
                {b.error ? <span className="text-destructive truncate">{b.error}</span> : null}
              </span>,
            ])}
          />
        ) : (
          <Note>{gateway.error ? "The gateway is not answering." : "…"}</Note>
        )}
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
      <Card className={GLASS} title="Links">
        <ul className="flex flex-col gap-1.5 text-[13px]">
          <li>
            <a href={REPO} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1.5 hover:underline">
              <ExternalLink className="size-3.5" /> The repository
              <span className="text-muted-foreground font-mono text-[12px]">github.com/0x19/ahto</span>
            </a>
          </li>
          <li>
            <a href={`${REPO}/tree/main/atlas`} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1.5 hover:underline">
              <BookOpen className="size-3.5" /> The docs: PRDs, RFCs, ADRs and studies
              <span className="text-muted-foreground font-mono text-[12px]">atlas/</span>
            </a>
          </li>
        </ul>
      </Card>
    </div>
  );
}
