package source

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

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
