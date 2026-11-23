// An example of fit "self": the app does not wrap the page, so it sets its own width, padding and scroll.
// Written for ahto on 2026-11-23 as a placeholder; eye's self pages (Settings, Help, Scouts) do the same.
import { Card, PageHead } from "../parts.tsx";

export function SelfPage() {
  return (
    <div className="flex min-h-full">
      <aside className="bg-muted/30 hidden w-56 shrink-0 border-r p-4 text-[13px] md:block">
        <p className="text-muted-foreground font-mono text-[10.5px] tracking-[0.12em] uppercase">Its own column</p>
        <p className="text-muted-foreground mt-2">A self page draws its own panes, as Settings does with its list of panes.</p>
      </aside>
      <div className="min-w-0 flex-1 px-6 py-6">
        <PageHead eyebrow="Example" title="Self" lede='fit: "self". The app renders the page as it is; the page picks its width, padding and scroll.' />
        <Card className="mt-5" title="When to use it">
          <p className="text-muted-foreground text-[13px]">Pages with their own side panes or a layout the centred column does not fit.</p>
        </Card>
      </div>
    </div>
  );
}
