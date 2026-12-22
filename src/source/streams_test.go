package source

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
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

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// sse reads a server-sent event stream: the data of each message event decoded by
// next, and the name of the last event.
func sse(t *testing.T, body []byte, next func([]byte)) string {
	t.Helper()
	last := ""
	for ev := range bytes.SplitSeq(bytes.TrimSpace(body), []byte("\n\n")) {
		if bytes.HasPrefix(ev, []byte(":")) { // a comment frame (": open", ": heartbeat"), not an event
			continue
		}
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

// watchRoute GETs a route that streams without end and returns a function that reads the
// next event: its name, with its data decoded into out when it is a message (out may be
// nil), and the data. header holds name, value pairs. The stream closes when the test ends.
func (f *fixtureServer) watchRoute(t *testing.T, route string, q url.Values, header ...string) func(out proto.Message) (string, []byte) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+route+"?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := fixtureClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("GET %s: %d %s", route, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	r := bufio.NewReader(resp.Body)
	type event struct {
		name string
		data []byte
		err  error
	}
	return func(out proto.Message) (string, []byte) {
		t.Helper()
		got := make(chan event, 1)
		go func() {
			var e event
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					e.err = err
					break
				}
				line = bytes.TrimRight(line, "\r\n")
				switch {
				case len(line) == 0 && e.name != "":
					got <- e
					return
				case bytes.HasPrefix(line, []byte("event: ")):
					e.name = string(line[len("event: "):])
				case bytes.HasPrefix(line, []byte("data: ")):
					e.data = line[len("data: "):]
				}
			}
			got <- e
		}()
		select {
		case e := <-got:
			if e.name == "" {
				t.Fatalf("%s ended: %v", route, e.err)
			}
			if e.name == "message" && out != nil {
				if err := protojson.Unmarshal(e.data, out); err != nil {
					t.Fatalf("%s: %v: %s", route, err, e.data)
				}
			}
			return e.name, e.data
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: no event in 20 s", route)
		}
		return "", nil
	}
}

// StreamFileStats and StreamHistory over REST send what ListFileStats and ListHistory
// answer, in chunks, with running counts and done on the last message; StreamHistory's
// counts equal git diff-tree against the first parent.
func TestStreams(t *testing.T) {
	t.Parallel()
	w := activityFixture(t)
	gittest.Git(t, w, "rm", "-q", "docs/guide.md")
	gittest.Git(t, w, "commit", "-q", "-m", "drop the guide", "--author", "ana <ana@example.com>")
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			for _, dir := range []string{"", "src"} {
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
				body := f.streamRoute(t, "/v1/source/history/stream", url.Values{"commit": {head}, "path": {dir}, "chunk": {"4"}, "paths": {"true"}})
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
					paths := []string{}
					for _, l := range strings.Split(gittest.Git(t, w, args...), "\n") {
						if l == "" {
							continue
						}
						if p := l[strings.IndexByte(l, '\t')+1:]; dir == "" || p == dir || strings.HasPrefix(p, dir+"/") {
							paths = append(paths, p)
						}
						n++
						switch l[0] {
						case 'A':
							a++
						case 'D':
							d++
						}
					}
					slices.Sort(paths)
					if fmt.Sprint(h.GetPaths()) != fmt.Sprint(paths) || h.GetPathsCut() {
						t.Errorf("commit %s under %q: paths %q cut %v; git %q", c, dir, h.GetPaths(), h.GetPathsCut(), paths)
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
			if h := first.GetCommits()[0]; h.GetCommit().GetCommit() != head || h.GetDeleted() != 1 || h.GetChanged() != 1 || h.GetPaths() != nil {
				t.Errorf("the head deletes one file, and no paths unless asked: %v", h)
			}
			// More paths than ChangePaths: the first ones by path, and paths_cut.
			query.ChangePaths = 1
			cut := 0
			sse(t, f.streamRoute(t, "/v1/source/history/stream", url.Values{"commit": {head}, "paths": {"true"}}), func(data []byte) {
				m := &sourcev1.StreamHistoryResponse{}
				if err := protojson.Unmarshal(data, m); err != nil {
					t.Fatal(err)
				}
				for _, h := range m.GetCommits() {
					if want := h.GetChanged() > 1; len(h.GetPaths()) != 1 || h.GetPathsCut() != want {
						t.Errorf("one path at most: %v", h)
					} else if want {
						cut++
					}
				}
			})
			query.ChangePaths = 1000
			if cut == 0 {
				t.Error("no commit of the fixture changes more than one path")
			}
			for _, route := range []string{"/v1/source/files/stats/stream?chunk=5001&commit=" + head, "/v1/source/history/stream?chunk=-1&commit=" + head} {
				if resp, body := f.get(t, route); resp.StatusCode != http.StatusBadRequest {
					t.Errorf("%s: %d %s, want 400", route, resp.StatusCode, body)
				}
			}
		})
	}
}

// StreamTimeLapse equals git: per bucket of first-parent commits that change the path,
// the commit and author counts of GetActivity, the newest commit, and each changed path
// with its net status from git diff-tree against the first parent (a path added and
// deleted in one bucket left out), its size from git cat-file at the frame's commit.
// Big frames come in parts; StreamActivity equals GetActivity per path.
func TestStreamTimeLapse(t *testing.T) {
	w := activityFixture(t)
	day := time.Date(2027, 3, 10, 9, 0, 0, 0, time.UTC)
	step := func(msg string, files map[string]string, rm ...string) {
		for p, body := range files {
			if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w, p), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, w, "add", "--", p)
		}
		for _, p := range rm {
			gittest.Git(t, w, "rm", "-q", "--", p)
		}
		gittest.Git(t, w, "commit", "-q", "-m", msg, "--author", "dee <dee@example.com>", "--date", day.Format(time.RFC3339))
		day = day.Add(time.Minute)
	}
	step("scratch", map[string]string{"src/tmp/scratch.txt": "x\n", "src/new.go": "package src\n"})
	step("drop scratch, guide", nil, "src/tmp/scratch.txt", "docs/guide.md")
	step("guide back", map[string]string{"docs/guide.md": "again\n", "src/new.go": "package src\n\nvar a = 1\n"})
	head := gittest.Git(t, w, "rev-parse", "HEAD")

	// lapse is the frames git gives: per frame "start commits authors newest" and then
	// "status path size" by path.
	lapse0 := func(p, bucket string) [][]string {
		args := []string{"log", "--no-renames", "--first-parent", "--reverse", "--format=%H %P %at", head}
		if p != "" {
			args = append(args, "--", p)
		}
		acts := gitActivity(t, w, head, p, bucket, query.Range{})
		// A bucket is every first-parent commit whose author time falls in it, wherever it
		// sits in the chain; commits are read oldest first.
		type frame struct {
			newest      string
			first, last map[string]byte
		}
		frames := map[int64]*frame{}
		for line := range strings.Lines(gittest.Git(t, w, args...)) {
			f := strings.Fields(line)
			ts, err := strconv.ParseInt(f[len(f)-1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			b := bucketStart(ts, bucket)
			fr := frames[b]
			if fr == nil {
				fr = &frame{first: map[string]byte{}, last: map[string]byte{}}
				frames[b] = fr
			}
			fr.newest = f[0]
			diff := []string{"diff-tree", "-r", "--no-renames", "--name-status", "--root", "--no-commit-id", f[0]}
			if len(f) > 2 {
				diff = []string{"diff-tree", "-r", "--no-renames", "--name-status", f[1], f[0]}
			}
			if p != "" {
				diff = append(diff, "--", p)
			}
			for l := range strings.Lines(gittest.Git(t, w, diff...)) {
				st, q, _ := strings.Cut(strings.TrimSpace(l), "\t")
				if _, ok := fr.first[q]; !ok {
					fr.first[q] = st[0]
				}
				fr.last[q] = st[0]
			}
		}
		var out [][]string
		for k, b := range slices.Sorted(maps.Keys(frames)) {
			fr := frames[b]
			// A frame carries the start, commits and authors of the bucket, not its commits.
			lines := []string{strings.Join(strings.Fields(acts[k])[:3], " ") + " " + fr.newest}
			for _, q := range slices.Sorted(maps.Keys(fr.first)) {
				st := fr.last[q]
				switch {
				case fr.first[q] == 'A' && st == 'D':
					continue
				case st == 'D':
				case fr.first[q] == 'A':
					st = 'A'
				case st == 'A':
					st = 'M'
				}
				size := "-"
				if st != 'D' {
					size = gittest.Git(t, w, "cat-file", "-s", fr.newest+":"+q)
				}
				lines = append(lines, fmt.Sprintf("%c %s %s", st, q, size))
			}
			out = append(out, lines)
		}
		if len(out) != len(acts) {
			t.Fatalf("%q %s: %d frames from git log, %d buckets from gitActivity", p, bucket, len(out), len(acts))
		}
		return out
	}

	// git's frames depend on the path and the bucket alone, not on the part sizes the
	// loops below vary, and the subtests read the same history: each is read once.
	lapseMemo := map[[2]string][][]string{}
	lapse := func(p, bucket string) [][]string {
		k := [2]string{p, bucket}
		if _, ok := lapseMemo[k]; !ok {
			lapseMemo[k] = lapse0(p, bucket)
		}
		return lapseMemo[k]
	}

	// stream reads a time-lapse stream as lapse writes git's, checking the parts.
	stream := func(f *fixtureServer, p, bucket string) [][]string {
		body := f.streamRoute(t, "/v1/source/timelapse/stream", url.Values{"commit": {head}, "path": {p}, "bucket": {bucket}})
		var out [][]string
		var msgs []*sourcev1.StreamTimeLapseResponse
		end := sse(t, body, func(data []byte) {
			m := &sourcev1.StreamTimeLapseResponse{}
			if err := protojson.Unmarshal(data, m); err != nil {
				t.Fatal(err)
			}
			msgs = append(msgs, m)
			if m.GetFrames() == 0 {
				// Nothing touched the path: one message, done.
				if len(msgs) != 1 || !m.GetDone() || len(m.GetChanges()) != 0 {
					t.Errorf("%q %s: an empty time-lapse sent %v", p, bucket, m)
				}
				return
			}
			if len(msgs) == 1 || msgs[len(msgs)-2].GetFrameEnd() {
				out = append(out, []string{fmt.Sprintf("%d %d %d %s", m.GetStart().AsTime().Unix(), m.GetCommits(), m.GetAuthors(), m.GetCommit())})
				if m.GetFrame() != int64(len(out)) {
					t.Errorf("%q %s: frame %d is number %d", p, bucket, m.GetFrame(), len(out))
				}
			}
			for _, c := range m.GetChanges() {
				size := "-"
				if c.Size != nil {
					size = strconv.FormatInt(c.GetSize(), 10)
				}
				if c.GetStatus() != "D" && (c.Lines == nil || c.GetLanguage() == "" && strings.HasSuffix(c.GetPath(), ".go")) || c.GetRole() == "" {
					t.Errorf("%q %s: change %v lacks lines, language or role", p, bucket, c)
				}
				out[len(out)-1] = append(out[len(out)-1], fmt.Sprintf("%s %s %s", c.GetStatus(), c.GetPath(), size))
			}
			if len(m.GetChanges()) > lapsePart {
				t.Errorf("%q %s: a part of %d changes", p, bucket, len(m.GetChanges()))
			}
		})
		last := msgs[len(msgs)-1]
		if last.GetFrames() == 0 {
			return nil
		}
		if end != "end" || !last.GetDone() || !last.GetFrameEnd() || last.GetFrames() != int64(len(out)) {
			t.Errorf("%q %s: end %q, last %v; want done and frame_end, frames %d", p, bucket, end, last, len(out))
		}
		for i, m := range msgs[:len(msgs)-1] {
			if m.GetDone() || m.GetFrames() != last.GetFrames() || (!m.GetFrameEnd() && len(m.GetChanges()) != lapsePart) {
				t.Errorf("%q %s: message %d: done %v, frames %d, frame_end %v with %d changes", p, bucket, i, m.GetDone(), m.GetFrames(), m.GetFrameEnd(), len(m.GetChanges()))
			}
		}
		return out
	}

	for _, derive := range []bool{false, true} {
		f := serveLake(t, w, derive)
		t.Run(fmt.Sprintf("derived=%v", derive), func(t *testing.T) {
			for _, part := range []int{2000, 1} {
				lapsePart = part
				// A first window of one frame reads the rest in a second window; 16
				// reads these few frames in one. The second pass of each is from memory.
				for _, first := range []int64{16, 1, 1} {
					lapseFirst = first
					for _, p := range []string{"", "src", "docs/guide.md", "nothing"} {
						for _, bucket := range []string{"month", "day"} {
							want, got := lapse(p, bucket), stream(f, p, bucket)
							if fmt.Sprint(got) != fmt.Sprint(want) {
								t.Errorf("part %d, first %d, %q %s:\n%v\nwant\n%v", part, first, p, bucket, got, want)
							}
							if !duckdb.ArrowBuilt {
								continue // the Arrow binary answers Unimplemented without the tag
							}
							if got := arrowLapse(t, f, &sourcev1.StreamTimeLapseRequest{Commit: head, Path: p, Bucket: bucket}); fmt.Sprint(got) != fmt.Sprint(want) {
								t.Errorf("arrow, first %d, %q %s:\n%v\nwant\n%v", first, p, bucket, got, want)
							}
						}
					}
				}
			}
			lapsePart, lapseFirst = 2000, 16
			// from_commit starts the window at the commit's author time, as since does.
			from := gittest.Git(t, w, "rev-parse", "HEAD~1")
			at, err := strconv.ParseInt(gittest.Git(t, w, "log", "-1", "--format=%at", from), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			since := time.Unix(at, 0).UTC().Format(time.RFC3339)
			for _, bucket := range []string{"day", "month"} {
				a := f.streamRoute(t, "/v1/source/timelapse/stream", url.Values{"commit": {head}, "bucket": {bucket}, "from_commit": {from}})
				b := f.streamRoute(t, "/v1/source/timelapse/stream", url.Values{"commit": {head}, "bucket": {bucket}, "since": {since}})
				if !bytes.Equal(a, b) || !bytes.Contains(a, []byte(head)) {
					t.Errorf("from_commit %s:\n%s\nsince:\n%s", bucket, a, b)
				}
				if duckdb.ArrowBuilt {
					if arrowFrom := arrowLapse(t, f, &sourcev1.StreamTimeLapseRequest{Commit: head, Bucket: bucket, FromCommit: from}); fmt.Sprint(arrowFrom) == "[]" {
						t.Errorf("arrow from_commit %s: nothing", bucket)
					}
				}
			}
			for q, code := range map[string]int{
				url.Values{"commit": {head}, "bucket": {"day"}, "from_commit": {from}, "since": {since}}.Encode(): http.StatusBadRequest,
				url.Values{"commit": {head}, "bucket": {"day"}, "from_commit": {"zz"}}.Encode():                   http.StatusNotFound,
			} {
				if resp, body := f.get(t, "/v1/source/timelapse/stream?"+q); resp.StatusCode != code {
					t.Errorf("%s: %d %s, want %d", q, resp.StatusCode, body, code)
				}
			}
			// The last day: scratch.txt came and went; the guide was deleted and came back.
			day := stream(f, "", "day")
			if got := strings.Join(day[len(day)-1][1:], ","); got != "M docs/guide.md 6,A src/new.go 23" {
				t.Errorf("the last day: %s", got)
			}

			paths := []string{"src", "", "docs/guide.md"}
			body := f.streamRoute(t, "/v1/source/activity/stream", url.Values{"commit": {head}, "paths": paths, "bucket": {"week"}})
			i := 0
			end := sse(t, body, func(data []byte) {
				m := &sourcev1.StreamActivityResponse{}
				if err := protojson.Unmarshal(data, m); err != nil {
					t.Fatal(err)
				}
				var want sourcev1.GetActivityResponse
				f.rest(t, "/v1/source/activity", url.Values{"commit": {head}, "path": {paths[i]}, "bucket": {"week"}}, &want)
				if m.GetPath() != paths[i] || !slicesEqual(m.GetBuckets(), want.GetBuckets()) || m.GetSent() != int64(i+1) ||
					m.GetTotal() != int64(len(paths)) || m.GetDone() != (i == len(paths)-1) {
					t.Errorf("activity %d: %v; GetActivity %v", i, m, &want)
				}
				i++
			})
			if end != "end" || i != len(paths) {
				t.Errorf("activity: end %q after %d messages", end, i)
			}
			// A path no commit ever changed is refused as GetActivity refuses it (see TestMissingPath):
			// the stream answers the paths before it, then ends with an error.
			i = 0
			gone := f.streamRoute(t, "/v1/source/activity/stream", url.Values{"commit": {head}, "paths": {"src", "nothing"}, "bucket": {"week"}})
			if end := sse(t, gone, func([]byte) { i++ }); end != "error" || i != 1 {
				t.Errorf("activity of a path never changed: end %q after %d messages, want error after 1", end, i)
			}

			// StreamUpkeep equals GetUpkeep per path at the same moment.
			asOf := "2026-02-01T00:00:00Z"
			// (a path that never existed is refused by upkeep, so it is left out here)
			paths = paths[:len(paths)-1]
			body = f.streamRoute(t, "/v1/source/upkeep/stream", url.Values{"commit": {head}, "paths": paths, "as_of": {asOf}})
			i = 0
			end = sse(t, body, func(data []byte) {
				m := &sourcev1.StreamUpkeepResponse{}
				if err := protojson.Unmarshal(data, m); err != nil {
					t.Fatal(err)
				}
				var want sourcev1.GetUpkeepResponse
				f.rest(t, "/v1/source/upkeep", url.Values{"commit": {head}, "path": {paths[i]}, "as_of": {asOf}}, &want)
				if m.GetPath() != paths[i] || !proto.Equal(m.GetUpkeep(), &want) || m.GetSent() != int64(i+1) ||
					m.GetTotal() != int64(len(paths)) || m.GetDone() != (i == len(paths)-1) {
					t.Errorf("upkeep %d: %v; GetUpkeep %v", i, m, &want)
				}
				i++
			})
			if end != "end" || i != len(paths) {
				t.Errorf("upkeep: end %q after %d messages", end, i)
			}
			many := url.Values{"commit": {head}, "paths": make([]string, maxActivityPaths+1)}
			for _, route := range []string{
				"/v1/source/timelapse/stream?" + url.Values{"commit": {head}, "bucket": {"fortnight"}}.Encode(),
				"/v1/source/activity/stream?" + url.Values{"commit": {head}, "bucket": {"fortnight"}}.Encode(),
				"/v1/source/activity/stream?" + many.Encode(),
				"/v1/source/upkeep/stream?" + many.Encode(),
			} {
				if resp, body := f.get(t, route); resp.StatusCode != http.StatusBadRequest {
					t.Errorf("%s: %d %s, want 400", route[:40], resp.StatusCode, body)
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

// arrowLapse reads the Arrow form of a time-lapse as TestStreamTimeLapse's lapse writes
// git's, checking that each bucket's data frame comes before the binary frame of its
// changes.
func arrowLapse(t *testing.T, f *fixtureServer, req *sourcev1.StreamTimeLapseRequest) [][]string {
	t.Helper()
	var bin []protocol.Binary
	for _, b := range f.srv.Binaries() {
		if b.Rpc == sourcev1.SourceService_StreamTimeLapse_FullMethodName && b.Format == FormatArrow {
			bin = append(bin, b)
		}
	}
	if len(bin) != 1 {
		t.Fatalf("%d arrow time-lapse binaries", len(bin))
	}
	out := &recordOut{}
	if err := bin[0].Serve(t.Context(), req, out); err != nil {
		t.Fatal(err)
	}
	if err := out.Flush(); err != nil {
		t.Fatal(err)
	}
	var lines [][]string
	for i, m := range out.msgs {
		if len(m.GetChanges()) != 0 || !m.GetFrameEnd() || m.GetFrame() != int64(i+1) || m.GetFrames() != int64(len(out.msgs)) {
			t.Errorf("bucket %d: %v", i, m)
		}
		lines = append(lines, []string{fmt.Sprintf("%d %d %d %s", m.GetStart().AsTime().Unix(), m.GetCommits(), m.GetAuthors(), m.GetCommit())})
	}
	rd, err := ipc.NewReader(&out.ipc)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Release()
	if !rd.Schema().Equal(lapseSchema) {
		t.Errorf("schema %v", rd.Schema())
	}
	name := func(a arrow.Array, i int) string {
		d := a.(*array.Dictionary)
		if d.IsNull(i) {
			return ""
		}
		return d.Dictionary().(*array.String).Value(d.GetValueIndex(i))
	}
	batch := 0
	for rd.Next() {
		rec := rd.RecordBatch()
		if batch >= len(out.before) {
			t.Fatalf("%d record batches in %d binary frames", batch+1, len(out.before))
		}
		for i := range int(rec.NumRows()) {
			b := int(rec.Column(0).(*array.Uint32).Value(i))
			if b < 1 || b > out.before[batch] {
				t.Fatalf("batch %d: bucket %d, %d buckets sent before it", batch, b, out.before[batch])
			}
			path, st := name(rec.Column(1), i), name(rec.Column(2), i)
			size := "-"
			if sz := rec.Column(3).(*array.Uint64); !sz.IsNull(i) {
				size = strconv.FormatUint(sz.Value(i), 10)
			}
			if st != "D" && (rec.Column(4).IsNull(i) || name(rec.Column(5), i) == "" && strings.HasSuffix(path, ".go")) || name(rec.Column(6), i) == "" {
				t.Errorf("arrow change %s lacks lines, language or role", path)
			}
			lines[b-1] = append(lines[b-1], fmt.Sprintf("%s %s %s", st, path, size))
		}
		batch++
	}
	if err := rd.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// recordOut is a protocol.BinaryOut that keeps what a Binary sends: the messages, the
// binary frames joined as one IPC stream, and per binary frame the messages before it.
type recordOut struct {
	buf, ipc bytes.Buffer
	msgs     []*sourcev1.StreamTimeLapseResponse
	before   []int
}

func (o *recordOut) Write(p []byte) (int, error) { return o.buf.Write(p) }

func (o *recordOut) Flush() error {
	if o.buf.Len() > 0 {
		o.before = append(o.before, len(o.msgs))
		o.ipc.Write(o.buf.Bytes())
		o.buf.Reset()
	}
	return nil
}

func (o *recordOut) Send(m proto.Message) error {
	_ = o.Flush()
	o.msgs = append(o.msgs, m.(*sourcev1.StreamTimeLapseResponse))
	return nil
}
