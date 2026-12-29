import { useEffect, useState, type AnchorHTMLAttributes, type ImgHTMLAttributes, type MouseEvent } from "react";
import { callBlob } from "./api.ts";
import { holdsPagePart } from "./page-part.ts";
import { rawHref } from "./source.ts";

/** An address for the file at `rawUrl` that a picture can show: /raw itself, or, while signed in, a copy of its
 *  bytes, since a picture's own request carries no session. The copy has the media type /raw answered with, which
 *  is the only guard a copy has (/raw serves HTML and SVG as plain text). `drop` lets the copy go. */
export async function rawSource(rawUrl: string): Promise<{ src: string; drop: () => void }> {
  if (!holdsPagePart()) return { src: rawHref(rawUrl), drop: () => undefined };
  const src = URL.createObjectURL(await callBlob(rawUrl));
  return { src, drop: () => URL.revokeObjectURL(src) };
}

/** A picture from /raw. */
export function RawImage({ rawUrl, ...img }: { rawUrl: string } & ImgHTMLAttributes<HTMLImageElement>) {
  const [src, setSrc] = useState<string>();
  useEffect(() => {
    let drop: (() => void) | undefined;
    let live = true;
    rawSource(rawUrl).then(
      (s) => {
        if (!live) return s.drop();
        drop = s.drop;
        setSrc(s.src);
      },
      () => undefined,
    );
    return () => {
      live = false;
      drop?.();
    };
  }, [rawUrl]);
  return <img {...img} src={src} />;
}

/** A link that downloads the file at `rawUrl` as `name`. A download that fails says so in the link's place. */
export function RawDownload({ rawUrl, name, children, ...a }: { rawUrl: string; name?: string } & AnchorHTMLAttributes<HTMLAnchorElement>) {
  const [failed, setFailed] = useState(false);
  const save = async (e: MouseEvent<HTMLAnchorElement>) => {
    if (!holdsPagePart()) return; // the browser's own download
    e.preventDefault();
    setFailed(false);
    const { src, drop } = await rawSource(rawUrl);
    const l = document.createElement("a");
    l.href = src;
    l.download = name || "file";
    l.click();
    setTimeout(drop, 60_000); // the browser reads the copy after the click
  };
  return (
    <a
      {...a}
      {...(failed && { "aria-label": undefined })}
      href={rawHref(rawUrl)}
      download={name || undefined}
      onClick={(e) => void save(e).catch(() => setFailed(true))}
    >
      {failed ? <span role="alert">Download failed. Try again</span> : children}
    </a>
  );
}
