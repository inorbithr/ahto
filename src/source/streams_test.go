package source

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/0x19/ahto/src/git/gittest"
	sourcev1 "github.com/0x19/ahto/src/pb/ahto/source/v1"
)

// sse reads a server-sent event stream: the data of each message event decoded by
// next, and the name of the last event.
func sse(t *testing.T, body []byte, next func([]byte)) string {
	t.Helper()
	last := ""
	for ev := range bytes.SplitSeq(bytes.TrimSpace(body), []byte("\n\n")) {
		name, data, ok := bytes.Cut(ev, []byte("\ndata: "))
		if !ok {
			t.Fatalf("not an event: %q", ev)
		}
		last = string(bytes.TrimPrefix(name, []byte("event: ")))
		if last == "message" {
			next(data)
		}
	}
	return last
}

// streamRoute GETs a stream route and returns its body; it fails unless the answer is
// an event stream.
func (f *fixtureServer) streamRoute(t *testing.T, route string, q url.Values) []byte {
	t.Helper()
	resp, body := f.get(t, route+"?"+q.Encode())
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("GET %s?%s: %d %s %s", route, q.Encode(), resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	return body
}

// StreamFileStats and StreamHistory over REST send what ListFileStats and ListHistory
// answer, in chunks, with running counts and done on the last message; StreamHistory's
// counts equal git diff-tree against the first parent.
func TestStreams(t *testing.T) {
	w := activityFixture(t)
	gittest.Git(t, w, "rm", "-q", "docs/guide.md")
	gittest.Git(t, w, "commit", "-q", "-m", "drop the guide", "--author", "ana <ana@example.com>")
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			for _, dir := range []string{"", "src", "nothing"} {
				var want sourcev1.ListFileStatsResponse
				f.rest(t, "/v1/source/files/stats", url.Values{"commit": {head}, "path": {dir}, "limit": {"1000"}}, &want)
				for _, chunk := range []string{"2", "0"} {
					body := f.streamRoute(t, "/v1/source/files/stats/stream", url.Values{"commit": {head}, "path": {dir}, "chunk": {chunk}})
					var got []*sourcev1.FileStat
					var msgs []*sourcev1.StreamFileStatsResponse
					end := sse(t, body, func(data []byte) {
						m := &sourcev1.StreamFileStatsResponse{}
						if err := protojson.Unmarshal(data, m); err != nil {
							t.Fatal(err)
						}
						msgs = append(msgs, m)
						got = append(got, m.GetFiles()...)
					})
					last := msgs[len(msgs)-1]
					if end != "end" || !last.GetDone() || last.GetSent() != int64(len(got)) || last.GetTotal() != want.GetTotal() {
						t.Errorf("files %q chunk %s: end %q, last %v; want done, sent %d, total %d", dir, chunk, end, last, len(got), want.GetTotal())
					}
					for i, m := range msgs[:len(msgs)-1] {
						if m.GetDone() || (chunk == "2" && len(m.GetFiles()) != 2) {
							t.Errorf("files %q chunk %s: message %d has %d files, done %v", dir, chunk, i, len(m.GetFiles()), m.GetDone())
						}
					}
					if !slicesEqual(got, want.GetFiles()) {
						t.Errorf("files %q chunk %s: streamed %d files, ListFileStats %d", dir, chunk, len(got), len(want.GetFiles()))
					}
				}
			}

			for _, dir := range []string{"", "src", "docs"} {
				var want []*sourcev1.CommitSummary
				var page sourcev1.ListHistoryResponse
				f.rest(t, "/v1/source/history", url.Values{"commit": {head}, "path": {dir}, "limit": {"1000"}}, &page)
				want = page.GetCommits()
				body := f.streamRoute(t, "/v1/source/history/stream", url.Values{"commit": {head}, "path": {dir}, "chunk": {"4"}})
				var got []*sourcev1.HistoryCommit
				var last *sourcev1.StreamHistoryResponse
				end := sse(t, body, func(data []byte) {
					last = &sourcev1.StreamHistoryResponse{}
					if err := protojson.Unmarshal(data, last); err != nil {
						t.Fatal(err)
					}
					if !last.GetDone() && len(last.GetCommits()) != 4 {
						t.Errorf("history %q: a message of %d commits before the last", dir, len(last.GetCommits()))
					}
					got = append(got, last.GetCommits()...)
				})
				if end != "end" || !last.GetDone() || last.GetSent() != int64(len(got)) || len(got) != len(want) {
					t.Fatalf("history %q: end %q, last %v, %d commits; ListHistory has %d", dir, end, last, len(got), len(want))
				}
				for i, h := range got {
					if !proto.Equal(h.GetCommit(), want[i]) {
						t.Errorf("history %q commit %d: %v, want %v", dir, i, h.GetCommit(), want[i])
					}
					c := h.GetCommit().GetCommit()
					args := []string{"diff-tree", "-r", "--no-renames", "--name-status", "--no-commit-id", "--root", c}
					if parents := strings.Fields(gittest.Git(t, w, "rev-list", "--parents", "-n1", c)); len(parents) > 1 {
						args = []string{"diff-tree", "-r", "--no-renames", "--name-status", parents[1], c}
					}
					var n, a, d int64
					for _, l := range strings.Split(gittest.Git(t, w, args...), "\n") {
						if l == "" {
							continue
						}
						n++
						switch l[0] {
						case 'A':
							a++
						case 'D':
							d++
						}
					}
					if h.GetChanged() != n || h.GetAdded() != a || h.GetDeleted() != d {
						t.Errorf("commit %s: changed %d added %d deleted %d; git %d %d %d", c, h.GetChanged(), h.GetAdded(), h.GetDeleted(), n, a, d)
					}
				}
			}
			var first *sourcev1.StreamHistoryResponse
			sse(t, f.streamRoute(t, "/v1/source/history/stream", url.Values{"commit": {head}, "chunk": {"1"}}), func(data []byte) {
				if first == nil {
					first = &sourcev1.StreamHistoryResponse{}
					if err := protojson.Unmarshal(data, first); err != nil {
						t.Fatal(err)
					}
				}
			})
			if h := first.GetCommits()[0]; h.GetCommit().GetCommit() != head || h.GetDeleted() != 1 || h.GetChanged() != 1 {
				t.Errorf("the head deletes one file: %v", h)
			}
			for _, route := range []string{"/v1/source/files/stats/stream?chunk=5001&commit=" + head, "/v1/source/history/stream?chunk=-1&commit=" + head} {
				if resp, body := f.get(t, route); resp.StatusCode != http.StatusBadRequest {
					t.Errorf("%s: %d %s, want 400", route, resp.StatusCode, body)
				}
			}
		})
	}
}

func slicesEqual[T proto.Message](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !proto.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}
