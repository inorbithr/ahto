package source

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/testwait"
)

// slowServer serves the fixture with a logger that writes to the returned buffer and
// slow_call set to limit. The warm-up and a call both log from their own goroutines, so
// the buffer is a locked one (race in CI, run 46959715914).
func slowServer(t *testing.T, limit time.Duration) (*Server, *testwait.Buffer) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Limits.SlowCall = limit
	crawlInto(t, s, fixture(t), true)
	buf := &testwait.Buffer{}
	srv, err := New(s, "test", zerolog.New(buf))
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, buf
}

// warmMethods are the calls the warm-up and the repository stats make on their own
// (warmAnswers, readStats), at a time no test controls; slowLines leaves them out.
var warmMethods = map[any]bool{"GetFileSummary": true, "ListHistory": true, "ListAuthors": true}

// slowLines is the "slow source call" lines of buf, decoded.
func slowLines(t *testing.T, buf *testwait.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(buf.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["message"] == "slow source call" && !warmMethods[m["method"]] {
			out = append(out, m)
		}
	}
	return out
}

// TestSlowSourceCallLog forces the slow path with a threshold of 0 and checks the line:
// the repository, the snapshot, the cache state and the phase times, and no path.
func TestSlowSourceCallLog(t *testing.T) {
	srv, buf := slowServer(t, 0)
	ctx := t.Context()
	const p = "README.md"
	req := &sourcev1.GetFileRequest{Path: p, Content: true}
	for range 2 { // a miss, then a hit
		if _, err := srv.GetFile(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	lines := slowLines(t, buf)
	if len(lines) != 2 {
		t.Fatalf("want 2 slow lines, got %d in\n%s", len(lines), buf.String())
	}
	miss, hit := lines[0], lines[1]
	for _, k := range []string{"method", "repo", "manifest_seq", "cache_hit", "total_ms", "acquire_ms", "lookup_ms", "entries_ms", "owners_ms", "cochanges_ms", "blob_ms"} {
		if _, ok := miss[k]; !ok {
			t.Errorf("miss line has no %s: %v", k, miss)
		}
	}
	if miss["method"] != "GetFile" || miss["cache_hit"] != false || hit["cache_hit"] != true {
		t.Errorf("method or cache state wrong: miss %v, hit %v", miss, hit)
	}
	if miss["repo"] == "" || miss["manifest_seq"].(float64) < 1 {
		t.Errorf("repo or snapshot missing: %v", miss)
	}
	if _, ok := hit["lookup_ms"]; ok {
		t.Errorf("a cache hit has no query phases: %v", hit)
	}
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "slow source call") {
			t.Logf("sample: %s", l)
			break
		}
	}
	if strings.Contains(buf.String(), "README") || strings.Contains(buf.String(), "path") {
		t.Errorf("the log names the path:\n%s", buf.String())
	}
}

// TestSlowSourceCallLogQuiet checks that a fast call and a negative threshold log nothing.
func TestSlowSourceCallLogQuiet(t *testing.T) {
	for name, limit := range map[string]time.Duration{"above": time.Hour, "off": -1} {
		srv, buf := slowServer(t, limit)
		if _, err := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: "README.md"}); err != nil {
			t.Fatal(err)
		}
		if n := len(slowLines(t, buf)); n != 0 {
			t.Errorf("%s: %d slow lines", name, n)
		}
	}
}

// TestSlowSearchLog forces the slow path and checks a Search's line: the repository, the
// snapshot, the partial flag and one time per kind, and not the words searched.
func TestSlowSearchLog(t *testing.T) {
	srv, buf := slowServer(t, 0)
	ctx := t.Context()
	const word = "zqxjkwordnotinfixture"
	for _, text := range []string{"README", word} {
		for range 2 { // a miss, then a hit
			if _, err := srv.Search(ctx, &sourcev1.SearchRequest{Text: text}); err != nil {
				t.Fatal(err)
			}
		}
	}
	lines := slowLines(t, buf)
	if len(lines) != 4 {
		t.Fatalf("want 4 slow lines, got %d in\n%s", len(lines), buf)
	}
	miss, hit := lines[0], lines[1]
	for _, k := range []string{"method", "manifest_seq", "cache_hit", "total_ms", "acquire_ms", "repos", "partial", "head_ms",
		"file_ms", "symbol_ms", "commit_ms", "person_ms", "code_ms"} {
		if _, ok := miss[k]; !ok {
			t.Errorf("miss line has no %s: %v", k, miss)
		}
	}
	if miss["method"] != "Search" || miss["cache_hit"] != false || hit["cache_hit"] != true || miss["partial"] != false {
		t.Errorf("method, cache state or partial wrong: miss %v, hit %v", miss, hit)
	}
	if miss["manifest_seq"].(float64) < 1 || miss["repos"].(float64) < 1 {
		t.Errorf("snapshot or repositories missing: %v", miss)
	}
	if _, ok := hit["code_ms"]; ok {
		t.Errorf("a cache hit has no phases: %v", hit)
	}
	if strings.Contains(buf.String(), "README") || strings.Contains(buf.String(), word) {
		t.Errorf("the log names the query:\n%s", buf)
	}
}
