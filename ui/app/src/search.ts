// The lake's search, without the page: how well a name matches what was typed, whether the typing is SQL, and
// the plain-language questions that answer in the Query lens (atlas/prd/0002-ahto-ui-code-browser.md, chunk 17).
// Written for ahto on 2026-11-24. Every question is honest SQL over the lake's tables, shown with its rows in
// Query, so a person can read how the answer was found. No question reads or shows an email.

/** A SQL string literal. */
export const quote = (s: string) => `'${s.replace(/'/g, "''")}'`;

/** Home's search placeholder: the whole sentence where it fits, a short whole phrase on a phone, where the
 *  sentence would be cut mid-word by the field's edge (issue 1478, item 10). */
export const searchPlaceholder = (narrow: boolean) => (narrow ? "Search the lake" : "Search files, people and repositories, or ask a question");

/** Typing that is SQL: it starts with SELECT or WITH, as RunQuery accepts. */
export const looksLikeSql = (s: string) => /^\s*(select|with)\s/i.test(s);

/** The line that says a search did not get through, "" for a whole answer: the first three repositories and a
 *  count of the rest. `code` is the kind of the lines of code (SearchKind.CODE). */
export function partialNote(groups: readonly { kind: number; partial: boolean; partialRepos: string[] }[], code: number, name = (r: string) => r): string {
  const cut = groups.filter((g) => g.partial);
  const repos = [...new Set(cut.flatMap((g) => g.partialRepos))].sort().map(name);
  if (!repos.length) return "";
  const more = repos.length > 3 ? ` and ${repos.length - 3} more` : "";
  return `The search${cut.every((g) => g.kind === code) ? " of code" : ""} did not get through: ${repos.slice(0, 3).join(", ")}${more}`;
}

const words = (s: string) => s.toLowerCase().split(/[^\p{L}\p{N}_.-]+/u).filter(Boolean);

/** How well `name` matches `q`, 0 for not at all: the whole name (100), its start (80), the start of one of its
 *  words (60), anywhere in it (40), or every typed word somewhere in it (20). Case does not matter. */
export function score(name: string, q: string): number {
  const n = name.toLowerCase();
  const t = q.trim().toLowerCase();
  if (!t) return 0;
  if (n === t) return 100;
  if (n.startsWith(t)) return 80;
  const at = n.indexOf(t);
  if (at > 0 && /[^\p{L}\p{N}]/u.test(n[at - 1]!)) return 60;
  if (at > 0) return 40;
  const ws = words(t);
  return ws.length > 1 && ws.every((w) => n.includes(w)) ? 20 : 0;
}

/** A file's name and its folder. */
export function splitPath(path: string): { name: string; folder: string } {
  const cut = path.lastIndexOf("/");
  return { name: path.slice(cut + 1), folder: cut > 0 ? path.slice(0, cut) : "" };
}

/** A file's match: its name counts more than its folders. */
export const pathScore = (path: string, q: string) => Math.max(score(splitPath(path).name, q), score(path, q) - 15, 0);

export type Question = { key: string; label: string; sql: string; score: number };

/** What the questions are written from: the year of the lake's last change, its busiest file, and the people
 *  and files that matched the typing (best first). */
export type QuestionContext = {
  year: number;
  hot?: { repo: string; path: string };
  people?: string[];
  files?: { repo: string; path: string }[];
};

/** The commits of one repository, for scoping a question about its files (paths repeat across repositories). */
const inRepo = (repo: string) =>
  `commit_oid IN (SELECT commit_oid FROM repo_commits JOIN repositories USING (repo_id) WHERE display_name = ${quote(repo)})`;

const day = (col = "author_ts") => `to_timestamp(${col})::DATE`;
const subject = "split_part(message, chr(10), 1)";

const together = (f: { repo: string; path: string }) =>
  `WITH c AS (SELECT DISTINCT commit_oid FROM changes WHERE path = ${quote(f.path)} AND ${inRepo(f.repo)}) SELECT path, count(DISTINCT commit_oid) AS together FROM changes WHERE commit_oid IN (SELECT commit_oid FROM c) AND path <> ${quote(f.path)} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`;

const whoInYear = (y: number) =>
  `SELECT author_name AS person, count(DISTINCT path) AS files, count(DISTINCT commit_oid) AS commits FROM path_changes WHERE year(to_timestamp(author_ts)) = ${y} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`;

const monthsOf = (y?: number) =>
  `SELECT strftime(to_timestamp(author_ts), '%Y-%m') AS month, count(*) AS commits, count(DISTINCT author_name) AS people FROM commits${y ? ` WHERE year(to_timestamp(author_ts)) = ${y}` : ""} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 12`;

/** The questions that need nothing typed, with the words that call them up. */
function standing(ctx: QuestionContext): (Omit<Question, "score"> & { words: string[] })[] {
  const out: (Omit<Question, "score"> & { words: string[] })[] = [
    {
      key: "who-year",
      label: `Who changed the most files in ${ctx.year}?`,
      sql: whoInYear(ctx.year),
      words: ["who", "most", "top", "people", "person", "authors", "contributors", "changed", "files", "year"],
    },
    {
      key: "busiest",
      label: "Which months were the busiest?",
      sql: monthsOf(),
      words: ["busiest", "busy", "active", "activity", "month", "months", "when"],
    },
    {
      key: "quiet",
      label: "Which files have been quiet longest?",
      sql: "SELECT path, max(to_timestamp(author_ts))::DATE AS last_change FROM path_changes GROUP BY path HAVING arg_max(status, author_ts) <> 'D' ORDER BY last_change, path LIMIT 30",
      words: ["quiet", "stale", "old", "oldest", "untouched", "abandoned", "dead", "unchanged", "longest"],
    },
    {
      key: "lately",
      label: "What changed lately?",
      sql: `SELECT ${day()} AS day, author_name AS person, ${subject} AS subject, left(commit_oid, 12) AS commit FROM commits ORDER BY author_ts DESC LIMIT 30`,
      words: ["latest", "lately", "recent", "recently", "new", "newest", "last", "changed", "changes", "commits"],
    },
    {
      key: "hot",
      label: "Which files change most often?",
      sql: "SELECT path, count(*) AS changes, count(DISTINCT author_name) AS people, max(to_timestamp(author_ts))::DATE AS last_change FROM path_changes GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 30",
      words: ["hot", "often", "most", "churn", "changed", "files", "busiest"],
    },
    {
      key: "people",
      label: "Who has made the most commits?",
      sql: `SELECT author_name AS person, count(*) AS commits, min(${day()}) AS first, max(${day()}) AS last FROM commits GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`,
      words: ["who", "people", "person", "authors", "contributors", "commits", "most", "top"],
    },
    {
      key: "biggest",
      label: "Which commits touched the most files?",
      sql: "SELECT any_value(to_timestamp(author_ts))::DATE AS day, any_value(author_name) AS person, any_value(subject) AS subject, count(*) AS files, left(commit_oid, 12) AS commit FROM path_changes GROUP BY commit_oid ORDER BY files DESC, day DESC LIMIT 20",
      words: ["biggest", "largest", "big", "large", "commits", "most", "files"],
    },
  ];
  if (ctx.hot)
    out.splice(1, 0, {
      key: "together-hot",
      label: `Which files change together with ${splitPath(ctx.hot.path).name}?`,
      sql: together(ctx.hot),
      words: ["together", "coupled", "related", "with", "alongside"],
    });
  return out;
}

/** The questions about one person: what they changed lately (first), and the files they change most. `names` is
 *  every name git recorded for them (`Person.names`), so a person merged from two spellings is asked for both. */
export function aboutPerson(name: string, names: string[] = [name]): Question[] {
  const all = [...new Set(names.length ? names : [name])];
  const by = all.length > 1 ? `author_name IN (${all.map(quote).join(", ")})` : `author_name = ${quote(all[0]!)}`;
  return [
    {
      key: `person-lately:${name}`,
      label: `What did ${name} change lately?`,
      sql: `SELECT ${day()} AS day, ${subject} AS subject, left(commit_oid, 12) AS commit FROM commits WHERE ${by} ORDER BY author_ts DESC LIMIT 50`,
      score: 58,
    },
    {
      key: `person-files:${name}`,
      label: `Which files does ${name} change most?`,
      sql: `SELECT path, count(*) AS changes, max(${day()}) AS last_change FROM path_changes WHERE ${by} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 30`,
      score: 57,
    },
  ];
}

/** The questions about one file of one repository: who knows it best, and what changes with it. */
export function aboutFile(f: { repo: string; path: string }): Question[] {
  const name = splitPath(f.path).name;
  return [
    {
      key: `file-who:${f.repo}:${f.path}`,
      label: `Who knows ${name} best?`,
      sql: `SELECT author_name AS person, count(*) AS changes, max(${day()}) AS last_change FROM path_changes WHERE path = ${quote(f.path)} AND ${inRepo(f.repo)} GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 20`,
      score: 56,
    },
    { key: `file-together:${f.repo}:${f.path}`, label: `What changes together with ${name}?`, sql: together(f), score: 55 },
  ];
}

/** The questions to try before anything is typed. */
export const suggestions = (ctx: QuestionContext, n = 4): Question[] =>
  standing(ctx)
    .filter((q) => ["who-year", "together-hot", "quiet", "busiest"].includes(q.key))
    .slice(0, n)
    .map(({ key, label, sql }) => ({ key, label, sql, score: 0 }));

/** The questions for what was typed: the standing ones its words call up, a year's, and those about the people
 *  and files it matched. Best first; scores sit just under the person's or file's own so they follow it. */
export function questionsFor(text: string, ctx: QuestionContext): Question[] {
  const t = text.trim();
  if (!t || looksLikeSql(t)) return [];
  const typed = words(t).filter((w) => w.length >= 3 || /^\d+$/.test(w));
  const out: Question[] = [];
  for (const s of standing(ctx)) {
    const hits = typed.filter((w) => s.words.some((k) => k.startsWith(w))).length;
    const sc = Math.max(score(s.label, t), hits ? 30 + 10 * Math.min(hits, 3) : 0);
    if (sc) out.push({ key: s.key, label: s.label, sql: s.sql, score: sc });
  }
  const year = /\b(19[7-9]\d|20\d\d)\b/.exec(t)?.[1];
  if (year) {
    const y = Number(year);
    out.push(
      { key: `who-${y}`, label: `Who changed the most files in ${y}?`, sql: whoInYear(y), score: 70 },
      { key: `months-${y}`, label: `Which months of ${y} were the busiest?`, sql: monthsOf(y), score: 69 },
    );
  }
  for (const name of (ctx.people ?? []).slice(0, 1)) out.push(...aboutPerson(name));
  for (const f of (ctx.files ?? []).slice(0, 1)) out.push(...aboutFile(f));
  // Words that matched nothing else may be in a commit message.
  if (t.length >= 3)
    out.push({
      key: `mention:${t}`,
      label: `Which commits mention “${t}”?`,
      sql: `SELECT ${day()} AS day, author_name AS person, ${subject} AS subject, left(commit_oid, 12) AS commit FROM commits WHERE contains(lower(message), lower(${quote(t)})) ORDER BY author_ts DESC LIMIT 50`,
      score: 10,
    });
  const seen = new Set<string>();
  return out
    .sort((a, b) => b.score - a.score)
    .filter((q) => !seen.has(q.label) && !!seen.add(q.label));
}

/** How many of one kind match, `more` when that is a lower bound. */
export type Count = { n: number; more: boolean; one: string; many?: string };

/** A code line around its first match: the indent dropped, and a long line started a little before the words
 *  so they show. `start` is in code points, as Search gives it. */
export function lineAround(text: string, start?: number): string {
  const cs = Array.from(text);
  const lead = cs.findIndex((c) => !/\s/.test(c));
  if (lead < 0) return "";
  const from = start !== undefined && start - lead > 48 ? Math.max(lead, start - 16) : lead;
  return `${from > lead ? "…" : ""}${cs.slice(from).join("").trimEnd()}`;
}

/** "3 files, 40+ lines match": how many of each kind matched, a lower bound marked "+". */
export function countsText(counts: Count[]): string {
  if (!counts.length) return "";
  const each = counts.map((c) => `${c.n.toLocaleString("en")}${c.more ? "+" : ""} ${c.n === 1 && !c.more ? c.one : (c.many ?? `${c.one}s`)}`);
  const one = counts.length === 1 && counts[0]!.n === 1 && !counts[0]!.more;
  return `${each.join(", ")} match${one ? "es" : ""}`;
}
