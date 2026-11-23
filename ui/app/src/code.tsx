// Copied from eye (ui/app/src/code.tsx, 2026-11-23) for the ahto code browser; the editor (CodeArea) is left out.
// Code coloured in React, copied on 2026-11-11 from the Mac app (iohr-mac origin/main src/components/code-pieces.tsx):
// the shared highlighter (code-highlight.ts) cut into pieces, each drawn in its syntax colour. Plain first,
// coloured once the language has loaded.
import { useEffect, useMemo, useState } from "react";
import { codeLines, languageReady, loadLanguage, pieceStyle, type Lang, type Piece } from "./code-highlight.ts";

/** Loads `f` on first use; true once codeLines colours it. Put the result in a memo's deps so it redraws coloured. */
export function useLanguage(f: Lang | null): boolean {
  const ready = languageReady(f);
  const [, bump] = useState(0);
  useEffect(() => {
    if (ready) return;
    let live = true;
    void loadLanguage(f).then(() => live && bump((n) => n + 1));
    return () => {
      live = false;
    };
  }, [f, ready]);
  return ready;
}

/** One line's pieces, each in its colour. */
export function Pieces({ line }: { line: Piece[] }) {
  return (
    <>
      {line.map((p, j) =>
        p.rule === undefined ? (
          p.s
        ) : (
          <span key={j} style={pieceStyle(p)}>
            {p.s}
          </span>
        ),
      )}
    </>
  );
}

/** A text drawn coloured in `lang`, line by line, to put inside a `<pre>`. */
export function CodeText({ text, lang }: { text: string; lang: Lang | null }) {
  const ready = useLanguage(lang);
  const lines = useMemo(() => codeLines(text, lang), [text, lang, ready]);
  return (
    <>
      {lines.map((line, i) => (
        <span key={i}>
          <Pieces line={line} />
          {i < lines.length - 1 ? "\n" : null}
        </span>
      ))}
    </>
  );
}
