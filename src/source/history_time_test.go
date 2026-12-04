package source

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// History rows carry the commit time next to the author time: a change written long
// before it landed, as on a reviewed change, keeps its old author time, and its commit
// time is when it landed. ListHistory and StreamHistory, from the base tables and from
// the read models, at the root and on a path.
func TestHistoryCommitTime(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "one\n", "first")
	// Written in June 2025, landed with the fixture's committer time, 2026-01-02.
	if err := os.WriteFile(filepath.Join(w, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "a.txt")
	gittest.Git(t, w, "commit", "-q", "-m", "reviewed", "--date=2025-06-01T00:00:00Z")
	gittest.Git(t, w, "tag", "v1") // the crawl takes every tag
	head := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	landed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	written := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			for _, path := range []string{"", "a.txt"} {
				var page sourcev1.ListHistoryResponse
				f.rest(t, "/v1/source/history", url.Values{"commit": {head}, "path": {path}}, &page)
				rows := page.GetCommits()
				if len(rows) == 0 || rows[0].GetCommit() != head {
					t.Fatalf("path %q: rows %v, want %s first", path, rows, head)
				}
				top := rows[0]
				if !top.GetAuthorTime().AsTime().Equal(written) || !top.GetCommitTime().AsTime().Equal(landed) {
					t.Errorf("path %q: author %v commit %v, want author %v commit %v", path,
						top.GetAuthorTime().AsTime(), top.GetCommitTime().AsTime(), written, landed)
				}
				for _, c := range rows[1:] {
					if !c.GetCommitTime().AsTime().Equal(landed) || !c.GetAuthorTime().AsTime().Equal(landed) {
						t.Errorf("path %q, %s: author %v commit %v, want both %v", path, c.GetSubject(),
							c.GetAuthorTime().AsTime(), c.GetCommitTime().AsTime(), landed)
					}
				}
				body := f.streamRoute(t, "/v1/source/history/stream", url.Values{"commit": {head}, "path": {path}})
				n := 0
				sse(t, body, func(data []byte) {
					m := &sourcev1.StreamHistoryResponse{}
					if err := protojson.Unmarshal(data, m); err != nil {
						t.Fatal(err)
					}
					for _, c := range m.GetCommits() {
						if c.GetCommit().GetCommit() == head && !c.GetCommit().GetCommitTime().AsTime().Equal(landed) {
							t.Errorf("path %q: streamed commit time %v, want %v", path, c.GetCommit().GetCommitTime().AsTime(), landed)
						}
						n++
					}
				})
				if n != len(rows) {
					t.Errorf("path %q: streamed %d rows, listed %d", path, n, len(rows))
				}
			}
		})
	}
}
