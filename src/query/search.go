package query

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/git"
)

// Search finds what holds every word of a text in one repository's head: files and
// symbols of its tree, commits and authors of its first-parent history. The source
// service merges the answers of each repository. Code lines are searched with git grep on
// the mirror, outside the lake, because blob_contents only holds the first crawl's files.

// Rank of a name against the text, best first: the whole name, its start, the start of a
// word in it for every word, anywhere.
const (
	RankExact  = 0
	RankPrefix = 1
	RankWord   = 2
	RankAny    = 3
)

// Words is text cut at white space, in lower case: what Search matches.
func Words(text string) []string { return strings.Fields(strings.ToLower(text)) }

// Alt joins the alternatives of one word of SearchWords: a line or a name holds the word
// when it holds one of them. No word of Words holds it, so a caller cannot write it.
const Alt = "\n"

// maxWholes bounds the choices of alternatives that rank as a whole name or its start.
const maxWholes = 16

// SearchWords is Words with "or" read: a | (also written \| as grep does) with a letter, a
// digit or _ directly on both sides joins two alternatives of a word (foo|bar, a|b|c). Any
// other | is ordinary text (||, |x|, a | b). readAs says how the text was read, such as
// "foo or bar", and is empty when no "or" was read.
func SearchWords(text string) (words []string, readAs string) {
	words = Words(text)
	if !strings.Contains(text, "|") {
		return words, ""
	}
	for i, w := range words {
		words[i] = alternatives(w)
	}
	if !hasAlt(words) {
		return words, ""
	}
	terms := make([]string, len(words))
	for i, w := range words {
		terms[i] = strings.ReplaceAll(w, Alt, " or ")
		if len(words) > 1 && strings.Contains(w, Alt) {
			terms[i] = "(" + terms[i] + ")"
		}
	}
	return words, strings.Join(terms, " and ")
}

// alternatives is w with each | that reads as "or" (and the backslash before it) as Alt.
func alternatives(w string) string {
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
	var b strings.Builder
	last := 0
	for i := range len(w) {
		if w[i] != '|' {
			continue
		}
		end := i
		if i > 0 && w[i-1] == '\\' {
			end = i - 1
		}
		before, _ := utf8.DecodeLastRuneInString(w[:end])
		after, _ := utf8.DecodeRuneInString(w[i+1:])
		if word(before) && word(after) {
			b.WriteString(w[last:end])
			b.WriteString(Alt)
			last = i + 1
		}
	}
	if last == 0 {
		return w
	}
	b.WriteString(w[last:])
	return b.String()
}

// hasAlt is whether a word of words has alternatives.
func hasAlt(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(w, Alt) })
}

// wholes are the words joined by a space, once per choice of alternatives, the first
// maxWholes of them.
func wholes(words []string) []string {
	if !hasAlt(words) {
		return []string{strings.Join(words, " ")}
	}
	out := []string{""}
	for i, w := range words {
		var next []string
		for _, head := range out {
			for a := range strings.SplitSeq(w, Alt) {
				if i > 0 {
					a = head + " " + a
				}
				if len(next) < maxWholes {
					next = append(next, a)
				}
			}
		}
		out = next
	}
	return out
}

// WordStart is an RE2 pattern for word at the start of a word: after a character that is
// not a letter or a digit, or at a step from lower case to upper case (the Conn of
// openConn), ignoring case for the rest.
func WordStart(word string) string {
	p := `(?:^|[^\pL\pN])(?i:` + regexp.QuoteMeta(word) + `)`
	if r, n := utf8.DecodeRuneInString(word); unicode.IsLetter(r) && unicode.ToUpper(r) != r {
		p += `|[\p{Ll}\pN]` + regexp.QuoteMeta(string(unicode.ToUpper(r))) + `(?i:` + regexp.QuoteMeta(word[n:]) + `)`
	}
	return p
}

// sqlArgs numbers the arguments of a statement as $1, $2 and so on, so a piece of SQL
// can use an argument where it likes.
type sqlArgs struct{ list []any }

func (a *sqlArgs) add(v any) string {
	a.list = append(a.list, v)
	return "$" + strconv.Itoa(len(a.list))
}

// renumber puts the ? arguments of q, from filesOf or touching, into a.
func (a *sqlArgs) renumber(q string, args []any) string {
	var b strings.Builder
	i := 0
	for _, c := range q {
		if c == '?' && i < len(args) {
			b.WriteString(a.add(args[i]))
			i++
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// match is the condition that col (already in lower case) holds every word.
func (a *sqlArgs) match(col string, words []string) string {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = a.anyOf(w, func(alt string) string { return "contains(" + col + ", " + a.add(alt) + ")" })
	}
	return strings.Join(parts, " AND ")
}

// anyOf is cond of word, or of one of its alternatives.
func (a *sqlArgs) anyOf(word string, cond func(string) string) string {
	if !strings.Contains(word, Alt) {
		return cond(word)
	}
	var parts []string
	for alt := range strings.SplitSeq(word, Alt) {
		parts = append(parts, cond(alt))
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// rank is the CASE of the Rank constants for name (as written) and full (in lower case,
// the same as name or a longer form such as container.name).
func (a *sqlArgs) rank(name, full string, words []string) string {
	var exact, prefix []string
	for _, w := range wholes(words) {
		q := a.add(w)
		exact = append(exact, "lower("+name+") = "+q+" OR "+full+" = "+q)
		prefix = append(prefix, "starts_with(lower("+name+"), "+q+") OR starts_with("+full+", "+q+")")
	}
	starts := make([]string, len(words))
	for i, w := range words {
		starts[i] = a.anyOf(w, func(alt string) string { return "regexp_matches(" + name + ", " + a.add(WordStart(alt)) + ")" })
	}
	return "CASE WHEN " + strings.Join(exact, " OR ") + " THEN 0" +
		" WHEN " + strings.Join(prefix, " OR ") + " THEN 1" +
		" WHEN " + strings.Join(starts, " AND ") + " THEN 2 ELSE 3 END"
}

// FileHit is a file Search found.
type FileHit struct {
	Path     string
	Language *string
	Rank     int
}

// SearchFiles is the first limit files of the head tree, at or under path when it is set,
// whose path holds every word, best first, and how many there are.
func (r *Repo) SearchFiles(ctx context.Context, head git.OID, words []string, path string, limit int) ([]FileHit, int64, error) {
	from, files, err := r.filesOf(ctx, head)
	if err != nil {
		return nil, 0, err
	}
	a := &sqlArgs{}
	from = a.renumber(from, files)
	under, args := pathFilter("path", path)
	cond := a.match("lower(path)", words) + " AND " + a.renumber(under, args)
	rank := a.rank("regexp_extract(path, '[^/]*$')", "lower(path)", words)
	q := `WITH m AS (SELECT path, oid, mode, ` + rank + ` AS rank, count(*) OVER () AS total
  FROM (SELECT path, oid, mode, kind FROM ` + from + `)
  WHERE kind IN ('file', 'exec', 'symlink') AND path IS NOT NULL AND ` + cond + `
  ORDER BY rank, length(path), path LIMIT ` + a.add(limit) + `)
SELECT m.path, (SELECT any_value(v.language) FROM file_versions v WHERE v.path = m.path AND v.blob_oid = m.oid AND v.mode = m.mode), m.rank, m.total
FROM m ORDER BY m.rank, length(m.path), m.path`
	res, err := r.e.SQL(ctx, q, a.list...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	out := make([]FileHit, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, FileHit{Path: row[0].(string), Language: text(row[1]), Rank: int(*integer(row[2]))})
		total = row[3].(int64)
	}
	return out, total, nil
}

// DeclLineSQL is the SQL of the line a symbol s declares its name on: name_line, the line
// of the name itself. start_line counts from the doc comment, and a Rust attribute, a Java
// or TypeScript annotation or a Python decorator can sit between that comment and the name,
// so "the line after the comment" can be the attribute's line. Rows of an older parse have
// no name_line: for them it is the line after the last line of the doc comment, else
// start_line. s must carry name_line. blobs, when given, is a SELECT of the blob_oids s
// can be in: the comments are then read for those files only, where without it the
// fallback groups the comments of every file in the lake.
func DeclLineSQL(s string, blobs ...string) string {
	in := ""
	if len(blobs) > 0 && blobs[0] != "" {
		in = ` AND dc.blob_oid IN (` + blobs[0] + `)`
	}
	return DeclLineFromSQL(s, `(SELECT max(dc.end_line) + 1 FROM comments dc WHERE dc.blob_oid = `+s+`.blob_oid AND dc.symbol_idx = `+s+`.idx`+in+`)`)
}

// DeclLineFromSQL is DeclLineSQL with the fallback line given: docEnd is the line after the
// last line of s's doc comment, as an SQL expression, for example the l of a DocEndSQL row
// joined to s.
func DeclLineFromSQL(s, docEnd string) string {
	return `coalesce(` + s + `.name_line, ` + docEnd + `, ` + s + `.start_line)::BIGINT`
}

// DocEndSQL is a SELECT of (blob_oid, symbol_idx, l): l is the line after the last line of
// the doc comment of each symbol syms (a SELECT of blob_oid, idx) holds. Joined back to
// those symbols it reads the comments once, where DeclLineSQL's correlated form reads them
// once a symbol. DeclLineFromSQL needs l only for a row without name_line (an older
// parse), so syms should hold only those: when every symbol has name_line the join is
// empty and the comments are not read at all.
func DocEndSQL(syms string) string { return DocEndFromSQL("comments", syms) }

// DocEndFromSQL is DocEndSQL reading the comments from the FROM item comments.
func DocEndFromSQL(comments, syms string) string {
	return `SELECT dc.blob_oid, dc.symbol_idx, max(dc.end_line) + 1 AS l
FROM (` + syms + `) q JOIN ` + comments + ` dc ON dc.blob_oid = q.blob_oid AND dc.symbol_idx = q.idx GROUP BY 1, 2`
}

// SymbolHit is a symbol Search found. StartLine is the line of its declaration, after any
// doc comment.
type SymbolHit struct {
	Name, Kind, Path     string
	Container, Signature *string
	StartLine            int64
	Rank                 int
	// Blob is the id of the file's blob, for reading the declaration's line.
	Blob string
}

// SearchSymbols is the first limit symbols declared in the files of the head tree, at or
// under path when it is set, whose name, or container.name, holds every word, best first
// (exported before not), and how many there are.
func (r *Repo) SearchSymbols(ctx context.Context, head git.OID, words []string, path string, limit int) ([]SymbolHit, int64, error) {
	from, files, err := r.filesOf(ctx, head)
	if err != nil {
		return nil, 0, err
	}
	exp, err := r.ExportedSQL(ctx, head, "s", "f.path")
	if err != nil {
		return nil, 0, err
	}
	a := &sqlArgs{}
	from = a.renumber(from, files)
	full := "lower(coalesce(s.container || '.', '') || s.name)"
	under, args := pathFilter("f.path", path)
	cond := a.match(full, words) + " AND " + a.renumber(under, args)
	rank := a.rank("s.name", full, words)
	// The matches are a MATERIALIZED CTE: with the count window in the same SELECT as the
	// join, DuckDB plans the join over all the symbols of the lake and the head files do not
	// narrow it (650 ms against 260 ms on golang/go, 2026-12-02). The doc-comment line and the
	// signature are read for the limit rows only: the signatures of every version of every file
	// go through memory otherwise, and the search of a large repository runs out of it.
	lim := a.add(limit)
	q := `WITH m AS MATERIALIZED (SELECT s.blob_oid, s.idx, s.name, s.kind, s.container, f.path, s.start_line, s.name_line, ` + exp + ` AS exported, ` + rank + ` AS rank
  FROM (SELECT DISTINCT path, oid FROM ` + from + `) f JOIN symbols s ON s.blob_oid = f.oid
  WHERE f.path IS NOT NULL AND ` + cond + `),
t AS MATERIALIZED (SELECT *, count(*) OVER () AS total FROM m ORDER BY rank, NOT exported, name, path, start_line LIMIT ` + lim + `),
g AS (SELECT blob_oid, idx, any_value(signature) AS signature FROM symbols WHERE blob_oid IN (SELECT blob_oid FROM t) GROUP BY ALL)
SELECT name, kind, container, path, ` + DeclLineSQL("t", "SELECT blob_oid FROM t") + `, g.signature, rank, total, t.blob_oid
FROM t LEFT JOIN g ON g.blob_oid = t.blob_oid AND g.idx = t.idx
ORDER BY rank, NOT exported, name, path, start_line`
	res, err := r.e.SQL(ctx, q, a.list...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	out := make([]SymbolHit, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, SymbolHit{Name: row[0].(string), Kind: row[1].(string), Container: text(row[2]), Path: row[3].(string),
			StartLine: *integer(row[4]), Signature: text(row[5]), Rank: int(*integer(row[6])), Blob: row[8].(string)})
		total = row[7].(int64)
	}
	return out, total, nil
}

// CommitHit is a commit Search found. Rank is RankExact for a commit whose id starts with
// the text, RankAny otherwise.
type CommitHit struct {
	OID      string
	Subject  *string
	Author   *string
	AuthorTS *int64
	Rank     int
}

// hexID is whether text can be the start of a commit id: 4 hex digits or more.
var hexID = regexp.MustCompile(`^[0-9a-f]{4,}$`)

// SearchCommits is the first limit commits of the first-parent chain from head whose
// message holds every word, or whose id starts with the text, newest first after the
// latter, and how many there are.
func (r *Repo) SearchCommits(ctx context.Context, head git.OID, words []string, limit int) ([]CommitHit, int64, error) {
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	a := &sqlArgs{}
	chain := a.renumber(`SELECT ch.pos, ch.commit_oid FROM fp_chain ch WHERE ch.chain = ? AND ch.pos >= ?`, []any{ch.id, start})
	hex := ""
	if len(words) == 1 && hexID.MatchString(words[0]) {
		hex = words[0]
	}
	h := a.add(hex)
	q := `SELECT commit_oid, subject, author_name, author_ts, rank, count(*) OVER () FROM (
  SELECT DISTINCT ON (ch.pos) c.commit_oid, split_part(c.message, chr(10), 1) AS subject, c.author_name, c.author_ts, ch.pos,
    CASE WHEN ` + h + ` <> '' AND starts_with(c.commit_oid, ` + h + `) THEN 0 ELSE 3 END AS rank
  FROM (` + chain + `) ch JOIN commits c ON c.commit_oid = ch.commit_oid
  WHERE (` + h + ` <> '' AND starts_with(c.commit_oid, ` + h + `)) OR (` + a.match("lower(c.message)", words) + `)
  ORDER BY ch.pos)
ORDER BY rank, pos LIMIT ` + a.add(limit)
	res, err := r.e.SQL(ctx, q, a.list...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	out := make([]CommitHit, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, CommitHit{OID: row[0].(string), Subject: text(row[1]), Author: text(row[2]), AuthorTS: integer(row[3]), Rank: int(*integer(row[4]))})
		total = row[5].(int64)
	}
	return out, total, nil
}

// PersonHit is an author Search found, by name: never an email.
type PersonHit struct {
	Name    string
	Commits int64
	LastTS  *int64
	Rank    int
	// Noreply is a forge noreply address the name committed with (GitHub or GitLab), for
	// the forge profile; empty when none. The gateway never sends it.
	Noreply string
	// Account is the GitHub account of the emails the name committed with (author_logins).
	Account Account
}

// SearchPeople is the first limit author names of the first-parent chain from head that
// hold every word, best first, then by commits, and how many there are. It matches the
// name only, never the email, so a search cannot find someone by their email.
func (r *Repo) SearchPeople(ctx context.Context, head git.OID, words []string, limit int) ([]PersonHit, int64, error) {
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	a := &sqlArgs{}
	commits := a.renumber(r.touching(ch, start-1, ""))
	cond := a.match("lower(author_name)", words)
	rank := a.rank("author_name", "lower(author_name)", words)
	q := `SELECT author_name, commits, last_ts, ` + rank + ` AS rank, count(*) OVER (), noreply, emails FROM (
  SELECT author_name, count(*) AS commits, max(author_ts) FILTER (WHERE ` + PlausibleSQL("author_ts") + `) AS last_ts,
    max(author_email) FILTER (WHERE author_email LIKE '%@users.noreply.github.com' OR author_email LIKE '%@users.noreply.gitlab.com') AS noreply,
    list(DISTINCT lower(trim(author_email))) FILTER (WHERE author_email IS NOT NULL) AS emails
  FROM (` + commits + `) t(commit_oid, author_ts, author_name, subject, pos, author_email)
  WHERE author_name IS NOT NULL AND ` + cond + ` GROUP BY author_name)
ORDER BY rank, commits DESC, author_name LIMIT ` + a.add(limit)
	lg, err := r.Logins(ctx)
	if err != nil {
		return nil, 0, err
	}
	res, err := r.e.SQL(ctx, q, a.list...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	out := make([]PersonHit, 0, len(res.Rows))
	for _, row := range res.Rows {
		h := PersonHit{Name: row[0].(string), Commits: *integer(row[1]), LastTS: integer(row[2]), Rank: int(*integer(row[3])), Noreply: deref(text(row[5]))}
		emails, _ := row[6].([]any)
		for _, e := range emails {
			if e, ok := e.(string); ok {
				h.Account.add(lg.Of(e))
			}
		}
		out = append(out, h)
		total = row[4].(int64)
	}
	return out, total, nil
}
