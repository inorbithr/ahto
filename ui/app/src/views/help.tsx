// Help: how to run the gateway and the UI. Written for ahto on 2026-11-23; the tasks are in mise.toml and
// the ports in vite.config.ts. eye's Help (its guide and tours) was not copied. The About card (2026-11-23)
// points at the About page and the Settings panes.
import { Card, PageHead, outlineButton } from "../parts.tsx";

const TASKS: [string, string][] = [
  ["mise run ui:setup", "Install the UI's packages (pnpm install --frozen-lockfile)."],
  ["mise run dev", "Start the gateway on 127.0.0.1:8080."],
  ["mise run ui:dev", "Start the UI on 127.0.0.1:8081; /api goes to the gateway."],
  ["mise run dev:all", "Both at once."],
  ["mise run ui:check", "Typecheck and the UI tests."],
  ["mise run ui:build", "Build ui/app/dist."],
];

export function HelpPage() {
  return (
    <div className="flex flex-col gap-5">
      <PageHead eyebrow="ahto" title="Help" lede="How to run the gateway and this UI." />
      <Card title="Tasks" description="Run them from the repository root.">
        <dl className="grid gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[auto_1fr]">
          {TASKS.map(([cmd, what]) => (
            <div key={cmd} className="contents">
              <dt className="font-mono text-[12.5px]">{cmd}</dt>
              <dd className="text-muted-foreground">{what}</dd>
            </div>
          ))}
        </dl>
      </Card>
      <Card title="Ports" description="AHTO_UI_PORT and AHTO_API change them (vite.config.ts).">
        <p className="text-muted-foreground text-[13px]">
          The UI listens on 8081 and fails rather than move if the port is taken. Calls to <code className="font-mono">/api/…</code> go to{" "}
          <code className="font-mono">http://127.0.0.1:8080/…</code> with the prefix removed, so <code className="font-mono">/api/healthz</code> is the
          gateway's <code className="font-mono">/healthz</code>.
        </p>
      </Card>
      <Card
        title="About this gateway"
        description="Its version, build, Go, host, start time, listen address, surfaces and backends, and this UI's build."
        aside={
          <a href="#/about" className={outlineButton}>
            Open About
          </a>
        }
      >
        <p className="text-muted-foreground text-[13px]">
          Every setting, with its default and where to change it, is in{" "}
          <a href="#/settings" className="text-foreground hover:underline">
            Settings
          </a>
          . <code className="font-mono">ahto config</code> prints the settings in effect.
        </p>
      </Card>
    </div>
  );
}
