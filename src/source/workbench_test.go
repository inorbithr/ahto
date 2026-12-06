package source

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/light"
)

// gitAuthor is an author as `git log --no-merges --full-history` counts them for a path.
type gitAuthor struct {
	name, email string
	n           int
	first, last int64
}

// gitAuthors is ListAuthors as `git log --no-merges --full-history` counts it: by email, the most
// commits first, then by name and email.
func gitAuthors(t *testing.T, w, commit, p string) []gitAuthor {
	t.Helper()
	return gitAuthorsIn(t, w, commit, p, -1<<62, 1<<62, false)
}

// gitAuthorsIn is gitAuthors over the commits authored in [since, until) (Unix
// seconds), one author per name instead of per email when byName.
func gitAuthorsIn(t *testing.T, w, commit, p string, since, until int64, byName bool) []gitAuthor {
	t.Helper()
	args := []string{"log", "--no-renames", "--no-merges", "--full-history", "--format=%at|%an|%ae", commit}
	if p != "" {
		args = append(args, "--", p)
	}
	by := map[string]*gitAuthor{}
	for line := range strings.Lines(gittest.Git(t, w, args...)) {
		f := strings.Split(strings.TrimSpace(line), "|")
		ts, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if ts < since || ts >= until {
			continue
		}
		key := f[2]
		if byName {
			key = f[1]
		}
		a := by[key]
		if a == nil {
			a = &gitAuthor{name: f[1], email: f[2], first: ts, last: ts}
			by[key] = a
		}
		a.n++
		a.first, a.last = min(a.first, ts), max(a.last, ts)
	}
	var out []gitAuthor
	for _, a := range by {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b gitAuthor) int {
		return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.name, b.name), cmp.Compare(a.email, b.email))
	})
	return out
}

// post sends body as JSON to a REST route and returns the answer and its body.
func (f *fixtureServer) post(t *testing.T, route, contentType, body string) (answer, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header}, out
}

// runQuery calls RunQuery over REST.
func (f *fixtureServer) runQuery(t *testing.T, req *sourcev1.RunQueryRequest) (answer, *sourcev1.RunQueryResponse, []byte) {
	t.Helper()
	in, err := protojson.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := f.post(t, "/v1/source/query", "application/json", string(in))
	var out sourcev1.RunQueryResponse
	if resp.StatusCode == http.StatusOK {
		if err := protojson.Unmarshal(body, &out); err != nil {
			t.Fatalf("RunQuery: %v: %s", err, body)
		}
	}
	return resp, &out, body
}

// ListFileStats equals git ls-tree and git log --first-parent per file, ListAuthors and
// GetUpkeep equal git log --no-merges --full-history per author (the side branch's author
// counts), from the base tables and from the
// read models, and the Arrow stats route streams the rows of ListFileStats. RunQuery
// runs one SELECT, cuts it to its limit, refuses anything else and stops at its timeout,
// over REST and Arrow.
func TestWorkbenchMatchGit(t *testing.T) {
	w := activityFixture(t)
	chain := strings.Split(gittest.Git(t, w, "rev-list", "--first-parent", "main"), "\n")
	commits := []string{chain[0], chain[len(chain)/2], chain[len(chain)-1]}
	all, err := strconv.Atoi(gittest.Git(t, w, "rev-list", "--count", "--all"))
	if err != nil {
		t.Fatal(err)
	}
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			var repos sourcev1.ListRepositoriesResponse
			f.rest(t, "/v1/source/repositories", nil, &repos)
			repo := url.PathEscape(repos.GetRepositories()[0].GetId())
			later := 0 // upkeep checks whose as_of falls before some of the changes
			for _, c := range commits {
				for _, dir := range []string{"", "src", "docs/guide.md"} {
					var want []string
					tree := gittest.Git(t, w, "-c", "core.quotePath=false", "ls-tree", "-r", "--format=%(path)|%(objectmode)|%(objectsize)", c)
					for _, l := range strings.Split(tree, "\n") {
						p, rest, _ := strings.Cut(l, "|")
						if dir != "" && p != dir && !strings.HasPrefix(p, dir+"/") {
							continue
						}
						mode, size, _ := strings.Cut(rest, "|")
						kind := map[string]string{"100644": "file", "100755": "exec", "120000": "symlink"}[mode]
						log := strings.Split(gittest.Git(t, w, "log", "--no-renames", "--first-parent", "--format=%H|%at|%ae", c, "--", p), "\n")
						emails := map[string]bool{}
						for _, e := range log {
							emails[strings.Split(e, "|")[2]] = true
						}
						last := strings.Split(log[0], "|")
						want = append(want, fmt.Sprintf("%s|%s|%s|1|%d|%d|%s|%s", p, kind, size, len(log), len(emails), last[0], last[1]))
					}
					if dir != "" && len(want) == 0 {
						continue // not in this snapshot: refused, see TestMissingPath
					}
					q := url.Values{"commit": {c}, "path": {dir}}
					var got sourcev1.ListFileStatsResponse
					f.rest(t, "/v1/source/files/stats", q, &got)
					var rows, arrowWant []string
					for _, s := range got.GetFiles() {
						rows = append(rows, fmt.Sprintf("%s|%s|%d|%d|%d|%d|%s|%d", s.GetPath(), s.GetKind(), s.GetSize(), s.GetLines(),
							s.GetCommits(), s.GetAuthors(), s.GetLastCommit(), s.GetLastTime().GetSeconds()))
						if want := map[string]string{".go": "Go", ".md": "Markdown"}[s.GetPath()[strings.LastIndex(s.GetPath(), "."):]]; s.GetLanguage() != want {
							t.Errorf("ListFileStats %s: language %q, want %q", s.GetPath(), s.GetLanguage(), want)
						}
						if want := filerole.Of(s.GetPath(), s.GetLanguage(), false); s.GetRole() != want || want == "" {
							t.Errorf("ListFileStats %s: role %q, want %q", s.GetPath(), s.GetRole(), want)
						}
						arrowWant = append(arrowWant, fmt.Sprintf("%s|%s|%d|%d|%s|%d|%d|%s|%d|%s", s.GetPath(), s.GetKind(), s.GetSize(), s.GetLines(),
							s.GetLanguage(), s.GetCommits(), s.GetAuthors(), s.GetLastCommit(), s.GetLastTime().GetSeconds(), s.GetRole()))
					}
					if !slices.Equal(rows, want) || got.GetTotal() != int64(len(want)) {
						t.Errorf("ListFileStats %s %q: %d of %d\n%q\nwant\n%q", c[:7], dir, len(rows), got.GetTotal(), rows, want)
					}
					if len(want) > 2 {
						var page sourcev1.ListFileStatsResponse
						f.rest(t, "/v1/source/files/stats", url.Values{"commit": {c}, "path": {dir}, "limit": {"2"}}, &page)
						if len(page.GetFiles()) != 2 || page.GetTotal() != int64(len(want)) || !proto.Equal(page.GetFiles()[1], got.GetFiles()[1]) {
							t.Errorf("ListFileStats %q limit 2: %v", dir, &page)
						}
					}
					checkArrow(t, f, "/arrow/v1/"+repo+"/stats?"+q.Encode(), arrowWant)

					// GetFileSummary is the sums of the same rows, the folders below dir and
					// the top 2 by commits, then path.
					var sum sourcev1.GetFileSummaryResponse
					if resp := f.rest(t, "/v1/source/files/summary", url.Values{"commit": {c}, "path": {dir}, "top": {"2"}}, &sum); resp.Header.Get("Cache-Control") != immutable {
						t.Errorf("GetFileSummary %q: Cache-Control %q", dir, resp.Header.Get("Cache-Control"))
					}
					var bytes, lines int64
					folders := map[string]bool{}
					files := slices.Clone(got.GetFiles())
					for _, s := range files {
						bytes, lines = bytes+s.GetSize(), lines+s.GetLines()
						for i, ch := range s.GetPath() {
							if ch == '/' && i > len(dir) {
								folders[s.GetPath()[:i]] = true
							}
						}
					}
					slices.SortStableFunc(files, func(a, b *sourcev1.FileStat) int { return cmp.Compare(b.GetCommits(), a.GetCommits()) })
					files = files[:min(2, len(files))]
					if sum.GetFiles() != int64(len(want)) || sum.GetBytes() != bytes || sum.GetLines() != lines || sum.GetFolders() != int64(len(folders)) ||
						len(sum.GetTop()) != len(files) {
						t.Errorf("GetFileSummary %s %q: %v, want %d files %d bytes %d lines %d folders", c[:7], dir, &sum, len(want), bytes, lines, len(folders))
					}
					for i := range sum.GetTop() {
						if !proto.Equal(sum.GetTop()[i], files[i]) {
							t.Errorf("GetFileSummary %q top %d: %v, want %v", dir, i, sum.GetTop()[i], files[i])
						}
					}
					// languages is the same files and lines per language, the most files first.
					byLang := map[string][2]int64{}
					for _, s := range got.GetFiles() {
						n := byLang[s.GetLanguage()]
						byLang[s.GetLanguage()] = [2]int64{n[0] + 1, n[1] + s.GetLines()}
					}
					var langs []string
					for l, n := range byLang {
						langs = append(langs, fmt.Sprintf("%s|%d|%d", l, n[0], n[1]))
					}
					slices.SortFunc(langs, func(a, b string) int {
						na, nb := byLang[strings.Split(a, "|")[0]][0], byLang[strings.Split(b, "|")[0]][0]
						return cmp.Or(cmp.Compare(nb, na), cmp.Compare(a, b))
					})
					var gotLangs []string
					for _, l := range sum.GetLanguages() {
						gotLangs = append(gotLangs, fmt.Sprintf("%s|%d|%d", l.GetLanguage(), l.GetFiles(), l.GetLines()))
					}
					if !slices.Equal(gotLangs, langs) {
						t.Errorf("GetFileSummary %s %q languages %q, want %q", c[:7], dir, gotLangs, langs)
					}
				}
				for _, p := range []string{"", "src", "src/main.go", "README.md"} {
					want := gitAuthors(t, w, c, p)
					if p != "" && len(want) == 0 {
						continue // never touched at this commit: refused, see TestMissingPath
					}
					var got sourcev1.ListAuthorsResponse
					resp := f.rest(t, "/v1/source/authors", url.Values{"commit": {c}, "path": {p}}, &got)
					var rows, wantRows []string
					for _, a := range got.GetAuthors() {
						rows = append(rows, fmt.Sprintf("%s|%s|%d|%d|%d", a.GetName(), a.GetEmail(), a.GetCommits(), a.GetFirstTime().GetSeconds(), a.GetLastTime().GetSeconds()))
					}
					for _, a := range want {
						wantRows = append(wantRows, fmt.Sprintf("%s|%s|%d|%d|%d", a.name, a.email, a.n, a.first, a.last))
					}
					if !slices.Equal(rows, wantRows) || got.GetTotal() != int64(len(want)) || resp.Header.Get("Cache-Control") != immutable {
						t.Errorf("ListAuthors %s %q: total %d\n%q\nwant\n%q", c[:7], p, got.GetTotal(), rows, wantRows)
					}
					// limit answers the first authors and the same total.
					if len(want) > 1 {
						var top sourcev1.ListAuthorsResponse
						f.rest(t, "/v1/source/authors", url.Values{"commit": {c}, "path": {p}, "limit": {"1"}}, &top)
						if len(top.GetAuthors()) != 1 || top.GetTotal() != int64(len(want)) || top.GetAuthors()[0].GetEmail() != got.GetAuthors()[0].GetEmail() {
							t.Errorf("ListAuthors %s %q limit 1: %v", c[:7], p, &top)
						}
					}
					// The side branch's commits are not on the first-parent chain; its
					// author counts all the same.
					if c == chain[0] && p == "" && !slices.ContainsFunc(got.GetAuthors(), func(a *sourcev1.Owner) bool { return a.GetName() == "side" && a.GetCommits() == 5 }) {
						t.Errorf("ListAuthors at the head leaves out the side branch's author: %q", rows)
					}
					// since and until keep the middle third of the path's history, half-open.
					if c == chain[0] && len(want) > 0 {
						lo, hi := want[0].first, want[0].last
						for _, a := range want {
							lo, hi = min(lo, a.first), max(hi, a.last)
						}
						since, until := lo+(hi-lo)/3, lo+2*(hi-lo)/3
						in := gitAuthorsIn(t, w, c, p, since, until, false)
						var got sourcev1.ListAuthorsResponse
						f.rest(t, "/v1/source/authors", url.Values{"commit": {c}, "path": {p},
							"since": {time.Unix(since, 0).UTC().Format(time.RFC3339)}, "until": {time.Unix(until, 0).UTC().Format(time.RFC3339)}}, &got)
						var rows, wantRows []string
						for _, a := range got.GetAuthors() {
							rows = append(rows, fmt.Sprintf("%s|%s|%d|%d|%d", a.GetName(), a.GetEmail(), a.GetCommits(), a.GetFirstTime().GetSeconds(), a.GetLastTime().GetSeconds()))
						}
						for _, a := range in {
							wantRows = append(wantRows, fmt.Sprintf("%s|%s|%d|%d|%d", a.name, a.email, a.n, a.first, a.last))
						}
						if !slices.Equal(rows, wantRows) || len(in) == len(want) && in[0].n == want[0].n {
							t.Errorf("ListAuthors %q in [%d, %d):\n%q\nwant\n%q", p, since, until, rows, wantRows)
						}
					}

					// GetUpkeep three months after the first commit of the path, inside the
					// fixture's half year: only the changes authored by then count, one
					// author per name.
					if len(want) == 0 {
						continue
					}
					var first int64
					for _, a := range want {
						first = cmp.Or(min(first, a.first), a.first)
					}
					asOf := time.Unix(first, 0).UTC().AddDate(0, 3, 0)
					upto := gitAuthorsIn(t, w, c, p, -1<<62, asOf.Unix()+1, true)
					commitsIn := func(as []gitAuthor) (n int) {
						for _, a := range as {
							n += a.n
						}
						return n
					}
					if commitsIn(upto) < commitsIn(want) {
						later++
					}
					var last int64
					var wantActive []string
					for _, a := range upto {
						last = max(last, a.last)
						if a.last >= asOf.AddDate(-1, 0, 0).Unix() {
							wantActive = append(wantActive, a.name)
						}
					}
					months := 0
					for !time.Unix(last, 0).UTC().AddDate(0, months+1, 0).After(asOf) {
						months++
					}
					var up sourcev1.GetUpkeepResponse
					resp = f.rest(t, "/v1/source/upkeep", url.Values{"commit": {c}, "path": {p}, "as_of": {asOf.Format(time.RFC3339)}}, &up)
					var active []string
					for _, a := range up.GetActiveAuthors() {
						active = append(active, a.GetName())
					}
					if up.GetLastChange().GetSeconds() != last || int(up.GetMonthsIdle()) != months || !slices.Equal(active, wantActive) ||
						int(up.GetAuthors()) != len(upto) || !up.GetAsOf().AsTime().Equal(asOf) || resp.Header.Get("Cache-Control") == immutable {
						t.Errorf("GetUpkeep %s %q at %s: %v; want last %d, %d months, active %q", c[:7], p, asOf, &up, last, months, wantActive)
					}
				}
			}
			if later == 0 {
				t.Error("GetUpkeep: no check had changes after as_of")
			}
			// Without as_of the moment is now.
			var up sourcev1.GetUpkeepResponse
			f.rest(t, "/v1/source/upkeep", url.Values{"commit": {chain[0]}}, &up)
			if d := time.Since(up.GetAsOf().AsTime()); d < 0 || d > time.Minute || up.GetLastChange() == nil {
				t.Errorf("GetUpkeep now: %v", &up)
			}

			// RunQuery.
			resp, q, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) AS n, 'x' AS s, NULL AS z, true AS b FROM commits"})
			if resp.StatusCode != http.StatusOK || !slices.Equal(q.GetColumns(), []string{"n", "s", "z", "b"}) || len(q.GetRows()) != 1 || q.GetTruncated() ||
				q.GetRows()[0].GetValues()[0].GetNumberValue() != float64(all) || q.GetRows()[0].GetValues()[1].GetStringValue() != "x" ||
				q.GetRows()[0].GetValues()[3].GetBoolValue() != true || resp.Header.Get("Cache-Control") == immutable {
				t.Errorf("RunQuery count: %d %s", resp.StatusCode, body)
			}
			// The answer names the type of each column, so a client can tell a DOUBLE of 1e15
			// from a BIGINT of the same size.
			resp, q, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 'x' AS s, CAST(1234567890123456 AS BIGINT) AS big, CAST(1e15 AS DOUBLE) AS d, true AS b"})
			if want := []string{"VARCHAR", "BIGINT", "DOUBLE", "BOOLEAN"}; resp.StatusCode != http.StatusOK || !slices.Equal(q.GetTypes(), want) {
				t.Errorf("RunQuery types: %v, want %v: %s", q.GetTypes(), want, body)
			}
			// The light build answers the same timestamp, blob and NULL row in the same
			// values (one jsonval.List for both).
			resp, q, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT NULL AS n, TIMESTAMP '2026-01-02 03:04:05' AS t, 'ab'::BLOB AS b"})
			lq, err := light.NewService(rowSelector{{nil, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), []byte("ab")}}).
				RunQuery(t.Context(), &sourcev1.RunQueryRequest{Sql: "SELECT 1"})
			if err != nil || resp.StatusCode != http.StatusOK || len(q.GetRows()) != 1 || len(lq.GetRows()) != 1 || !proto.Equal(q.GetRows()[0], lq.GetRows()[0]) {
				t.Errorf("RunQuery full %s, light %v (%v)", body, lq.GetRows(), err)
			}
			resp, q, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "WITH c AS (SELECT commit_oid FROM commits) SELECT * FROM c ORDER BY 1;", Limit: 3})
			if resp.StatusCode != http.StatusOK || len(q.GetRows()) != 3 || !q.GetTruncated() {
				t.Errorf("RunQuery limit 3: %d %s", resp.StatusCode, body)
			}
			// StreamQuery sends the same rows, chunk to a message, the columns on the first.
			var parts []*sourcev1.StreamQueryResponse
			end := sse(t, f.streamRoute(t, "/v1/source/query/stream", url.Values{
				"sql": {"WITH c AS (SELECT commit_oid FROM commits) SELECT * FROM c ORDER BY 1"}, "limit": {"3"}, "chunk": {"2"},
			}), func(data []byte) {
				var m sourcev1.StreamQueryResponse
				if err := protojson.Unmarshal(data, &m); err != nil {
					t.Fatalf("StreamQuery: %v: %s", err, data)
				}
				parts = append(parts, &m)
			})
			if end != "end" || len(parts) != 2 || !slices.Equal(parts[0].GetColumns(), []string{"commit_oid"}) || len(parts[1].GetColumns()) != 0 ||
				!slices.Equal(parts[0].GetTypes(), []string{"VARCHAR"}) || len(parts[1].GetTypes()) != 0 ||
				len(parts[0].GetRows()) != 2 || parts[0].GetSent() != 2 || parts[0].GetDone() ||
				len(parts[1].GetRows()) != 1 || parts[1].GetSent() != 3 || !parts[1].GetTruncated() || !parts[1].GetDone() ||
				!proto.Equal(parts[0].GetRows()[0], q.GetRows()[0]) || !proto.Equal(parts[1].GetRows()[0], q.GetRows()[2]) {
				t.Errorf("StreamQuery limit 3 chunk 2: %s %v", end, parts)
			}
			parts = nil
			end = sse(t, f.streamRoute(t, "/v1/source/query/stream", url.Values{"sql": {"SELECT count(*) AS n, author_email AS a FROM commits GROUP BY a"}}), func(data []byte) {
				if bytes.Contains(data, []byte("@")) {
					t.Errorf("StreamQuery sent an email address: %s", data)
				}
				var m sourcev1.StreamQueryResponse
				_ = protojson.Unmarshal(data, &m)
				parts = append(parts, &m)
			})
			if end != "end" || len(parts) != 1 || !parts[0].GetDone() || parts[0].GetTruncated() || len(parts[0].GetRows()) == 0 {
				t.Errorf("StreamQuery in one message: %s %v", end, parts)
			}
			for _, sql := range []string{"DROP VIEW commits", "SELEC 1", "SELECT * FROM read_text('/etc/hosts')"} {
				if resp, body := f.get(t, "/v1/source/query/stream?"+url.Values{"sql": {sql}}.Encode()); resp.StatusCode != http.StatusBadRequest {
					t.Errorf("StreamQuery %q: %d %s", sql, resp.StatusCode, body)
				}
			}
			if resp, body := f.get(t, "/v1/source/query/stream?"+url.Values{"sql": {"SELECT 1"}, "chunk": {"5001"}}.Encode()); resp.StatusCode != http.StatusBadRequest {
				t.Errorf("StreamQuery chunk 5001: %d %s", resp.StatusCode, body)
			}
			// No email address leaves the server, by column, alias or SELECT *: each reads
			// as its salted hash (atlas/adr/0028).
			resp, _, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT author_email AS a, list(committer_email) OVER () AS l, author_raw, * FROM commits"})
			if resp.StatusCode != http.StatusOK || bytes.Contains(body, []byte("@")) || !emailHash.Match(body) {
				t.Errorf("RunQuery emails: %d %s", resp.StatusCode, body)
			}
			for _, req := range []*sourcev1.RunQueryRequest{
				{Sql: "DROP VIEW commits"}, {Sql: "SELECT 1; SELECT 2"}, {Sql: "SELECT nope FROM commits"},
				{Sql: "SELECT 1", Limit: 100001}, {Sql: "SELECT 1", Timeout: durationpb.New(time.Hour)},
				{Sql: "SELECT * FROM read_text('/etc/hosts')"},
			} {
				if resp, _, body := f.runQuery(t, req); resp.StatusCode != http.StatusBadRequest {
					t.Errorf("RunQuery %q: %d %s", req.GetSql(), resp.StatusCode, body)
				}
			}
			// DuckDB's error and where it points, in the error body's details; public mode
			// says only the kind.
			resp, _, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELEC 1"})
			var e struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Details []struct {
					Type     string `json:"@type"`
					Kind     string `json:"kind"`
					Message  string `json:"message"`
					Position *int   `json:"position"`
					Length   int    `json:"length"`
				} `json:"details"`
			}
			if err := json.Unmarshal(body, &e); err != nil || resp.StatusCode != http.StatusBadRequest || e.Code != "invalid_argument" ||
				e.Message != `parser error: syntax error at or near "SELEC" (at character 0)` || len(e.Details) != 1 ||
				e.Details[0].Type != "type.googleapis.com/ahto.source.v1.QueryError" || e.Details[0].Kind != "parser" ||
				e.Details[0].Position == nil || *e.Details[0].Position != 0 || e.Details[0].Length != 5 {
				t.Errorf("RunQuery parse error: %d %s", resp.StatusCode, body)
			}
			f.srv.SetPublic(true)
			for sql, want := range map[string]string{
				"SELEC 1": "the query does not parse (parser error)", "SELECT nope FROM commits": "the query failed (binder error)",
			} {
				resp, _, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql})
				e.Details = nil
				if err := json.Unmarshal(body, &e); err != nil || resp.StatusCode != http.StatusBadRequest || e.Message != want || len(e.Details) != 0 {
					t.Errorf("RunQuery %q in public mode: %d %s", sql, resp.StatusCode, body)
				}
			}
			f.srv.SetPublic(false)
			slow := &sourcev1.RunQueryRequest{Sql: "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b", Timeout: durationpb.New(50 * time.Millisecond)}
			if resp, _, body := f.runQuery(t, slow); resp.StatusCode != http.StatusGatewayTimeout {
				t.Errorf("RunQuery past its timeout: %d %s", resp.StatusCode, body)
			}
			// The commits view is still there.
			if resp, q, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits"}); resp.StatusCode != http.StatusOK || q.GetRows()[0].GetValues()[0].GetNumberValue() != float64(all) {
				t.Errorf("RunQuery after the refusals: %d %s", resp.StatusCode, body)
			}

			// The Arrow query route: GET with ?sql= and POST with the SQL as the body.
			sql := "SELECT commit_oid FROM commits ORDER BY 1"
			oids := strings.Split(gittest.Git(t, w, "rev-list", "--all"), "\n")
			slices.Sort(oids)
			for _, call := range []func() (answer, []byte){
				func() (answer, []byte) {
					return f.get(t, "/arrow/v1/"+repo+"/query?"+url.Values{"sql": {sql}, "limit": {"5"}, "timeout": {"5s"}}.Encode())
				},
				func() (answer, []byte) {
					return f.post(t, "/arrow/v1/"+repo+"/query?limit=5", "application/sql", sql)
				},
			} {
				resp, body := call()
				if !duckdb.ArrowBuilt {
					if resp.StatusCode != http.StatusNotImplemented {
						t.Errorf("Arrow query without Arrow: %d %s", resp.StatusCode, body)
					}
					continue
				}
				if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("ETag") != "" {
					t.Fatalf("Arrow query: %d %v %s", resp.StatusCode, resp.Header, body)
				}
				if got := arrowRows(t, body); !slices.Equal(got, oids[:5]) {
					t.Errorf("Arrow query:\n%q\nwant\n%q", got, oids[:5])
				}
			}
			if resp, body := f.post(t, "/arrow/v1/"+repo+"/query", "application/sql", "DELETE FROM commits"); resp.StatusCode != http.StatusBadRequest {
				t.Errorf("Arrow query DELETE: %d %s", resp.StatusCode, body)
			}
			if resp, body := f.post(t, "/arrow/v1/"+repo+"/stats?commit="+chain[0], "application/sql", ""); resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("POST to the stats route: %d %s", resp.StatusCode, body)
			}

			// A branch is answered as its head is, never cached.
			branch := []string{"/v1/source/files/stats?commit=main"}
			if duckdb.ArrowBuilt {
				branch = append(branch, "/arrow/v1/"+repo+"/stats?commit=main")
			}
			for _, route := range branch {
				if resp, body := f.get(t, route); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") == immutable || resp.Header.Get("ETag") != "" {
					t.Errorf("GET %s: %d %v %.80s", route, resp.StatusCode, resp.Header, body)
				}
			}
			for _, route := range []string{
				"/v1/source/files/stats?limit=-1&commit=" + chain[0],
				"/v1/source/files/stats?path=../x&commit=" + chain[0],
				"/v1/source/authors?commit=" + strings.Repeat("0", 40),
				"/v1/source/authors?limit=-1&commit=" + chain[0],
				"/v1/source/upkeep?path=../x&commit=" + chain[0],
				"/arrow/v1/nope/query?sql=SELECT+1",
				"/arrow/v1/" + repo + "/query?sql=SELECT+1&timeout=forever",
				"/arrow/v1/" + repo + "/query?sql=SELECT+1&limit=x",
			} {
				if resp, body := f.get(t, route); resp.StatusCode/100 != 4 || resp.Header.Get("Cache-Control") == immutable {
					t.Errorf("GET %s: %d %q %s", route, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
				}
			}
		})
	}
}

// TestListAuthorsBlankIdent proves a blank author name or email counts as none: git
// lets a commit carry one (old kernel and php-src commits do), and it must neither take
// the place of the person's real name nor key everyone without an email as one person.
func TestListAuthorsBlankIdent(t *testing.T) {
	w := gittest.Init(t)
	const ts = "1767323045 +0000" // gittest's GIT_AUTHOR_DATE
	write := func(n int) {
		if err := os.WriteFile(filepath.Join(w, "a.txt"), fmt.Appendf(nil, "change %d\n", n), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "a.txt")
	}
	for n := range 2 {
		write(n)
		gittest.Git(t, w, "commit", "-q", "-m", "ann", "--author", "Ann <ann@example.com>")
	}
	// git commit refuses a blank ident, so these are written as raw objects.
	for n, ident := range []string{" <ann@example.com>", "Bo <>", "Cy <>", "  <>"} {
		write(10 + n)
		raw := fmt.Sprintf("tree %s\nparent %s\nauthor %s %s\ncommitter c <c@example.com> %s\n\nraw %d\n",
			gittest.Git(t, w, "write-tree"), gittest.Git(t, w, "rev-parse", "HEAD"), ident, ts, ts, n)
		p := filepath.Join(t.TempDir(), "commit")
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "update-ref", "HEAD", gittest.Git(t, w, "hash-object", "-t", "commit", "-w", "--literally", p))
	}
	gittest.Git(t, w, "tag", "v1") // the crawl fetches the tags too
	f := serveLake(t, w, false)
	var got sourcev1.ListAuthorsResponse
	f.rest(t, "/v1/source/authors", url.Values{"commit": {gittest.Git(t, w, "rev-parse", "HEAD")}}, &got)
	var rows []string
	for _, a := range got.GetAuthors() {
		rows = append(rows, fmt.Sprintf("%s|%s|%d", a.GetName(), a.GetEmail(), a.GetCommits()))
	}
	// The last commit has neither a name nor an email: it is named for its committer.
	if want := []string{"Ann|ann@example.com|3", "Bo||1", "Cy||1", "committed by c||1"}; !slices.Equal(rows, want) {
		t.Errorf("ListAuthors:\n%q\nwant\n%q", rows, want)
	}
}

// TestListAuthorsMailmapAndFallbacks proves ListAuthors folds the identities the .mailmap
// at HEAD names into one person, as git shortlog does, and that an author with no name
// gets one from the commit: the first Signed-off-by trailer, then the local part of a
// role address (php-src's changelog@, which is then a bot), then the committer.
func TestListAuthorsMailmapAndFallbacks(t *testing.T) {
	w := gittest.Init(t)
	const ts = "1767323045 +0000" // gittest's GIT_AUTHOR_DATE
	n := 0
	write := func() {
		n++
		if err := os.WriteFile(filepath.Join(w, "a.txt"), fmt.Appendf(nil, "change %d\n", n), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "a.txt")
	}
	write()
	gittest.Git(t, w, "commit", "-q", "-m", "ann", "--author", "Ann <ann@example.com>")
	write()
	gittest.Git(t, w, "commit", "-q", "-m", "old ann", "--author", "A. Old <ann.old@example.com>")
	write()
	gittest.Git(t, w, "commit", "-q", "-m", "bo", "--author", "Bo <bo@example.com>")
	if err := os.WriteFile(filepath.Join(w, ".mailmap"), []byte("Ann <ann@example.com> <ann.old@example.com>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", ".mailmap")
	for _, c := range []struct{ author, committer, message string }{
		{" <dee@example.com>", "c <c@example.com>", "fix\n\nSigned-off-by: Dee Proper <dee@example.com>\n"},
		{" <changelog@example.org>", " <>", "news\n"},
		{" <>", "Cy <cy@example.com>", "raw\n"},
	} {
		write()
		raw := fmt.Sprintf("tree %s\nparent %s\nauthor %s %s\ncommitter %s %s\n\n%s",
			gittest.Git(t, w, "write-tree"), gittest.Git(t, w, "rev-parse", "HEAD"), c.author, ts, c.committer, ts, c.message)
		p := filepath.Join(t.TempDir(), "commit")
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "update-ref", "HEAD", gittest.Git(t, w, "hash-object", "-t", "commit", "-w", "--literally", p))
	}
	gittest.Git(t, w, "tag", "v1") // the crawl fetches the tags too
	f := serveLake(t, w, false)
	var got sourcev1.ListAuthorsResponse
	f.rest(t, "/v1/source/authors", url.Values{"commit": {gittest.Git(t, w, "rev-parse", "HEAD")}}, &got)
	var rows []string
	for _, a := range got.GetAuthors() {
		rows = append(rows, fmt.Sprintf("%s|%s|%d|%s|bot=%v", a.GetName(), a.GetEmail(), a.GetCommits(), a.GetNameSource(), a.GetProfile().GetBot()))
	}
	want := []string{
		"Ann|ann@example.com|2|NAME_SOURCE_MAILMAP|bot=false",
		"Bo|bo@example.com|1|NAME_SOURCE_COMMIT|bot=false", // the committed name is not unspecified
		"Dee Proper|dee@example.com|1|NAME_SOURCE_SIGNED_OFF_BY|bot=false",
		"changelog|changelog@example.org|1|NAME_SOURCE_EMAIL|bot=true",
		"committed by Cy||1|NAME_SOURCE_COMMITTER|bot=false",
	}
	if !slices.Equal(rows, want) {
		t.Errorf("ListAuthors:\n%q\nwant\n%q", rows, want)
	}
}

// TestMailmapCountsOneAuthor proves the per-folder and per-file author counts (GetTree and
// ListFileStats) count two emails the .mailmap joins as one person, as ListAuthors does.
func TestMailmapCountsOneAuthor(t *testing.T) {
	w := gittest.Init(t)
	if err := os.MkdirAll(filepath.Join(w, "pkg"), 0o750); err != nil {
		t.Fatal(err)
	}
	for i, a := range []string{"Ann <ann@example.com>", "A. Old <ann.old@example.com>", "Bo <bo@example.com>"} {
		if err := os.WriteFile(filepath.Join(w, "pkg", "a.txt"), fmt.Appendf(nil, "change %d\n", i), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "pkg/a.txt")
		gittest.Git(t, w, "commit", "-q", "-m", "change", "--author", a)
	}
	if err := os.MkdirAll(filepath.Join(w, "solo"), 0o750); err != nil {
		t.Fatal(err)
	}
	for i, a := range []string{"Ann <ann@example.com>", "A. Old <ann.old@example.com>"} {
		if err := os.WriteFile(filepath.Join(w, "solo", "b.txt"), fmt.Appendf(nil, "solo %d\n", i), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "solo/b.txt")
		gittest.Git(t, w, "commit", "-q", "-m", "solo", "--author", a)
	}
	if err := os.WriteFile(filepath.Join(w, ".mailmap"), []byte("Ann <ann@example.com> <ann.old@example.com>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", ".mailmap")
	gittest.Git(t, w, "commit", "-q", "-m", "mailmap", "--author", "Bo <bo@example.com>")
	gittest.Git(t, w, "tag", "v1")
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			var tree sourcev1.GetTreeResponse
			f.rest(t, "/v1/source/tree", url.Values{"commit": {head}}, &tree)
			folder := int64(-1)
			for _, e := range tree.GetEntries() {
				if e.GetName() == "pkg" {
					folder = e.GetAuthors()
				}
			}
			if folder != 2 { // Ann under two emails, and Bo
				t.Errorf("GetTree: pkg has %d authors, want 2", folder)
			}
			var files sourcev1.ListFileStatsResponse
			f.rest(t, "/v1/source/files/stats", url.Values{"commit": {head}, "path": {"pkg"}}, &files)
			if len(files.GetFiles()) != 1 || files.GetFiles()[0].GetAuthors() != 2 {
				t.Errorf("ListFileStats: %v, want pkg/a.txt with 2 authors", files.GetFiles())
			}
			// solo/ was changed only by Ann, under two emails: one person.
			var act sourcev1.GetActivityResponse
			f.rest(t, "/v1/source/activity", url.Values{"commit": {head}, "path": {"solo"}, "bucket": {"year"}}, &act)
			if len(act.GetBuckets()) != 1 || act.GetBuckets()[0].GetCommits() != 2 || act.GetBuckets()[0].GetAuthors() != 1 {
				t.Errorf("GetActivity: %v, want 2 commits by 1 author", act.GetBuckets())
			}
			if duckdb.ArrowBuilt {
				rows, err := runTool(t, f, "hot_files", map[string]string{"path": "solo", "last": "100"})
				if err != nil {
					t.Fatalf("hot_files: %v", err)
				}
				if len(rows) != 1 || rows[0]["commits"] != "2" || rows[0]["authors"] != "1" {
					t.Errorf("hot_files: %v, want solo/b.txt with 2 commits by 1 author", rows)
				}
			}
		})
	}
}

// emailHash is an email address as client SQL reads it, in a JSON answer.
var emailHash = regexp.MustCompile(`"[0-9a-f]{16}"`)

// rowSelector is a light.Selector over fixed rows, as the query service hands them.
type rowSelector [][]any

func (r rowSelector) SelectEach(_ context.Context, _ string, _ int, head func(cols, types []string) error, fn func([]any) error) (bool, error) {
	if err := head(nil, nil); err != nil {
		return false, err
	}
	for _, row := range r {
		if err := fn(row); err != nil {
			return false, err
		}
	}
	return false, nil
}
