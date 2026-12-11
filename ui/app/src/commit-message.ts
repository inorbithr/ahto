// A commit message read the way GitHub shows a pull request: its subject and pull request number, a
// Markdown body, the commits a squash merge folded in, and the trailers (Co-authored-by, Signed-off-by…)
// as names. Written for the commit page (views/code-history.tsx) on 2026-11-24, after the owner found the
// body of a commit in a private repository shown as one block of raw text.
//
// Privacy: nothing it returns holds an email address. A trailer keeps the name before `<…>`, and an address
// anywhere else in the text is replaced by EMAIL_HIDDEN.

/** A trailer line of the message, as `key` and the name it carries (never an address), or the `url` it names
 *  (`Reviewed-on: https://…`). */
export type Trailer = { key: string; name: string; url?: string };
export type CommitMessage = {
  subject: string;
  /** The pull request a GitHub merge or squash made this commit from: `Title (#39)` or `Merge pull request #39 from …`. */
  pr: number | null;
  /** The rest of the message as Markdown, without the squashed commits and the trailers. */
  body: string;
  /** A squash merge's folded commits ("* a\n\n* b"), oldest first, as GitHub lists them. */
  squashed: string[];
  trailers: Trailer[];
};

export const EMAIL_HIDDEN = "(email hidden)";
const ADDRESS = /[\w.!#$%&'*+/=?^`{|}~-]+@[\w-]+(?:\.[\w-]+)+/g;
/** The mask the engine puts on an address in public mode (`Name <[email hidden]>`). */
const MASKED = /\[email hidden\]/g;
/** Text without addresses: `Name <a@b.c>` and `Name <[email hidden]>` keep the name, a bare address (or the
 *  engine's mask of one) becomes EMAIL_HIDDEN. */
export const hideEmails = (s: string) =>
  s
    .replace(/\s*<(?:[^<>\s]+@[^<>\s]+|\[email hidden\])>/g, "")
    .replace(ADDRESS, EMAIL_HIDDEN)
    .replace(MASKED, EMAIL_HIDDEN);

const TRAILER = /^([A-Za-z][\w-]*):\s+(\S.*)$/;
const SQUASH_ITEM = /^\* /;

/** The paragraphs of a text: runs of non-blank lines. */
const paragraphs = (s: string) => s.split(/\n[ \t]*\n/).map((p) => p.replace(/^\n+|\s+$/g, "")).filter(Boolean);

export function parseCommitMessage(message: string): CommitMessage {
  const [first = "", ...rest] = message.replace(/\r\n?/g, "\n").replace(/\s+$/, "").split("\n");
  let subject = first.trim();
  let body = rest.join("\n").replace(/^\s*\n/, "");
  let pr: number | null = null;

  const merge = /^Merge pull request #(\d+) from \S+/.exec(subject);
  const squash = /\s*\(#(\d+)\)$/.exec(subject);
  if (merge) {
    pr = Number(merge[1]);
    // GitHub puts the pull request's title on the first line of the body.
    const [title, ...after] = body.split("\n");
    if (title?.trim() && !SQUASH_ITEM.test(title)) {
      subject = title.trim();
      body = after.join("\n").replace(/^\s*\n/, "");
    }
  } else if (squash) {
    pr = Number(squash[1]);
    subject = subject.slice(0, squash.index).trim() || subject;
  }

  // Trailers: the last paragraph when every line in it is `Key: value` (and the `-----` GitHub puts before
  // a squash merge's Co-authored-by lines goes with them).
  const paras = paragraphs(body);
  let trailers: Trailer[] = [];
  const last = paras.at(-1)?.split("\n");
  if (last && last.every((l) => TRAILER.test(l)) && last.some((l) => /-by$|^Change-Id$/i.test(TRAILER.exec(l)![1]))) {
    // One row per key and name: Gerrit writes a Reviewed-by again for each vote of the same person.
    const seen = new Set<string>();
    for (const l of last) {
      const [, key, value] = TRAILER.exec(l)!;
      const url = /^https?:\/\/\S+$/.test(value.trim()) ? value.trim() : undefined;
      const name = url ?? (hideEmails(value).trim() || EMAIL_HIDDEN);
      const id = `${key.toLowerCase()}\u0000${name}`;
      if (seen.has(id)) continue;
      seen.add(id);
      trailers.push(url ? { key, name, url } : { key, name });
    }
    paras.pop();
    if (paras.length && /^-{3,}$/.test(paras.at(-1)!)) paras.pop();
  }

  // A squash merge's commits: the paragraphs from the first `* ` one on, when they all start that way.
  let squashed: string[] = [];
  const from = paras.findIndex((p) => SQUASH_ITEM.test(p));
  if (from >= 0 && paras.length - from >= 2 && paras.slice(from).every((p) => SQUASH_ITEM.test(p) && !/\n\* /.test(p))) {
    squashed = paras.slice(from).map((p) => hideEmails(p.slice(2).replace(/\n\s*/g, " ")).trim());
    paras.splice(from);
  }

  return { subject: hideEmails(subject), pr, body: hideEmails(paras.join("\n\n")), squashed, trailers };
}

/** Where a pull request is read, for a repository on GitHub. */
export function pullRequestUrl(repo: string, pr: number): string | null {
  const m = /^github\.com\/([\w.-]+)\/([\w.-]+?)(?:\.git)?$/.exec(repo);
  return m ? `https://github.com/${m[1]}/${m[2]}/pull/${pr}` : null;
}

/** The address of the review a commit came from: a `Reviewed-on:` trailer (Gerrit), else null. */
export const reviewedOn = (m: CommitMessage) => m.trailers.find((t) => /^reviewed-on$/i.test(t.key) && t.url)?.url ?? null;

/**
 * Markdown with references made links, as GitHub and Gerrit show them: `#123`, `For #123`, `Fixes owner/repo#123`
 * to the issue on GitHub (GitHub forwards an issue number that is a pull request), and `CL 123` to the change on the
 * Gerrit host `gerrit` names (`https://go-review.googlesource.com`). Code spans, fences and links are left alone.
 */
export function linkRefs(md: string, repo: string, gerrit?: string | null): string {
  const gh = /^github\.com\/([\w.-]+)\/([\w.-]+?)(?:\.git)?$/.exec(repo);
  const host = gerrit ? /^(https:\/\/[^/\s]+)\//.exec(gerrit)?.[1] : undefined;
  if (!gh && !host) return md;
  const one = (text: string) =>
    text
      .replace(/(^|[\s(\[,;])(?:([\w.-]+\/[\w.-]+))?#(\d+)\b(?![\w\]])/g, (all, pre: string, other: string | undefined, n: string) =>
        gh ? `${pre}[${other ?? ""}#${n}](https://github.com/${other ?? `${gh[1]}/${gh[2]}`}/issues/${n})` : all,
      )
      .replace(/\bCL (\d{3,})\b(?!\])/g, (all, n: string) => (host ? `[CL ${n}](${host}/c/${n})` : all));
  // Leave fences, code spans and the text and address of a link as they are.
  return md
    .split(/(^```[\s\S]*?^```|`[^`\n]*`|\[[^\]\n]*\]\([^)\s]*\)|https?:\/\/\S+)/m)
    .map((part, i) => (i % 2 ? part : one(part)))
    .join("");
}
