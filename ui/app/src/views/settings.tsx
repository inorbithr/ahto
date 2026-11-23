// Settings: Developer mode and the browser-kept layout. Written for ahto on 2026-11-23; eye's Settings
// panes (sources, InOrbit, setup) were not copied. The keys are the ones devmode.ts, nav-layout.ts and
// app.tsx write.
import { setDevMode, useDevMode } from "../devmode.ts";
import { NAV_KEY } from "../nav-layout.ts";
import { Card, PageHead, Switch, outlineButton } from "../parts.tsx";

const KEYS = [NAV_KEY, "ahto.sidebar", "ahto.devmode"];

export function SettingsPage() {
  const dev = useDevMode();
  const reset = () => {
    try {
      KEYS.forEach((k) => localStorage.removeItem(k));
    } catch {
      /* no storage: nothing was kept */
    }
    location.reload();
  };
  return (
    <div className="mx-auto w-full max-w-3xl px-6 py-6">
      <PageHead eyebrow="ahto" title="Settings" lede="Kept in this browser only." />
      <div className="mt-5 flex flex-col gap-3">
        <Card title="Developer mode" description="Every page in a sidebar you can reorder, pin and hide. Off is Simple mode, a top bar." aside={<Switch on={dev} label="Developer mode" onChange={setDevMode} />}>
          <span />
        </Card>
        <Card
          title="Reset the layout"
          description="Puts the sidebar order, its width and Developer mode back to how they start. Right-click a sidebar row to pin, move or hide it."
          aside={
            <button type="button" className={outlineButton} onClick={reset}>
              Reset
            </button>
          }
        >
          <p className="text-muted-foreground font-mono text-[11.5px]">{KEYS.join(", ")}</p>
        </Card>
      </div>
    </div>
  );
}
