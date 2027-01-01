package source

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// Builtins are the functions the server ships over the lake (atlas/rfc/0009, part D).
// Each reads one repository at one commit (the head when the call names none), save
// repo_summary, which reads every listed repository at its head, and the run tools, and
// answers its rows as Arrow, so a Call pages them into a Batch and the Arrow route
// streams them. None answers an email: a text that may hold one has it masked.
func (s *Server) Builtins() []function.Builtin {
	return append([]function.Builtin{
		// Observability: the files of the tree and their history, from StatsQuery.
		s.lake(function.Builtin{
			Name: "hot_files", Title: "Hot files", Category: function.CategoryObservability, Pure: true,
			Description: "The files changed most often along the first-parent history. Churn is where bugs and reviews cluster. " +
				"With since or until, every commit reachable from the commit counts, side branches too, merges not, by commit time in [since, until), as git log --no-merges --since --until counts them; a file deleted since still shows, with no language or lines. " +
				"A since that is not a time is a commit, tag or branch: only the commits reachable from the commit and not from it count, as git log --no-merges since..HEAD (a number is always Unix seconds). " +
				"With last, only the newest last of those commits count, as git log --no-merges -n last: the file most of the last 50 commits change is last=50 limit=1.",
			Tags: []string{"churn", "hotspot", "risk"},
			Params: []function.Param{pathParam, sinceParam, untilParam,
				{Name: "last", Type: function.ParamInt, Default: "0", Min: 0, Max: 1000000, Description: "count only the newest last non-merge commits; 0 is all"},
				limitParam(50)},
			Columns: []function.Col{pathCol, languageCol, roleCol,
				{Name: "commits", Type: function.Int, Description: "commits that changed the file"},
				{Name: "authors", Type: function.Int, Description: "distinct authors of those commits"},
				{Name: "lines", Type: function.Int, Description: "lines in the file at the commit; empty for a file deleted since"}, {Name: "last_time", Type: function.Int, Description: "author time of the last change, Unix seconds"}},
		}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
			if call.Args["since"] == "" && call.Args["until"] == "" && call.Int("last") == 0 {
				return overStats(func(c function.BuiltinCall) (string, []any) {
					return `SELECT path, language, role, commits, authors, lines, last_time FROM s WHERE commits > 0
ORDER BY commits DESC, path LIMIT ` + limit(c), nil
				})(ctx, r, c, call)
			}
			rg, not, err := windowOrRev(ctx, r, call)
			if err != nil {
				return query.Named{}, err
			}
			h, err := r.HotWindowQuery(ctx, c, not, call.Args["path"], rg, call.Int("last"))
			if err != nil {
				return query.Named{}, err
			}
			n, err := r.StatsQuery(ctx, c, call.Args["path"])
			if err != nil {
				return query.Named{}, err
			}
			return with("s", n, `SELECT h.path, s.language, s.role, h.commits, h.authors, s.lines, h.last_time
FROM (`+h.SQL+`) h LEFT JOIN s USING (path) ORDER BY h.commits DESC, h.path LIMIT `+limit(call), h.Args), nil
		}),
		s.lake(function.Builtin{
			Name: "stale_files", Title: "Stale files", Category: function.CategoryObservability, Pure: true,
			Description: "Source files nobody has changed for the longest time, generated and vendored files left out. Old code no one remembers is where upgrades break.",
			Tags:        []string{"age", "maintenance", "abandoned"},
			Params:      []function.Param{pathParam, limitParam(50)},
			Columns: []function.Col{pathCol, languageCol, roleCol,
				{Name: "lines", Type: function.Int, Description: "lines in the file"}, {Name: "commits", Type: function.Int, Description: "commits that changed the file"},
				{Name: "last_commit", Type: function.Text, Description: "the id of the last commit that changed the file"}, {Name: "last_time", Type: function.Int, Description: "author time of the last change, Unix seconds"}},
		}, overStats(func(c function.BuiltinCall) (string, []any) {
			return `SELECT path, language, role, lines, commits, last_commit, last_time FROM s
WHERE kind IN ('file', 'exec') AND last_time IS NOT NULL AND coalesce(role, '') NOT IN ('generated', 'vendor')
ORDER BY last_time, path LIMIT ` + limit(c), nil
		})),
		s.lake(function.Builtin{
			Name: "lone_maintainer", Title: "Files with one author", Category: function.CategoryObservability, Pure: true,
			Description: "Files that changed several times but only ever by one person: the bus factor of the code, biggest first. Generated and vendored files are left out.",
			Tags:        []string{"bus-factor", "ownership", "knowledge", "risk"},
			Params: []function.Param{pathParam, {Name: "min_commits", Type: function.ParamInt, Default: "3", Min: 1, Max: 100000,
				Description: "the fewest commits a file needs to count"}, limitParam(50)},
			Columns: []function.Col{pathCol, languageCol, {Name: "lines", Type: function.Int, Description: "lines in the file"},
				{Name: "commits", Type: function.Int, Description: "commits that changed the file, all by one author"}, {Name: "last_time", Type: function.Int, Description: "author time of the last change, Unix seconds"}},
		}, overStats(func(c function.BuiltinCall) (string, []any) {
			return `SELECT path, language, lines, commits, last_time FROM s
WHERE authors = 1 AND commits >= ` + strconv.Itoa(c.Int("min_commits")) + ` AND kind IN ('file', 'exec') AND coalesce(role, '') NOT IN ('generated', 'vendor')
ORDER BY lines DESC NULLS LAST, path LIMIT ` + limit(c), nil
		})),
		s.lake(function.Builtin{
			Name: "largest_files", Title: "Largest files", Category: function.CategoryObservability, Pure: true,
			Description: "The biggest files of the tree by bytes, with their lines and role.",
			Tags:        []string{"size", "bloat"},
			Params:      []function.Param{pathParam, limitParam(50)},
			Columns: []function.Col{pathCol, languageCol, roleCol,
				{Name: "size", Type: function.Int, Description: "bytes"}, {Name: "lines", Type: function.Int, Description: "lines in the file"}},
		}, overStats(func(c function.BuiltinCall) (string, []any) {
			return `SELECT path, language, role, size, lines FROM s WHERE size IS NOT NULL ORDER BY size DESC, path LIMIT ` + limit(c), nil
		})),
		s.lake(function.Builtin{
			Name: "language_breakdown", Title: "Languages", Category: function.CategoryObservability, Pure: true,
			Description: "Files, lines and bytes per language under a path.",
			Tags:        []string{"languages", "inventory", "size"},
			Params:      []function.Param{pathParam},
			Columns: []function.Col{{Name: "language", Type: function.Text, Description: "the language; (unknown) for files without one"}, {Name: "files", Type: function.Int, Description: "files of the language"},
				{Name: "lines", Type: function.Int, Description: "lines in those files"}, {Name: "bytes", Type: function.Int, Description: "bytes in those files"}},
		}, overStats(func(function.BuiltinCall) (string, []any) {
			return `SELECT coalesce(language, '(unknown)') AS language, count(*) AS files, sum(coalesce(lines, 0))::BIGINT AS lines,
  sum(coalesce(size, 0))::BIGINT AS bytes
FROM s WHERE kind IN ('file', 'exec') GROUP BY 1 ORDER BY lines DESC, files DESC, language`, nil
		})),
		s.lake(function.Builtin{
			Name: "role_breakdown", Title: "File roles", Category: function.CategoryObservability, Pure: true,
			Description: "Files and lines per role: code, test, docs, config, build, deploy, ci, generated, vendor and the rest. Shows the test and docs share at a glance.",
			Tags:        []string{"tests", "docs", "inventory", "ratio"},
			Params:      []function.Param{pathParam},
			Columns:     []function.Col{{Name: "role", Type: function.Text, Description: "the role of the files; empty when none"}, {Name: "files", Type: function.Int, Description: "files of the role"}, {Name: "lines", Type: function.Int, Description: "lines in those files"}},
		}, overStats(func(function.BuiltinCall) (string, []any) {
			return `SELECT coalesce(role, 'other') AS role, count(*) AS files, sum(coalesce(lines, 0))::BIGINT AS lines
FROM s WHERE kind IN ('file', 'exec', 'symlink') GROUP BY 1 ORDER BY files DESC, role`, nil
		})),
		s.lake(function.Builtin{
			Name: "directory_churn", Title: "Churn per directory", Category: function.CategoryObservability, Pure: true,
			Description: "Per directory at a depth: files, lines, the changes to its files and when it last changed. Finds the busy subsystems.",
			Tags:        []string{"churn", "subsystem", "hotspot"},
			Params: []function.Param{pathParam, {Name: "depth", Type: function.ParamInt, Default: "1", Min: 1, Max: 12,
				Description: "how many path segments name a directory"}, limitParam(100)},
			Columns: []function.Col{{Name: "dir", Type: function.Text, Description: "the directory, as many path segments as depth"}, {Name: "files", Type: function.Int, Description: "files under it"}, {Name: "lines", Type: function.Int, Description: "lines in those files"},
				{Name: "changes", Type: function.Int, Description: "the commits of its files, summed"},
				{Name: "max_authors", Type: function.Int, Description: "the most authors one file has"},
				{Name: "last_time", Type: function.Int, Description: "author time of the last change in the directory, Unix seconds"}},
		}, overStats(func(c function.BuiltinCall) (string, []any) {
			d := strconv.Itoa(c.Int("depth"))
			return `SELECT CASE WHEN len(string_split(path, '/')) > ` + d + ` THEN array_to_string(string_split(path, '/')[1:` + d + `], '/') ELSE '.' END AS dir,
  count(*) AS files, sum(coalesce(lines, 0))::BIGINT AS lines, sum(commits)::BIGINT AS changes, max(authors) AS max_authors, max(last_time) AS last_time
FROM s WHERE kind IN ('file', 'exec') GROUP BY 1 ORDER BY changes DESC, dir LIMIT ` + limit(c), nil
		})),

		// History.
		s.lake(function.Builtin{
			Name: "activity", Title: "Commit activity", Category: function.CategoryHistory, Pure: true,
			Description: "Commits and distinct authors per hour, day, week, month or year along the first-parent history, oldest first.",
			Tags:        []string{"commits", "cadence", "timeline", "velocity"},
			Params: []function.Param{pathParam,
				{Name: "bucket", Type: function.ParamChoice, Default: "month", Choices: query.Buckets, Description: "the span each row counts"},
				sinceParam, untilParam},
			Columns: []function.Col{{Name: "start", Type: function.Int, Description: "the bucket's first second, Unix seconds"},
				{Name: "commits", Type: function.Int, Description: "commits in the bucket"}, {Name: "authors", Type: function.Int, Description: "distinct authors in the bucket"},
				{Name: "commit", Type: function.Text, Description: "the newest commit of the bucket"},
				{Name: "author_ts", Type: function.Int, Description: "the author time of commit, Unix seconds"},
				{Name: "first_commit", Type: function.Text, Description: "the oldest commit of the bucket"}},
		}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
			rg, err := window(call)
			if err != nil {
				return query.Named{}, err
			}
			return r.ActivityQuery(ctx, c, call.Args["path"], call.Args["bucket"], rg)
		}),
		s.lake(function.Builtin{
			Name: "commit_heatmap", Title: "Commits by weekday and hour", Category: function.CategoryHistory, Pure: true,
			Description: "Commits along the first-parent history per day of the week and hour of the day, on the author's own clock or UTC: when the work happens. Slots with no commit are left out.",
			Tags:        []string{"commits", "cadence", "time-zone", "working-hours"},
			Params: []function.Param{pathParam,
				{Name: "tz", Type: function.ParamChoice, Default: "author", Choices: query.HeatmapZones, Description: "author reads each commit in its author's time zone, utc in UTC"},
				sinceParam, untilParam},
			Columns: []function.Col{{Name: "dow", Type: function.Int, Description: "day of the week, 0 Sunday to 6 Saturday"},
				{Name: "hour", Type: function.Int, Description: "0 to 23"}, {Name: "commits", Type: function.Int, Description: "commits in the slot"}},
		}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
			rg, err := window(call)
			if err != nil {
				return query.Named{}, err
			}
			return r.HeatmapQuery(ctx, c, call.Args["path"], call.Args["tz"], rg)
		}),
		s.lake(function.Builtin{
			Name: "co_changes", Title: "Files changed together", Category: function.CategoryHistory, Pure: true,
			Description: "The files changed in the same commits as a file or directory, most often first: what else a change to it touches. " +
				"Every commit reachable from the commit counts, side branches too, merges not, as git log --no-merges --full-diff --name-only -- path lists them. A renamed file shows under both names.",
			Tags: []string{"coupling", "blast-radius", "co-change", "impact"},
			Params: []function.Param{{Name: "path", Type: function.ParamPath, Required: true, Description: "the file or directory whose commits are read"},
				limitParam(50)},
			Columns: []function.Col{{Name: "path", Type: function.Text, Description: "a file changed in some of those commits, outside path"},
				{Name: "commits", Type: function.Int, Description: "how many of path's commits changed it"},
				{Name: "path_commits", Type: function.Int, Description: "how many commits changed path"}},
		}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
			return r.CoChangesQuery(ctx, c, call.Args["path"], call.Int("limit"))
		}),
		s.lake(function.Builtin{
			Name: "introduced_by", Title: "Commits that added or removed a text", Category: function.CategoryHistory, Pure: true,
			Description: "The commits that changed how many times an exact text occurs in a file, oldest first: the first one added it, a later one may have removed it. " +
				"The text matches exactly, case and spaces included, as git log --reverse -S text -- path finds it; with match=regex it is a regular expression (RE2) and the commits are those that change how many times it matches in a file, as git log -S --pickaxe-regex. Every commit reachable from the commit counts, side branches too, merges not.",
			Tags: []string{"pickaxe", "regression", "bisect", "origin", "blame"},
			Params: []function.Param{{Name: "text", Type: function.ParamString, Required: true, Description: "the exact text to look for, or the regular expression with match=regex"},
				{Name: "match", Type: function.ParamChoice, Choices: []string{"exact", "regex"}, Default: "exact", Description: "exact text (default) or a regular expression; an invalid one is refused"},
				pathParam, limitParam(5)},
			Columns: []function.Col{{Name: "commit", Type: function.Text, Description: "the commit's full id"}, {Name: "path", Type: function.Text, Description: "the first file whose count changed"},
				{Name: "before", Type: function.Int, Description: "times the text occurs in that file before the commit"},
				{Name: "after", Type: function.Int, Description: "times it occurs after"},
				authorCol, {Name: "time", Type: function.Int, Description: "author time, Unix seconds"},
				{Name: "commit_time", Type: function.Int, Description: "commit time, Unix seconds"},
				{Name: "subject", Type: function.Text, Description: "the first line of the message"}},
		}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
			done, err := s.place(ctx, s.pasts, false)
			if err != nil {
				return query.Named{}, err
			}
			defer done()
			n, err := r.IntroducedByQuery(ctx, c, call.Args["path"], call.Args["text"], call.Args["match"] == "regex", call.Int("limit"))
			if err != nil {
				return query.Named{}, err
			}
			n.SQL = `SELECT commit, path, before, after, author, time, commit_time, ` + query.HideEmailsSQL("subject") + ` AS subject FROM (` + n.SQL + `)`
			return n, nil
		}),
		s.lake(function.Builtin{
			Name: "commit_diff", Title: "A commit's diff", Category: function.CategoryHistory, Pure: true,
			Description: "The unified diff a commit makes against its first parent (a root commit against the empty tree), as git diff-tree -p prints it: " +
				"one row with the text. With path, only the changes at or under it. A diff over max_bytes is cut at a whole line and truncated says so; " +
				"for the files and line counts of the commit, source_get_commit.",
			Tags: []string{"diff", "patch", "commit", "review"},
			Params: []function.Param{pathParam,
				{Name: "max_bytes", Type: function.ParamInt, Default: strconv.Itoa(maxPatchBytes), Min: 1, Max: maxPatchCap, Description: "the most bytes of diff to answer"}},
			Columns: []function.Col{{Name: "commit", Type: function.Text, Description: "the commit's full id"},
				{Name: "patch", Type: function.Text, Description: "the unified diff; empty when the commit changes nothing (under path)"},
				{Name: "truncated", Type: function.Bool, Description: "whether the diff was cut at max_bytes"}},
		}, s.commitDiff),
		// Not pure: a new tag on the same head changes the answer, so it is never cached.
		s.lake(function.Builtin{
			Name: "releases", Title: "Releases", Category: function.CategoryHistory,
			Description: "Release tags of the last snapshot named prefix then MAJOR.MINOR.PATCH (v1.2.3), newest version first, with the commit each tag names. Versions are compared by number, so v0.10.0 is newer than v0.9.9. The tags are the repository's, whatever commit the call names.",
			Tags:        []string{"release", "tags", "version", "semver"},
			Params: []function.Param{
				{Name: "prefix", Type: function.ParamString, Default: "v", Description: "the text before the version in the tag name; empty for bare 1.2.3 tags"},
				limitParam(20)},
			Columns: []function.Col{{Name: "release", Type: function.Text, Description: "the tag name"},
				{Name: "commit", Type: function.Text, Description: "the commit the tag names, peeled for an annotated tag"},
				{Name: "committer_ts", Type: function.Int, Description: "the commit time of that commit, Unix seconds"}},
		}, func(_ context.Context, r *query.Repo, _ git.OID, c function.BuiltinCall) (query.Named, error) {
			p := c.Args["prefix"]
			return query.Named{SQL: `SELECT substr(f.name, 11) AS release, c.commit_oid AS commit, c.committer_ts
FROM refs f JOIN commits c ON c.commit_oid = coalesce(f.peeled_oid, f.target_oid)
WHERE f.snapshot_id = ? AND starts_with(f.name, 'refs/tags/' || ?)
  AND regexp_matches(substr(f.name, 11 + length(?)), '^[0-9]+\.[0-9]+\.[0-9]+$')
ORDER BY string_split(substr(f.name, 11 + length(?)), '.')::BIGINT[] DESC, f.name LIMIT ` + limit(c),
				Args: []any{r.Snapshot, p, p, p}, Release: func() {}}, nil
		}),

		// Security: the advisories of the lake against this repository.
		s.lake(securityFixes("security_fix_commits", "Security fix commits",
			"Commits of this repository that fix a vulnerability: an advisory (OSV, with CISA KEV and EPSS) names the commit as its fix, or the commit's message names a CVE or GHSA id. Known-exploited and highest score first; found_by says which. Every commit the lake holds for the repository counts.",
			false), fixCommits(false)),
		s.lake(securityFixes("known_exploited_fixes", "Fixes of known-exploited bugs",
			"Commits of this repository that fix a vulnerability on the CISA Known Exploited Vulnerabilities list. A branch or release without them is exposed to attacks seen in the wild.",
			true), fixCommits(true)),
		s.lake(function.Builtin{
			Name: "binary_files", Title: "Binary files", Category: function.CategorySecurity, Pure: true,
			Description: "Files whose content holds a NUL byte, biggest first. Binaries in a source tree cannot be reviewed and have hidden backdoors before.",
			Tags:        []string{"binary", "supply-chain", "review"},
			Params:      []function.Param{pathParam, limitParam(100)},
			Columns:     []function.Col{pathCol, {Name: "size", Type: function.Int, Description: "bytes"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT DISTINCT ON (f.path) f.path, b.size FROM f JOIN blobs b ON b.blob_oid = f.oid
WHERE f.kind IN ('file', 'exec') AND b.is_binary ORDER BY b.size DESC, f.path LIMIT ` + limit(c), nil
		})),

		// Quality: what the parsers took out of the source (Go today).
		s.lake(function.Builtin{
			Name: "todo_comments", Title: "TODO comments", Category: function.CategoryQuality,
			Description: "TODO, FIXME, HACK and XXX comments in parsed source, with their line. Emails in the text are masked.",
			Tags:        []string{"todo", "fixme", "debt", "comments"},
			Params: []function.Param{pathParam, {Name: "tag", Type: function.ParamChoice, Default: "any",
				Choices: []string{"any", "TODO", "FIXME", "HACK", "XXX"}, Description: "only this marker"}, limitParam(200)},
			Columns: []function.Col{pathCol, {Name: "line", Type: function.Int, Description: "the line the comment starts on"},
				{Name: "tag", Type: function.Text, Description: "the marker: TODO, FIXME, HACK or XXX"}, {Name: "text", Type: function.Text, Description: "the comment, at most 300 characters"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT path, line, tag, text FROM (
  SELECT f.path, c.start_line::BIGINT AS line, regexp_extract(c.text, '\b(TODO|FIXME|HACK|XXX)\b', 1) AS tag,
    left(` + query.HideEmailsSQL("trim(c.text)") + `, 300) AS text
  FROM f JOIN comments c ON c.blob_oid = f.oid
  WHERE f.kind IN ('file', 'exec') AND NOT c.directive AND regexp_matches(c.text, '\b(TODO|FIXME|HACK|XXX)\b'))
WHERE ? = 'any' OR tag = ? ORDER BY path, line LIMIT ` + limit(c), []any{c.Args["tag"], c.Args["tag"]}
		})),
		s.lake(function.Builtin{
			Name: "parse_errors", Title: "Files that do not parse", Category: function.CategoryQuality,
			Description: "Source files the parser reported syntax errors for, most errors first, with the first error.",
			Tags:        []string{"syntax", "broken", "parse"},
			Params:      []function.Param{pathParam, limitParam(100)},
			Columns: []function.Col{pathCol, languageCol,
				{Name: "errors", Type: function.Int, Description: "syntax errors in the file"}, {Name: "error", Type: function.Text, Description: "the first error, with its position"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			// parse_status is by blob: every empty file shares one blob, so the row only
			// counts for a path of the parser's language. The latest run decides, so a
			// file a later run parsed is left out.
			return `SELECT path, language, errors, error FROM (
  SELECT f.path, p.language, p.status, p.errors::BIGINT AS errors, ` + query.HideEmailsSQL("coalesce(p.error, '')") + ` AS error
  FROM f JOIN file_versions v ON v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode
  JOIN parse_status p ON p.blob_oid = f.oid AND p.language = v.language
  QUALIFY row_number() OVER (PARTITION BY f.path ORDER BY p.run_id DESC) = 1)
WHERE status = 'syntax_error' ORDER BY errors DESC, path LIMIT ` + limit(c), nil
		})),
		s.lake(function.Builtin{
			Name: "exported_api", Title: "Exported API", Category: function.CategoryQuality,
			Description: "The exported functions, methods, types, constants and variables of parsed source, and whether each has a doc comment. documented=no lists the public API with no docs. " +
				"container=T lists the exported methods and fields of type T, T and *T receivers alike. line is the declaration's own line, after its doc comment.",
			Tags: []string{"api", "docs", "undocumented", "symbols", "methods"},
			Params: []function.Param{pathParam,
				{Name: "documented", Type: function.ParamChoice, Default: "any", Choices: []string{"any", "yes", "no"}, Description: "only documented or undocumented ones"},
				{Name: "container", Type: function.ParamString, Description: "only the members of this type (a method's receiver, a field's struct); a leading * is ignored"},
				limitParam(500)},
			Columns: []function.Col{pathCol, {Name: "kind", Type: function.Text, Description: "the kind of symbol, such as function, method, type, constant, variable or field"}, {Name: "name", Type: function.Text, Description: "the symbol's name"},
				{Name: "container", Type: function.Text, Description: "the receiver of a method, the type of a field"},
				{Name: "line", Type: function.Int, Description: "the line the name is declared on, after any doc comment"}, {Name: "documented", Type: function.Bool, Description: "whether a doc comment is attached"}},
		}, exportedAPI),
		s.lake(function.Builtin{
			Name: "largest_functions", Title: "Longest functions", Category: function.CategoryQuality,
			Description: "Functions and methods by their length in lines, longest first. Long functions are hard to review and test.",
			Tags:        []string{"complexity", "size", "refactor"},
			Params:      []function.Param{pathParam, limitParam(100)},
			Columns: []function.Col{pathCol, {Name: "name", Type: function.Text, Description: "the symbol's name"}, {Name: "container", Type: function.Text, Description: "the receiver type or class of a method; empty for a function"},
				{Name: "line", Type: function.Int, Description: "the line the name is declared on, after any doc comment"}, {Name: "lines", Type: function.Int, Description: "lines of the function, its doc comment included"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT f.path, s.name, s.container, ` + query.DeclLineSQL("s") + ` AS line, (s.end_line - s.start_line + 1)::BIGINT AS lines
FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE s.kind IN ('function', 'method')
ORDER BY lines DESC, f.path, line LIMIT ` + limit(c), nil
		})),
		s.lake(function.Builtin{
			Name: "duplicate_functions", Title: "Duplicated functions", Category: function.CategoryQuality,
			Description: "Functions and methods whose bodies are the same, whitespace aside, in more than one place. A bug fixed in one copy stays in the others.",
			Tags:        []string{"duplicate", "copy-paste", "clone", "refactor"},
			Params: []function.Param{pathParam, {Name: "min_lines", Type: function.ParamInt, Default: "5", Min: 1, Max: 10000,
				Description: "the shortest body that counts"}, limitParam(100)},
			Columns: []function.Col{{Name: "body_hash", Type: function.Text, Description: "a hash of the body, whitespace aside; equal hashes are copies"}, {Name: "copies", Type: function.Int, Description: "how many places hold that body"}, {Name: "lines", Type: function.Int, Description: "lines of the longest copy"},
				{Name: "places", Type: function.Text, Description: "path:line name of the first 20 copies"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT s.body_hash, count(*) AS copies, max(s.end_line - s.start_line + 1)::BIGINT AS lines,
  array_to_string(list(f.path || ':' || ` + query.DeclLineSQL("s") + ` || ' ' || s.name ORDER BY f.path, s.start_line)[1:20], ', ') AS places
FROM f JOIN symbols s ON s.blob_oid = f.oid
WHERE s.kind IN ('function', 'method') AND s.body_hash IS NOT NULL AND s.end_line - s.start_line + 1 >= ` + strconv.Itoa(c.Int("min_lines")) + `
GROUP BY s.body_hash HAVING count(*) > 1 ORDER BY copies * lines DESC, s.body_hash LIMIT ` + limit(c), nil
		})),

		// Dependencies.
		s.lake(function.Builtin{
			Name: "top_imports", Title: "Most imported packages", Category: function.CategoryDependencies,
			Description: "The packages parsed source imports, by how many files import each. stdlib tells the standard library (no dot in the first path element) from the rest.",
			Tags:        []string{"imports", "packages", "third-party"},
			Params: []function.Param{pathParam,
				{Name: "scope", Type: function.ParamChoice, Default: "all", Choices: []string{"all", "external", "stdlib"}, Description: "which imports"},
				limitParam(100)},
			Columns: []function.Col{{Name: "import", Type: function.Text, Description: "the import path"}, {Name: "stdlib", Type: function.Bool, Description: "whether it is in the standard library"}, {Name: "files", Type: function.Int, Description: "files that import it"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT import, stdlib, files FROM (
  SELECT i.path AS import, NOT contains(split_part(i.path, '/', 1), '.') AS stdlib, count(DISTINCT f.path) AS files
  FROM f JOIN imports i ON i.blob_oid = f.oid AND ` + importRow + ` GROUP BY 1, 2)
WHERE ? = 'all' OR stdlib = (? = 'stdlib') ORDER BY files DESC, import LIMIT ` + limit(c), []any{c.Args["scope"], c.Args["scope"]}
		})),
		s.lake(function.Builtin{
			Name: "import_users", Title: "Who imports a package", Category: function.CategoryDependencies,
			Description: "The files that import a package or one under it, such as crypto/md5, unsafe or a vulnerable module, with the line.",
			Tags:        []string{"imports", "usage", "blast-radius", "security"},
			Params: []function.Param{{Name: "import", Type: function.ParamString, Required: true, Description: "the import path"},
				pathParam, limitParam(500)},
			Columns: []function.Col{pathCol, {Name: "import", Type: function.Text, Description: "the import path as written"},
				{Name: "alias", Type: function.Text, Description: "the name the file imports it under; empty when none"}, {Name: "line", Type: function.Int, Description: "the line of the import"}},
		}, overFiles(func(c function.BuiltinCall) (string, []any) {
			return `SELECT f.path, i.path AS import, i.alias, i.start_line::BIGINT AS line FROM f JOIN imports i ON i.blob_oid = f.oid
WHERE ` + importRow + ` AND (i.path = ? OR starts_with(i.path, ? || '/')) ORDER BY f.path, line LIMIT ` + limit(c), []any{c.Args["import"], c.Args["import"]}
		})),
		s.lake(function.Builtin{
			Name: "submodules", Title: "Submodules", Category: function.CategoryDependencies, Pure: true,
			Description: "The git submodules of the tree: the path, the commit it pins and the URL .gitmodules gives, with any user and password taken out.",
			Tags:        []string{"gitlink", "vendored", "supply-chain"},
			Params:      []function.Param{pathParam},
			Columns: []function.Col{pathCol, {Name: "commit_oid", Type: function.Text, Description: "the commit the submodule pins"},
				{Name: "url", Type: function.Text, Description: "the URL .gitmodules gives, with any user and password taken out"}, {Name: "branch", Type: function.Text, Description: "the branch .gitmodules names; empty when none"}},
		}, overFiles(func(function.BuiltinCall) (string, []any) {
			return `SELECT DISTINCT ON (f.path) f.path, f.oid AS commit_oid, regexp_replace(m.url, '://[^/@]*@', '://') AS url, m.branch
FROM f LEFT JOIN submodules m ON m.path = f.path
  AND m.gitmodules_blob_oid IN (SELECT oid FROM f WHERE path = '.gitmodules')
WHERE f.kind = 'gitlink' ORDER BY f.path`, nil
		})),
		s.repoSummary(),
		s.sharedAuthors(),
		s.changesSince(),
	}, s.agentTools()...)
}

// pathParam is the directory or file a built-in reads under.
var pathParam = function.Param{Name: "path", Type: function.ParamPath, Description: "a directory or file; empty is the whole tree"}

// sinceParam and untilParam bound a time window, read by window.
var (
	sinceParam = function.Param{Name: "since", Type: function.ParamString, Description: "RFC 3339 or Unix seconds; empty is open"}
	untilParam = function.Param{Name: "until", Type: function.ParamString, Description: "RFC 3339 or Unix seconds; empty is open"}
)

// window is the since and until params as a range.
func window(c function.BuiltinCall) (query.Range, error) {
	return rangeParams(url.Values{"since": {c.Args["since"]}, "until": {c.Args["until"]}})
}

// windowOrRev is window, except that a since that is no time (not RFC 3339, not Unix
// seconds) is a commit, tag or branch, resolved to the commit that the window leaves
// out the history of (git log rev..HEAD). A number is a time, never a short commit id.
func windowOrRev(ctx context.Context, r *query.Repo, c function.BuiltinCall) (query.Range, git.OID, error) {
	v := c.Args["since"]
	if _, ok := parseTime(v); v == "" || ok {
		rg, err := window(c)
		return rg, "", err
	}
	not, err := r.At(ctx, v, "commit")
	if err != nil {
		return query.Range{}, "", err
	}
	rg, err := rangeParams(url.Values{"until": {c.Args["until"]}})
	return rg, not, err
}

// limitParam is the most rows a built-in answers, def by default.
func limitParam(def int) function.Param {
	return function.Param{Name: "limit", Type: function.ParamInt, Default: strconv.Itoa(def), Min: 1, Max: function.MaxBuiltinRows,
		Description: "the most rows"}
}

// limit is the limit param as SQL. It is a checked int, so it is safe in the text.
func limit(c function.BuiltinCall) string { return strconv.Itoa(c.Int("limit")) }

// lakeQuery is the query of a built-in at a resolved commit.
type lakeQuery func(ctx context.Context, r *query.Repo, commit git.OID, call function.BuiltinCall) (query.Named, error)

// lake makes b run q: it holds the lake state, resolves the repository and the commit
// (the head when the call names none), and answers the rows as Arrow. Releasing the
// reader frees the query and the state.
//
// A cached answer is keyed on the repository's version as well as on the commit: a parse or a
// sync that rewrites the rows of a commit (a parser upgrade, a read model built later)
// makes a new version, so the answer from before it is not served again, and a crawl of another
// repository does not (repoVersion). b.Version,
// when set, names what else the answer reads (the advisory files).
func (s *Server) lake(b function.Builtin, q lakeQuery) function.Builtin {
	if v := b.Version; v != nil {
		b.Version = func(repo string) string { return s.repoVersion(repo) + "\x00" + v(repo) }
	} else {
		b.Version = s.repoVersion
	}
	b.Run = func(ctx context.Context, call function.BuiltinCall) (_ array.RecordReader, err error) {
		st, release, err := s.acquire(ctx)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err != nil {
				release()
			}
		}()
		r, err := st.repo(call.Repository)
		if err != nil {
			return nil, err
		}
		c, err := r.AnswerAt(ctx, call.Commit)
		if err != nil {
			return nil, StatusOf(err)
		}
		var n query.Named
		var rr array.RecordReader
		// The engine has computed the whole answer when Arrow returns, so a slow reader holds no turn.
		compute := func() (err error) {
			if n, err = q(ctx, r, c, call); lacksMemory(err) {
				return err
			} else if err != nil {
				return StatusOf(err)
			}
			if rr, err = s.turns.arrow(ctx, r, n); err != nil {
				n.Release()
			}
			return err
		}
		if err = s.turns.run(ctx, compute); lacksMemory(err) {
			var again bool
			if again, err = s.waitUses(ctx, st, r, usesWait, err); again {
				err = s.turns.run(ctx, compute)
			}
		}
		if err != nil {
			return nil, s.queryError(ctx, err)
		}
		return &heldReader{RecordReader: rr, done: func() { n.Release(); release() }}, nil
	}
	return b
}

// overStats is a query over StatsQuery at the path param, as the table s.
func overStats(sel func(function.BuiltinCall) (string, []any)) lakeQuery {
	return func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
		n, err := r.StatsQuery(ctx, c, call.Args["path"])
		if err != nil {
			return query.Named{}, err
		}
		sql, args := sel(call)
		return with("s", n, sql, args), nil
	}
}

// overFiles is a query over the files of the tree (path, kind, mode, oid) under the path
// param, as the table f.
func overFiles(sel func(function.BuiltinCall) (string, []any)) lakeQuery {
	return func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
		n, err := r.FindQuery(ctx, c, "", "")
		if err != nil {
			return query.Named{}, err
		}
		p := call.Args["path"]
		n.SQL = `SELECT * FROM (` + n.SQL + `) WHERE ? = '' OR path = ? OR starts_with(path, ? || '/')`
		n.Args = append(n.Args, p, p, p)
		sql, args := sel(call)
		return with("f", n, sql, args), nil
	}
}

// exportedAPI is the exported_api query: the symbols of the files under the path that are
// exported, by the parser and, for Rust, by the module tree of the commit's tree
// (Repo.ExportedSQL derives the Rust rules of a tree on its first query). A field counts only when a
// container is asked for: then it is a member of T.
func exportedAPI(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
	under := call.Args["path"]
	exported, err := r.ExportedSQLUnder(ctx, c, "s", "f.path", under)
	if err != nil {
		return query.Named{}, err
	}
	return overFiles(func(c function.BuiltinCall) (string, []any) {
		return exportedAPISQL(c, exported)
	})(ctx, r, c, call)
}

// exportedAPISQL is the select of exported_api over f, and its args. A named container T is
// matched as s.container IN (T, *T), since no container in the lake starts with two *. It
// was the ltrim of every symbol's container compared in an OR on the bound value: DuckDB
// plans a prepared statement before it sees the value, so that form computed ltrim for
// every symbol of the files in scope, about 2 CPU-seconds a call on golang/go. With no
// container, or a container of only *, the filter is as before: written as a literal
// s.kind <> 'field' it measured slower, not faster.
func exportedAPISQL(c function.BuiltinCall, exported string) (string, []any) {
	doc := c.Args["documented"]
	cond := `(? = '' AND s.kind <> 'field' OR ltrim(coalesce(s.container, ''), '*') = ltrim(?, '*'))`
	args := []any{doc, doc, c.Args["container"], c.Args["container"]}
	if t := strings.TrimLeft(c.Args["container"], "*"); t != "" {
		cond = `s.container IN (?, ?)`
		args = []any{doc, doc, t, "*" + t}
	}
	return `SELECT f.path, s.kind, s.name, s.container, ` + query.DeclLineSQL("s") + ` AS line, s.doc IS NOT NULL AS documented
FROM f JOIN symbols s ON s.blob_oid = f.oid
WHERE ` + exported + ` AND (? = 'any' OR (s.doc IS NOT NULL) = (? = 'yes'))
  AND ` + cond + `
ORDER BY f.path, s.start_line LIMIT ` + limit(c), args
}

// with puts n as the table name in front of the query sel and its args.
func with(name string, n query.Named, sel string, args []any) query.Named {
	n.SQL = "WITH " + name + " AS (" + n.SQL + ")\n" + sel
	n.Args = append(n.Args, args...)
	return n
}

// securityFixes is the description of a fix-commit built-in.
func securityFixes(name, title, desc string, kevOnly bool) function.Builtin {
	params := []function.Param{{Name: "severity", Type: function.ParamChoice, Default: "any",
		Choices: severityChoices(), Description: "the lowest severity"}}
	if !kevOnly {
		params = append(params, function.Param{Name: "kev", Type: function.ParamChoice, Default: "any", Choices: []string{"any", "only"},
			Description: "only known-exploited ones"})
	}
	tags := []string{"cve", "advisory", "osv", "kev", "epss", "patch"}
	if kevOnly {
		tags = append(tags, "exploited", "cisa")
	}
	return function.Builtin{
		Name: name, Title: title, Description: desc, Category: function.CategorySecurity, Tags: tags,
		Params: append(params, limitParam(200)),
		Columns: []function.Col{{Name: "commit_oid", Type: function.Text, Description: "the fixing commit's full id"}, {Name: "advisory_id", Type: function.Text, Description: "the advisory's id, such as GHSA-xxxx or an OSV id"},
			{Name: "cve", Type: function.Text, Description: "the CVE id; empty when none"}, {Name: "severity", Type: function.Text, Description: "the advisory's severity: critical, high, medium or low"},
			{Name: "score", Type: function.Float, Description: "CVSS base score"},
			{Name: "kev", Type: function.Bool, Description: "on the CISA KEV list"},
			{Name: "epss", Type: function.Float, Description: "chance of exploitation in the next 30 days"},
			{Name: "summary", Type: function.Text, Description: "the advisory's summary"}, {Name: "author_time", Type: function.Int, Description: "Unix seconds"},
			{Name: "subject", Type: function.Text, Description: "the first line of the commit message"},
			{Name: "found_by", Type: function.Text, Description: "advisory: an advisory names the commit as its fix; message: the commit's message names the id"}},
	}
}

// fixIDs matches the CVE and GHSA ids a commit message names, in any case.
const fixIDs = `(?i)\b(?:CVE-\d{4}-\d{4,}|GHSA(?:-[23456789cfghjmpqrvwx]{4}){3})\b`

// fixCommits finds the fix commits of the repository two ways: an advisory names the
// commit as its fix (whole or abbreviated ids), or the commit's message names a CVE or
// GHSA id. Advisories alone found 2 of the 618 commits of golang/go that name a CVE
// (study 0031, G3, 2026-11-30). A message id matches an advisory by its CVE or its own id
// and takes its severity; an id no advisory has stays, with no severity, so it counts
// only when the call asks for any.
func fixCommits(kevOnly bool) lakeQuery {
	return func(_ context.Context, r *query.Repo, _ git.OID, c function.BuiltinCall) (query.Named, error) {
		kev := c.Args["kev"]
		if kevOnly {
			kev = "only"
		}
		return query.Named{SQL: `SELECT commit_oid, advisory_id, cve, severity, score, kev, epss, summary, author_time, subject, found_by
FROM (` + fixesSQL("SELECT commit_oid FROM repo_commits WHERE repo_id = ?") + `)
WHERE rank >= ? AND (? <> 'only' OR kev)
ORDER BY kev DESC, score DESC NULLS LAST, epss DESC NULLS LAST, commit_oid LIMIT ` + limit(c),
			Args: []any{r.Row.RepoID, advisory.GradedRank(c.Args["severity"]), kev}, Release: func() {}}, nil
	}
}

// fixesSQL is the SQL of the fix commits among commits (a query of commit_oid), one
// row per commit and advisory, with the columns of security_fix_commits and rank (0 for
// an id no advisory has), in no order. Its own names start with fx_ so it can sit in a
// query whose names are short.
func fixesSQL(commits string) string {
	return `WITH fx_ref AS (
  SELECT DISTINCT advisory_id, lower(commit) AS commit FROM advisory_refs WHERE commit IS NOT NULL AND length(commit) >= 7),
fx_rc AS (` + commits + `),
fx_a AS (` + advisoryRanked + `),
fx_m AS (
  SELECT DISTINCT rc.commit_oid,
    CASE WHEN upper(t.id) LIKE 'CVE-%' THEN upper(t.id) ELSE 'GHSA' || lower(substr(t.id, 5)) END AS id
  FROM fx_rc rc JOIN commits c ON c.commit_oid = rc.commit_oid,
    unnest(regexp_extract_all(c.message, '` + fixIDs + `')) AS t(id)
  WHERE regexp_matches(c.message, '(?i)CVE-|GHSA-')),
fx_f AS (
  SELECT rc.commit_oid, x.advisory_id, NULL::VARCHAR AS id, 'advisory' AS found_by
  FROM fx_ref x JOIN fx_rc rc ON left(rc.commit_oid, 7) = left(x.commit, 7) AND starts_with(rc.commit_oid, x.commit)
  UNION ALL SELECT m.commit_oid, a.advisory_id, m.id, 'message' FROM fx_m m JOIN fx_a a ON a.cve = m.id
  UNION ALL SELECT m.commit_oid, a.advisory_id, m.id, 'message' FROM fx_m m JOIN fx_a a ON a.advisory_id = m.id
  UNION ALL SELECT m.commit_oid, m.id, m.id, 'message' FROM fx_m m
  WHERE NOT EXISTS (SELECT 1 FROM fx_a a WHERE a.cve = m.id) AND NOT EXISTS (SELECT 1 FROM fx_a a WHERE a.advisory_id = m.id))
SELECT f.commit_oid, f.advisory_id, coalesce(a.cve, CASE WHEN f.id LIKE 'CVE-%' THEN f.id END) AS cve,
  a.severity, a.score, coalesce(a.kev, false) AS kev, a.epss, a.summary, c.author_ts AS author_time,
  split_part(coalesce(c.message, ''), chr(10), 1) AS subject, f.found_by, coalesce(a.rank, 0) AS rank
FROM fx_f f LEFT JOIN fx_a a ON a.advisory_id = f.advisory_id
LEFT JOIN commits c ON c.commit_oid = f.commit_oid
WHERE (a.advisory_id IS NOT NULL OR f.found_by = 'message') AND a.withdrawn_ts IS NULL
QUALIFY row_number() OVER (PARTITION BY f.commit_oid, f.advisory_id ORDER BY f.found_by, c.author_ts) = 1`
}

// advisoryRanked is the advisories with their KEV flag, EPSS and a rank of the severity.
var advisoryRanked = `SELECT a.advisory_id, a.cve, a.severity, a.score, a.summary, a.withdrawn_ts,
  k.cve IS NOT NULL AS kev, e.epss,
  ` + advisory.RankSQL("a.severity") + ` AS rank
FROM advisories a LEFT JOIN (SELECT DISTINCT cve FROM kev) k ON k.cve = a.cve LEFT JOIN epss e ON e.cve = a.cve`

// severityChoices are the severities a call may ask for as its lowest: any, then low up to critical.
func severityChoices() []string {
	out := []string{"any"}
	sevs := advisory.Severities()
	for i := len(sevs) - 1; i >= 0; i-- {
		if advisory.GradedRank(sevs[i]) > 0 {
			out = append(out, sevs[i])
		}
	}
	return out
}
