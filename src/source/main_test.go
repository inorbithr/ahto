package source

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
)

// repoTemplates are the fixture repositories built once for the package (sharedRepo), in
// a directory TestMain removes when the tests end.
var repoTemplates struct {
	root string
	mu   sync.Mutex
	made map[string]*sync.Once
	dirs map[string]string
}

// sharedRepo is a fresh copy of the repository build makes, for a test to own: it may
// commit to it. A fixture history takes hundreds of git processes to build, so the
// first call per name builds it and every call copies it (a file copy of a small
// repository costs a few milliseconds). build must give the same repository every time.
func sharedRepo(t *testing.T, name string, build func(*testing.T) string) string {
	t.Helper()
	repoTemplates.mu.Lock()
	once := repoTemplates.made[name]
	if once == nil {
		once = new(sync.Once)
		repoTemplates.made[name] = once
	}
	repoTemplates.mu.Unlock()
	once.Do(func() {
		src := build(t)
		dst := filepath.Join(repoTemplates.root, name)
		if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
			t.Fatal(err)
		}
		repoTemplates.mu.Lock()
		repoTemplates.dirs[name] = dst
		repoTemplates.mu.Unlock()
	})
	repoTemplates.mu.Lock()
	tmpl := repoTemplates.dirs[name]
	repoTemplates.mu.Unlock()
	if tmpl == "" {
		t.Fatalf("the %s fixture could not be built", name)
	}
	dst := filepath.Join(t.TempDir(), "repo")
	if err := os.CopyFS(dst, os.DirFS(tmpl)); err != nil {
		t.Fatal(err)
	}
	return dst
}

// The tests run client queries in query workers, as ahto does (isolate.go): the test
// program is the worker, so its main answers WorkerArg first.
func TestMain(m *testing.M) {
	// A worker started with LC_AHTO_TEST_HOG (a name the worker environment passes) holds
	// that many MiB of Go memory outside the engine, as a query result in Go would.
	if mib, err := strconv.Atoi(os.Getenv("LC_AHTO_TEST_HOG")); err == nil {
		go func() {
			hog := make([]byte, mib<<20)
			for i := 0; i < len(hog); i += 4096 {
				hog[i] = 1
			}
			time.Sleep(time.Hour)
			runtime.KeepAlive(hog)
		}()
	}
	if os.Getenv("LC_AHTO_TEST_OOM") != "" {
		oomHelper()
	}
	if os.Getenv("LC_AHTO_TEST_EXITNOTE") != "" {
		exitNote(1, "the gateway that started it is gone")
		os.Exit(1)
	}
	if RunQueryWorker(os.Args) {
		return
	}
	if path := os.Getenv("AHTO_TEST_FAKE_PARENT"); path != "" {
		fakeParent(path)
	}
	// No test reaches the real advisory feeds (up to 222 MB each, minutes on a loaded host,
	// #824): one that syncs without osvFeed gets a refused connection and fails at once.
	advisory.Feeds = []advisory.Feed{{Name: "osv:none", URL: "http://127.0.0.1:1/feed.zip", Kind: advisory.OSV, Default: true}}
	root, err := os.MkdirTemp("", "ahto-source-repos-")
	if err != nil {
		panic(err)
	}
	repoTemplates.root, repoTemplates.made, repoTemplates.dirs = root, map[string]*sync.Once{}, map[string]string{}
	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
