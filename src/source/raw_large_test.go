package source

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestHugeFileIsRefused: a file over mostWhole is refused with its size wherever a caller would read it whole, without a turn and
// without waiting for one. What ahto says of the file stays, and a file of just that size is read.
func TestHugeFileIsRefused(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	const line = "a line of text\n"
	size := int64(len(line) * (2 * freeRead / len(line)))
	gittest.Commit(t, w, "huge.txt", strings.Repeat(line, int(size)/len(line)), "huge")
	gittest.Git(t, w, "tag", "v1")
	f := serve(t, w)
	srv := f.srv
	srv.placeWait = time.Minute
	srv.mostWhole = size - 1
	oid := gittest.Git(t, w, "rev-parse", "HEAD:huge.txt")
	entry, err := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: "huge.txt"})
	if err != nil || entry.GetEntry().GetSize() != size || entry.GetRawUrl() == "" {
		t.Fatalf("the file without its text: %v, %v", entry, err)
	}
	read := func() map[string]error {
		_, whole := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: "huge.txt", Content: true})
		_, lines := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: "huge.txt", StartLine: 3, EndLine: 4})
		_, match := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: "huge.txt", Match: "text"})
		_, blob := srv.FunctionBlobs().ReadBlob(t.Context(), oid)
		return map[string]error{"text": whole, "lines": lines, "match": match, "read_blob": blob}
	}
	// Nobody gets a turn now, so an answer before the minute is over did not wait for one.
	_, _ = srv.reads.TryAcquire(wholeBytes), srv.sends.TryAcquire(wholeBytes)
	for name, err := range read() {
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), strconv.FormatInt(size, 10)) {
			t.Errorf("%s of a file over the limit: %v", name, err)
		}
	}
	if resp, body := f.get(t, entry.GetRawUrl()); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), strconv.FormatInt(size, 10)) {
		t.Errorf("/raw of a file over the limit: %d %.200s", resp.StatusCode, body)
	}
	srv.reads.Release(wholeBytes)
	srv.sends.Release(wholeBytes)

	srv.mostWhole = size
	for name, err := range read() {
		if err != nil {
			t.Errorf("%s of a file at the limit: %v", name, err)
		}
	}
	if resp, _ := f.get(t, entry.GetRawUrl()); resp.StatusCode != http.StatusOK {
		t.Errorf("/raw of a file at the limit: %d", resp.StatusCode)
	}
}

// TestLargeFilesTakeTurns: callers that read a large file whole wait for their turn or are told that ahto is busy, each gives
// its turn back, and small files need none. A client of /raw gets no turn to wait for, and not all the time in the world.
func TestLargeFilesTakeTurns(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	line := strings.Repeat("a", 99) + "\n"
	gittest.Commit(t, w, "small.txt", strings.Repeat(line, freeRead/100), "small")
	gittest.Commit(t, w, "large.txt", strings.Repeat(line, 16*freeRead/100), "large")
	gittest.Git(t, w, "tag", "v1")
	f := serve(t, w)
	srv := f.srv
	oid := func(p string) string { return gittest.Git(t, w, "rev-parse", "HEAD:"+p) }
	list, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	repo := list.GetRepositories()[0].GetId()
	text := func(p string, start int32) error {
		got, err := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Path: p, Content: true, StartLine: start})
		if err == nil && !strings.HasPrefix(got.GetText(), line) {
			t.Errorf("%s from line %d: %d bytes of text", p, start, len(got.GetText()))
		}
		return err
	}
	blob := func(p string) error {
		b, err := srv.FunctionBlobs().ReadBlob(t.Context(), oid(p)) // no run names a repository: the lake has one
		if err == nil && !strings.HasPrefix(string(b), line) {
			t.Errorf("read_blob of %s: %d bytes", p, len(b))
		}
		return err
	}
	raw := func(p string) int { resp, _ := f.get(t, RawURL(repo, oid(p), p)); return resp.StatusCode }
	free := func(b *semaphore.Weighted) bool {
		ok := b.TryAcquire(wholeBytes)
		if ok {
			b.Release(wholeBytes)
		}
		return ok
	}

	for _, p := range []string{"small.txt", "large.txt"} {
		if err := errors.Join(text(p, 0), text(p, 2), blob(p)); err != nil || raw(p) != http.StatusOK {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if err := text("large.txt", 1<<30); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a line past the end: %v", err)
	}
	if !free(srv.reads) || !free(srv.sends) {
		t.Fatal("a turn was not given back")
	}

	srv.placeWait = 50 * time.Millisecond
	_, _ = srv.reads.TryAcquire(wholeBytes), srv.sends.TryAcquire(wholeBytes)
	for name, err := range map[string]error{"text": text("large.txt", 0), "lines": text("large.txt", 3), "read_blob": blob("large.txt")} {
		if !errors.Is(err, errFileBusy) {
			t.Errorf("%s of a large file without a turn: %v", name, err)
		}
	}
	if got := raw("large.txt"); got != http.StatusTooManyRequests {
		t.Errorf("/raw of a large file without a turn: %d", got)
	}
	if err := errors.Join(text("small.txt", 0), blob("small.txt")); err != nil || raw("small.txt") != http.StatusOK {
		t.Errorf("a small file waited for a turn: %v", err)
	}
	srv.placeWait = time.Minute
	time.AfterFunc(50*time.Millisecond, func() { srv.reads.Release(wholeBytes) })
	if err := text("large.txt", 0); err != nil {
		t.Errorf("after its turn came: %v", err)
	}
	srv.sends.Release(wholeBytes)

	// A client that takes nothing: the kernel holds a part of the file, the rest waits for it. The time is for the head of the
	// answer too, and a busy machine needs some of it for that.
	srv.sendTime = func(int) time.Duration { return 5 * time.Second }
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url+RawURL(repo, oid("large.txt"), "large.txt"), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := fixtureClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if free(srv.sends) {
		t.Error("the file is out already: the test needs a larger one")
	}
	for end := time.Now().Add(time.Minute); !free(srv.sends); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a client that takes nothing keeps its turn")
		}
	}
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("the client was given all %d bytes after its time was over", n)
	}
}
