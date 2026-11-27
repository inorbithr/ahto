// A review (GetReview: the GitHub pull request or Gerrit change that landed a commit) read for the commit page
// (views/code-history.tsx), written on 2026-11-27 after the owner found golang/go fcca25d's page lacking its
// review. The engine answers each Gerrit vote and each message as the forge keeps them; this file shows them
// the way the forge's own page does: one chip per person with their latest vote per label, a message's
// "Patch Set 2: Code-Review+2" head as a patch set and votes, and a bot's machine lines left out.
//
// Privacy: the engine masks addresses in public mode (`[email hidden]`); an account with no name shows as
// UNNAMED, and Gerrit's `<GERRIT_ACCOUNT_n>` placeholders as "an account". Nothing here adds an address.

import { hideEmails } from "./commit-message.ts";

export type Tone = "good" | "bad" | "muted";
/** One verdict, as text for a chip ("Code-Review +2", "Approved") with its tone. */
export type Verdict = { label: string; text: string; tone: Tone };
export type ReviewerRow = { name: string; verdicts: Verdict[] };
/** One entry of the conversation: an event (a vote, an upload) is one line; a comment has a Markdown body. */
export type Entry = { author: string; time?: { seconds: bigint; nanos: number }; patchSet: number | null; votes: Verdict[]; body: string; event: boolean };

export const UNNAMED = "Unnamed account";

/** A name to show: the engine's mask of an address, or nothing, is UNNAMED. */
export const nameOf = (n: string) => {
  const s = hideEmails(n.replace(/\[email hidden\]/g, "")).replace(/\(email hidden\)/g, "").trim();
  return s || UNNAMED;
};

const GITHUB: Record<string, Verdict> = {
  approved: { label: "review", text: "Approved", tone: "good" },
  changes_requested: { label: "review", text: "Changes requested", tone: "bad" },
  commented: { label: "review", text: "Commented", tone: "muted" },
  dismissed: { label: "review", text: "Dismissed", tone: "muted" },
};
/** A Gerrit vote as written in a reviewer or a message: `Code-Review+2`, `Verified-1`, `-Commit-Queue` (removed). */
const VOTE = /^(-)?([A-Z][\w-]*?)([+-]\d+)?$/;

/** A verdict from GetReview's text: GitHub's state, or one Gerrit label vote. */
export function verdictOf(v: string): Verdict | null {
  const gh = GITHUB[v.toLowerCase()];
  if (gh) return gh;
  const m = VOTE.exec(v.trim());
  if (!m || (!m[1] && !m[3])) return null;
  if (m[1]) return { label: m[2], text: `${m[2]} removed`, tone: "muted" };
  const n = Number(m[3]);
  return { label: m[2], text: `${m[2]} ${n > 0 ? "+" : ""}${n}`, tone: n > 0 ? "good" : n < 0 ? "bad" : "muted" };
}

/** The reviewers, one row per person in the order they first voted, each label once at its latest vote. */
export function reviewerRows(reviewers: { name: string; verdict: string }[]): ReviewerRow[] {
  const rows = new Map<string, Map<string, Verdict>>();
  for (const r of reviewers) {
    const name = nameOf(r.name);
    const v = verdictOf(r.verdict);
    if (!rows.has(name)) rows.set(name, new Map());
    if (v) rows.get(name)!.set(v.label, v);
  }
  return [...rows].map(([name, vs]) => ({ name, verdicts: [...vs.values()] }));
}

/** A message of the conversation, read: Gerrit's `Patch Set n: votes` head split off, bot data and account
 *  placeholders left out. A message with nothing left to say is an event. */
export function readMessage(m: { author: string; time?: { seconds: bigint; nanos: number }; body: string }): Entry {
  let body = m.body.replace(/\r\n?/g, "\n");
  let patchSet: number | null = null;
  let votes: Verdict[] = [];
  const head = /^Patch Set (\d+):[ \t]*([^\n]*)\n?/.exec(body);
  if (head) {
    patchSet = Number(head[1]);
    const words = head[2].trim().split(/\s+/).filter(Boolean);
    const vs = words.map(verdictOf);
    if (vs.every(Boolean)) {
      votes = vs as Verdict[];
      body = body.slice(head[0].length);
    } else body = head[2] + "\n" + body.slice(head[0].length);
  }
  body = hideEmails(
    body
      .split("\n")
      .filter((l) => !/^Bot data: /.test(l))
      .join("\n")
      .replace(/<GERRIT_ACCOUNT_\d+>/g, "an account")
      .replace(/\[email hidden\]/g, "(email hidden)"),
  )
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  const short = !body.includes("\n") && body.length <= 120;
  // An upload, an edit, a cherry-pick or a vote with no words is one line in the timeline.
  const event = !body || (short && /^(Uploaded patch set|Published edit|Change has been successfully|Removed |Set Ready For Review|Abandoned|Restored)/.test(body));
  return { author: nameOf(m.author), time: m.time, patchSet, votes, body, event };
}

/** The inline comments grouped by file and line, in the order the files and lines come. */
export function commentThreads<C extends { path: string; line: number; side: string }>(comments: C[]): { path: string; line: number; side: string; comments: C[] }[] {
  const out = new Map<string, { path: string; line: number; side: string; comments: C[] }>();
  for (const c of comments) {
    const k = `${c.path}\u0000${c.side}\u0000${c.line}`;
    if (!out.has(k)) out.set(k, { path: c.path, line: c.line, side: c.side, comments: [] });
    out.get(k)!.comments.push(c);
  }
  return [...out.values()].sort((a, b) => a.path.localeCompare(b.path) || a.line - b.line);
}

/** What the review is, for its head: "Gerrit change 867623" or "Pull request #22". */
export const reviewName = (r: { kind: string; number: bigint }) => (r.kind === "gerrit_change" ? `Gerrit change ${r.number}` : `Pull request #${r.number}`);
