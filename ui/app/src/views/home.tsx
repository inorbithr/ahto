// Home and Services: the gateway as the app last read it (notifications.tsx polls it every 10 s through
// /api). Written for ahto on 2026-11-23 from eye's page pieces (PageHead, Card, Pill, Note); no eye page
// was copied. The shapes are GET /healthz, GET /v1/base/info and GET /v1/base/services.
import { RefreshCw } from "lucide-react";
import type { Backend } from "../api.ts";
import { agoText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { useActions, useNow } from "../pages.tsx";
import { Card, EYEBROW, headerButton, Note, PageHead, Pill } from "../parts.tsx";
import { LakeCard } from "./code.tsx";

/** The reload button in the frame's actions slot, shared by both pages. */
function useReload() {
  const { gateway } = useNotifications();
  useActions(
    <button type="button" className={headerButton} onClick={gateway.reload} title="Read the gateway again">
      <RefreshCw />
      Reload
    </button>,
    [gateway.reload],
  );
}

function Unreachable({ error }: { error: string }) {
  return (
    <Note>
      The gateway is unreachable ({error}). Is <code className="font-mono">mise run dev</code> running? The UI expects it on
      127.0.0.1:8080, through the dev server's <code className="font-mono">/api</code> proxy.
    </Note>
  );
}

export function BackendsTable({ backends }: { backends: Backend[] }) {
  if (!backends.length) return <Note>No backends are registered.</Note>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left text-[13px]">
        <thead>
          <tr className={EYEBROW}>
            <th className="py-2 pr-4 font-normal">Backend</th>
            <th className="py-2 pr-4 font-normal">Address</th>
            <th className="py-2 pr-4 font-normal">Services</th>
            <th className="py-2 font-normal">State</th>
          </tr>
        </thead>
        <tbody className="divide-y">
          {backends.map((b) => (
            <tr key={b.name}>
              <td className="py-2 pr-4 font-medium">{b.name}</td>
              <td className="text-muted-foreground py-2 pr-4 font-mono text-[12px]">{b.address}</td>
              <td className="py-2 pr-4 font-mono text-[12px]">{b.services.join(", ")}</td>
              <td className="py-2">
                {b.ready ? (
                  <Pill tone="live">ready</Pill>
                ) : (
                  <Pill tone="bad" title={b.error}>
                    not ready
                  </Pill>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function HomePage() {
  const { gateway } = useNotifications();
  const now = useNow();
  useReload();
  const g = gateway.data;
  const backends = g?.services.backends ?? [];
  const ready = backends.filter((b) => b.ready).length;
  return (
    <div className="flex flex-col gap-5">
      <PageHead
        eyebrow="Gateway"
        title="ahto"
        lede="The gateway's health, version and backends, read through /api every 10 seconds."
        aside={
          gateway.error ? (
            <Pill tone="bad">unreachable</Pill>
          ) : g ? (
            <Pill tone="live" title={`Read ${agoText(g.at, now)}`}>
              {g.health.status}
            </Pill>
          ) : (
            <Pill>checking</Pill>
          )
        }
      />
      {gateway.error ? (
        <Card>
          <Unreachable error={gateway.error} />
        </Card>
      ) : !g ? (
        <Card>
          <Note>Reading the gateway…</Note>
        </Card>
      ) : (
        <>
          <div className="grid gap-3 sm:grid-cols-3">
            <Card title="Health" description="GET /healthz">
              <p className="text-[20px] font-semibold">{g.health.status}</p>
            </Card>
            <Card title="Version" description="GET /v1/base/info">
              <p className="text-[20px] font-semibold">{g.info.version}</p>
              <p className="text-muted-foreground text-[12.5px]">{g.info.environment}</p>
            </Card>
            <Card title="Backends" description="GET /v1/base/services">
              <p className="text-[20px] font-semibold">
                {ready} of {backends.length} ready
              </p>
            </Card>
          </div>
          <LakeCard />
          <Card title="Backends" description={`Read ${agoText(g.at, now)}.`}>
            <BackendsTable backends={backends} />
          </Card>
        </>
      )}
    </div>
  );
}

export function ServicesPage() {
  const { gateway } = useNotifications();
  useReload();
  const g = gateway.data;
  return (
    <div className="flex flex-col gap-5">
      <PageHead eyebrow="Gateway" title="Services" lede="Each backend the gateway routes to and the gRPC services it serves." />
      <Card>
        {gateway.error ? <Unreachable error={gateway.error} /> : g ? <BackendsTable backends={g.services.backends} /> : <Note>Reading the gateway…</Note>}
      </Card>
    </div>
  );
}
