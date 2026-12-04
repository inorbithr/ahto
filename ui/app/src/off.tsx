// What a page says when this gateway does not offer it (the Debugger and Networks on a public gateway):
// a card that says what the page is for, the two lines that run it on your own machine and why it is off
// here, and under it small drawn pictures of what the page then shows. The pictures are examples, never
// data. Shared so the pages cannot drift apart; the pictures are each page's own (views/debugger.tsx,
// views/networks.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { Lock } from "lucide-react";
import type { ReactNode } from "react";
import { CodeText } from "./code.tsx";
import { CopyButton } from "./parts.tsx";
import { CARD } from "./views/lake.tsx";

/** What to run to have the page: the installer and `ahto serve`. */
export const RUN_HERE = "curl -fsSL https://ahto.dev/install.sh | sh\nahto serve";

/** A copy button small enough to sit beside an id. `cn` only joins classes, so these win over the outlined
 *  button's size with Tailwind's important modifier. */
export const COPY_SMALL = "h-6! px-2! text-[11px]! shadow-none!";

/** An inline name of code: a variable, a function, a file. */
export const Code = ({ children }: { children: ReactNode }) => <span className="text-foreground font-mono text-[12px]">{children}</span>;

/** Lines to copy, coloured as `lang`, with the language and a copy button on top. Long lines wrap inside the
 *  box; the page never scrolls sideways. */
export function Snippet({ lang, text }: { lang: "shell" | "go"; text: string }) {
  return (
    <div className="bg-muted/40 text-foreground mt-2 overflow-hidden rounded-lg border">
      <div className="text-muted-foreground flex h-8 items-center justify-between border-b pr-1 pl-3 font-mono text-[11px]">
        {lang === "go" ? "Go" : "shell"}
        <CopyButton text={text} className={cn(COPY_SMALL, "border-transparent! bg-transparent!")} />
      </div>
      <pre className="px-3 py-2.5 font-mono text-[11px] leading-[1.65] whitespace-pre-wrap [overflow-wrap:anywhere]">
        <CodeText text={text} lang={lang} />
      </pre>
    </div>
  );
}

/** The card of an off page: `text` says what it does and how to start it, `why` (the lock line) why it is off
 *  here, and the install lines sit beside them. */
export function RunHere({ text, why }: { text: ReactNode; why: ReactNode }) {
  return (
    <section className={cn(CARD, "grid gap-x-8 gap-y-4 px-5 py-5 md:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] md:items-center")}>
      <div className="min-w-0">
        <h2 className="text-[15px] font-semibold">Run it on your machine</h2>
        <p className="text-muted-foreground mt-1.5 text-[13px] leading-[1.55]">{text}</p>
        <p className="text-muted-foreground mt-3 flex items-start gap-2 text-[12px] leading-[1.5]">
          <Lock className="mt-0.5 size-3.5 shrink-0" aria-hidden />
          <span>{why}</span>
        </p>
      </div>
      <Snippet lang="shell" text={RUN_HERE} />
    </section>
  );
}

/** One picture of what a page shows, with a title and a line under it. The picture is hidden from a screen reader:
 *  the title and the line say it. */
export function Preview({ title, text, children }: { title: string; text: string; children: ReactNode }) {
  return (
    <figure className={cn(CARD, "flex min-w-0 flex-col overflow-hidden")}>
      <div className="bg-muted/40 border-b px-4 py-4" aria-hidden>
        <div className="bg-background h-[148px] overflow-hidden rounded-md border px-3 py-2.5 shadow-sm">{children}</div>
      </div>
      <figcaption className="px-4 pt-3 pb-4">
        <div className="text-[13.5px] font-semibold">{title}</div>
        <p className="text-muted-foreground mt-1 text-[12.5px] leading-[1.5]">{text}</p>
      </figcaption>
    </figure>
  );
}
