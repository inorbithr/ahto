package syncer

import (
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// A server that crawls what AddRepository names does not follow a redirect to another
// host, and does follow one within the host (issue #1239).
func TestAddRedirects(t *testing.T) {
	gittest.RequireGit(t)
	out, err := exec.CommandContext(t.Context(), "git", "--exec-path").Output()
	if err != nil {
		t.Skip("no git exec path")
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "one\n", "first")
	bare := gittest.Bare(t, src)

	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	h := &cgi.Handler{Path: backend, Root: "/new", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(bare), "GIT_HTTP_EXPORT_ALL=1"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/old/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new/"+strings.TrimPrefix(r.URL.Path, "/old/")+"?"+r.URL.RawQuery, http.StatusMovedPermanently)
	})
	mux.HandleFunc("/away/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/"+strings.TrimPrefix(r.URL.Path, "/away/")+"?"+r.URL.RawQuery, http.StatusFound)
	})
	mux.Handle("/new/", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s := settings(t)
	s.Git.AllowHTTP = true
	y := newSyncer(t, s)
	y.Start()

	j, err := y.Add(AddRequest{URL: srv.URL + "/away/bare.git"})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateFailed || !strings.Contains(j.Error, "another host") {
		t.Fatalf("redirect to another host finished as %s: %q", j.State, j.Error)
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the other host was reached %d times", n)
	}

	j, err = y.Add(AddRequest{URL: srv.URL + "/old/bare.git"})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || j.Result == nil || j.Result.Status != crawl.StatusPublished {
		t.Fatalf("redirect within the host finished as %+v", j)
	}

	// SyncRepository goes the same way: the stored remote is the address that redirects.
	sj, err := y.Sync(t.Context(), j.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if sj = wait(t, y, sj.ID); sj.State != StateDone {
		t.Fatalf("sync through a same-host redirect finished as %s: %q", sj.State, sj.Error)
	}
}
