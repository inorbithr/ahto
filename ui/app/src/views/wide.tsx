// An example of fit "wide": the app centres the page at max-w-6xl with px-6 py-6 (app.tsx).
// Written for ahto on 2026-11-23 as a placeholder; eye's list pages (Crawlers, Runs, Workers) use it.
import { Card, PageHead } from "../parts.tsx";

export function WidePage() {
  return (
    <div className="flex flex-col gap-5">
      <PageHead eyebrow="Example" title="Wide" lede='fit: "wide". The app centres the page in a 72rem column with the standard padding.' />
      <div className="grid gap-3 sm:grid-cols-3">
        {["One", "Two", "Three"].map((t) => (
          <Card key={t} title={`Card ${t.toLowerCase()}`} description="A Card from parts.tsx.">
            <p className="text-muted-foreground text-[13px]">Lists, tables and dashboards go here.</p>
          </Card>
        ))}
      </div>
    </div>
  );
}
