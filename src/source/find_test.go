package source

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/query"
)

// activityFixture is a repository whose 40 first-parent commits spread over two years
// and three authors, with a side branch of 5 commits by a fourth author merged with
// --no-ff: its commits are not on the first-parent chain.
func activityFixture(t *testing.T) string {
	t.Helper()
	return sharedRepo(t, "activity", buildActivityFixture)
}

func buildActivityFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	day := time.Date(2025, 11, 20, 12, 0, 0, 0, time.UTC)
	paths := []string{"src/main.go", "src/lib/x.go", "docs/guide.md", "README.md", "src/Main_test.go"}
	commit := func(n int, p, author string) {
		if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w, p), fmt.Appendf(nil, "%s change %d\n", p, n), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "--", p)
		gittest.Git(t, w, "commit", "-q", "-m", fmt.Sprintf("commit %d", n),
			"--author", author+" <"+author+"@example.com>", "--date", day.Format(time.RFC3339))
	}
	for n := range 40 {
		if n == 30 {
			gittest.Git(t, w, "checkout", "-q", "-b", "side")
			for j := range 5 {
				commit(100+j, paths[j], "side")
			}
			gittest.Git(t, w, "checkout", "-q", "main")
			gittest.Git(t, w, "merge", "-q", "--no-ff", "-X", "theirs", "-m", "merge side", "side")
		}
		commit(n, paths[(n*3)%len(paths)], []string{"ana", "bo", "cy"}[n%3])
		day = day.Add(time.Duration(n%9+1) * 23 * time.Hour)
	}
	gittest.Git(t, w, "tag", "v1", "HEAD~3")
	return w
}

// bucketStart is the first second of the bucket of ts, in UTC, as GetActivity counts.
func bucketStart(ts int64, bucket string) int64 {
	t := time.Unix(ts, 0).UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	switch bucket {
	case "hour":
		d = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.UTC)
	case "week":
		d = d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	case "month":
		d = d.AddDate(0, 0, 1-d.Day())
	case "year":
		d = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return d.Unix()
}

// gitActivity is GetActivity as `git log --first-parent` counts it: "start commits
// authors commit author_ts first_commit" per bucket, oldest first, of the commits whose
// author time is in rg. commit is the bucket's newest commit along the chain (the first
// git log gives) and first_commit its oldest.
func gitActivity(t *testing.T, w, commit, p, bucket string, rg query.Range) []string {
	t.Helper()
	args := []string{"log", "--no-renames", "--first-parent", "--format=%H %at %ae", commit}
	if p != "" {
		args = append(args, "--", p)
	}
	type row struct {
		commits        int64
		authors        map[string]bool
		newest, oldest string
		newestAt       int64
	}
	rows := map[int64]*row{}
	for line := range strings.Lines(gittest.Git(t, w, args...)) {
		f := strings.Fields(line)
		ts, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if at := time.Unix(ts, 0); (!rg.Since.IsZero() && at.Before(rg.Since)) || (!rg.Until.IsZero() && !at.Before(rg.Until)) {
			continue
		}
		b := bucketStart(ts, bucket)
		r := rows[b]
		if r == nil {
			r = &row{authors: map[string]bool{}, newest: f[0], newestAt: ts}
			rows[b] = r
		}
		r.commits++
		r.authors[f[2]] = true
		r.oldest = f[0]
	}
	var out []string
	for _, b := range slices.Sorted(maps.Keys(rows)) {
		r := rows[b]
		out = append(out, fmt.Sprintf("%d %d %d %s %d %s", b, r.commits, len(r.authors), r.newest, r.newestAt, r.oldest))
	}
	return out
}

// bucketEnd is the first second after the bucket that starts at start.
func bucketEnd(start int64, bucket string) time.Time {
	t := time.Unix(start, 0).UTC()
	switch bucket {
	case "hour":
		return t.Add(time.Hour)
	case "day":
		return t.AddDate(0, 0, 1)
	case "week":
		return t.AddDate(0, 0, 7)
	case "year":
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}

// arrowRows reads an Arrow IPC stream as one "a|b|c" string per row.
func arrowRows(t *testing.T, body []byte) []string {
	t.Helper()
	r, err := arrow.ReadIPC(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	var out []string
	for r.Next() {
		rec := r.RecordBatch()
		for i := range int(rec.NumRows()) {
			var cols []string
			for _, c := range rec.Columns() {
				cols = append(cols, c.ValueStr(i))
			}
			out = append(out, strings.Join(cols, "|"))
		}
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// FindFiles equals git ls-tree -r filtered by the text and the exclude ignoring case, and GetActivity
// equals git log --first-parent bucketed, from the base tables and from the read models.
// The Arrow surface streams the same rows as the JSON answers, with the cache headers of
// /raw.
func TestFindActivityMatchGit(t *testing.T) {
	t.Parallel()
	w := activityFixture(t)
	chain := strings.Split(gittest.Git(t, w, "rev-list", "--first-parent", "main"), "\n")
	commits := []string{chain[0], chain[len(chain)/2], chain[len(chain)-1]}
	// Windows of author time: open, open at each end, one that starts half a second after a
	// commit (so it leaves that commit out) and one that holds exactly one second.
	var times []int64
	for l := range strings.Lines(gittest.Git(t, w, "log", "--first-parent", "--format=%at", "main")) {
		ts, err := strconv.ParseInt(strings.TrimSpace(l), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, ts)
	}
	slices.Sort(times)
	lo, hi := time.Unix(times[len(times)/4], 0), time.Unix(times[3*len(times)/4], 0)
	windows := []query.Range{{}, {Since: lo}, {Until: hi}, {Since: lo.Add(500 * time.Millisecond), Until: hi}, {Since: lo, Until: lo.Add(time.Second)}}
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			t.Parallel()
			var repos sourcev1.ListRepositoriesResponse
			f.rest(t, "/v1/source/repositories", nil, &repos)
			repo := url.PathEscape(repos.GetRepositories()[0].GetId())
			for _, c := range commits {
				files := strings.Split(gittest.Git(t, w, "-c", "core.quotePath=false", "ls-tree", "-r", "--format=%(path)|%(objectmode)|%(objectname)", c), "\n")
				for _, tx := range [][2]string{{"", ""}, {"src", ""}, {"MAIN", ""}, {".md", ""}, {"lib/x", ""}, {"nothing", ""},
					{"", "_TEST.go"}, {"src", "lib/"}, {"", "nothing"}} {
					text, exclude := tx[0], tx[1]
					var want []string
					for _, l := range files {
						p, _, _ := strings.Cut(l, "|")
						p = strings.ToLower(p)
						if strings.Contains(p, strings.ToLower(text)) && (exclude == "" || !strings.Contains(p, strings.ToLower(exclude))) {
							want = append(want, l)
						}
					}
					q := url.Values{"commit": {c}, "text": {text}, "exclude": {exclude}}
					var got sourcev1.FindFilesResponse
					f.rest(t, "/v1/source/files/find", q, &got)
					var rows, arrowWant []string
					for _, m := range got.GetFiles() {
						rows = append(rows, m.GetPath()+"|"+m.GetMode()+"|"+m.GetOid())
						arrowWant = append(arrowWant, m.GetPath()+"|"+m.GetKind()+"|"+m.GetMode()+"|"+m.GetOid())
					}
					if !slices.Equal(rows, want) || got.GetTotal() != int64(len(want)) {
						t.Errorf("FindFiles %s %q but %q: %d of %d\n%q\nwant\n%q", c[:7], text, exclude, len(rows), got.GetTotal(), rows, want)
					}
					if len(want) > 2 {
						var page sourcev1.FindFilesResponse
						f.rest(t, "/v1/source/files/find", url.Values{"commit": {c}, "text": {text}, "exclude": {exclude}, "limit": {"2"}}, &page)
						if len(page.GetFiles()) != 2 || page.GetTotal() != int64(len(want)) || page.GetFiles()[1].GetPath() != got.GetFiles()[1].GetPath() {
							t.Errorf("FindFiles %q limit 2: %v", text, &page)
						}
					}
					checkArrow(t, f, "/arrow/v1/"+repo+"/files?"+q.Encode(), arrowWant)
				}
				for _, p := range []string{"", "src", "src/main.go", "README.md", "src/lib"} {
					for _, bucket := range []string{"hour", "day", "week", "month", "year", ""} {
						for i, rg := range windows {
							if i > 0 && bucket != "hour" && bucket != "" {
								continue
							}
							want := gitActivity(t, w, c, p, cmp.Or(bucket, "month"), rg)
							q := url.Values{"commit": {c}, "path": {p}, "bucket": {bucket}}
							aq := url.Values{"commit": {c}, "path": {p}, "bucket": {bucket}}
							for name, at := range map[string]time.Time{"since": rg.Since, "until": rg.Until} {
								if at.IsZero() {
									continue
								}
								q.Set(name, at.UTC().Format(time.RFC3339Nano))
								aq.Set(name, at.UTC().Format(time.RFC3339Nano))
								if at.Nanosecond() == 0 {
									aq.Set(name, strconv.FormatInt(at.Unix(), 10)) // the Arrow surface takes Unix seconds too
								}
							}
							var got sourcev1.GetActivityResponse
							f.rest(t, "/v1/source/activity", q, &got)
							var rows []string
							for _, b := range got.GetBuckets() {
								rows = append(rows, fmt.Sprintf("%d %d %d %s %d %s", b.GetStart().GetSeconds(), b.GetCommits(), b.GetAuthors(),
									b.GetCommit(), b.GetAuthorTime().GetSeconds(), b.GetFirstCommit()))
							}
							if !slices.Equal(rows, want) {
								t.Errorf("GetActivity %s %q %q %v:\n%q\nwant\n%q", c[:7], p, bucket, rg, rows, want)
							}
							// A bucket's commit is the first row ListHistory gives for the bucket's
							// window, so a client opens the bucket without reading its history.
							for _, b := range got.GetBuckets() {
								if i > 0 || bucket == "hour" {
									break // the open window, each scale from a day up
								}
								hq := url.Values{"commit": {c}, "path": {p}, "page_size": {"1"},
									"since": {b.GetStart().AsTime().UTC().Format(time.RFC3339)},
									"until": {bucketEnd(b.GetStart().GetSeconds(), cmp.Or(bucket, "month")).Format(time.RFC3339)}}
								var page sourcev1.ListHistoryResponse
								f.rest(t, "/v1/source/history", hq, &page)
								if len(page.GetCommits()) != 1 || page.GetCommits()[0].GetCommit() != b.GetCommit() {
									t.Errorf("ListHistory %s %q %q bucket %d: %v, want %s", c[:7], p, bucket, b.GetStart().GetSeconds(), &page, b.GetCommit())
								}
							}
							var arrowWant []string
							for _, r := range rows {
								arrowWant = append(arrowWant, strings.ReplaceAll(r, " ", "|"))
							}
							checkArrow(t, f, "/arrow/v1/"+repo+"/activity?"+aq.Encode(), arrowWant)
						}
					}
				}
			}
			// A branch is answered as its head is, never cached.
			branch := []string{"/v1/source/activity?commit=main"}
			if duckdb.ArrowBuilt {
				branch = append(branch, "/arrow/v1/"+repo+"/files?commit=main")
			}
			for _, route := range branch {
				if resp, body := f.get(t, route); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") == immutable || resp.Header.Get("ETag") != "" {
					t.Errorf("GET %s: %d %v %.80s", route, resp.StatusCode, resp.Header, body)
				}
			}
			for _, route := range []string{
				"/v1/source/activity?bucket=minute&commit=" + chain[0],
				"/v1/source/activity?since=2025-12-01T00:00:00Z&until=2025-12-01T00:00:00Z&commit=" + chain[0],
				"/v1/source/activity?since=yesterday&commit=" + chain[0],
				"/arrow/v1/" + repo + "/activity?since=1764547200&until=1764540000&commit=" + chain[0],
				"/arrow/v1/" + repo + "/activity?until=yesterday&commit=" + chain[0],
				"/v1/source/activity?path=../x&commit=" + chain[0],
				"/v1/source/files/find?limit=-1&commit=" + chain[0],
				"/v1/source/files/find?commit=" + strings.Repeat("0", 40),
				"/arrow/v1/" + repo + "/activity?bucket=minute&commit=" + chain[0],
				"/arrow/v1/nope/files?commit=" + chain[0],
				"/arrow/v1/" + repo + "/blame?commit=" + chain[0],
			} {
				if resp, body := f.get(t, route); resp.StatusCode/100 != 4 || resp.Header.Get("Cache-Control") == immutable {
					t.Errorf("GET %s: %d %q %s", route, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
				}
			}
		})
	}
}

// checkArrow gets an Arrow route and checks its rows, its cache headers and its 304; it
// checks the 501 of a build without -tags=duckdb_arrow instead.
func checkArrow(t *testing.T, f *fixtureServer, route string, want []string) {
	t.Helper()
	resp, body := f.get(t, route)
	if !duckdb.ArrowBuilt {
		if resp.StatusCode != http.StatusNotImplemented {
			t.Errorf("GET %s without Arrow: %d %s", route, resp.StatusCode, body)
		}
		return
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != arrow.ContentType {
		t.Fatalf("GET %s: %d %v %s", route, resp.StatusCode, resp.Header, body)
	}
	if got := arrowRows(t, body); !slices.Equal(got, want) {
		t.Errorf("GET %s:\n%q\nwant the rows of the JSON answer\n%q", route, got, want)
	}
	u, err := url.Parse(route)
	if err != nil {
		t.Fatal(err)
	}
	etag := resp.Header.Get("ETag")
	if resp.Header.Get("Cache-Control") != immutable || etag == "" {
		t.Errorf("GET %s headers: %v", route, resp.Header)
	}
	if resp, _ := f.get(t, route, "If-None-Match", etag); resp.StatusCode != http.StatusNotModified {
		t.Errorf("GET %s If-None-Match: %d", route, resp.StatusCode)
	}
	// The answer is kept, so the codings below are answered from memory and must decode
	// to the same rows.
	kept := false
	if st := f.srv.peek(); st != nil {
		st.arrows.c.Oldest(func(k string, _ any) bool {
			kept = strings.HasSuffix(k, "\x00"+u.Query().Encode())
			return !kept
		})
	}
	if !kept {
		t.Errorf("GET %s: the answer is not kept", route)
	}
	checkArrowEncodings(t, f, route, want)
}

// checkArrowEncodings asks for route in each coding: the bytes decode to the same rows,
// each coding has its own ETag, and a 304 needs the ETag of the coding asked for.
func checkArrowEncodings(t *testing.T, f *fixtureServer, route string, want []string) {
	t.Helper()
	etags := map[string]string{}
	for _, c := range []struct{ accept, enc string }{
		{"identity", ""},
		{"gzip;q=0.5, zstd", "zstd"},
		{"br, gzip", "gzip"},
		{"zstd;q=0, gzip", "gzip"},
	} {
		resp, body := f.get(t, route, "Accept-Encoding", c.accept)
		if got := resp.Header.Get("Content-Encoding"); resp.StatusCode != http.StatusOK || got != c.enc {
			t.Fatalf("GET %s Accept-Encoding %q: %d, Content-Encoding %q, want %q", route, c.accept, resp.StatusCode, got, c.enc)
		}
		if !strings.Contains(resp.Header.Get("Vary"), "Accept-Encoding") {
			t.Errorf("GET %s Accept-Encoding %q: no Vary: %v", route, c.accept, resp.Header)
		}
		var plain []byte
		switch c.enc {
		case "zstd":
			d, err := zstd.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			plain, err = io.ReadAll(d)
			d.Close()
			if err != nil {
				t.Fatal(err)
			}
		case "gzip":
			d, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			if plain, err = io.ReadAll(d); err != nil {
				t.Fatal(err)
			}
		default:
			plain = body
		}
		if got := arrowRows(t, plain); !slices.Equal(got, want) {
			t.Errorf("GET %s Accept-Encoding %q: rows %q", route, c.accept, got)
		}
		etags[c.enc] = resp.Header.Get("ETag")
		if r, _ := f.get(t, route, "Accept-Encoding", c.accept, "If-None-Match", etags[c.enc]); r.StatusCode != http.StatusNotModified {
			t.Errorf("GET %s Accept-Encoding %q If-None-Match: %d", route, c.accept, r.StatusCode)
		}
	}
	if len(etags) != 3 || etags[""] == etags["zstd"] || etags["zstd"] == etags["gzip"] {
		t.Errorf("GET %s: one ETag per coding, got %v", route, etags)
	}
	if r, _ := f.get(t, route, "Accept-Encoding", "gzip", "If-None-Match", etags["zstd"]); r.StatusCode != http.StatusOK {
		t.Errorf("GET %s: the zstd ETag answered a gzip request with %d", route, r.StatusCode)
	}
}

// commit_heatmap counts each commit on its author's clock or in UTC: the zones at both ends
// of the range (+14:00 and -12:00, whose minutes times 60 overflow a SMALLINT) move a
// commit across a day, and a commit on the hour is in that hour, one a second before in
// the one before.
func TestCommitHeatmapZones(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w := gittest.Init(t)
	for i, date := range []string{
		"2026-01-01T00:00:00+14:00", // Thursday 00h there, Wednesday 10h UTC
		"2026-01-03T23:59:59-12:00", // Saturday 23h there, Sunday 11h UTC
		"2026-01-05T09:00:00+00:00", // Monday 09h
		"2026-01-05T08:59:59+00:00", // Monday 08h
		"2026-01-05T09:30:00+05:30", // Monday 09h there, Monday 04h UTC
	} {
		gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("c%d", i), "--date", date)
	}
	gittest.Git(t, w, "tag", "v1")
	f := serve(t, w)
	cells := func(tz string) string {
		t.Helper()
		rows, err := runTool(t, f, "commit_heatmap", map[string]string{"tz": tz})
		if err != nil {
			t.Fatalf("tz %s: %v", tz, err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r["dow"]+"/"+r["hour"]+"="+r["commits"])
		}
		return strings.Join(out, " ")
	}
	if got, want := cells("author"), "1/8=1 1/9=2 4/0=1 6/23=1"; got != want {
		t.Errorf("tz author: %s, want %s", got, want)
	}
	if got, want := cells("utc"), "0/11=1 1/4=1 1/8=1 1/9=1 3/10=1"; got != want {
		t.Errorf("tz utc: %s, want %s", got, want)
	}
	// A window of author time leaves out what is before it, on any clock.
	rows, err := runTool(t, f, "commit_heatmap", map[string]string{"since": "2026-01-05T00:00:00Z"})
	if err != nil || len(rows) != 2 {
		t.Errorf("since Monday: %v %v", rows, err)
	}
	if _, err := runTool(t, f, "commit_heatmap", map[string]string{"tz": "local"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("tz local: %v, want InvalidArgument", err)
	}
}
